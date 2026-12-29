package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/objectstore"
	"github.com/laiai/laiai-next/core/internal/playground"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	pg2026MaxUploadBytes  int64 = 50 << 20  // 50 MiB server-proxied upload fallback
	pg2026MaxUploadBody   int64 = 55 << 20  // multipart overhead
	pg2026MaxPersistBytes int64 = 200 << 20 // 200 MiB upstream result persist limit
)

func (s *Server) pg2026CallerUID(ctx context.Context, userID uint64) string {
	var uid string
	_ = s.readOnly().WithContext(ctx).Table("users").Select("uid").Where("id = ?", userID).Scan(&uid).Error
	return cmp.Or(strings.TrimSpace(uid), strconv.FormatUint(userID, 10))
}

func (s *Server) pg2026SignAsset(store *objectstore.ObjectStore, a *playground.Asset) {
	if store == nil || a == nil {
		return
	}
	a.FileURL = store.ResolveReadableURL(a.ObjectKey, a.FileURL, time.Hour)
	if a.ThumbnailURL != "" {
		a.ThumbnailURL = store.ResolveReadableURL("", a.ThumbnailURL, time.Hour)
	}
}

func (s *Server) pg2026SignWorkflow(store *objectstore.ObjectStore, wf *playground.Workflow) {
	if store == nil || wf == nil || wf.CoverURL == "" {
		return
	}
	wf.CoverURL = store.ResolveReadableURL("", wf.CoverURL, time.Hour)
}

func pg2026ParseIntDefault(raw string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return def
	}
	return n
}

func pg2026NewID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func pg2026MediaFromContentType(ct, fallbackName string) string {
	lct := strings.ToLower(strings.TrimSpace(ct))
	switch {
	case strings.HasPrefix(lct, "video/"):
		return "video"
	case strings.HasPrefix(lct, "audio/"):
		return "audio"
	case strings.HasPrefix(lct, "image/"):
		return "image"
	}
	ext := objectstore.UploadExt(fallbackName, "")
	switch ext {
	case "mp4", "mov", "webm", "mkv", "avi", "m4v":
		return "video"
	case "mp3", "wav", "ogg", "m4a", "flac", "pcm", "aac", "opus":
		return "audio"
	default:
		return "image"
	}
}

func pg2026NormalizeMediaType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "video", "videos":
		return "video"
	case "audio", "audios", "voice", "music":
		return "audio"
	case "image", "images":
		return "image"
	default:
		return ""
	}
}

func (s *Server) ensureFavoritesAlbum(ctx context.Context, orgID, userID uint64) (playground.Album, error) {
	var fav playground.Album
	err := s.db.WithContext(ctx).
		Where("org_id = ? AND user_id = ? AND kind = 'favorites'", orgID, userID).
		First(&fav).Error
	if err == nil {
		return fav, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return fav, err
	}
	fav = playground.Album{
		OrgID:     orgID,
		UserID:    userID,
		Name:      "收藏夹",
		Kind:      "favorites",
		IsSystem:  1,
		SortOrder: 0,
	}
	if createErr := s.db.WithContext(ctx).
		Clauses(clause.OnConflict{DoNothing: true}).
		Create(&fav).Error; createErr != nil {
		return fav, createErr
	}
	if fav.ID == 0 {
		if err := s.db.WithContext(ctx).
			Where("org_id = ? AND user_id = ? AND kind = 'favorites'", orgID, userID).
			First(&fav).Error; err != nil {
			return fav, err
		}
	}
	return fav, nil
}

func (s *Server) v1PG2026PublicConfig(c *gin.Context) {
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)

	var bindings []pricing.ModelRuleBinding
	if err := rdb.Where("is_listed = 1 AND is_active = 1").
		Order("sort_order DESC, uid ASC, model ASC").
		Find(&bindings).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to load models")
		return
	}

	var classRows []ModelClassificationRow
	_ = rdb.Find(&classRows).Error
	typeNames := map[uint64]string{}
	providerNames := map[uint64]string{}
	for _, r := range classRows {
		switch r.Kind {
		case "type":
			typeNames[r.ID] = r.Name
		case "provider":
			providerNames[r.ID] = r.Name
		}
	}

	schemes := s.pg2026LoadSchemes()
	overrides := s.pg2026LoadModelOverrides()
	promptOptCfg := s.pg2026LoadPromptOptimizeConfig()
	models := make([]playground.PlaygroundModelView, 0, len(bindings))
	for _, b := range bindings {
		ov := s.pg2026LookupModelOverride(overrides, b)
		mv, ok := playground.BuildModelViewWithOverride(
			b,
			typeNames[b.TypeID],
			providerNames[b.ProviderID],
			schemes,
			ov,
			promptOptCfg.Enabled,
		)
		if !ok {
			continue
		}
		models = append(models, mv)
	}
	slices.SortStableFunc(models, func(a, b playground.PlaygroundModelView) int {
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return -1
			}
			return 1
		}
		if a.SortOrder != b.SortOrder {
			return b.SortOrder - a.SortOrder
		}
		return strings.Compare(a.Name, b.Name)
	})

	navModules := s.pg2026LoadNavModules()
	_, storageOK := s.loadSystemObjectStore()
	c.JSON(http.StatusOK, gin.H{
		"models":                  models,
		"schemes":                 schemes,
		"user_nav_modules":        navModules,
		"prompt_presets":          playground.DefaultPromptPresets(),
		"storage_configured":      storageOK,
		"prompt_optimize_enabled": promptOptCfg.Enabled,
		"error_mappings":          s.pg2026LoadErrorMappings(),
		"default_quota_mb":        s.pg2026DefaultQuotaMB(),
	})
}

func (s *Server) v1PG2026GetPrefs(c *gin.Context) {
	claims := mustClaims(c)
	var row playground.UserPref
	err := s.readOnly().WithContext(c.Request.Context()).
		Where("user_id = ?", claims.UserID).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusOK, gin.H{"prefs": gin.H{}})
			return
		}
		fail(c, http.StatusInternalServerError, "failed to load preferences")
		return
	}
	var prefs map[string]any
	if err := json.Unmarshal([]byte(row.PrefsJSON), &prefs); err != nil || prefs == nil {
		prefs = map[string]any{}
	}
	c.JSON(http.StatusOK, gin.H{"prefs": prefs})
}

func (s *Server) v1PG2026PutPrefs(c *gin.Context) {
	claims := mustClaims(c)
	var body struct {
		Prefs map[string]any `json:"prefs"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, "invalid prefs payload")
		return
	}
	if body.Prefs == nil {
		body.Prefs = map[string]any{}
	}
	encoded, err := json.Marshal(body.Prefs)
	if err != nil || len(encoded) > 128<<10 {
		fail(c, http.StatusBadRequest, "prefs payload too large or invalid")
		return
	}
	row := playground.UserPref{
		UserID:    claims.UserID,
		OrgID:     claims.OrgID,
		PrefsJSON: string(encoded),
		UpdatedAt: s.now().UTC(),
	}
	if err := s.db.WithContext(c.Request.Context()).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"org_id", "prefs_json", "updated_at"}),
		}).Create(&row).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to save preferences")
		return
	}
	c.JSON(http.StatusOK, gin.H{"prefs": body.Prefs})
}

func (s *Server) v1PG2026GetModelConfig(c *gin.Context) {
	claims := mustClaims(c)
	mid := strings.TrimSpace(c.Param("mid"))
	if mid == "" {
		fail(c, http.StatusBadRequest, "missing model mid")
		return
	}
	var row playground.UserModelConfig
	err := s.readOnly().WithContext(c.Request.Context()).
		Where("user_id = ? AND model_mid = ?", claims.UserID, mid).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusOK, gin.H{"model_mid": mid, "param_values": gin.H{}, "is_locked": 0})
			return
		}
		fail(c, http.StatusInternalServerError, "failed to load model config")
		return
	}
	var params map[string]any
	if json.Unmarshal([]byte(row.ParamValues), &params) != nil || params == nil {
		params = map[string]any{}
	}
	c.JSON(http.StatusOK, gin.H{
		"model_mid":    row.ModelMid,
		"param_values": params,
		"is_locked":    row.IsLocked,
	})
}

func (s *Server) v1PG2026PutModelConfig(c *gin.Context) {
	claims := mustClaims(c)
	mid := strings.TrimSpace(c.Param("mid"))
	if mid == "" {
		fail(c, http.StatusBadRequest, "missing model mid")
		return
	}
	var body struct {
		ParamValues map[string]any `json:"param_values"`
		IsLocked    *int8          `json:"is_locked"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, "invalid model config payload")
		return
	}
	if body.ParamValues == nil {
		body.ParamValues = map[string]any{}
	}
	encoded, err := json.Marshal(body.ParamValues)
	if err != nil || len(encoded) > 32<<10 {
		fail(c, http.StatusBadRequest, "model config too large or invalid")
		return
	}
	locked := int8(1)
	if body.IsLocked != nil {
		if *body.IsLocked == 0 {
			locked = 0
		}
	}
	now := s.now().UTC()
	row := playground.UserModelConfig{
		UserID:      claims.UserID,
		ModelMid:    mid,
		ParamValues: string(encoded),
		IsLocked:    locked,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.db.WithContext(c.Request.Context()).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "model_mid"}},
			DoUpdates: clause.AssignmentColumns([]string{"param_values", "is_locked", "updated_at"}),
		}).Create(&row).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to save model config")
		return
	}
	c.JSON(http.StatusOK, gin.H{"model_mid": mid, "param_values": body.ParamValues, "is_locked": locked})
}

func (s *Server) v1PG2026DeleteModelConfig(c *gin.Context) {
	claims := mustClaims(c)
	mid := strings.TrimSpace(c.Param("mid"))
	if err := s.db.WithContext(c.Request.Context()).
		Where("user_id = ? AND model_mid = ?", claims.UserID, mid).
		Delete(&playground.UserModelConfig{}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to delete model config")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (s *Server) v1PG2026StorageStats(c *gin.Context) {
	claims := mustClaims(c)
	_, storageOK := s.loadSystemObjectStore()
	stats, err := playground.GetStorageStatsWithDefault(c.Request.Context(), s.readOnly(), claims.OrgID, claims.UserID, s.pg2026DefaultQuotaBytes(), storageOK)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load storage stats")
		return
	}
	c.JSON(http.StatusOK, stats)
}

func (s *Server) v1PG2026ListAssets(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)

	page := max(1, pg2026ParseIntDefault(c.Query("page"), 1))
	perPage := min(100, max(1, pg2026ParseIntDefault(c.Query("per_page"), 40)))
	source := strings.ToLower(strings.TrimSpace(c.Query("source")))
	mediaType := pg2026NormalizeMediaType(c.Query("media_type"))
	albumIDRaw := strings.TrimSpace(c.Query("album_id"))
	kw := strings.TrimSpace(c.Query("q"))
	sortBy := strings.ToLower(strings.TrimSpace(c.Query("sort")))

	q := rdb.Model(&playground.Asset{}).
		Where("org_id = ? AND user_id = ? AND is_deleted = 0", claims.OrgID, claims.UserID)

	switch source {
	case "work", "works":
		q = q.Where("source_type = 'work'")
	case "upload", "uploads":
		q = q.Where("source_type = 'upload'")
	case "favorites":
		fav, err := s.ensureFavoritesAlbum(ctx, claims.OrgID, claims.UserID)
		if err != nil {
			fail(c, http.StatusInternalServerError, "failed to resolve favorites album")
			return
		}
		q = q.Where("id IN (SELECT asset_id FROM playground_2026_album_items WHERE album_id = ? AND user_id = ?)", fav.ID, claims.UserID)
	}

	if albumIDRaw != "" {
		aid, err := strconv.ParseUint(albumIDRaw, 10, 64)
		if err != nil || aid == 0 {
			fail(c, http.StatusBadRequest, "invalid album_id")
			return
		}
		var cnt int64
		_ = rdb.Model(&playground.Album{}).
			Where("id = ? AND org_id = ? AND user_id = ?", aid, claims.OrgID, claims.UserID).
			Count(&cnt).Error
		if cnt == 0 {
			fail(c, http.StatusNotFound, "album not found")
			return
		}
		q = q.Where("id IN (SELECT asset_id FROM playground_2026_album_items WHERE album_id = ? AND user_id = ?)", aid, claims.UserID)
	}

	if mediaType != "" {
		q = q.Where("media_type = ?", mediaType)
	}
	if kw != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(kw)) + "%"
		q = q.Where(`LOWER(prompt) LIKE ? ESCAPE '\' OR LOWER(file_name) LIKE ? ESCAPE '\' OR LOWER(model_name) LIKE ? ESCAPE '\'`, pat, pat, pat)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to count assets")
		return
	}

	switch sortBy {
	case "oldest":
		q = q.Order("created_at ASC, id ASC")
	case "name":
		q = q.Order("file_name ASC, id DESC")
	default:
		q = q.Order("created_at DESC, id DESC")
	}

	var rows []playground.Asset
	if err := q.Offset((page - 1) * perPage).Limit(perPage).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to list assets")
		return
	}

	// Enrich with favorite + album membership in one batch query.
	favID := uint64(0)
	if fav, err := s.ensureFavoritesAlbum(ctx, claims.OrgID, claims.UserID); err == nil {
		favID = fav.ID
	}
	albumMap := map[uint64][]uint64{}
	if len(rows) > 0 {
		ids := make([]uint64, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		var links []playground.AlbumItem
		_ = rdb.Where("user_id = ? AND asset_id IN ?", claims.UserID, ids).Find(&links).Error
		for _, l := range links {
			albumMap[l.AssetID] = append(albumMap[l.AssetID], l.AlbumID)
		}
	}

	store, _ := s.loadSystemObjectStore()
	out := make([]playground.AssetView, 0, len(rows))
	for _, r := range rows {
		s.pg2026SignAsset(store, &r)
		aids := albumMap[r.ID]
		if aids == nil {
			aids = []uint64{}
		}
		isFav := false
		for _, id := range aids {
			if favID > 0 && id == favID {
				isFav = true
				break
			}
		}
		out = append(out, playground.AssetView{
			Asset:      r,
			IsFavorite: isFav,
			AlbumIDs:   aids,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"data":     out,
		"total":    total,
		"page":     page,
		"per_page": perPage,
	})
}

func (s *Server) v1PG2026CreateAssetRecord(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		SourceType      string  `json:"source_type"`
		MediaType       string  `json:"media_type"`
		Status          string  `json:"status"`
		FileName        string  `json:"file_name"`
		FileSize        int64   `json:"file_size"`
		FileURL         string  `json:"file_url"`
		ObjectKey       string  `json:"object_key"`
		ThumbnailURL    string  `json:"thumbnail_url"`
		Prompt          string  `json:"prompt"`
		ModelMid        string  `json:"model_mid"`
		ModelName       string  `json:"model_name"`
		ParamValues     any     `json:"param_values"`
		AspectRatio     string  `json:"aspect_ratio"`
		Resolution      string  `json:"resolution"`
		DurationSeconds float64 `json:"duration_seconds"`
		Width           int     `json:"width"`
		Height          int     `json:"height"`
		UpstreamTaskID  string  `json:"upstream_task_id"`
		SysLogID        string  `json:"sys_log_id"`
		BatchID         string  `json:"batch_id"`
		ErrorMessage    string  `json:"error_message"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid asset record payload")
		return
	}
	src := strings.ToLower(strings.TrimSpace(req.SourceType))
	if src != "upload" {
		src = "work"
	}
	media := cmp.Or(pg2026NormalizeMediaType(req.MediaType), "image")
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status != "pending" && status != "error" {
		status = "done"
	}
	paramJSON := "{}"
	switch v := req.ParamValues.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			paramJSON = v
		}
	case nil:
	default:
		if b, err := json.Marshal(v); err == nil {
			paramJSON = string(b)
		}
	}
	now := s.now().UTC()
	row := playground.Asset{
		OrgID:           claims.OrgID,
		UserID:          claims.UserID,
		UID:             s.pg2026CallerUID(c.Request.Context(), claims.UserID),
		SourceType:      src,
		MediaType:       media,
		Status:          status,
		FileName:        strings.TrimSpace(req.FileName),
		FileSize:        max(0, req.FileSize),
		FileURL:         strings.TrimSpace(req.FileURL),
		ObjectKey:       strings.TrimSpace(req.ObjectKey),
		ThumbnailURL:    strings.TrimSpace(req.ThumbnailURL),
		Prompt:          req.Prompt,
		ModelMid:        strings.TrimSpace(req.ModelMid),
		ModelName:       strings.TrimSpace(req.ModelName),
		ParamValues:     paramJSON,
		AspectRatio:     strings.TrimSpace(req.AspectRatio),
		Resolution:      strings.TrimSpace(req.Resolution),
		DurationSeconds: max(0, req.DurationSeconds),
		Width:           max(0, req.Width),
		Height:          max(0, req.Height),
		UpstreamTaskID:  strings.TrimSpace(req.UpstreamTaskID),
		SysLogID:        strings.TrimSpace(req.SysLogID),
		BatchID:         strings.TrimSpace(req.BatchID),
		ErrorMessage:    req.ErrorMessage,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.db.WithContext(c.Request.Context()).Create(&row).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to create asset record")
		return
	}
	store, _ := s.loadSystemObjectStore()
	s.pg2026SignAsset(store, &row)
	c.JSON(http.StatusCreated, playground.AssetView{
		Asset:    row,
		AlbumIDs: []uint64{},
	})
}

func (s *Server) v1PG2026PatchAssetRecord(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid asset id")
		return
	}
	var existing playground.Asset
	if err := s.db.WithContext(c.Request.Context()).
		Where("id = ? AND org_id = ? AND user_id = ? AND is_deleted = 0", id, claims.OrgID, claims.UserID).
		First(&existing).Error; err != nil {
		fail(c, http.StatusNotFound, "asset not found")
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, "invalid patch payload")
		return
	}
	updates := map[string]any{"updated_at": s.now().UTC()}
	copyStr := func(key string) {
		if v, ok := body[key].(string); ok {
			updates[key] = strings.TrimSpace(v)
		}
	}
	copyStr("status")
	copyStr("file_name")
	copyStr("file_url")
	copyStr("thumbnail_url")
	copyStr("upstream_task_id")
	copyStr("sys_log_id")
	copyStr("error_message")
	copyStr("aspect_ratio")
	copyStr("resolution")
	if v, ok := body["file_size"].(float64); ok && v >= 0 {
		updates["file_size"] = int64(v)
	}
	if v, ok := body["duration_seconds"].(float64); ok && v >= 0 {
		updates["duration_seconds"] = v
	}
	if v, ok := body["width"].(float64); ok && v >= 0 {
		updates["width"] = int(v)
	}
	if v, ok := body["height"].(float64); ok && v >= 0 {
		updates["height"] = int(v)
	}
	if err := s.db.WithContext(c.Request.Context()).Model(&existing).Updates(updates).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to update asset record")
		return
	}
	_ = s.db.WithContext(c.Request.Context()).First(&existing, existing.ID).Error
	store, _ := s.loadSystemObjectStore()
	s.pg2026SignAsset(store, &existing)
	c.JSON(http.StatusOK, existing)
}

func (s *Server) v1PG2026PresignUpload(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	store, ok := s.loadSystemObjectStore()
	if !ok {
		fail(c, http.StatusServiceUnavailable, "对象存储未配置，请先在后台 系统设置 -> 存储配置 中配置 TOS 或 COS")
		return
	}
	var req struct {
		FileName    string `json:"file_name"`
		ContentType string `json:"content_type"`
		FileSize    int64  `json:"file_size"`
		MediaType   string `json:"media_type"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.FileName) == "" {
		fail(c, http.StatusBadRequest, "invalid presign payload")
		return
	}
	if req.FileSize > 0 {
		stats, fits, err := playground.CheckQuotaWithDefault(ctx, s.readOnly(), claims.OrgID, claims.UserID, s.pg2026DefaultQuotaBytes(), req.FileSize)
		if err != nil {
			fail(c, http.StatusInternalServerError, "failed to check storage quota")
			return
		}
		if !fits {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error": gin.H{
					"message":     "存储空间配额不足，请清理素材或联系管理员扩容",
					"used_bytes":  stats.UsedBytes,
					"quota_bytes": stats.QuotaBytes,
				},
			})
			return
		}
	}
	uid := s.pg2026CallerUID(ctx, claims.UserID)
	ext := objectstore.UploadExt(req.FileName, "bin")
	rel := fmt.Sprintf("uploads/%d_%s.%s", time.Now().UnixMilli(), pg2026NewID(""), ext)
	key := store.UserKey(uid, objectstore.UserFolderPlayground, rel)
	presigned, err := store.PresignPutURL(key, req.ContentType, 15*time.Minute)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to presign upload url")
		return
	}
	c.JSON(http.StatusOK, presigned)
}

func (s *Server) v1PG2026ConfirmUpload(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	store, ok := s.loadSystemObjectStore()
	if !ok {
		fail(c, http.StatusServiceUnavailable, "对象存储未配置")
		return
	}
	var req struct {
		ObjectKey       string  `json:"object_key"`
		FileName        string  `json:"file_name"`
		FileSize        int64   `json:"file_size"`
		ContentType     string  `json:"content_type"`
		MediaType       string  `json:"media_type"`
		Width           int     `json:"width"`
		Height          int     `json:"height"`
		DurationSeconds float64 `json:"duration_seconds"`
		FileHash        string  `json:"file_hash"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ObjectKey) == "" {
		fail(c, http.StatusBadRequest, "invalid confirm payload")
		return
	}
	uid := s.pg2026CallerUID(ctx, claims.UserID)
	expectedPrefix := store.UserKey(uid, objectstore.UserFolderPlayground, "uploads/")
	if !strings.HasPrefix(req.ObjectKey, expectedPrefix) {
		fail(c, http.StatusForbidden, "object key does not belong to current user")
		return
	}
	if req.FileSize > 0 {
		if _, fits, err := playground.CheckQuotaWithDefault(ctx, s.readOnly(), claims.OrgID, claims.UserID, s.pg2026DefaultQuotaBytes(), req.FileSize); err != nil {
			fail(c, http.StatusInternalServerError, "failed to check storage quota")
			return
		} else if !fits {
			fail(c, http.StatusRequestEntityTooLarge, "存储空间配额不足")
			return
		}
	}
	media := pg2026NormalizeMediaType(req.MediaType)
	if media == "" {
		media = pg2026MediaFromContentType(req.ContentType, req.FileName)
	}
	now := s.now().UTC()
	row := playground.Asset{
		OrgID:           claims.OrgID,
		UserID:          claims.UserID,
		UID:             uid,
		SourceType:      "upload",
		MediaType:       media,
		Status:          "done",
		FileName:        cmp.Or(strings.TrimSpace(req.FileName), path.Base(req.ObjectKey)),
		FileSize:        max(0, req.FileSize),
		FileURL:         store.FileURL(req.ObjectKey),
		ObjectKey:       req.ObjectKey,
		Width:           max(0, req.Width),
		Height:          max(0, req.Height),
		DurationSeconds: max(0, req.DurationSeconds),
		FileHash:        strings.TrimSpace(req.FileHash),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to confirm upload")
		return
	}
	s.pg2026SignAsset(store, &row)
	c.JSON(http.StatusCreated, playground.AssetView{Asset: row, AlbumIDs: []uint64{}})
}

func (s *Server) v1PG2026UploadAsset(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	store, ok := s.loadSystemObjectStore()
	if !ok {
		fail(c, http.StatusServiceUnavailable, "对象存储未配置，请先在后台 系统设置 -> 存储配置 中配置 TOS 或 COS")
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		fail(c, http.StatusBadRequest, "missing upload file")
		return
	}
	if fh.Size > pg2026MaxUploadBytes {
		fail(c, http.StatusRequestEntityTooLarge, "单文件不能超过 50MB")
		return
	}
	if _, fits, err := playground.CheckQuotaWithDefault(ctx, s.readOnly(), claims.OrgID, claims.UserID, s.pg2026DefaultQuotaBytes(), fh.Size); err != nil {
		fail(c, http.StatusInternalServerError, "failed to check storage quota")
		return
	} else if !fits {
		fail(c, http.StatusRequestEntityTooLarge, "存储空间配额不足，请清理素材或联系管理员扩容")
		return
	}
	f, err := fh.Open()
	if err != nil {
		fail(c, http.StatusBadRequest, "cannot read upload file")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, pg2026MaxUploadBytes+1))
	if err != nil || int64(len(data)) > pg2026MaxUploadBytes {
		fail(c, http.StatusRequestEntityTooLarge, "单文件不能超过 50MB")
		return
	}
	ct := fh.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	media := pg2026NormalizeMediaType(c.PostForm("media_type"))
	if media == "" {
		media = pg2026MediaFromContentType(ct, fh.Filename)
	}
	uid := s.pg2026CallerUID(ctx, claims.UserID)
	ext := objectstore.UploadExt(fh.Filename, "bin")
	key := store.UserKey(uid, objectstore.UserFolderPlayground, fmt.Sprintf("uploads/%d_%s.%s", time.Now().UnixMilli(), pg2026NewID(""), ext))
	urlStr, err := store.UploadFile(ctx, key, data, ct, "")
	if err != nil {
		s.Log().Error("pg2026 upload failed", "err", err)
		fail(c, http.StatusBadGateway, "上传至对象存储失败")
		return
	}
	sum := sha256.Sum256(data)
	now := s.now().UTC()
	row := playground.Asset{
		OrgID:      claims.OrgID,
		UserID:     claims.UserID,
		UID:        uid,
		SourceType: "upload",
		MediaType:  media,
		Status:     "done",
		FileName:   fh.Filename,
		FileSize:   int64(len(data)),
		FileURL:    urlStr,
		ObjectKey:  key,
		FileHash:   hex.EncodeToString(sum[:]),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		_ = store.DeleteFile(ctx, key)
		fail(c, http.StatusInternalServerError, "failed to save asset record")
		return
	}
	s.pg2026SignAsset(store, &row)
	c.JSON(http.StatusCreated, playground.AssetView{Asset: row, AlbumIDs: []uint64{}})
}

func (s *Server) v1PG2026PersistAsset(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	var req struct {
		AssetID   uint64 `json:"asset_id"`
		SourceURL string `json:"source_url"`
		MediaType string `json:"media_type"`
		FileName  string `json:"file_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid persist payload")
		return
	}
	srcURL := strings.TrimSpace(req.SourceURL)
	if !strings.HasPrefix(srcURL, "http://") && !strings.HasPrefix(srcURL, "https://") {
		fail(c, http.StatusBadRequest, "invalid source_url")
		return
	}
	// SSRF protection: guarded media client blocks private, loopback, and metadata IPs at dial time.
	store, ok := s.loadSystemObjectStore()
	if !ok {
		c.JSON(http.StatusOK, gin.H{"persisted": false, "file_url": srcURL, "reason": "storage_not_configured"})
		return
	}
	client := relay.NewGuardedMediaClient(60*time.Second, false)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, srcURL, nil)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid source_url")
		return
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "ssrf blocked") {
			fail(c, http.StatusBadRequest, "source_url blocked by security policy")
			return
		}
		fail(c, http.StatusBadGateway, "failed to download upstream asset")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail(c, http.StatusBadGateway, fmt.Sprintf("upstream returned status %d", resp.StatusCode))
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, pg2026MaxPersistBytes+1))
	if err != nil || int64(len(data)) > pg2026MaxPersistBytes {
		fail(c, http.StatusRequestEntityTooLarge, "upstream asset exceeds persist limit")
		return
	}
	if _, fits, err := playground.CheckQuotaWithDefault(ctx, s.readOnly(), claims.OrgID, claims.UserID, s.pg2026DefaultQuotaBytes(), int64(len(data))); err != nil {
		fail(c, http.StatusInternalServerError, "failed to check storage quota")
		return
	} else if !fits {
		c.JSON(http.StatusOK, gin.H{"persisted": false, "file_url": srcURL, "reason": "quota_exceeded"})
		return
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	media := pg2026NormalizeMediaType(req.MediaType)
	if media == "" {
		media = pg2026MediaFromContentType(ct, cmp.Or(req.FileName, srcURL))
	}
	extFallback := "png"
	if media == "video" {
		extFallback = "mp4"
	} else if media == "audio" {
		extFallback = "mp3"
	}
	ext := objectstore.UploadExt(cmp.Or(req.FileName, path.Base(srcURL)), extFallback)
	uid := s.pg2026CallerUID(ctx, claims.UserID)
	key := store.UserKey(uid, objectstore.UserFolderPlayground, fmt.Sprintf("works/%d_%s.%s", time.Now().UnixMilli(), pg2026NewID(""), ext))
	urlStr, err := store.UploadFile(ctx, key, data, ct, "")
	if err != nil {
		s.Log().Error("pg2026 persist upload failed", "err", err)
		fail(c, http.StatusBadGateway, "failed to store persisted asset")
		return
	}
	if req.AssetID > 0 {
		_ = s.db.WithContext(ctx).Model(&playground.Asset{}).
			Where("id = ? AND org_id = ? AND user_id = ? AND is_deleted = 0", req.AssetID, claims.OrgID, claims.UserID).
			Updates(map[string]any{
				"file_url":   urlStr,
				"object_key": key,
				"file_size":  int64(len(data)),
				"status":     "done",
				"updated_at": s.now().UTC(),
			}).Error
	}
	respURL := store.ResolveReadableURL(key, urlStr, time.Hour)
	c.JSON(http.StatusOK, gin.H{
		"persisted":  true,
		"file_url":   respURL,
		"object_key": key,
		"file_size":  int64(len(data)),
	})
}

func (s *Server) deletePG2026Assets(ctx context.Context, orgID, userID uint64, ids []uint64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var rows []playground.Asset
	if err := s.db.WithContext(ctx).
		Where("org_id = ? AND user_id = ? AND id IN ? AND is_deleted = 0", orgID, userID, ids).
		Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	foundIDs := make([]uint64, 0, len(rows))
	keys := make([]string, 0, len(rows))
	for _, r := range rows {
		foundIDs = append(foundIDs, r.ID)
		if r.ObjectKey != "" {
			keys = append(keys, r.ObjectKey)
		}
	}
	res := s.db.WithContext(ctx).Model(&playground.Asset{}).
		Where("id IN ? AND org_id = ? AND user_id = ?", foundIDs, orgID, userID).
		Updates(map[string]any{"is_deleted": 1, "updated_at": s.now().UTC()})
	if res.Error != nil {
		return 0, res.Error
	}
	_ = s.db.WithContext(ctx).Where("user_id = ? AND asset_id IN ?", userID, foundIDs).Delete(&playground.AlbumItem{}).Error

	// Best-effort remove unreferenced objects from storage.
	if len(keys) > 0 {
		if store, ok := s.loadSystemObjectStore(); ok {
			for _, key := range keys {
				var refs int64
				_ = s.readOnly().WithContext(ctx).Model(&playground.Asset{}).
					Where("object_key = ? AND is_deleted = 0", key).
					Count(&refs).Error
				if refs == 0 {
					_ = store.DeleteFile(ctx, key)
				}
			}
		}
	}
	return res.RowsAffected, nil
}

func (s *Server) v1PG2026DeleteAsset(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid asset id")
		return
	}
	deleted, err := s.deletePG2026Assets(c.Request.Context(), claims.OrgID, claims.UserID, []uint64{id})
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to delete asset")
		return
	}
	if deleted == 0 {
		fail(c, http.StatusNotFound, "asset not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": deleted})
}

func (s *Server) v1PG2026BatchDeleteAssets(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		IDs []uint64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		fail(c, http.StatusBadRequest, "ids required")
		return
	}
	deleted, err := s.deletePG2026Assets(c.Request.Context(), claims.OrgID, claims.UserID, req.IDs)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to delete assets")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": deleted})
}

// ── Albums & Favorites ────────────────────────────────────────

func (s *Server) v1PG2026ListAlbums(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	if _, err := s.ensureFavoritesAlbum(ctx, claims.OrgID, claims.UserID); err != nil {
		fail(c, http.StatusInternalServerError, "failed to initialize favorites album")
		return
	}
	rdb := s.readOnly().WithContext(ctx)
	var albums []playground.Album
	if err := rdb.Where("org_id = ? AND user_id = ?", claims.OrgID, claims.UserID).
		Order("is_system DESC, sort_order ASC, id ASC").
		Find(&albums).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to list albums")
		return
	}
	counts := map[uint64]int64{}
	var countRows []struct {
		AlbumID uint64 `gorm:"column:album_id"`
		Cnt     int64  `gorm:"column:cnt"`
	}
	_ = rdb.Model(&playground.AlbumItem{}).
		Select("album_id, COUNT(*) AS cnt").
		Where("user_id = ? AND asset_id IN (SELECT id FROM playground_2026_assets WHERE org_id = ? AND user_id = ? AND is_deleted = 0)", claims.UserID, claims.OrgID, claims.UserID).
		Group("album_id").
		Scan(&countRows).Error
	for _, r := range countRows {
		counts[r.AlbumID] = r.Cnt
	}
	out := make([]playground.AlbumView, 0, len(albums))
	for _, a := range albums {
		out = append(out, playground.AlbumView{Album: a, ItemCount: counts[a.ID]})
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (s *Server) v1PG2026CreateAlbum(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		fail(c, http.StatusBadRequest, "分类名称不能为空")
		return
	}
	now := s.now().UTC()
	album := playground.Album{
		OrgID:     claims.OrgID,
		UserID:    claims.UserID,
		Name:      strings.TrimSpace(req.Name),
		Kind:      "custom",
		IsSystem:  0,
		SortOrder: 10,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.db.WithContext(c.Request.Context()).Create(&album).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to create album")
		return
	}
	c.JSON(http.StatusCreated, playground.AlbumView{Album: album, ItemCount: 0})
}

func (s *Server) v1PG2026PatchAlbum(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid album id")
		return
	}
	var req struct {
		Name      *string `json:"name"`
		SortOrder *int    `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid album patch")
		return
	}
	var album playground.Album
	if err := s.db.WithContext(c.Request.Context()).
		Where("id = ? AND org_id = ? AND user_id = ?", id, claims.OrgID, claims.UserID).
		First(&album).Error; err != nil {
		fail(c, http.StatusNotFound, "album not found")
		return
	}
	if album.IsSystem == 1 {
		fail(c, http.StatusBadRequest, "系统收藏夹不可修改")
		return
	}
	updates := map[string]any{"updated_at": s.now().UTC()}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		updates["name"] = strings.TrimSpace(*req.Name)
	}
	if req.SortOrder != nil {
		updates["sort_order"] = *req.SortOrder
	}
	if err := s.db.WithContext(c.Request.Context()).Model(&album).Updates(updates).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to update album")
		return
	}
	_ = s.db.WithContext(c.Request.Context()).First(&album, album.ID).Error
	c.JSON(http.StatusOK, album)
}

func (s *Server) v1PG2026DeleteAlbum(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid album id")
		return
	}
	var album playground.Album
	if err := s.db.WithContext(c.Request.Context()).
		Where("id = ? AND org_id = ? AND user_id = ?", id, claims.OrgID, claims.UserID).
		First(&album).Error; err != nil {
		fail(c, http.StatusNotFound, "album not found")
		return
	}
	if album.IsSystem == 1 {
		fail(c, http.StatusBadRequest, "系统收藏夹不可删除")
		return
	}
	if err := s.db.WithContext(c.Request.Context()).Delete(&album).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to delete album")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (s *Server) v1PG2026AddAlbumItems(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	albumID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || albumID == 0 {
		fail(c, http.StatusBadRequest, "invalid album id")
		return
	}
	var album playground.Album
	if err := s.readOnly().WithContext(ctx).
		Where("id = ? AND org_id = ? AND user_id = ?", albumID, claims.OrgID, claims.UserID).
		First(&album).Error; err != nil {
		fail(c, http.StatusNotFound, "album not found")
		return
	}
	var req struct {
		AssetIDs []uint64 `json:"asset_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.AssetIDs) == 0 {
		fail(c, http.StatusBadRequest, "asset_ids required")
		return
	}
	var validIDs []uint64
	_ = s.readOnly().WithContext(ctx).Model(&playground.Asset{}).
		Where("org_id = ? AND user_id = ? AND is_deleted = 0 AND id IN ?", claims.OrgID, claims.UserID, req.AssetIDs).
		Pluck("id", &validIDs).Error
	for _, aid := range validIDs {
		item := playground.AlbumItem{AlbumID: albumID, AssetID: aid, UserID: claims.UserID, CreatedAt: s.now().UTC()}
		_ = s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&item).Error
	}
	c.JSON(http.StatusOK, gin.H{"added": len(validIDs)})
}

func (s *Server) v1PG2026RemoveAlbumItem(c *gin.Context) {
	claims := mustClaims(c)
	albumID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || albumID == 0 {
		fail(c, http.StatusBadRequest, "invalid album id")
		return
	}
	assetID, err := strconv.ParseUint(c.Param("assetId"), 10, 64)
	if err != nil || assetID == 0 {
		fail(c, http.StatusBadRequest, "invalid asset id")
		return
	}
	if err := s.db.WithContext(c.Request.Context()).
		Where("album_id = ? AND asset_id = ? AND user_id = ?", albumID, assetID, claims.UserID).
		Delete(&playground.AlbumItem{}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to remove album item")
		return
	}
	c.JSON(http.StatusOK, gin.H{"removed": true})
}

func (s *Server) v1PG2026ToggleFavorite(c *gin.Context) {
	claims := mustClaims(c)
	ctx := c.Request.Context()
	assetID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || assetID == 0 {
		fail(c, http.StatusBadRequest, "invalid asset id")
		return
	}
	var cnt int64
	_ = s.readOnly().WithContext(ctx).Model(&playground.Asset{}).
		Where("id = ? AND org_id = ? AND user_id = ? AND is_deleted = 0", assetID, claims.OrgID, claims.UserID).
		Count(&cnt).Error
	if cnt == 0 {
		fail(c, http.StatusNotFound, "asset not found")
		return
	}
	fav, err := s.ensureFavoritesAlbum(ctx, claims.OrgID, claims.UserID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to initialize favorites album")
		return
	}
	var existing playground.AlbumItem
	err = s.db.WithContext(ctx).
		Where("album_id = ? AND asset_id = ?", fav.ID, assetID).
		First(&existing).Error
	if err == nil {
		_ = s.db.WithContext(ctx).Delete(&existing).Error
		c.JSON(http.StatusOK, gin.H{"is_favorite": false, "album_id": fav.ID})
		return
	}
	item := playground.AlbumItem{AlbumID: fav.ID, AssetID: assetID, UserID: claims.UserID, CreatedAt: s.now().UTC()}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&item).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to favorite asset")
		return
	}
	c.JSON(http.StatusOK, gin.H{"is_favorite": true, "album_id": fav.ID})
}

// ── Conversations & Messages ──────────────────────────────────

func (s *Server) v1PG2026ListConversations(c *gin.Context) {
	claims := mustClaims(c)
	var rows []playground.Conversation
	if err := s.readOnly().WithContext(c.Request.Context()).
		Where("org_id = ? AND user_id = ?", claims.OrgID, claims.UserID).
		Order("updated_at DESC").
		Limit(100).
		Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to list conversations")
		return
	}
	if rows == nil {
		rows = []playground.Conversation{}
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (s *Server) v1PG2026CreateConversation(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		Title    string `json:"title"`
		ModelMid string `json:"model_mid"`
		SkillID  string `json:"skill_id"`
	}
	_ = c.ShouldBindJSON(&req)
	now := s.now().UTC()
	conv := playground.Conversation{
		ID:        pg2026NewID("conv_"),
		OrgID:     claims.OrgID,
		UserID:    claims.UserID,
		Title:     cmp.Or(strings.TrimSpace(req.Title), "新对话"),
		ModelMid:  strings.TrimSpace(req.ModelMid),
		SkillID:   strings.TrimSpace(req.SkillID),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.db.WithContext(c.Request.Context()).Create(&conv).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to create conversation")
		return
	}
	c.JSON(http.StatusCreated, conv)
}

func (s *Server) v1PG2026GetConversation(c *gin.Context) {
	claims := mustClaims(c)
	convID := strings.TrimSpace(c.Param("id"))
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	var conv playground.Conversation
	if err := rdb.Where("id = ? AND org_id = ? AND user_id = ?", convID, claims.OrgID, claims.UserID).
		First(&conv).Error; err != nil {
		fail(c, http.StatusNotFound, "conversation not found")
		return
	}
	var msgs []playground.ConversationMessage
	_ = rdb.Where("conversation_id = ? AND user_id = ?", conv.ID, claims.UserID).
		Order("created_at ASC, id ASC").
		Find(&msgs).Error
	if msgs == nil {
		msgs = []playground.ConversationMessage{}
	}
	c.JSON(http.StatusOK, gin.H{"conversation": conv, "messages": msgs})
}

func (s *Server) v1PG2026PatchConversation(c *gin.Context) {
	claims := mustClaims(c)
	convID := strings.TrimSpace(c.Param("id"))
	var req struct {
		Title    *string `json:"title"`
		ModelMid *string `json:"model_mid"`
		SkillID  *string `json:"skill_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid conversation patch")
		return
	}
	var conv playground.Conversation
	if err := s.db.WithContext(c.Request.Context()).
		Where("id = ? AND org_id = ? AND user_id = ?", convID, claims.OrgID, claims.UserID).
		First(&conv).Error; err != nil {
		fail(c, http.StatusNotFound, "conversation not found")
		return
	}
	updates := map[string]any{"updated_at": s.now().UTC()}
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		updates["title"] = strings.TrimSpace(*req.Title)
	}
	if req.ModelMid != nil {
		updates["model_mid"] = strings.TrimSpace(*req.ModelMid)
	}
	if req.SkillID != nil {
		updates["skill_id"] = strings.TrimSpace(*req.SkillID)
	}
	if err := s.db.WithContext(c.Request.Context()).Model(&conv).Updates(updates).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to update conversation")
		return
	}
	_ = s.db.WithContext(c.Request.Context()).First(&conv, "id = ?", conv.ID).Error
	c.JSON(http.StatusOK, conv)
}

func (s *Server) v1PG2026DeleteConversation(c *gin.Context) {
	claims := mustClaims(c)
	convID := strings.TrimSpace(c.Param("id"))
	res := s.db.WithContext(c.Request.Context()).
		Where("id = ? AND org_id = ? AND user_id = ?", convID, claims.OrgID, claims.UserID).
		Delete(&playground.Conversation{})
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "failed to delete conversation")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "conversation not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (s *Server) v1PG2026AppendMessage(c *gin.Context) {
	claims := mustClaims(c)
	convID := strings.TrimSpace(c.Param("id"))
	ctx := c.Request.Context()
	var conv playground.Conversation
	if err := s.db.WithContext(ctx).
		Where("id = ? AND org_id = ? AND user_id = ?", convID, claims.OrgID, claims.UserID).
		First(&conv).Error; err != nil {
		fail(c, http.StatusNotFound, "conversation not found")
		return
	}
	var req struct {
		Role             string `json:"role"`
		Content          string `json:"content"`
		ReasoningContent string `json:"reasoning_content"`
		Parts            any    `json:"parts"`
		Usage            any    `json:"usage"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid message payload")
		return
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role != "user" && role != "assistant" && role != "system" {
		fail(c, http.StatusBadRequest, "invalid message role")
		return
	}
	partsJSON := "[]"
	if req.Parts != nil {
		if b, err := json.Marshal(req.Parts); err == nil {
			partsJSON = string(b)
		}
	}
	usageJSON := "{}"
	if req.Usage != nil {
		if b, err := json.Marshal(req.Usage); err == nil {
			usageJSON = string(b)
		}
	}
	now := s.now().UTC()
	msg := playground.ConversationMessage{
		ID:               pg2026NewID("msg_"),
		ConversationID:   conv.ID,
		UserID:           claims.UserID,
		Role:             role,
		Content:          req.Content,
		ReasoningContent: req.ReasoningContent,
		Parts:            partsJSON,
		UsageJSON:        usageJSON,
		CreatedAt:        now,
	}
	if err := s.db.WithContext(ctx).Create(&msg).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to append message")
		return
	}
	_ = s.db.WithContext(ctx).Model(&conv).Update("updated_at", now).Error
	c.JSON(http.StatusCreated, msg)
}
