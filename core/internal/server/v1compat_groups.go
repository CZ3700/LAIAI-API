package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var groupSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type serviceGroupRequest struct {
	Name          string   `json:"name"`
	DisplayName   *string  `json:"display_name"`
	Description   *string  `json:"description"`
	Ratio         *string  `json:"ratio"`
	RatioNum      *float64 `json:"ratio_num"`
	IsPublic      *int8    `json:"is_public"`
	Status        *int8    `json:"status"`
	SortOrder     *int     `json:"sort_order"`
	AllowedLevels []uint64 `json:"allowed_levels"`
	GrantOrgIDs   []uint64 `json:"grant_org_ids"`
}

func formatServiceGroupDTO(g ServiceGroup, grantOrgIDs []uint64, channelCount int64) gin.H {
	ratioVal, _ := g.Ratio.Float64()
	var allowedLevels []uint64
	if strings.TrimSpace(g.AllowedLevelsJSON) != "" {
		_ = json.Unmarshal([]byte(g.AllowedLevelsJSON), &allowedLevels)
	}
	if allowedLevels == nil {
		allowedLevels = []uint64{}
	}
	if grantOrgIDs == nil {
		grantOrgIDs = []uint64{}
	}
	return gin.H{
		"name":           g.Name,
		"display_name":   cmp.Or(strings.TrimSpace(g.DisplayName), g.Name),
		"description":    g.Description,
		"ratio":          g.Ratio.String(),
		"ratio_num":      ratioVal,
		"is_public":      g.IsPublic,
		"status":         g.Status,
		"sort_order":     g.SortOrder,
		"allowed_levels": allowedLevels,
		"grant_org_ids":  grantOrgIDs,
		"channel_count":  channelCount,
		"is_default":     g.Name == "default",
		"created_at":     g.CreatedAt,
		"updated_at":     g.UpdatedAt,
	}
}

func (s *Server) optionalSessionClaims(c *gin.Context) *identity.SessionClaims {
	if raw, ok := c.Get("claims"); ok {
		if cl, ok2 := raw.(*identity.SessionClaims); ok2 {
			return cl
		}
	}
	h := c.GetHeader("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return nil
	}
	tok := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	if tok == "" || len(s.secret) == 0 {
		return nil
	}
	claims, err := identity.VerifySessionToken(s.secret, tok, s.now())
	if err != nil {
		return nil
	}
	return claims
}

func (s *Server) listServiceGroupsWithFallback(ctx context.Context) ([]ServiceGroup, error) {
	var groups []ServiceGroup
	err := s.readOnly().WithContext(ctx).Order("sort_order DESC, name ASC").Find(&groups).Error
	if err == nil {
		return groups, nil
	}
	if !isMissingSchemaErr(err) {
		return nil, err
	}
	// Fallback for minimal test databases that only define (name, ratio).
	var legacy []GroupRatio
	if lerr := s.readOnly().WithContext(ctx).Order("name ASC").Find(&legacy).Error; lerr != nil {
		if isMissingSchemaErr(lerr) {
			return []ServiceGroup{{
				Name: "default", Ratio: decimal.NewFromInt(1), DisplayName: "默认分组", IsPublic: 1, Status: 1, SortOrder: 100,
			}}, nil
		}
		return nil, lerr
	}
	groups = make([]ServiceGroup, 0, len(legacy))
	for _, r := range legacy {
		groups = append(groups, ServiceGroup{
			Name:        r.Name,
			Ratio:       r.Ratio,
			DisplayName: cmp.Or(map[bool]string{true: "默认分组"}[r.Name == "default"], r.Name),
			IsPublic:    1,
			Status:      1,
			SortOrder:   map[bool]int{true: 100}[r.Name == "default"],
		})
	}
	return groups, nil
}

// v1GroupsPublic handles GET /api/v1/groups/public and returns active public groups plus org-granted private groups.
func (s *Server) v1GroupsPublic(c *gin.Context) {
	ctx := c.Request.Context()
	groups, err := s.listServiceGroupsWithFallback(ctx)
	if err != nil {
		fail(c, http.StatusInternalServerError, "list groups failed")
		return
	}

	granted := map[string]bool{}
	if claims := s.optionalSessionClaims(c); claims != nil && claims.OrgID > 0 {
		var grantNames []string
		if gerr := s.readOnly().WithContext(ctx).
			Table("service_group_grants").
			Where("org_id = ?", claims.OrgID).
			Pluck("group_name", &grantNames).Error; gerr == nil {
			for _, g := range grantNames {
				granted[strings.TrimSpace(g)] = true
			}
		}
	}

	out := make([]gin.H, 0, len(groups)+1)
	hasDefault := false
	for _, g := range groups {
		if g.Status != 1 {
			continue
		}
		if g.IsPublic != 1 && !granted[g.Name] {
			continue
		}
		if g.Name == "default" {
			hasDefault = true
		}
		ratioVal, _ := g.Ratio.Float64()
		out = append(out, gin.H{
			"name":         g.Name,
			"display_name": cmp.Or(strings.TrimSpace(g.DisplayName), g.Name),
			"description":  g.Description,
			"ratio":        g.Ratio.String(),
			"ratio_num":    ratioVal,
			"is_public":    g.IsPublic,
			"sort_order":   g.SortOrder,
			"is_default":   g.Name == "default",
		})
	}
	if !hasDefault {
		out = append([]gin.H{{
			"name":         "default",
			"display_name": "默认分组",
			"description":  "平台标准默认路由分组",
			"ratio":        "1",
			"ratio_num":    1.0,
			"is_public":    1,
			"sort_order":   100,
			"is_default":   true,
		}}, out...)
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// v1AdminListGroups handles GET /api/v1/groups.
func (s *Server) v1AdminListGroups(c *gin.Context) {
	ctx := c.Request.Context()
	groups, err := s.listServiceGroupsWithFallback(ctx)
	if err != nil {
		fail(c, http.StatusInternalServerError, "list groups failed")
		return
	}

	grantsByGroup := map[string][]uint64{}
	var grantRows []ServiceGroupGrant
	if gerr := s.readOnly().WithContext(ctx).Order("org_id ASC").Find(&grantRows).Error; gerr == nil {
		for _, gr := range grantRows {
			grantsByGroup[gr.GroupName] = append(grantsByGroup[gr.GroupName], gr.OrgID)
		}
	}

	chCounts := map[string]int64{}
	var cntRows []struct {
		GroupName string `gorm:"column:group_name"`
		Cnt       int64  `gorm:"column:cnt"`
	}
	if cerr := s.readOnly().WithContext(ctx).
		Table("channel_groups").
		Select("group_name, COUNT(*) AS cnt").
		Where("status = 1").
		Group("group_name").
		Scan(&cntRows).Error; cerr == nil {
		for _, r := range cntRows {
			chCounts[r.GroupName] = r.Cnt
		}
	}

	out := make([]gin.H, 0, len(groups))
	for _, g := range groups {
		out = append(out, formatServiceGroupDTO(g, grantsByGroup[g.Name], chCounts[g.Name]))
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func parseGroupRatioValue(req serviceGroupRequest) (decimal.Decimal, bool) {
	if req.Ratio != nil && strings.TrimSpace(*req.Ratio) != "" {
		d, err := decimal.NewFromString(strings.TrimSpace(*req.Ratio))
		if err != nil || d.IsNegative() {
			return decimal.Zero, false
		}
		return d, true
	}
	if req.RatioNum != nil {
		if *req.RatioNum < 0 {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat(*req.RatioNum), true
	}
	return decimal.NewFromInt(1), true
}

func (s *Server) saveServiceGroup(c *gin.Context, paramName string) {
	var req serviceGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	name := strings.TrimSpace(cmp.Or(paramName, req.Name))
	if name == "" || strings.EqualFold(name, "auto") || !groupSlugPattern.MatchString(name) {
		fail(c, http.StatusBadRequest, "group name must match [A-Za-z0-9][A-Za-z0-9._-]{0,63} and cannot be 'auto'")
		return
	}
	ratio, ok := parseGroupRatioValue(req)
	if !ok {
		fail(c, http.StatusBadRequest, "ratio must be a non-negative decimal")
		return
	}

	ctx := c.Request.Context()
	var saved ServiceGroup
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing ServiceGroup
		lookupErr := tx.Where("name = ?", name).Take(&existing).Error
		if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) && !isMissingSchemaErr(lookupErr) {
			return lookupErr
		}
		isNew := errors.Is(lookupErr, gorm.ErrRecordNotFound)

		row := ServiceGroup{
			Name:              name,
			Ratio:             ratio,
			DisplayName:       cmp.Or(existing.DisplayName, name),
			Description:       existing.Description,
			IsPublic:          existing.IsPublic,
			Status:            existing.Status,
			SortOrder:         existing.SortOrder,
			AllowedLevelsJSON: cmp.Or(existing.AllowedLevelsJSON, "[]"),
		}
		if isNew {
			row.IsPublic = 1
			row.Status = 1
			if name == "default" {
				row.DisplayName = "默认分组"
				row.SortOrder = 100
			}
		} else if req.Ratio == nil && req.RatioNum == nil {
			row.Ratio = existing.Ratio
		}
		if req.DisplayName != nil {
			row.DisplayName = strings.TrimSpace(*req.DisplayName)
		}
		if req.Description != nil {
			row.Description = strings.TrimSpace(*req.Description)
		}
		if req.IsPublic != nil {
			row.IsPublic = *req.IsPublic
		}
		if req.Status != nil {
			row.Status = *req.Status
		}
		if req.SortOrder != nil {
			row.SortOrder = *req.SortOrder
		}
		if req.AllowedLevels != nil {
			b, _ := json.Marshal(compactUintIDs(req.AllowedLevels))
			row.AllowedLevelsJSON = string(b)
		}
		if name == "default" {
			row.Status = 1
		}

		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "name"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"ratio", "display_name", "description", "is_public", "status", "sort_order", "allowed_levels_json", "updated_at",
			}),
		}).Create(&row).Error; err != nil {
			return err
		}

		if req.GrantOrgIDs != nil {
			if err := tx.Where("group_name = ?", name).Delete(&ServiceGroupGrant{}).Error; err != nil && !isMissingSchemaErr(err) {
				return err
			}
			cleanOrgs := compactUintIDs(req.GrantOrgIDs)
			if len(cleanOrgs) > 0 {
				grants := make([]ServiceGroupGrant, 0, len(cleanOrgs))
				for _, oid := range cleanOrgs {
					grants = append(grants, ServiceGroupGrant{OrgID: oid, GroupName: name})
				}
				if err := tx.Create(&grants).Error; err != nil && !isMissingSchemaErr(err) {
					return err
				}
			}
		}
		saved = row
		return nil
	})
	if err != nil {
		s.Log().Error("save service group", "group", name, "err", err)
		fail(c, http.StatusInternalServerError, "save group failed")
		return
	}

	var grants []uint64
	_ = s.db.WithContext(ctx).Table("service_group_grants").Where("group_name = ?", name).Order("org_id ASC").Pluck("org_id", &grants).Error
	var chCount int64
	_ = s.db.WithContext(ctx).Table("channel_groups").Where("group_name = ? AND status = 1", name).Count(&chCount).Error

	s.writeAudit(c, "service_group_save", name, "ratio="+saved.Ratio.String())
	s.invalidateCache(relay.KindRatio, "")
	s.invalidateCache(relay.KindChannel, "")
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"data": formatServiceGroupDTO(saved, grants, chCount)})
}

// v1AdminCreateGroup handles POST /api/v1/groups.
func (s *Server) v1AdminCreateGroup(c *gin.Context) {
	s.saveServiceGroup(c, "")
}

// v1AdminUpdateGroup handles PUT /api/v1/groups/:name.
func (s *Server) v1AdminUpdateGroup(c *gin.Context) {
	name := strings.TrimSpace(c.Param("name"))
	s.saveServiceGroup(c, name)
}

// v1AdminDeleteGroup handles DELETE /api/v1/groups/:name.
func (s *Server) v1AdminDeleteGroup(c *gin.Context) {
	name := strings.TrimSpace(c.Param("name"))
	if name == "" || name == "default" || strings.EqualFold(name, "auto") {
		fail(c, http.StatusBadRequest, "the default/auto group cannot be deleted")
		return
	}
	ctx := c.Request.Context()
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("group_name = ?", name).Delete(&ServiceGroupGrant{}).Error; err != nil && !isMissingSchemaErr(err) {
			return err
		}
		var affectedChannelIDs []uint64
		_ = tx.Table("channel_groups").Where("group_name = ?", name).Pluck("channel_id", &affectedChannelIDs).Error
		if err := tx.Where("group_name = ?", name).Delete(&relay.ChannelGroupMeta{}).Error; err != nil && !isMissingSchemaErr(err) {
			return err
		}
		// Keep channels CSV metadata consistent when a group is deleted.
		for _, cid := range affectedChannelIDs {
			var remaining []string
			_ = tx.Table("channel_groups").Where("channel_id = ? AND status = 1", cid).Pluck("group_name", &remaining).Error
			_ = tx.Model(&relay.Channel{}).Where("id = ?", cid).Update("user_groups_csv", joinTrim(remaining)).Error
			_ = updateV1ChannelMeta(tx, cid, func(meta *v1ChannelMeta) {
				meta.UserGroups = slices.DeleteFunc(meta.UserGroups, func(g string) bool { return strings.TrimSpace(g) == name })
			})
		}
		return tx.Where("name = ?", name).Delete(&ServiceGroup{}).Error
	}); err != nil {
		s.Log().Error("delete service group", "group", name, "err", err)
		fail(c, http.StatusInternalServerError, "delete group failed")
		return
	}
	s.invalidateSettingsCache()
	s.writeAudit(c, "service_group_delete", name, "group deleted")
	s.invalidateCache(relay.KindRatio, "")
	s.invalidateCache(relay.KindChannel, "")
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"deleted": name})
}

// validateTokenGroupName verifies an org token's requested routing group against active public or org-granted groups.
func (s *Server) validateTokenGroupName(ctx context.Context, orgID uint64, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "default" {
		return trimmed, nil
	}
	if strings.EqualFold(trimmed, "auto") {
		return "auto", nil
	}
	var grp ServiceGroup
	if err := s.db.WithContext(ctx).Where("name = ?", trimmed).Take(&grp).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", fmt.Errorf("group %q does not exist", trimmed)
		}
		if isMissingSchemaErr(err) {
			var legacy GroupRatio
			if lerr := s.db.WithContext(ctx).Where("name = ?", trimmed).Take(&legacy).Error; lerr == nil {
				return trimmed, nil
			}
			return "", fmt.Errorf("group %q does not exist", trimmed)
		}
		return "", err
	}
	if grp.Status != 1 {
		return "", fmt.Errorf("group %q is disabled", trimmed)
	}
	if grp.IsPublic == 1 {
		return trimmed, nil
	}
	var grant ServiceGroupGrant
	if err := s.db.WithContext(ctx).Where("org_id = ? AND group_name = ?", orgID, trimmed).Take(&grant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", fmt.Errorf("organization does not have access to private group %q", trimmed)
		}
		return "", err
	}
	return trimmed, nil
}
