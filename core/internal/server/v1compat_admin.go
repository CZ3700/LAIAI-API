package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	v1KeyModelProviders    = "v1_model_providers_json"
	v1KeyModelAPIProviders = "v1_model_api_providers_json"
	v1KeyModelTypes        = "v1_model_types_json"
	v1KeyModelExt          = "v1_model_ext_json"
)

type v1ModelExt struct {
	ProviderID        uint64 `json:"provider_id,omitempty"`
	ProviderSet       bool   `json:"provider_set,omitempty"`
	APIProviderID     uint64 `json:"api_provider_id,omitempty"`
	APIProviderSet    bool   `json:"api_provider_set,omitempty"`
	TypeID            uint64 `json:"type_id,omitempty"`
	TypeSet           bool   `json:"type_set,omitempty"`
	OriginalID        string `json:"original_id,omitempty"`
	Mid               string `json:"mid,omitempty"`
	Remark            string `json:"remark,omitempty"`
	FeatureAttributes string `json:"feature_attributes,omitempty"`
	GroupRatios       string `json:"group_ratios,omitempty"`
}

func modelNumericID(model string) uint64 {
	id := uint64(crc32.ChecksumIEEE([]byte(model)) & 0x7fffffff)
	if id == 0 {
		return 1
	}
	return id
}

func derefUint64(p *uint64) uint64 {
	if p == nil {
		return 0
	}
	return *p
}

func sortClassifications(items []v1compat.ClassificationItem) []v1compat.ClassificationItem {
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, func(a, b v1compat.ClassificationItem) int {
		if c := cmp.Compare(b.SortOrder, a.SortOrder); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return sorted
}

func activeClassifications(items []v1compat.ClassificationItem) ([]v1compat.ClassificationItem, map[uint64]bool) {
	sorted := sortClassifications(items)
	active := make([]v1compat.ClassificationItem, 0, len(sorted))
	validIDs := make(map[uint64]bool, len(sorted))
	for _, it := range sorted {
		if it.IsActive == 1 {
			active = append(active, it)
			validIDs[it.ID] = true
		}
	}
	return active, validIDs
}

func isLibraryModelSource(source string) bool {
	s := strings.TrimSpace(source)
	return strings.EqualFold(s, "library") || strings.EqualFold(s, "system")
}

type classificationFilterQuery struct {
	ProviderID    *uint64
	APIProviderID *uint64
	TypeID        *uint64
	Source        string
	Keyword       string
	IsActive      *int8
	PageSize      int
}

func parseOptionalClassID(c *gin.Context, key string) *uint64 {
	raw, exists := c.GetQuery(key)
	if !exists {
		return nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if trimmed == "0" || trimmed == "-1" {
		zero := uint64(0)
		return &zero
	}
	id, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil {
		invalid := ^uint64(0)
		return &invalid
	}
	return &id
}

func parseClassificationQuery(c *gin.Context) classificationFilterQuery {
	q := classificationFilterQuery{
		ProviderID:    parseOptionalClassID(c, "provider_id"),
		APIProviderID: parseOptionalClassID(c, "api_provider_id"),
		TypeID:        parseOptionalClassID(c, "type_id"),
		Source:        strings.TrimSpace(c.Query("source")),
		Keyword:       strings.TrimSpace(c.Query("keyword")),
	}
	if activeRaw := strings.TrimSpace(c.Query("is_active")); activeRaw != "" {
		switch strings.ToLower(activeRaw) {
		case "1", "true", "active":
			v := int8(1)
			q.IsActive = &v
		case "0", "false", "disabled":
			v := int8(0)
			q.IsActive = &v
		}
	}
	if psRaw := strings.TrimSpace(c.Query("page_size")); psRaw != "" {
		if ps, err := strconv.Atoi(psRaw); err == nil && ps > 0 {
			q.PageSize = min(ps, 10000)
		}
	}
	return q
}

func matchesClassFilter(val uint64, filter *uint64) bool {
	return filter == nil || val == *filter
}

func resolveModelClassificationIDs(
	ext v1ModelExt,
	meta ModelMeta,
	modelName string,
	validProv, validAPIProv, validType map[uint64]bool,
) (provID, apiProvID, typeID uint64, inferredTypeName string) {
	inferredProvID, _, inferredTypeID, inferredTypeName, _ := v1compat.InferModelProviderAndType(meta.Vendor, meta.Category, modelName)
	switch {
	case ext.ProviderSet:
		provID = ext.ProviderID
	case ext.ProviderID > 0:
		provID = ext.ProviderID
	default:
		provID = inferredProvID
	}
	if provID > 0 && validProv != nil && !validProv[provID] {
		provID = 0
	}

	switch {
	case ext.APIProviderSet:
		apiProvID = ext.APIProviderID
	case ext.APIProviderID > 0:
		apiProvID = ext.APIProviderID
	default:
		apiProvID = provID
	}
	if apiProvID > 0 && validAPIProv != nil && !validAPIProv[apiProvID] {
		apiProvID = 0
	}

	switch {
	case ext.TypeSet:
		typeID = ext.TypeID
	case ext.TypeID > 0:
		typeID = ext.TypeID
	default:
		typeID = inferredTypeID
	}
	if typeID > 0 && validType != nil && !validType[typeID] {
		typeID = 0
	}
	return provID, apiProvID, typeID, inferredTypeName
}

func classificationKindForSettingKey(settingKey string) string {
	switch settingKey {
	case v1KeyModelProviders:
		return "provider"
	case v1KeyModelAPIProviders:
		return "api_provider"
	case v1KeyModelTypes:
		return "type"
	default:
		return ""
	}
}

func (s *Server) loadClassifications(settingKey string, defaults []v1compat.ClassificationItem) []v1compat.ClassificationItem {
	var list []v1compat.ClassificationItem
	if kind := classificationKindForSettingKey(settingKey); kind != "" && s.readOnly() != nil {
		var rows []ModelClassificationRow
		if err := s.readOnly().Where("kind = ?", kind).Order("sort_order DESC, id ASC").Find(&rows).Error; err == nil && len(rows) > 0 {
			list = make([]v1compat.ClassificationItem, 0, len(rows))
			for _, r := range rows {
				list = append(list, v1compat.ClassificationItem{
					ID:              r.ID,
					Name:            r.Name,
					NameEn:          r.NameEn,
					Logo:            r.Logo,
					SortOrder:       r.SortOrder,
					IsActive:        r.IsActive,
					IsSystem:        r.IsSystem,
					Remark:          r.Remark,
					DefaultFeatures: r.DefaultFeatures,
				})
			}
		}
	}
	if len(list) == 0 {
		raw := s.getSetting(settingKey)
		if strings.TrimSpace(raw) == "" {
			return slices.Clone(defaults)
		}
		if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list) == 0 {
			return slices.Clone(defaults)
		}
	}
	defByID := make(map[uint64]v1compat.ClassificationItem, len(defaults))
	defByName := make(map[string]v1compat.ClassificationItem, len(defaults))
	seenID := make(map[uint64]bool, len(list))
	seenName := make(map[string]bool, len(list))
	for _, d := range defaults {
		defByID[d.ID] = d
		defByName[d.Name] = d
	}
	for i := range list {
		seenID[list[i].ID] = true
		seenName[list[i].Name] = true
		def, ok := defByID[list[i].ID]
		if !ok {
			def, ok = defByName[list[i].Name]
		}
		if ok {
			if def.IsSystem == 1 && def.DefaultFeatures != "" {
				list[i].DefaultFeatures = def.DefaultFeatures
				list[i].IsSystem = 1
			} else if list[i].DefaultFeatures == "" && def.DefaultFeatures != "" {
				list[i].DefaultFeatures = def.DefaultFeatures
			}
			if list[i].IsSystem == 0 && def.IsSystem != 0 {
				list[i].IsSystem = def.IsSystem
			}
			if list[i].NameEn == "" && def.NameEn != "" {
				list[i].NameEn = def.NameEn
			}
			if list[i].Logo == "" && def.Logo != "" {
				list[i].Logo = def.Logo
			}
		}
	}
	for _, d := range defaults {
		if d.IsSystem == 1 && !seenID[d.ID] && !seenName[d.Name] {
			list = append(list, d)
		}
	}
	return list
}

type modelClassificationCountInput struct {
	Model         string
	Name          string
	ProviderID    uint64
	APIProviderID uint64
	TypeID        uint64
	IsListed      bool
}

func (s *Server) loadAllModelClassificationInputs(c *gin.Context) []modelClassificationCountInput {
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	var bindings []pricing.ModelRuleBinding
	_ = rdb.Select("model, display_name, is_listed, provider_id, api_provider_id, type_id").Find(&bindings).Error
	var prices []relay.ModelPrice
	_ = rdb.Select("model").Find(&prices).Error
	var metas []ModelMeta
	_ = rdb.Select("model, vendor, category").Find(&metas).Error
	metaMap := make(map[string]ModelMeta, len(metas))
	for _, m := range metas {
		metaMap[m.Model] = m
	}
	_, validProv := activeClassifications(s.listModelProvidersData())
	_, validAPIProv := activeClassifications(s.listModelAPIProvidersData())
	_, validType := activeClassifications(s.listModelTypesData())

	seen := make(map[string]struct{}, len(bindings)+len(prices))
	extMap := s.loadV1ModelExtMap()
	out := make([]modelClassificationCountInput, 0, len(bindings)+len(prices))
	addModel := func(modelName, displayName string, isListed bool, b *pricing.ModelRuleBinding) {
		if _, ok := seen[modelName]; ok {
			return
		}
		seen[modelName] = struct{}{}
		ext := extMap[modelName]
		if b != nil {
			if b.ProviderID > 0 {
				ext.ProviderID, ext.ProviderSet = b.ProviderID, true
			}
			if b.APIProviderID > 0 {
				ext.APIProviderID, ext.APIProviderSet = b.APIProviderID, true
			}
			if b.TypeID > 0 {
				ext.TypeID, ext.TypeSet = b.TypeID, true
			}
		}
		meta := metaMap[modelName]
		pid, apid, tid, _ := resolveModelClassificationIDs(ext, meta, modelName, validProv, validAPIProv, validType)
		out = append(out, modelClassificationCountInput{
			Model:         modelName,
			Name:          cmp.Or(displayName, modelName),
			ProviderID:    pid,
			APIProviderID: apid,
			TypeID:        tid,
			IsListed:      isListed,
		})
	}
	for i := range bindings {
		b := &bindings[i]
		addModel(b.Model, b.DisplayName, b.IsListed == 1, b)
	}
	for _, p := range prices {
		addModel(p.Model, p.Model, true, nil)
	}
	return out
}

func (s *Server) listModelProvidersData() []v1compat.ClassificationItem {
	return s.loadClassifications(v1KeyModelProviders, v1compat.StandardProviders())
}

func (s *Server) listModelAPIProvidersData() []v1compat.ClassificationItem {
	return s.loadClassifications(v1KeyModelAPIProviders, v1compat.StandardProviders())
}

func (s *Server) listModelTypesData() []v1compat.ClassificationItem {
	return s.loadClassifications(v1KeyModelTypes, v1compat.StandardModelTypes())
}

func (s *Server) v1ModelProviders(c *gin.Context) {
	items := sortClassifications(s.listModelProvidersData())
	models := s.loadAllModelClassificationInputs(c)
	counts := map[uint64]int64{}
	for _, m := range models {
		if m.IsListed {
			counts[m.ProviderID]++
		}
	}
	for i := range items {
		items[i].ModelCount = counts[items[i].ID]
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) v1ModelAPIProviders(c *gin.Context) {
	items := sortClassifications(s.listModelAPIProvidersData())
	models := s.loadAllModelClassificationInputs(c)
	counts := map[uint64]int64{}
	for _, m := range models {
		if m.IsListed {
			counts[m.APIProviderID]++
		}
	}
	for i := range items {
		items[i].ModelCount = counts[items[i].ID]
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) v1ModelTypes(c *gin.Context) {
	items := sortClassifications(s.listModelTypesData())
	models := s.loadAllModelClassificationInputs(c)
	counts := map[uint64]int64{}
	for _, m := range models {
		if m.IsListed {
			counts[m.TypeID]++
		}
	}
	for i := range items {
		items[i].ModelCount = counts[items[i].ID]
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) handleSaveClassification(c *gin.Context, settingKey string, defaults []v1compat.ClassificationItem) {
	var req struct {
		Name            string  `json:"name" binding:"required"`
		NameEn          string  `json:"name_en"`
		Logo            string  `json:"logo"`
		SortOrder       int     `json:"sort_order"`
		IsActive        *int8   `json:"is_active"`
		Remark          *string `json:"remark"`
		DefaultFeatures *string `json:"default_features"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "name is required")
		return
	}
	active := int8(1)
	if req.IsActive != nil && *req.IsActive == 0 {
		active = 0
	}
	id, _ := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	var item v1compat.ClassificationItem
	status := http.StatusCreated
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		return updateSettingJSON(tx, settingKey, defaults, func(list *[]v1compat.ClassificationItem) error {
			maxID := uint64(0)
			index := -1
			for i, existing := range *list {
				maxID = max(maxID, existing.ID)
				if id != 0 && existing.ID == id {
					index = i
				}
			}
			if index >= 0 {
				item = (*list)[index]
				status = http.StatusOK
			} else {
				item.ID = maxID + 1
			}
			if item.IsSystem == 0 {
				item.Name = strings.TrimSpace(req.Name)
				if req.DefaultFeatures != nil {
					item.DefaultFeatures = strings.TrimSpace(*req.DefaultFeatures)
				}
			}
			item.NameEn = strings.TrimSpace(req.NameEn)
			item.Logo = strings.TrimSpace(req.Logo)
			item.SortOrder = req.SortOrder
			item.IsActive = active
			if req.Remark != nil {
				item.Remark = strings.TrimSpace(*req.Remark)
			}
			if index >= 0 {
				(*list)[index] = item
			} else {
				*list = append(*list, item)
			}
			return nil
		})
	})
	if err != nil {
		s.Log().Error("save model classification", "setting", settingKey, "err", err)
		fail(c, http.StatusInternalServerError, "save classification failed")
		return
	}
	if kind := classificationKindForSettingKey(settingKey); kind != "" {
		row := ModelClassificationRow{
			ID: item.ID, Kind: kind, Name: item.Name, NameEn: item.NameEn, Logo: item.Logo,
			Remark: item.Remark, DefaultFeatures: item.DefaultFeatures, SortOrder: item.SortOrder,
			IsActive: item.IsActive, IsSystem: item.IsSystem,
		}
		_ = s.db.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "kind"}, {Name: "id"}},
			UpdateAll: true,
		}).Create(&row).Error
	}
	s.invalidateSettingsCache()
	c.JSON(status, item)
}

func (s *Server) handleDeleteClassification(c *gin.Context, settingKey string, defaults []v1compat.ClassificationItem) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	system := errors.New("system classification cannot be deleted")
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if kind := classificationKindForSettingKey(settingKey); kind != "" {
			if derr := tx.Where("kind = ? AND id = ?", kind, id).Delete(&ModelClassificationRow{}).Error; derr != nil && !isMissingSchemaErr(derr) {
				return derr
			}
			switch settingKey {
			case v1KeyModelProviders:
				_ = tx.Model(&pricing.ModelRuleBinding{}).Where("provider_id = ?", id).Update("provider_id", 0).Error
				_ = tx.Model(&pricing.BillingRule{}).Where("provider_id = ?", id).Update("provider_id", nil).Error
			case v1KeyModelAPIProviders:
				_ = tx.Model(&pricing.ModelRuleBinding{}).Where("api_provider_id = ?", id).Update("api_provider_id", 0).Error
			case v1KeyModelTypes:
				_ = tx.Model(&pricing.ModelRuleBinding{}).Where("type_id = ?", id).Update("type_id", 0).Error
				_ = tx.Model(&pricing.BillingRule{}).Where("type_id = ?", id).Update("type_id", nil).Error
			}
		}
		if err := updateSettingJSON(tx, settingKey, defaults, func(list *[]v1compat.ClassificationItem) error {
			for _, item := range *list {
				if item.ID == id && item.IsSystem == 1 {
					return system
				}
			}
			*list = slices.DeleteFunc(*list, func(item v1compat.ClassificationItem) bool { return item.ID == id })
			return nil
		}); err != nil {
			return err
		}
		return updateSettingJSON(tx, v1KeyModelExt, map[string]v1ModelExt{}, func(m *map[string]v1ModelExt) error {
			for name, ext := range *m {
				switch {
				case settingKey == v1KeyModelProviders && ext.ProviderID == id:
					ext.ProviderID, ext.ProviderSet = 0, true
				case settingKey == v1KeyModelAPIProviders && ext.APIProviderID == id:
					ext.APIProviderID, ext.APIProviderSet = 0, true
				case settingKey == v1KeyModelTypes && ext.TypeID == id:
					ext.TypeID, ext.TypeSet = 0, true
				default:
					continue
				}
				(*m)[name] = ext
			}
			return nil
		})
	})
	if errors.Is(err, system) {
		fail(c, http.StatusBadRequest, system.Error())
		return
	}
	if err != nil {
		s.Log().Error("delete model classification", "setting", settingKey, "err", err)
		fail(c, http.StatusInternalServerError, "delete classification failed")
		return
	}
	s.invalidateSettingsCache()
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

func (s *Server) v1SaveModelProvider(c *gin.Context) {
	s.handleSaveClassification(c, v1KeyModelProviders, v1compat.StandardProviders())
}
func (s *Server) v1DeleteModelProvider(c *gin.Context) {
	s.handleDeleteClassification(c, v1KeyModelProviders, v1compat.StandardProviders())
}
func (s *Server) v1SaveModelAPIProvider(c *gin.Context) {
	s.handleSaveClassification(c, v1KeyModelAPIProviders, v1compat.StandardProviders())
}
func (s *Server) v1DeleteModelAPIProvider(c *gin.Context) {
	s.handleDeleteClassification(c, v1KeyModelAPIProviders, v1compat.StandardProviders())
}
func (s *Server) v1SaveModelType(c *gin.Context) {
	s.handleSaveClassification(c, v1KeyModelTypes, v1compat.StandardModelTypes())
}
func (s *Server) v1DeleteModelType(c *gin.Context) {
	s.handleDeleteClassification(c, v1KeyModelTypes, v1compat.StandardModelTypes())
}

func (s *Server) v1ClassificationsStats(c *gin.Context) {
	q := parseClassificationQuery(c)
	providers, _ := activeClassifications(s.listModelProvidersData())
	apiProviders, _ := activeClassifications(s.listModelAPIProvidersData())
	types, _ := activeClassifications(s.listModelTypesData())
	models := s.loadAllModelClassificationInputs(c)

	var customCount, libraryCount int64
	provCounts := map[uint64]int64{}
	apiProvCounts := map[uint64]int64{}
	typeCounts := map[uint64]int64{}
	var unProv, unAPIProv, unType int64
	wantListed := !isLibraryModelSource(q.Source)

	for _, m := range models {
		matchProv := matchesClassFilter(m.ProviderID, q.ProviderID)
		matchAPIProv := matchesClassFilter(m.APIProviderID, q.APIProviderID)
		matchType := matchesClassFilter(m.TypeID, q.TypeID)

		if matchProv && matchAPIProv && matchType {
			if m.IsListed {
				customCount++
			} else {
				libraryCount++
			}
		}

		if m.IsListed != wantListed {
			continue
		}

		// 交叉统计：每个维度排除自身条件，仅保留另外两个维度的已选筛选
		if matchAPIProv && matchType {
			if m.ProviderID > 0 {
				provCounts[m.ProviderID]++
			} else {
				unProv++
			}
		}
		if matchProv && matchType {
			if m.APIProviderID > 0 {
				apiProvCounts[m.APIProviderID]++
			} else {
				unAPIProv++
			}
		}
		if matchProv && matchAPIProv {
			if m.TypeID > 0 {
				typeCounts[m.TypeID]++
			} else {
				unType++
			}
		}
	}

	toStats := func(items []v1compat.ClassificationItem, counts map[uint64]int64) []gin.H {
		out := make([]gin.H, 0, len(items))
		for _, it := range items {
			out = append(out, gin.H{
				"id":        it.ID,
				"name":      it.Name,
				"name_en":   it.NameEn,
				"logo":      it.Logo,
				"is_system": it.IsSystem,
				"count":     counts[it.ID],
			})
		}
		return out
	}
	c.JSON(http.StatusOK, gin.H{
		"providers":                  toStats(providers, provCounts),
		"api_providers":              toStats(apiProviders, apiProvCounts),
		"types":                      toStats(types, typeCounts),
		"unclassified_providers":     unProv,
		"unclassified_api_providers": unAPIProv,
		"unclassified_types":         unType,
		"source_counts": gin.H{
			"custom":  customCount,
			"library": libraryCount,
		},
	})
}

func (s *Server) loadV1ModelExtMap() map[string]v1ModelExt {
	raw := s.getSetting(v1KeyModelExt)
	out := map[string]v1ModelExt{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (s *Server) updateV1ModelExt(tx *gorm.DB, model string, update func(*v1ModelExt)) error {
	return updateSettingJSON(tx, v1KeyModelExt, map[string]v1ModelExt{}, func(m *map[string]v1ModelExt) error {
		if *m == nil {
			*m = make(map[string]v1ModelExt)
		}
		ext := (*m)[model]
		update(&ext)
		(*m)[model] = ext
		return nil
	})
}

func (s *Server) resolveModelNameByParam(c *gin.Context) string {
	param := strings.TrimSpace(c.Param("id"))
	if param == "" {
		return ""
	}
	if numID, err := strconv.ParseUint(param, 10, 64); err == nil && numID > 0 {
		var byUID pricing.ModelRuleBinding
		if uerr := s.readOnly().WithContext(c.Request.Context()).Select("model").Where("uid = ?", numID).First(&byUID).Error; uerr == nil && byUID.Model != "" {
			return byUID.Model
		}
		var bindings []pricing.ModelRuleBinding
		_ = s.readOnly().WithContext(c.Request.Context()).Select("model").Find(&bindings).Error
		for _, b := range bindings {
			if modelNumericID(b.Model) == numID {
				return b.Model
			}
		}
		var prices []relay.ModelPrice
		_ = s.readOnly().WithContext(c.Request.Context()).Select("model").Find(&prices).Error
		for _, p := range prices {
			if modelNumericID(p.Model) == numID {
				return p.Model
			}
		}
	}
	return param
}

func (s *Server) v1ListChannelCategories(c *gin.Context) {
	rows := []forward.ChannelCategory{}
	if err := s.readOnly().WithContext(c.Request.Context()).Order("sort_order ASC, id ASC").Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list channel categories failed")
		return
	}
	c.JSON(http.StatusOK, rows)
}

func (s *Server) v1ListBillingRules(c *gin.Context) {
	ctx := c.Request.Context()
	rows := []pricing.BillingRule{}
	if err := s.readOnly().WithContext(ctx).Order("sort_order DESC, id DESC").Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list billing rules failed")
		return
	}
	c.JSON(http.StatusOK, rows)
}

func (s *Server) v1RestoreDefaultBillingRule(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var existing pricing.BillingRule
	if err := s.db.WithContext(ctx).First(&existing, id).Error; err != nil {
		fail(c, http.StatusNotFound, "billing rule not found")
		return
	}
	preset, found := v1compat.PresetBillingRuleByPIDOrName(existing.PID, existing.Name)
	if !found {
		fail(c, http.StatusBadRequest, "no system default exists for this billing rule")
		return
	}
	updates := map[string]any{
		"provider_id":                preset.ProviderID,
		"type_id":                    preset.TypeID,
		"billing_type":               preset.BillingType,
		"billing_rule":               preset.BillingRule,
		"pricing_type":               preset.PricingType,
		"prompt_rate":                preset.PromptRate,
		"completion_rate":            preset.CompletionRate,
		"cached_rate":                preset.CachedRate,
		"claude_cache_creation_rate": preset.ClaudeCacheCreationRate,
		"claude_cache_read_rate":     preset.ClaudeCacheReadRate,
		"fixed_rate":                 preset.FixedRate,
		"duration_rate":              preset.DurationRate,
		"pricing_tiers":              preset.PricingTiers,
		"extended_config":            preset.ExtendedConfig,
	}
	if err := s.db.WithContext(ctx).Model(&pricing.BillingRule{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		fail(c, http.StatusInternalServerError, "restore billing rule failed")
		return
	}
	_ = s.db.WithContext(ctx).First(&existing, id).Error
	s.invalidateCache(relay.KindBillingRule, "")
	c.JSON(http.StatusOK, gin.H{"rule": existing, "message": "已恢复系统默认配置"})
}

func (s *Server) v1ListForwardRules(c *gin.Context) {
	ctx := c.Request.Context()
	rows := []forward.ForwardRule{}
	if err := s.readOnly().WithContext(ctx).Order("sort_order DESC, id DESC").Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list forward rules failed")
		return
	}
	out := make([]forward.ForwardRule, 0, len(rows))
	for _, r := range rows {
		if !v1compat.ShouldHidePluginGatedForwardRule(r) {
			out = append(out, r)
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) v1AdminListModels(c *gin.Context) {
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	q := parseClassificationQuery(c)

	var bindings []pricing.ModelRuleBinding
	if err := rdb.Order("sort_order DESC, model ASC").Find(&bindings).Error; err != nil && !v1compat.IsMissingTable(err) {
		fail(c, http.StatusInternalServerError, "list model bindings failed")
		return
	}
	var prices []relay.ModelPrice
	_ = rdb.Order("model ASC").Find(&prices).Error
	var metas []ModelMeta
	_ = rdb.Find(&metas).Error
	var billingRules []pricing.BillingRule
	_ = rdb.Find(&billingRules).Error
	var forwardRules []forward.ForwardRule
	_ = rdb.Find(&forwardRules).Error

	priceMap := make(map[string]relay.ModelPrice, len(prices))
	for _, p := range prices {
		priceMap[p.Model] = p
	}
	metaMap := make(map[string]ModelMeta, len(metas))
	for _, m := range metas {
		metaMap[m.Model] = m
	}
	brMap := make(map[uint64]pricing.BillingRule, len(billingRules))
	for _, br := range billingRules {
		brMap[br.ID] = br
	}
	frMap := make(map[uint64]forward.ForwardRule, len(forwardRules))
	for _, fr := range forwardRules {
		frMap[fr.ID] = fr
	}
	bindingMap := make(map[string]pricing.ModelRuleBinding, len(bindings))
	for _, b := range bindings {
		bindingMap[b.Model] = b
	}

	seen := make(map[string]struct{}, len(bindings)+len(prices))
	names := make([]string, 0, len(bindings)+len(prices))
	for _, b := range bindings {
		seen[b.Model] = struct{}{}
		names = append(names, b.Model)
	}
	for _, p := range prices {
		if _, ok := seen[p.Model]; !ok {
			seen[p.Model] = struct{}{}
			names = append(names, p.Model)
		}
	}

	extMap := s.loadV1ModelExtMap()
	_, validProv := activeClassifications(s.listModelProvidersData())
	_, validAPIProv := activeClassifications(s.listModelAPIProvidersData())
	typesList, validType := activeClassifications(s.listModelTypesData())
	typeNameByID := make(map[uint64]string, len(typesList))
	for _, tp := range typesList {
		typeNameByID[tp.ID] = tp.Name
	}

	wantListed := !isLibraryModelSource(q.Source)
	kwLower := strings.ToLower(q.Keyword)
	out := make([]gin.H, 0, len(names))
	for _, modelName := range names {
		b, hasB := bindingMap[modelName]
		p := priceMap[modelName]
		meta := metaMap[modelName]

		displayName := modelName
		isListed := true
		isActive := true
		sortOrder := 0
		preDed := decimal.Zero
		siteDisc := decimal.NewFromInt(1)
		siteDiscEn := false
		if hasB {
			displayName = cmp.Or(strings.TrimSpace(b.DisplayName), modelName)
			isListed = b.IsListed == 1
			isActive = b.IsActive == 1
			sortOrder = b.SortOrder
			preDed = b.PreDeduction
			if b.SiteDiscount.IsPositive() {
				siteDisc = b.SiteDiscount
			}
			siteDiscEn = b.SiteDiscountEnabled == 1
		}

		if isListed != wantListed {
			continue
		}
		if q.IsActive != nil && b2i8(isActive) != *q.IsActive {
			continue
		}

		ext := extMap[modelName]
		if hasB {
			if b.ProviderID > 0 {
				ext.ProviderID, ext.ProviderSet = b.ProviderID, true
			}
			if b.APIProviderID > 0 {
				ext.APIProviderID, ext.APIProviderSet = b.APIProviderID, true
			}
			if b.TypeID > 0 {
				ext.TypeID, ext.TypeSet = b.TypeID, true
			}
			if strings.TrimSpace(b.Mid) != "" {
				ext.Mid = b.Mid
			}
			if strings.TrimSpace(b.OriginalID) != "" {
				ext.OriginalID = b.OriginalID
			}
			if strings.TrimSpace(b.FeatureAttributes) != "" && strings.TrimSpace(b.FeatureAttributes) != "[]" {
				ext.FeatureAttributes = b.FeatureAttributes
			}
			if strings.TrimSpace(b.Remark) != "" {
				ext.Remark = b.Remark
			}
			if strings.TrimSpace(b.GroupRatiosJSON) != "" && strings.TrimSpace(b.GroupRatiosJSON) != "{}" {
				ext.GroupRatios = b.GroupRatiosJSON
			}
		}
		provID, apiProvID, typeID, inferredTypeName := resolveModelClassificationIDs(ext, meta, modelName, validProv, validAPIProv, validType)
		if !matchesClassFilter(provID, q.ProviderID) || !matchesClassFilter(apiProvID, q.APIProviderID) || !matchesClassFilter(typeID, q.TypeID) {
			continue
		}

		numID := cmp.Or(b.UID, modelNumericID(modelName))
		mid := cmp.Or(ext.Mid, "m-"+strconv.FormatUint(numID, 10))
		origID := cmp.Or(ext.OriginalID, modelName)
		if kwLower != "" {
			if !strings.Contains(strings.ToLower(modelName), kwLower) &&
				!strings.Contains(strings.ToLower(displayName), kwLower) &&
				!strings.Contains(strings.ToLower(b.ModelAlias), kwLower) &&
				!strings.Contains(strings.ToLower(mid), kwLower) &&
				!strings.Contains(strings.ToLower(ext.Remark), kwLower) &&
				!strings.Contains(strings.ToLower(origID), kwLower) {
				continue
			}
		}

		fwdIDs := []uint64{}
		fwdNames := []string{}
		if hasB {
			fwdIDs = v1compat.ParseRuleIDList(b.ForwardRuleIDs)
			for _, fid := range fwdIDs {
				if fr, ok := frMap[fid]; ok {
					fwdNames = append(fwdNames, fmt.Sprintf("%s (%s)", fr.Name, fr.EID))
				}
			}
		}
		var brName, brPID string
		if hasB && b.BillingRuleID > 0 {
			if br, ok := brMap[b.BillingRuleID]; ok {
				brName = br.Name
				brPID = br.PID
			}
		}

		typeName := cmp.Or(typeNameByID[typeID], inferredTypeName, "聊天")
		featAttrs := cmp.Or(ext.FeatureAttributes, "[]")
		fwdJSON := b.ForwardRuleIDs
		if strings.TrimSpace(fwdJSON) == "" {
			fwdJSON = "[]"
		}

		var globalDisc decimal.Decimal = decimal.NewFromInt(1)
		var globalDiscEn bool
		var discountSchedule string
		if hasB {
			if b.GlobalDiscount.IsPositive() {
				globalDisc = b.GlobalDiscount
			}
			globalDiscEn = b.GlobalDiscountEnabled == 1
			discountSchedule = b.DiscountSchedule
		}
		var brObj any
		if hasB && b.BillingRuleID > 0 {
			if br, ok := brMap[b.BillingRuleID]; ok {
				brObj = br
			}
		}

		row := gin.H{
			"id":                      numID,
			"mid":                     mid,
			"model":                   modelName,
			"model_id":                modelName,
			"original_id":             origID,
			"model_id_alias":          b.ModelAlias,
			"name":                    displayName,
			"model_alias":             b.ModelAlias,
			"provider_id":             provID,
			"api_provider_id":         apiProvID,
			"type_id":                 typeID,
			"type_name":               typeName,
			"vendor":                  meta.Vendor,
			"category":                cmp.Or(meta.Category, typeName),
			"description":             meta.Description,
			"remark":                  ext.Remark,
			"feature_attributes":      featAttrs,
			"feature_keys":            v1compat.ParseFeatureAttributes(featAttrs),
			"group_ratios":            cmp.Or(ext.GroupRatios, "{}"),
			"context_length":          meta.ContextLength,
			"logo":                    meta.Icon,
			"icon":                    meta.Icon,
			"billing_rule_id":         b.BillingRuleID,
			"billing_rule_name":       brName,
			"billing_rule_pid":        brPID,
			"billing_rule":            brObj,
			"forward_rule_ids":        fwdJSON,
			"forward_rule_id_list":    fwdIDs,
			"forward_rule_names":      fwdNames,
			"pre_deduction":           preDed,
			"site_discount":           siteDisc,
			"site_discount_enabled":   map[bool]int{true: 1, false: 0}[siteDiscEn],
			"global_discount":         globalDisc,
			"global_discount_enabled": map[bool]int{true: 1, false: 0}[globalDiscEn],
			"discount_schedule":       discountSchedule,
			"enable_log_content":      b.EnableLogContent,
			"input_usd_per_1m":        p.InputUSDPer1M,
			"output_usd_per_1m":       p.OutputUSDPer1M,
			"image_usd":               p.ImageUSD,
			"per_call_usd":            p.PerCallUSD,
			"is_listed":               map[bool]int{true: 1, false: 0}[isListed],
			"is_active":               map[bool]int{true: 1, false: 0}[isActive],
			"sort_order":              sortOrder,
			"created_at":              b.CreatedAt,
		}
		if !isListed {
			row["library_kind"] = "unlisted"
		}
		out = append(out, row)
	}
	total := len(out)
	if q.PageSize > 0 && len(out) > q.PageSize {
		out = out[:q.PageSize]
	}
	c.JSON(http.StatusOK, gin.H{"data": out, "total": total})
}

var (
	errModelIDTaken       = errors.New("model id already exists")
	errModelTargetChanged = errors.New("model target changed")
	errModelTargetMissing = errors.New("model not found")
)

// Numeric UIDs may be reused after deletion. Match the editor's original
// identity on the primary and hold the row lock for the whole mutation.
// Clients predating the guard can still use the existing name/UID routes.
func lockModelTarget(tx *gorm.DB, c *gin.Context, model string, requireExisting bool) (pricing.ModelRuleBinding, error) {
	var b pricing.ModelRuleBinding
	expected, guarded := c.GetQuery("expected_model_id")
	if guarded && (model == "" || expected != model) {
		return b, errModelTargetChanged
	}
	lock := clause.Locking{Strength: "UPDATE"}
	err := tx.Clauses(lock).Where("model = ?", model).Take(&b).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return b, err
	}
	if guarded {
		uid := cmp.Or(b.UID, modelNumericID(model))
		if id := c.Param("id"); id != model && id != strconv.FormatUint(uid, 10) {
			return b, errModelTargetChanged
		}
		if mid := c.Query("expected_mid"); mid != "" && b.Mid != "" && mid != b.Mid {
			return b, errModelTargetChanged
		}
	}
	if err == nil || (!requireExisting && !guarded) {
		return b, nil
	}
	// Legacy imports may have a standalone price without a rule binding.
	var price relay.ModelPrice
	if err := tx.Clauses(lock).Select("model").Where("model = ?", model).Take(&price).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return b, err
		}
		if guarded {
			return b, errModelTargetChanged
		}
		return b, errModelTargetMissing
	}
	return b, nil
}

func modelTargetError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, errModelTargetChanged):
		fail(c, http.StatusConflict, errModelTargetChanged.Error())
	case errors.Is(err, errModelTargetMissing):
		fail(c, http.StatusNotFound, errModelTargetMissing.Error())
	default:
		return false
	}
	return true
}

// Reserve the unique model name inside the same transaction as the write.
// Older catalogs can have only a price or a binding and no model_meta row.
func reserveModelID(tx *gorm.DB, model string) error {
	res := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, DoNothing: true}).
		Create(&ModelMeta{Model: model})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errModelIDTaken
	}
	for _, row := range []any{&pricing.ModelRuleBinding{}, &relay.ModelPrice{}} {
		var count int64
		if err := tx.Model(row).Where("model = ?", model).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return errModelIDTaken
		}
	}
	return nil
}

func (s *Server) v1AdminUpsertModel(c *gin.Context) {
	ctx := c.Request.Context()
	rawBody, readErr := io.ReadAll(c.Request.Body)
	if readErr != nil || len(bytes.TrimSpace(rawBody)) == 0 {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &rawFields); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var req struct {
		CreateOnly            bool             `json:"create_only"`
		Model                 string           `json:"model"`
		ModelID               string           `json:"model_id"`
		OriginalID            *string          `json:"original_id"`
		Name                  string           `json:"name"`
		ModelAlias            string           `json:"model_alias"`
		ModelIDAlias          string           `json:"model_id_alias"`
		Vendor                string           `json:"vendor"`
		Category              string           `json:"category"`
		Description           string           `json:"description"`
		Remark                *string          `json:"remark"`
		FeatureAttributes     *string          `json:"feature_attributes"`
		GroupRatios           *string          `json:"group_ratios"`
		ContextLength         int              `json:"context_length"`
		Icon                  string           `json:"icon"`
		Logo                  string           `json:"logo"`
		ProviderID            *uint64          `json:"provider_id"`
		APIProviderID         *uint64          `json:"api_provider_id"`
		TypeID                *uint64          `json:"type_id"`
		BillingRuleID         uint64           `json:"billing_rule_id"`
		ForwardRuleIDsRaw     json.RawMessage  `json:"forward_rule_ids"`
		PreDeduction          *decimal.Decimal `json:"pre_deduction"`
		SiteDiscount          *decimal.Decimal `json:"site_discount"`
		SiteDiscountEnabled   *flexBool        `json:"site_discount_enabled"`
		GlobalDiscount        *decimal.Decimal `json:"global_discount"`
		GlobalDiscountEnabled *flexBool        `json:"global_discount_enabled"`
		DiscountSchedule      *string          `json:"discount_schedule"`
		EnableLogContent      *flexBool        `json:"enable_log_content"`
		InputUSDPer1M         *decimal.Decimal `json:"input_usd_per_1m"`
		OutputUSDPer1M        *decimal.Decimal `json:"output_usd_per_1m"`
		ImageUSD              *decimal.Decimal `json:"image_usd"`
		PerCallUSD            *decimal.Decimal `json:"per_call_usd"`
		IsListed              *flexBool        `json:"is_listed"`
		IsActive              *flexBool        `json:"is_active"`
		SortOrder             int              `json:"sort_order"`
	}
	if err := json.Unmarshal(rawBody, &req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	resolvedParam := s.resolveModelNameByParam(c)
	model := cmp.Or(resolvedParam, strings.TrimSpace(req.Model), strings.TrimSpace(req.ModelID))
	if model == "" {
		fail(c, http.StatusBadRequest, "model is required")
		return
	}

	var parsedFwds []uint64
	if raw := strings.TrimSpace(string(req.ForwardRuleIDsRaw)); raw != "" && raw != "null" {
		if strings.HasPrefix(raw, `"`) {
			var str string
			if json.Unmarshal(req.ForwardRuleIDsRaw, &str) == nil {
				if str != "" && json.Unmarshal([]byte(str), &parsedFwds) != nil {
					fail(c, 400, "invalid forward rule list")
					return
				}
			}
		} else {
			if json.Unmarshal(req.ForwardRuleIDsRaw, &parsedFwds) != nil {
				fail(c, 400, "invalid forward rule list")
				return
			}
		}
	}

	db := s.db.WithContext(ctx)
	if req.BillingRuleID > 0 {
		var cnt int64
		if err := db.Table("billing_rules").Where("id = ?", req.BillingRuleID).Count(&cnt).Error; err != nil || cnt == 0 {
			fail(c, http.StatusBadRequest, "referenced billing_rule_id not found")
			return
		}
	}
	uniqueFwds := deduplicateUint64s(parsedFwds)
	if len(uniqueFwds) > 0 {
		var cnt int64
		if err := db.Table("forward_rules").Where("id IN ?", uniqueFwds).Count(&cnt).Error; err != nil || cnt != int64(len(uniqueFwds)) {
			fail(c, http.StatusBadRequest, "referenced forward_rule_ids contain unknown id")
			return
		}
	}

	curExt := s.loadV1ModelExtMap()[model]

	_, hasLogoField := rawFields["logo"]
	_, hasIconField := rawFields["icon"]
	_, hasSortOrderField := rawFields["sort_order"]

	err := db.Transaction(func(tx *gorm.DB) error {
		if req.CreateOnly {
			if err := reserveModelID(tx, model); err != nil {
				return err
			}
		}
		existingB, err := lockModelTarget(tx, c, model, false)
		if err != nil {
			return err
		}
		dVal := func(p *decimal.Decimal) decimal.Decimal {
			if p == nil || p.IsNegative() {
				return decimal.Zero
			}
			return *p
		}
		p := relay.ModelPrice{Model: model}
		var columns []string
		if req.InputUSDPer1M != nil {
			p.InputUSDPer1M = dVal(req.InputUSDPer1M)
			columns = append(columns, "input_usd_per_1m")
		}
		if req.OutputUSDPer1M != nil {
			p.OutputUSDPer1M = dVal(req.OutputUSDPer1M)
			columns = append(columns, "output_usd_per_1m")
		}
		if req.ImageUSD != nil {
			p.ImageUSD = dVal(req.ImageUSD)
			columns = append(columns, "image_usd")
		}
		if req.PerCallUSD != nil {
			p.PerCallUSD = dVal(req.PerCallUSD)
			columns = append(columns, "per_call_usd")
		}
		if len(columns) != 0 || req.BillingRuleID > 0 {
			if err := upsertPriceColumns(tx, &p, columns); err != nil {
				return err
			}
		}
		meta := ModelMeta{
			Model: model, Vendor: strings.TrimSpace(req.Vendor), Category: strings.TrimSpace(req.Category),
			Description: strings.TrimSpace(req.Description), ContextLength: max(0, req.ContextLength),
			Icon:      cmp.Or(strings.TrimSpace(req.Logo), strings.TrimSpace(req.Icon)),
			UpdatedAt: s.now().UnixMilli(),
		}
		// Tags belong to the metadata editor. Only patch fields actually sent by this editor.
		metaColumns := []string{"updated_at"}
		for _, field := range []string{"vendor", "category", "description", "context_length"} {
			if _, ok := rawFields[field]; ok {
				metaColumns = append(metaColumns, field)
			}
		}
		if hasLogoField || hasIconField {
			metaColumns = append(metaColumns, "icon")
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, DoUpdates: clause.AssignmentColumns(metaColumns)}).Create(&meta).Error; err != nil {
			return err
		}

		fwdStr := cmp.Or(existingB.ForwardRuleIDs, "[]")
		if req.ForwardRuleIDsRaw != nil {
			fwdBytes, _ := json.Marshal(uniqueFwds)
			fwdStr = string(fwdBytes)
		}
		preDed := existingB.PreDeduction
		if req.PreDeduction != nil {
			preDed = dVal(req.PreDeduction)
		}
		siteDisc := cmp.Or(existingB.SiteDiscount, decimal.NewFromInt(1))
		if req.SiteDiscount != nil && req.SiteDiscount.IsPositive() {
			siteDisc = *req.SiteDiscount
		}
		isListed := int8(1)
		if existingB.Model != "" {
			isListed = existingB.IsListed
		}
		if req.IsListed != nil {
			isListed = b2i8(bool(*req.IsListed))
		}
		isActive := int8(1)
		if existingB.Model != "" {
			isActive = existingB.IsActive
		}
		if req.IsActive != nil {
			isActive = b2i8(bool(*req.IsActive))
		}
		siteEn := existingB.SiteDiscountEnabled
		if req.SiteDiscountEnabled != nil {
			siteEn = b2i8(bool(*req.SiteDiscountEnabled))
		}
		logContent := existingB.EnableLogContent
		if req.EnableLogContent != nil {
			logContent = b2i8(bool(*req.EnableLogContent))
		}
		alias := existingB.ModelAlias
		if rawFields["model_alias"] != nil || rawFields["model_id_alias"] != nil {
			alias = cmp.Or(strings.TrimSpace(req.ModelIDAlias), strings.TrimSpace(req.ModelAlias))
		}
		bRuleID := req.BillingRuleID
		if _, sent := rawFields["billing_rule_id"]; !sent {
			bRuleID = existingB.BillingRuleID
		}
		globalDisc := cmp.Or(existingB.GlobalDiscount, decimal.NewFromInt(1))
		if req.GlobalDiscount != nil && req.GlobalDiscount.IsPositive() {
			globalDisc = *req.GlobalDiscount
		}
		globalEn := existingB.GlobalDiscountEnabled
		if req.GlobalDiscountEnabled != nil {
			globalEn = b2i8(bool(*req.GlobalDiscountEnabled))
		}
		discSched := existingB.DiscountSchedule
		if req.DiscountSchedule != nil {
			discSched = *req.DiscountSchedule
		}
		sortOrder := existingB.SortOrder
		if hasSortOrderField {
			sortOrder = req.SortOrder
		}
		uidVal := existingB.UID
		if uidVal == 0 {
			uidVal = s.nextModelUID(ctx, tx)
		}
		midVal := cmp.Or(strings.TrimSpace(existingB.Mid), strings.TrimSpace(curExt.Mid))
		if midVal == "" {
			if alloc, aerr := idgen.AllocateModelMID(tx, isListed == 0); aerr == nil && alloc != "" {
				midVal = alloc
			} else {
				midVal = fmt.Sprintf("m-%d", uidVal)
			}
		}
		origIDVal := cmp.Or(strings.TrimSpace(existingB.OriginalID), strings.TrimSpace(curExt.OriginalID), model)
		if req.OriginalID != nil {
			origIDVal = cmp.Or(strings.TrimSpace(*req.OriginalID), model)
		}
		provIDVal := existingB.ProviderID
		if provIDVal == 0 && (curExt.ProviderSet || curExt.ProviderID > 0) {
			provIDVal = curExt.ProviderID
		}
		if _, ok := rawFields["provider_id"]; ok {
			provIDVal = derefUint64(req.ProviderID)
		}
		apiProvIDVal := existingB.APIProviderID
		if apiProvIDVal == 0 && (curExt.APIProviderSet || curExt.APIProviderID > 0) {
			apiProvIDVal = curExt.APIProviderID
		}
		if _, ok := rawFields["api_provider_id"]; ok {
			apiProvIDVal = derefUint64(req.APIProviderID)
		}
		typeIDVal := existingB.TypeID
		if typeIDVal == 0 && (curExt.TypeSet || curExt.TypeID > 0) {
			typeIDVal = curExt.TypeID
		}
		if _, ok := rawFields["type_id"]; ok {
			typeIDVal = derefUint64(req.TypeID)
		}
		featVal := cmp.Or(strings.TrimSpace(existingB.FeatureAttributes), strings.TrimSpace(curExt.FeatureAttributes), "[]")
		if req.FeatureAttributes != nil {
			featVal = cmp.Or(strings.TrimSpace(*req.FeatureAttributes), "[]")
		}
		remarkVal := cmp.Or(existingB.Remark, curExt.Remark)
		if req.Remark != nil {
			remarkVal = strings.TrimSpace(*req.Remark)
		}
		groupRatiosVal := cmp.Or(strings.TrimSpace(existingB.GroupRatiosJSON), strings.TrimSpace(curExt.GroupRatios), "{}")
		if req.GroupRatios != nil {
			groupRatiosVal = cmp.Or(strings.TrimSpace(*req.GroupRatios), "{}")
		}
		binding := pricing.ModelRuleBinding{
			Model:                 model,
			DisplayName:           cmp.Or(strings.TrimSpace(req.Name), existingB.DisplayName, model),
			ModelAlias:            alias,
			BillingRuleID:         bRuleID,
			ForwardRuleIDs:        fwdStr,
			PreDeduction:          preDed,
			EnableLogContent:      logContent,
			SiteDiscount:          siteDisc,
			SiteDiscountEnabled:   siteEn,
			GlobalDiscount:        globalDisc,
			GlobalDiscountEnabled: globalEn,
			DiscountSchedule:      discSched,
			IsListed:              isListed,
			IsActive:              isActive,
			SortOrder:             sortOrder,
			UID:                   uidVal,
			Mid:                   midVal,
			OriginalID:            origIDVal,
			ProviderID:            provIDVal,
			APIProviderID:         apiProvIDVal,
			TypeID:                typeIDVal,
			FeatureAttributes:     featVal,
			Remark:                remarkVal,
			GroupRatiosJSON:       groupRatiosVal,
		}
		if err := upsertBindingPatch(tx, &binding, rawFields, true); err != nil {
			return err
		}
		return s.updateV1ModelExt(tx, model, func(ext *v1ModelExt) {
			ext.ProviderSet = true
			ext.ProviderID = provIDVal
			ext.APIProviderSet = true
			ext.APIProviderID = apiProvIDVal
			ext.TypeSet = true
			ext.TypeID = typeIDVal
			ext.OriginalID = origIDVal
			ext.Mid = midVal
			ext.Remark = remarkVal
			ext.FeatureAttributes = featVal
			ext.GroupRatios = groupRatiosVal
		})
	})
	if err != nil {
		if modelTargetError(c, err) {
			return
		}
		if errors.Is(err, errModelIDTaken) || errors.Is(err, errRuleConflict) {
			fail(c, http.StatusConflict, err.Error())
			return
		}
		s.Log().Error("save model", "model", model, "err", err)
		fail(c, http.StatusInternalServerError, "save model failed")
		return
	}
	s.invalidateSettingsCache()

	s.writeAudit(c, "v1_model_upsert", model, "saved model metadata & rule binding")
	s.invalidateCache(relay.KindPrice, model)
	s.invalidateCache(relay.KindForwardRule, model)
	s.invalidateCache(relay.KindBillingRule, model)
	var savedUID uint64
	_ = s.db.WithContext(ctx).Table("model_rule_bindings").Select("uid").Where("model = ?", model).Scan(&savedUID).Error
	c.JSON(http.StatusOK, gin.H{"id": cmp.Or(savedUID, modelNumericID(model)), "model": model})
}

func (s *Server) v1AdminDeleteModel(c *gin.Context) {
	model := s.resolveModelNameByParam(c)
	if model == "" {
		fail(c, http.StatusBadRequest, "model required")
		return
	}
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := lockModelTarget(tx, c, model, false); err != nil {
			return err
		}
		if err := tx.Where("model = ?", model).Delete(&pricing.ModelRuleBinding{}).Error; err != nil && !v1compat.IsMissingTable(err) {
			return err
		}
		if err := tx.Where("model = ?", model).Delete(&ModelMeta{}).Error; err != nil {
			return err
		}
		if err := tx.Where("model = ?", model).Delete(&relay.ModelPrice{}).Error; err != nil {
			return err
		}
		return updateSettingJSON(tx, v1KeyModelExt, map[string]v1ModelExt{}, func(m *map[string]v1ModelExt) error {
			delete(*m, model)
			return nil
		})
	})
	if err != nil {
		if modelTargetError(c, err) {
			return
		}
		s.Log().Error("delete model", "model", model, "err", err)
		fail(c, http.StatusInternalServerError, "delete model failed")
		return
	}
	s.invalidateSettingsCache()

	s.writeAudit(c, "v1_model_delete", model, "deleted model binding and price")
	s.invalidateCache(relay.KindPrice, model)
	s.invalidateCache(relay.KindForwardRule, model)
	s.invalidateCache(relay.KindBillingRule, model)
	c.JSON(http.StatusOK, gin.H{"deleted": model})
}

func (s *Server) v1ModelSetListed(c *gin.Context, listed int8) {
	model := s.resolveModelNameByParam(c)
	if model == "" {
		fail(c, http.StatusBadRequest, "model not found")
		return
	}
	ctx := c.Request.Context()
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		b, err := lockModelTarget(tx, c, model, true)
		if err != nil {
			return err
		}
		if b.Model != "" {
			return tx.Model(&b).Where("model = ?", model).Update("is_listed", listed).Error
		}
		b = legacyModelBinding(model)
		b.IsListed = listed
		s.assignModelIdentity(tx, &b)
		return tx.Create(&b).Error
	}); err != nil {
		if modelTargetError(c, err) {
			return
		}
		s.Log().Error("update model listed state", "model", model, "err", err)
		fail(c, http.StatusInternalServerError, "update model listed state failed")
		return
	}
	s.invalidateCache(relay.KindPrice, model)
	c.JSON(http.StatusOK, gin.H{"model": model, "is_listed": listed})
}

func legacyModelBinding(model string) pricing.ModelRuleBinding {
	return pricing.ModelRuleBinding{Model: model, DisplayName: model, OriginalID: model, ForwardRuleIDs: "[]",
		IsActive: 1, IsListed: 1, SiteDiscount: decimal.NewFromInt(1), GlobalDiscount: decimal.NewFromInt(1)}
}

func (s *Server) assignModelIdentity(tx *gorm.DB, b *pricing.ModelRuleBinding) {
	b.UID = s.nextModelUID(tx.Statement.Context, tx)
	if mid, err := idgen.AllocateModelMID(tx, b.IsListed == 0); err == nil && mid != "" {
		b.Mid = mid
	} else {
		b.Mid = fmt.Sprintf("m-%d", b.UID)
	}
}

func (s *Server) v1ModelCopy(c *gin.Context) {
	srcModel := s.resolveModelNameByParam(c)
	if srcModel == "" {
		fail(c, http.StatusBadRequest, "source model not found")
		return
	}
	var req struct {
		Name    string `json:"name"`
		AsDraft bool   `json:"as_draft"`
	}
	if c.Request.ContentLength != 0 && c.ShouldBindJSON(&req) != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	newModel := cmp.Or(strings.TrimSpace(req.Name), srcModel+"-copy")
	ctx := c.Request.Context()
	var src pricing.ModelRuleBinding
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		b, err := lockModelTarget(tx, c, srcModel, true)
		if err != nil {
			return err
		}
		if b.Model == "" {
			b = legacyModelBinding(srcModel)
		}
		if err := reserveModelID(tx, newModel); err != nil {
			return err
		}
		src = b
		src.Model = newModel
		src.DisplayName = cmp.Or(strings.TrimSpace(req.Name), src.DisplayName+" (Copy)")
		if req.AsDraft {
			src.IsActive = 0
		}
		src.CreatedAt, src.UpdatedAt = s.now(), s.now()
		s.assignModelIdentity(tx, &src)
		if err := tx.Create(&src).Error; err != nil {
			return err
		}
		var srcMeta ModelMeta
		if err := tx.Where("model = ?", srcModel).First(&srcMeta).Error; err == nil {
			srcMeta.Model = newModel
			srcMeta.UpdatedAt = s.now().UnixMilli()
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, UpdateAll: true}).Create(&srcMeta).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var srcPrice relay.ModelPrice
		if err := tx.Where("model = ?", srcModel).First(&srcPrice).Error; err == nil {
			srcPrice.ID = 0
			srcPrice.Model = newModel
			if err := tx.Create(&srcPrice).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return updateSettingJSON(tx, v1KeyModelExt, map[string]v1ModelExt{}, func(m *map[string]v1ModelExt) error {
			if ext, ok := (*m)[srcModel]; ok {
				ext.Mid = src.Mid
				(*m)[newModel] = ext
			}
			return nil
		})
	}); err != nil {
		if modelTargetError(c, err) {
			return
		}
		if errors.Is(err, errModelIDTaken) {
			fail(c, http.StatusConflict, errModelIDTaken.Error())
			return
		}
		s.Log().Error("copy model", "model", srcModel, "err", err)
		fail(c, http.StatusConflict, "could not copy model")
		return
	}
	s.invalidateSettingsCache()

	s.writeAudit(c, "v1_model_copy", newModel, "copied model metadata & rule binding")
	s.invalidateCache(relay.KindPrice, newModel)
	s.invalidateCache(relay.KindForwardRule, newModel)
	s.invalidateCache(relay.KindBillingRule, newModel)
	c.JSON(http.StatusCreated, gin.H{"id": src.UID, "model": newModel})
}

var errAnnouncementNotFound = errors.New("announcement not found")

func (s *Server) mutateAnnouncements(ctx context.Context, fn func(*[]v1Announcement) error) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return updateSettingJSON(tx, "announcements_json", []v1Announcement{}, func(items *[]v1Announcement) error {
			if len(*items) == 0 {
				var single Setting
				if tx.Where("name = ?", "announcement").First(&single).Error == nil && strings.TrimSpace(single.Value) != "" {
					now := s.now().UTC().Format(time.RFC3339)
					*items = []v1Announcement{{
						ID:        1,
						Title:     "平台公告",
						Content:   single.Value,
						IsPinned:  1,
						IsActive:  1,
						CreatedAt: now,
						UpdatedAt: now,
					}}
				}
			}
			return fn(items)
		})
	})
	if err == nil {
		s.invalidateSettingsCache()
	}
	return err
}

func (s *Server) v1AdminListAnnouncements(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": s.loadAnnouncements(c.Request.Context())})
}

func (s *Server) v1AdminCreateAnnouncement(c *gin.Context) {
	var req struct {
		Title     string `json:"title" binding:"required"`
		Content   string `json:"content" binding:"required"`
		IsPinned  int8   `json:"is_pinned"`
		IsActive  *int8  `json:"is_active"`
		IsPopup   int8   `json:"is_popup"`
		SortOrder int    `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "title and content are required")
		return
	}
	active := int8(1)
	if req.IsActive != nil && *req.IsActive == 0 {
		active = 0
	}
	now := s.now().UTC().Format(time.RFC3339)
	entry := v1Announcement{
		Title:     strings.TrimSpace(req.Title),
		Content:   req.Content,
		IsPinned:  req.IsPinned,
		IsActive:  active,
		IsPopup:   req.IsPopup,
		SortOrder: req.SortOrder,
		CreatedAt: now,
		UpdatedAt: now,
	}
	err := s.mutateAnnouncements(c.Request.Context(), func(items *[]v1Announcement) error {
		var maxID uint64
		for _, it := range *items {
			if it.ID > maxID {
				maxID = it.ID
			}
		}
		entry.ID = maxID + 1
		*items = append([]v1Announcement{entry}, *items...)
		return nil
	})
	if err != nil {
		s.Log().Error("create announcement", "err", err)
		fail(c, http.StatusInternalServerError, "save announcement failed")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"announcement": entry})
}

func (s *Server) v1AdminUpdateAnnouncement(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Title     *string `json:"title"`
		Content   *string `json:"content"`
		IsPinned  *int8   `json:"is_pinned"`
		IsActive  *int8   `json:"is_active"`
		IsPopup   *int8   `json:"is_popup"`
		SortOrder *int    `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	err := s.mutateAnnouncements(c.Request.Context(), func(items *[]v1Announcement) error {
		for i := range *items {
			if (*items)[i].ID != id {
				continue
			}
			if req.Title != nil {
				(*items)[i].Title = strings.TrimSpace(*req.Title)
			}
			if req.Content != nil {
				(*items)[i].Content = *req.Content
			}
			if req.IsPinned != nil {
				(*items)[i].IsPinned = *req.IsPinned
			}
			if req.IsActive != nil {
				(*items)[i].IsActive = *req.IsActive
			}
			if req.IsPopup != nil {
				(*items)[i].IsPopup = *req.IsPopup
			}
			if req.SortOrder != nil {
				(*items)[i].SortOrder = *req.SortOrder
			}
			(*items)[i].UpdatedAt = s.now().UTC().Format(time.RFC3339)
			return nil
		}
		return errAnnouncementNotFound
	})
	if errors.Is(err, errAnnouncementNotFound) {
		fail(c, http.StatusNotFound, "announcement not found")
		return
	}
	if err != nil {
		s.Log().Error("update announcement", "id", id, "err", err)
		fail(c, http.StatusInternalServerError, "save announcement failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"updated": id})
}

func (s *Server) v1AdminDeleteAnnouncement(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	err := s.mutateAnnouncements(c.Request.Context(), func(items *[]v1Announcement) error {
		next := make([]v1Announcement, 0, len(*items))
		removed := false
		for _, it := range *items {
			if it.ID == id {
				removed = true
				continue
			}
			next = append(next, it)
		}
		if !removed {
			return errAnnouncementNotFound
		}
		*items = next
		return nil
	})
	if errors.Is(err, errAnnouncementNotFound) {
		fail(c, http.StatusNotFound, "announcement not found")
		return
	}
	if err != nil {
		s.Log().Error("delete announcement", "id", id, "err", err)
		fail(c, http.StatusInternalServerError, "delete announcement failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

// ── Admin Docs API ──────────────────────────

func (s *Server) v1AdminListDocs(c *gin.Context) {
	tree, err := v1compat.ListDocTree(c.Request.Context(), s.db, "", false)
	if err != nil {
		fail(c, http.StatusInternalServerError, "list docs failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"tree": tree})
}

func (s *Server) v1AdminGetDoc(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	doc, err := v1compat.GetDocDetail(c.Request.Context(), s.db, id, c.Query("lang"), c.Query("lang") == "", false)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusNotFound, "document not found")
			return
		}
		fail(c, http.StatusInternalServerError, "get doc failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"doc": doc})
}

func (s *Server) v1AdminCreateDoc(c *gin.Context) {
	var req v1compat.DocMutationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	doc, err := v1compat.CreateDoc(c.Request.Context(), s.db, req)
	if errors.Is(err, v1compat.ErrDocParentNotDir) || errors.Is(err, v1compat.ErrDocCycle) {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "create doc failed")
		return
	}
	s.writeAudit(c, "doc_create", strconv.FormatUint(doc.ID, 10), "created doc "+doc.Title)
	c.JSON(http.StatusCreated, gin.H{"doc": doc})
}

func (s *Server) v1AdminUpdateDoc(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var req v1compat.DocMutationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	doc, err := v1compat.UpdateDoc(c.Request.Context(), s.db, id, req)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "document not found")
		return
	}
	if errors.Is(err, v1compat.ErrDocParentNotDir) || errors.Is(err, v1compat.ErrDocCycle) {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "update doc failed")
		return
	}
	s.writeAudit(c, "doc_update", strconv.FormatUint(id, 10), "updated doc "+doc.Title)
	c.JSON(http.StatusOK, gin.H{"doc": doc})
}

func (s *Server) v1AdminDeleteDoc(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	err := v1compat.DeleteDoc(c.Request.Context(), s.db, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "document not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete doc failed")
		return
	}
	s.writeAudit(c, "doc_delete", strconv.FormatUint(id, 10), "deleted doc")
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

func (s *Server) v1AdminSetDocExpanded(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		DefaultExpanded int8 `json:"default_expanded"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	err := v1compat.SetDocDefaultExpanded(c.Request.Context(), s.db, id, req.DefaultExpanded != 0)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusBadRequest, "directory not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "update default expanded failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "default_expanded": req.DefaultExpanded != 0})
}

func (s *Server) v1AdminImportDefaultDocs(c *gin.Context) {
	if err := v1compat.EnsurePresetDocs(c.Request.Context(), s.db, true); err != nil {
		fail(c, http.StatusInternalServerError, "import default docs failed")
		return
	}
	s.writeAudit(c, "doc_import_default", "all", "restored preset docs")
	c.JSON(http.StatusOK, gin.H{"message": "已重置系统预设文档"})
}

func (s *Server) v1AdminClearAllDocs(c *gin.Context) {
	if err := v1compat.ClearAllDocs(c.Request.Context(), s.db); err != nil {
		fail(c, http.StatusInternalServerError, "clear docs failed")
		return
	}
	s.writeAudit(c, "doc_clear_all", "all", "cleared all docs")
	c.JSON(http.StatusOK, gin.H{"message": "cleared"})
}

func (s *Server) v1AdminTranslateDoc(c *gin.Context) {
	var req struct {
		Text   string `json:"text"`
		Title  string `json:"title"`
		ToLang string `json:"to_lang"`
		Target string `json:"target_lang"`
		Model  string `json:"model"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid translate request")
		return
	}
	sourceText := cmp.Or(strings.TrimSpace(req.Text), strings.TrimSpace(req.Title))
	if sourceText == "" {
		fail(c, http.StatusBadRequest, "text is required")
		return
	}
	toLang := cmp.Or(strings.TrimSpace(req.ToLang), strings.TrimSpace(req.Target), "en")
	ctx := c.Request.Context()

	var channels []relay.Channel
	_ = s.readOnly().WithContext(ctx).Where("status = 1 AND owner_org_id = 0").Order("priority DESC, id DESC").Find(&channels).Error
	var chosenCh *relay.Channel
	var chosenModel, cred string
	for i := range channels {
		ch := &channels[i]
		if ch.BaseURL == "" {
			continue
		}
		plain := s.decryptConfigSecret(ch.CredentialEnc)
		if !usableChannelKey(plain) {
			continue
		}
		if req.Model != "" && ch.ServesModel(req.Model) {
			chosenCh = ch
			chosenModel = ch.UpstreamModel(req.Model)
			cred = plain
			break
		}
		if chosenCh == nil {
			for m := range strings.SplitSeq(ch.Models, ",") {
				if trimmed := strings.TrimSpace(m); trimmed != "" {
					chosenCh = ch
					chosenModel = ch.UpstreamModel(trimmed)
					cred = plain
					break
				}
			}
		}
	}
	if chosenCh == nil {
		fail(c, http.StatusBadRequest, "请先配置至少一个可用的上游对话渠道与模型后再使用 AI 翻译")
		return
	}

	targetURL := strings.TrimRight(chosenCh.BaseURL, "/") + "/v1/chat/completions"
	if strings.HasSuffix(strings.TrimRight(chosenCh.BaseURL, "/"), "/v1") {
		targetURL = strings.TrimRight(chosenCh.BaseURL, "/") + "/chat/completions"
	}
	bodyMap := map[string]any{
		"model": chosenModel,
		"messages": []map[string]string{
			{"role": "system", "content": "Translate the provided Markdown documentation cleanly into target language " + toLang + ". Preserve Markdown formatting, code blocks, URLs, and {{baseUrl}} variables verbatim. Output only the translation."},
			{"role": "user", "content": sourceText},
		},
		"temperature": 0.2,
	}
	b, _ := json.Marshal(bodyMap)
	upCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	upReq, err := http.NewRequestWithContext(upCtx, http.MethodPost, targetURL, bytes.NewReader(b))
	if err != nil {
		s.Log().Warn("build translate doc upstream request", "err", err)
		fail(c, http.StatusInternalServerError, "AI 翻译请求构建失败")
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Authorization", "Bearer "+cred)
	resp, err := s.upstreamHTTPClient().Do(upReq)
	if err != nil {
		s.Log().Warn("translate doc upstream failed", "err", err)
		fail(c, http.StatusBadGateway, "AI 翻译上游请求失败")
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail(c, http.StatusBadGateway, fmt.Sprintf("AI 翻译上游返回 HTTP %d", resp.StatusCode))
		return
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Choices) == 0 {
		fail(c, http.StatusBadGateway, "AI 翻译响应解析失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"translated": strings.TrimSpace(parsed.Choices[0].Message.Content)})
}
