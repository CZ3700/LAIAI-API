package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/playground"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	pg2026DefaultCanvasJSON   = `{"nodes":[],"edges":[],"viewport":{"x":0,"y":0,"zoom":1}}`
	pg2026MaxCanvasDataBytes  = 2 << 20 // 2 MiB max serialized workflow canvas
	pg2026MaxWorkflowNameLen  = 200
	pg2026MaxWorkflowDescLen  = 2000
	pg2026MaxWorkflowPageSize = 100
)

func pg2026NormalizeCanvasData(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return pg2026DefaultCanvasJSON, nil
	}
	if len(trimmed) > pg2026MaxCanvasDataBytes {
		return "", errPG2026CanvasTooLarge
	}

	var candidate string
	if strings.HasPrefix(trimmed, `"`) {
		if err := json.Unmarshal([]byte(trimmed), &candidate); err != nil {
			return "", errors.New("canvas_data 不是有效的 JSON 字符串")
		}
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			return pg2026DefaultCanvasJSON, nil
		}
		if len(candidate) > pg2026MaxCanvasDataBytes {
			return "", errPG2026CanvasTooLarge
		}
		if !json.Valid([]byte(candidate)) {
			return "", errors.New("canvas_data 字符串内容不是有效的 JSON")
		}
		return candidate, nil
	}

	if !json.Valid([]byte(trimmed)) {
		return "", errors.New("canvas_data 不是有效的 JSON")
	}
	return trimmed, nil
}

var errPG2026CanvasTooLarge = errors.New("工作流画布数据超过 2MB 上限")

func pg2026CountCanvasElements(raw string) (nodes, edges int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return 0, 0
	}
	var parsed struct {
		Nodes []json.RawMessage `json:"nodes"`
		Edges []json.RawMessage `json:"edges"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return 0, 0
	}
	return len(parsed.Nodes), len(parsed.Edges)
}

func pg2026ParseWorkflowID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "无效的工作流 ID")
		return 0, false
	}
	return id, true
}

func pg2026BuildWorkflowView(wf playground.Workflow, assetCount int64) playground.WorkflowView {
	nodes, edges := pg2026CountCanvasElements(wf.CanvasData)
	return playground.WorkflowView{
		Workflow:   wf,
		NodeCount:  nodes,
		EdgeCount:  edges,
		AssetCount: assetCount,
	}
}

func (s *Server) pg2026LoadOwnedWorkflow(c *gin.Context, id, orgID, userID uint64) (playground.Workflow, bool) {
	var wf playground.Workflow
	err := s.readOnly().WithContext(c.Request.Context()).
		Where("id = ? AND org_id = ? AND user_id = ? AND is_deleted = 0", id, orgID, userID).
		Take(&wf).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "工作流不存在或无权访问")
		return playground.Workflow{}, false
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "查询工作流失败")
		return playground.Workflow{}, false
	}
	return wf, true
}

func (s *Server) pg2026WorkflowAssetCount(c *gin.Context, workflowID uint64) int64 {
	var cnt int64
	_ = s.readOnly().WithContext(c.Request.Context()).
		Table("playground_2026_workflow_assets AS wa").
		Joins("JOIN playground_2026_assets AS a ON a.id = wa.asset_id AND a.is_deleted = 0").
		Where("wa.workflow_id = ?", workflowID).
		Count(&cnt).Error
	return cnt
}

func (s *Server) pg2026QueryWorkflowAssets(
	c *gin.Context,
	workflowID, orgID, userID uint64,
) ([]playground.AssetView, error) {
	assets := make([]playground.Asset, 0)
	err := s.readOnly().WithContext(c.Request.Context()).
		Table("playground_2026_assets AS a").
		Select("a.*").
		Joins("JOIN playground_2026_workflow_assets AS wa ON wa.asset_id = a.id").
		Where("wa.workflow_id = ? AND a.org_id = ? AND a.user_id = ? AND a.is_deleted = 0", workflowID, orgID, userID).
		Order("wa.created_at DESC, a.id DESC").
		Find(&assets).Error
	if err != nil {
		return nil, err
	}
	return s.pg2026AssetViews(c, assets)
}

func (s *Server) v1PG2026ListWorkflows(c *gin.Context) {
	claims := mustClaims(c)
	page := max(1, pg2026ParseIntDefault(c.Query("page"), 1))
	perPage := min(pg2026MaxWorkflowPageSize, max(1, pg2026ParseIntDefault(c.Query("per_page"), 40)))

	q := s.readOnly().WithContext(c.Request.Context()).
		Model(&playground.Workflow{}).
		Where("org_id = ? AND user_id = ? AND is_deleted = 0", claims.OrgID, claims.UserID)

	if kw := strings.TrimSpace(c.Query("q")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("name LIKE ? OR description LIKE ?", like, like)
	}
	if strings.TrimSpace(c.Query("pinned")) == "1" {
		q = q.Where("is_pinned = 1")
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		fail(c, http.StatusInternalServerError, "查询工作流数量失败")
		return
	}

	rows := make([]playground.Workflow, 0)
	if err := q.Order("is_pinned DESC, updated_at DESC, id DESC").
		Offset((page - 1) * perPage).
		Limit(perPage).
		Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "查询工作流列表失败")
		return
	}

	assetCounts := map[uint64]int64{}
	if len(rows) > 0 {
		ids := make([]uint64, 0, len(rows))
		for _, wf := range rows {
			ids = append(ids, wf.ID)
		}
		var grouped []struct {
			WorkflowID uint64 `gorm:"column:workflow_id"`
			Cnt        int64  `gorm:"column:cnt"`
		}
		_ = s.readOnly().WithContext(c.Request.Context()).
			Table("playground_2026_workflow_assets AS wa").
			Select("wa.workflow_id, COUNT(*) AS cnt").
			Joins("JOIN playground_2026_assets AS a ON a.id = wa.asset_id AND a.is_deleted = 0").
			Where("wa.workflow_id IN ?", ids).
			Group("wa.workflow_id").
			Scan(&grouped).Error
		for _, g := range grouped {
			assetCounts[g.WorkflowID] = g.Cnt
		}
	}

	store, _ := s.loadSystemObjectStore()
	views := make([]playground.WorkflowView, 0, len(rows))
	for _, wf := range rows {
		s.pg2026SignWorkflow(store, &wf)
		views = append(views, pg2026BuildWorkflowView(wf, assetCounts[wf.ID]))
	}
	c.JSON(http.StatusOK, gin.H{
		"data":     views,
		"total":    total,
		"page":     page,
		"per_page": perPage,
	})
}

func (s *Server) v1PG2026CreateWorkflow(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		CoverURL    string          `json:"cover_url"`
		CanvasData  json.RawMessage `json:"canvas_data"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "请求参数无效")
		return
	}

	canvasStr, err := pg2026NormalizeCanvasData(req.CanvasData)
	if err != nil {
		if errors.Is(err, errPG2026CanvasTooLarge) {
			fail(c, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	name := cmp.Or(strings.TrimSpace(req.Name), "未命名工作流")
	if len([]rune(name)) > pg2026MaxWorkflowNameLen {
		name = string([]rune(name)[:pg2026MaxWorkflowNameLen])
	}
	desc := strings.TrimSpace(req.Description)
	if len([]rune(desc)) > pg2026MaxWorkflowDescLen {
		desc = string([]rune(desc)[:pg2026MaxWorkflowDescLen])
	}

	now := s.now()
	wf := playground.Workflow{
		OrgID:       claims.OrgID,
		UserID:      claims.UserID,
		UID:         pg2026NewID("wf_"),
		Name:        name,
		Description: desc,
		CoverURL:    strings.TrimSpace(req.CoverURL),
		CanvasData:  canvasStr,
		IsDeleted:   0,
		IsPinned:    0,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.db.WithContext(c.Request.Context()).Create(&wf).Error; err != nil {
		fail(c, http.StatusInternalServerError, "创建工作流失败")
		return
	}

	c.JSON(http.StatusCreated, pg2026BuildWorkflowView(wf, 0))
}

func (s *Server) v1PG2026GetWorkflow(c *gin.Context) {
	claims := mustClaims(c)
	id, ok := pg2026ParseWorkflowID(c)
	if !ok {
		return
	}
	wf, ok := s.pg2026LoadOwnedWorkflow(c, id, claims.OrgID, claims.UserID)
	if !ok {
		return
	}
	assets, err := s.pg2026QueryWorkflowAssets(c, id, claims.OrgID, claims.UserID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "查询工作流关联资产失败")
		return
	}
	store, _ := s.loadSystemObjectStore()
	s.pg2026SignWorkflow(store, &wf)
	c.JSON(http.StatusOK, gin.H{
		"workflow": pg2026BuildWorkflowView(wf, int64(len(assets))),
		"assets":   assets,
	})
}

func (s *Server) v1PG2026UpdateWorkflow(c *gin.Context) {
	claims := mustClaims(c)
	id, ok := pg2026ParseWorkflowID(c)
	if !ok {
		return
	}
	wf, ok := s.pg2026LoadOwnedWorkflow(c, id, claims.OrgID, claims.UserID)
	if !ok {
		return
	}

	var req struct {
		Name        *string         `json:"name"`
		Description *string         `json:"description"`
		CoverURL    *string         `json:"cover_url"`
		CanvasData  json.RawMessage `json:"canvas_data"`
		IsPinned    *int8           `json:"is_pinned"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "请求参数无效")
		return
	}

	now := s.now()
	updates := map[string]any{
		"updated_at": now,
	}
	if req.Name != nil {
		name := cmp.Or(strings.TrimSpace(*req.Name), "未命名工作流")
		if len([]rune(name)) > pg2026MaxWorkflowNameLen {
			name = string([]rune(name)[:pg2026MaxWorkflowNameLen])
		}
		updates["name"] = name
		wf.Name = name
	}
	if req.Description != nil {
		desc := strings.TrimSpace(*req.Description)
		if len([]rune(desc)) > pg2026MaxWorkflowDescLen {
			desc = string([]rune(desc)[:pg2026MaxWorkflowDescLen])
		}
		updates["description"] = desc
		wf.Description = desc
	}
	if req.CoverURL != nil {
		cover := strings.TrimSpace(*req.CoverURL)
		updates["cover_url"] = cover
		wf.CoverURL = cover
	}
	if len(req.CanvasData) > 0 {
		canvasStr, err := pg2026NormalizeCanvasData(req.CanvasData)
		if err != nil {
			if errors.Is(err, errPG2026CanvasTooLarge) {
				fail(c, http.StatusRequestEntityTooLarge, err.Error())
				return
			}
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		updates["canvas_data"] = canvasStr
		wf.CanvasData = canvasStr
	}
	if req.IsPinned != nil {
		var pin int8
		if *req.IsPinned != 0 {
			pin = 1
		}
		updates["is_pinned"] = pin
		wf.IsPinned = pin
	}

	if err := s.db.WithContext(c.Request.Context()).
		Model(&playground.Workflow{}).
		Where("id = ? AND org_id = ? AND user_id = ? AND is_deleted = 0", id, claims.OrgID, claims.UserID).
		Updates(updates).Error; err != nil {
		fail(c, http.StatusInternalServerError, "更新工作流失败")
		return
	}
	wf.UpdatedAt = now
	store, _ := s.loadSystemObjectStore()
	s.pg2026SignWorkflow(store, &wf)
	c.JSON(http.StatusOK, pg2026BuildWorkflowView(wf, s.pg2026WorkflowAssetCount(c, id)))
}

func (s *Server) v1PG2026DuplicateWorkflow(c *gin.Context) {
	claims := mustClaims(c)
	id, ok := pg2026ParseWorkflowID(c)
	if !ok {
		return
	}
	orig, ok := s.pg2026LoadOwnedWorkflow(c, id, claims.OrgID, claims.UserID)
	if !ok {
		return
	}
	name := orig.Name + " (副本)"
	if len([]rune(name)) > pg2026MaxWorkflowNameLen {
		name = string([]rune(orig.Name)[:pg2026MaxWorkflowNameLen-5]) + " (副本)"
	}
	now := s.now()
	copyWF := playground.Workflow{
		OrgID:       claims.OrgID,
		UserID:      claims.UserID,
		UID:         pg2026NewID("wf_"),
		Name:        name,
		Description: orig.Description,
		CoverURL:    orig.CoverURL,
		CanvasData:  cmp.Or(strings.TrimSpace(orig.CanvasData), pg2026DefaultCanvasJSON),
		IsDeleted:   0,
		IsPinned:    0,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	var assetCount int64
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&copyWF).Error; err != nil {
			return err
		}
		res := tx.Exec(`INSERT INTO playground_2026_workflow_assets (workflow_id, asset_id, user_id, created_at)
			SELECT ?, wa.asset_id, wa.user_id, wa.created_at
			FROM playground_2026_workflow_assets wa
			JOIN playground_2026_assets a ON a.id=wa.asset_id AND a.user_id=wa.user_id
			WHERE wa.workflow_id=? AND a.org_id=? AND a.user_id=? AND a.is_deleted=0`,
			copyWF.ID,
			orig.ID,
			claims.OrgID,
			claims.UserID,
		)
		assetCount = res.RowsAffected
		return res.Error
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, "复制工作流失败")
		return
	}
	store, _ := s.loadSystemObjectStore()
	s.pg2026SignWorkflow(store, &copyWF)
	c.JSON(http.StatusCreated, pg2026BuildWorkflowView(copyWF, assetCount))
}

func (s *Server) v1PG2026DeleteWorkflow(c *gin.Context) {
	claims := mustClaims(c)
	id, ok := pg2026ParseWorkflowID(c)
	if !ok {
		return
	}
	res := s.db.WithContext(c.Request.Context()).
		Model(&playground.Workflow{}).
		Where("id = ? AND org_id = ? AND user_id = ? AND is_deleted = 0", id, claims.OrgID, claims.UserID).
		Updates(map[string]any{
			"is_deleted": 1,
			"updated_at": s.now(),
		})
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "删除工作流失败")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "工作流不存在或无权访问")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true, "id": id})
}

func (s *Server) v1PG2026ListWorkflowAssets(c *gin.Context) {
	claims := mustClaims(c)
	id, ok := pg2026ParseWorkflowID(c)
	if !ok {
		return
	}
	if _, ok := s.pg2026LoadOwnedWorkflow(c, id, claims.OrgID, claims.UserID); !ok {
		return
	}
	assets, err := s.pg2026QueryWorkflowAssets(c, id, claims.OrgID, claims.UserID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "查询工作流关联资产失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": assets})
}

func (s *Server) v1PG2026AttachWorkflowAssets(c *gin.Context) {
	claims := mustClaims(c)
	id, ok := pg2026ParseWorkflowID(c)
	if !ok {
		return
	}
	if _, ok := s.pg2026LoadOwnedWorkflow(c, id, claims.OrgID, claims.UserID); !ok {
		return
	}

	var req struct {
		AssetIDs []uint64 `json:"asset_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "请求参数无效")
		return
	}
	if len(req.AssetIDs) == 0 {
		c.JSON(http.StatusOK, gin.H{"attached": 0})
		return
	}

	// Filter strictly to non-deleted assets owned by the caller (org + user).
	validIDs := make([]uint64, 0, len(req.AssetIDs))
	if err := s.readOnly().WithContext(c.Request.Context()).
		Model(&playground.Asset{}).
		Where("id IN ? AND org_id = ? AND user_id = ? AND is_deleted = 0", req.AssetIDs, claims.OrgID, claims.UserID).
		Pluck("id", &validIDs).Error; err != nil {
		fail(c, http.StatusInternalServerError, "校验资产归属失败")
		return
	}
	if len(validIDs) == 0 {
		c.JSON(http.StatusOK, gin.H{"attached": 0})
		return
	}

	now := s.now()
	rows := make([]playground.WorkflowAsset, 0, len(validIDs))
	for _, aid := range validIDs {
		rows = append(rows, playground.WorkflowAsset{
			WorkflowID: id,
			AssetID:    aid,
			UserID:     claims.UserID,
			CreatedAt:  now,
		})
	}
	res := s.db.WithContext(c.Request.Context()).
		Clauses(clause.OnConflict{DoNothing: true}).
		Create(&rows)
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "关联工作流资产失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"attached": res.RowsAffected})
}

func (s *Server) v1PG2026DetachWorkflowAsset(c *gin.Context) {
	claims := mustClaims(c)
	id, ok := pg2026ParseWorkflowID(c)
	if !ok {
		return
	}
	assetID, err := strconv.ParseUint(strings.TrimSpace(c.Param("assetId")), 10, 64)
	if err != nil || assetID == 0 {
		fail(c, http.StatusBadRequest, "无效的资产 ID")
		return
	}
	if _, ok := s.pg2026LoadOwnedWorkflow(c, id, claims.OrgID, claims.UserID); !ok {
		return
	}
	if err := s.db.WithContext(c.Request.Context()).
		Where("workflow_id = ? AND asset_id = ? AND user_id = ?", id, assetID, claims.UserID).
		Delete(&playground.WorkflowAsset{}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "解除资产关联失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"detached": true})
}
