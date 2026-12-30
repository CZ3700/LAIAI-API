package server

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/playground"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	pg2026KeySchemes              = "pg2026_schemes_json"
	pg2026KeyModelOverrides       = "pg2026_model_overrides"
	pg2026KeyNavModules           = "pg2026_user_nav_modules"
	pg2026KeyPromptOptimize       = "pg2026_prompt_optimize_config"
	pg2026KeyErrorMappings        = "pg2026_error_mappings"
	pg2026KeyDefaultQuotaMB       = "pg2026_default_quota_mb"
	pg2026MaxQuotaMB        int64 = math.MaxInt64 >> 20
)

type pg2026Settings map[string]string

// Read the studio settings as a single primary snapshot. A process-local
// cache invalidation cannot reach a sibling API instance after an admin save.
func pg2026ReadSettings(db *gorm.DB, names ...string) (pg2026Settings, error) {
	rows := make([]Setting, 0, len(names))
	if err := db.Where("name IN ?", names).Find(&rows).Error; err != nil {
		return nil, err
	}
	cfg := make(pg2026Settings, len(rows))
	for _, row := range rows {
		cfg[row.Name] = strings.TrimSpace(row.Value)
	}
	return cfg, nil
}

func (settings pg2026Settings) schemes() []playground.Scheme {
	raw := settings[pg2026KeySchemes]
	if raw != "" {
		var list []playground.Scheme
		if json.Unmarshal([]byte(raw), &list) == nil && list != nil {
			return list
		}
	}
	return playground.OfficialSchemes17()
}

func (settings pg2026Settings) overrides() map[string]playground.ModelOverride {
	out := map[string]playground.ModelOverride{}
	if raw := settings[pg2026KeyModelOverrides]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
		if out == nil {
			out = map[string]playground.ModelOverride{}
		}
	}
	return out
}

func (settings pg2026Settings) navModules() []playground.UserNavModule {
	if raw := settings[pg2026KeyNavModules]; raw != "" {
		var custom []playground.UserNavModule
		if json.Unmarshal([]byte(raw), &custom) == nil && len(custom) > 0 {
			return custom
		}
	}
	return playground.DefaultUserNavModules()
}

func (settings pg2026Settings) promptConfig() playground.PromptOptimizeConfig {
	cfg := playground.DefaultPromptOptimizeConfig()
	if raw := settings[pg2026KeyPromptOptimize]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
		if strings.TrimSpace(cfg.SystemPrompt) == "" {
			cfg.SystemPrompt = playground.DefaultPromptOptimizeConfig().SystemPrompt
		}
	}
	return cfg
}

func (settings pg2026Settings) errorMappings() []playground.ErrorMapping {
	if raw := settings[pg2026KeyErrorMappings]; raw != "" {
		var list []playground.ErrorMapping
		if json.Unmarshal([]byte(raw), &list) == nil && list != nil {
			return list
		}
	}
	return playground.DefaultErrorMappings()
}

func (settings pg2026Settings) quotaMB() int64 {
	raw := settings[pg2026KeyDefaultQuotaMB]
	if raw == "" {
		return playground.DefaultQuotaBytes >> 20
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || n > pg2026MaxQuotaMB {
		return playground.DefaultQuotaBytes >> 20
	}
	return n
}

func (s *Server) pg2026SaveSettings(c *gin.Context, rows []Setting) error {
	err := s.db.WithContext(c.Request.Context()).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "name"}},
			DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).
		Create(&rows).Error
	if err != nil {
		return err
	}
	s.invalidateSettingsCache()
	return nil
}

func (s *Server) pg2026LookupModelOverride(overrides map[string]playground.ModelOverride, b pricing.ModelRuleBinding) *playground.ModelOverride {
	if mid := strings.TrimSpace(b.Mid); mid != "" {
		if ov, ok := overrides[mid]; ok {
			cp := ov
			return &cp
		}
	}
	if ov, ok := overrides[b.Model]; ok {
		cp := ov
		return &cp
	}
	return nil
}

// ── User-facing M2 Endpoints: Skills & Prompt Optimize ──────────

func (s *Server) v1PG2026ListSkillCategories(c *gin.Context) {
	var rows []playground.SkillCategory
	if err := s.readOnly().WithContext(c.Request.Context()).
		Order("sort_order ASC, id ASC").
		Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to load skill categories")
		return
	}
	if rows == nil {
		rows = []playground.SkillCategory{}
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (s *Server) v1PG2026ListSkills(c *gin.Context) {
	claims := mustClaims(c)
	source := strings.ToLower(strings.TrimSpace(c.Query("source")))
	cat := strings.ToLower(strings.TrimSpace(c.Query("category")))
	kw := strings.ToLower(strings.TrimSpace(c.Query("q")))

	q := s.readOnly().WithContext(c.Request.Context()).Model(&playground.Skill{})
	switch source {
	case "official":
		q = q.Where("user_id IS NULL AND enabled = 1")
	case "user":
		q = q.Where("user_id = ?", claims.UserID)
	default:
		q = q.Where("(user_id IS NULL AND enabled = 1) OR user_id = ?", claims.UserID)
	}
	if kw != "" {
		pat := "%" + escapeSQLLike(kw) + "%"
		q = q.Where(`LOWER(name) LIKE ? ESCAPE '\' OR LOWER(description) LIKE ? ESCAPE '\' OR LOWER(slug) LIKE ? ESCAPE '\'`, pat, pat, pat)
	}

	var rows []playground.Skill
	if err := q.Order("CASE WHEN user_id IS NULL THEN 0 ELSE 1 END ASC, updated_at DESC").Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to list skills")
		return
	}
	out := make([]playground.Skill, 0, len(rows))
	for _, r := range rows {
		if cat != "" && cat != "all" {
			var applies []string
			_ = json.Unmarshal([]byte(r.AppliesTo), &applies)
			matched := false
			for _, a := range applies {
				if strings.EqualFold(strings.TrimSpace(a), cat) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, r)
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (s *Server) v1PG2026CreateSkill(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		Name         string   `json:"name"`
		Slug         string   `json:"slug"`
		Description  string   `json:"description"`
		BodyMD       string   `json:"body_md"`
		AppliesTo    []string `json:"applies_to"`
		TriggerWords []string `json:"trigger_words"`
		Enabled      *int8    `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid skill payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	bodyMD := strings.TrimSpace(req.BodyMD)
	if name == "" || bodyMD == "" {
		fail(c, http.StatusBadRequest, "技能名称与指令内容不能为空")
		return
	}
	applies := req.AppliesTo
	if len(applies) == 0 {
		applies = []string{"chat"}
	}
	triggers := req.TriggerWords
	if triggers == nil {
		triggers = []string{}
	}
	appliesJSON, _ := json.Marshal(applies)
	triggersJSON, _ := json.Marshal(triggers)
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = pg2026NewID("u-")
	}
	enabled := int8(1)
	if req.Enabled != nil && *req.Enabled == 0 {
		enabled = 0
	}
	uid := claims.UserID
	now := s.now().UTC()
	sk := playground.Skill{
		ID:           pg2026NewID("skill_"),
		UserID:       &uid,
		Slug:         slug,
		Name:         name,
		Description:  strings.TrimSpace(req.Description),
		BodyMD:       bodyMD,
		AppliesTo:    string(appliesJSON),
		TriggerWords: string(triggersJSON),
		Source:       "user",
		Enabled:      enabled,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.db.WithContext(c.Request.Context()).Create(&sk).Error; err != nil {
		fail(c, http.StatusBadRequest, "技能创建失败（可能存在重复标识）")
		return
	}
	c.JSON(http.StatusCreated, sk)
}

func (s *Server) v1PG2026PatchSkill(c *gin.Context) {
	claims := mustClaims(c)
	id := strings.TrimSpace(c.Param("id"))
	var sk playground.Skill
	if err := s.db.WithContext(c.Request.Context()).Where("id = ?", id).First(&sk).Error; err != nil {
		fail(c, http.StatusNotFound, "skill not found")
		return
	}
	if sk.UserID == nil {
		fail(c, http.StatusForbidden, "官方内置技能不可修改")
		return
	}
	if *sk.UserID != claims.UserID {
		fail(c, http.StatusNotFound, "skill not found")
		return
	}
	var req struct {
		Name         *string  `json:"name"`
		Description  *string  `json:"description"`
		BodyMD       *string  `json:"body_md"`
		AppliesTo    []string `json:"applies_to"`
		TriggerWords []string `json:"trigger_words"`
		Enabled      *int8    `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid skill patch")
		return
	}
	updates := map[string]any{"updated_at": s.now().UTC()}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		updates["name"] = strings.TrimSpace(*req.Name)
	}
	if req.Description != nil {
		updates["description"] = strings.TrimSpace(*req.Description)
	}
	if req.BodyMD != nil && strings.TrimSpace(*req.BodyMD) != "" {
		updates["body_md"] = strings.TrimSpace(*req.BodyMD)
	}
	if req.AppliesTo != nil {
		b, _ := json.Marshal(req.AppliesTo)
		updates["applies_to"] = string(b)
	}
	if req.TriggerWords != nil {
		b, _ := json.Marshal(req.TriggerWords)
		updates["trigger_words"] = string(b)
	}
	if req.Enabled != nil {
		v := int8(1)
		if *req.Enabled == 0 {
			v = 0
		}
		updates["enabled"] = v
	}
	if err := s.db.WithContext(c.Request.Context()).Model(&sk).Updates(updates).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to update skill")
		return
	}
	_ = s.db.WithContext(c.Request.Context()).First(&sk, "id = ?", sk.ID).Error
	c.JSON(http.StatusOK, sk)
}

func (s *Server) v1PG2026DeleteSkill(c *gin.Context) {
	claims := mustClaims(c)
	id := strings.TrimSpace(c.Param("id"))
	var sk playground.Skill
	if err := s.db.WithContext(c.Request.Context()).Where("id = ?", id).First(&sk).Error; err != nil {
		fail(c, http.StatusNotFound, "skill not found")
		return
	}
	if sk.UserID == nil {
		fail(c, http.StatusForbidden, "官方内置技能不可删除")
		return
	}
	if *sk.UserID != claims.UserID {
		fail(c, http.StatusNotFound, "skill not found")
		return
	}
	if err := s.db.WithContext(c.Request.Context()).Delete(&sk).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to delete skill")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (s *Server) v1PG2026PromptOptimize(c *gin.Context) {
	if s.relay == nil {
		fail(c, http.StatusServiceUnavailable, "relay service unavailable")
		return
	}
	catalog, err := s.pg2026LoadCatalog(c)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load models")
		return
	}
	cfg := catalog.settings.promptConfig()
	if !cfg.Enabled {
		fail(c, http.StatusBadRequest, "管理员已关闭提示词优化功能")
		return
	}
	var req struct {
		Prompt   string `json:"prompt"`
		Modality string `json:"modality"`
		ModelID  string `json:"model_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Prompt) == "" {
		fail(c, http.StatusBadRequest, "请先输入需要优化的提示词")
		return
	}

	key := s.pg2026ManagedKey(c)
	if key == nil {
		return
	}
	// Use the relay's priced route view for both selection and dispatch. A
	// listed text model may have no active channel in this member's group.
	ctx, err := s.relay.PinRoute(c.Request.Context())
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "model catalog unavailable")
		return
	}
	available, err := s.relay.PricedModelsForKey(ctx, key)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "model catalog unavailable")
		return
	}
	models := s.pg2026VisibleModels(catalog, cfg.Enabled)
	models = slices.DeleteFunc(models, func(model playground.PlaygroundModelView) bool {
		_, ok := available[model.ModelID]
		return !ok
	})
	target := cmp.Or(strings.TrimSpace(req.ModelID), strings.TrimSpace(cfg.ModelID))
	targetModel := pg2026PromptModel(models, target)
	if targetModel == "" {
		fail(c, http.StatusBadRequest, "未找到可用的提示词优化文本模型，请在后台 创作中心配置 中指定")
		return
	}

	sysPrompt := strings.TrimSpace(cfg.SystemPrompt)
	if sysPrompt == "" {
		var official playground.Skill
		if err := s.readOnly().WithContext(ctx).Where("slug = 'prompt-rewriter' AND user_id IS NULL").First(&official).Error; err == nil && strings.TrimSpace(official.BodyMD) != "" {
			sysPrompt = official.BodyMD
		} else {
			sysPrompt = playground.DefaultPromptOptimizeConfig().SystemPrompt
		}
	}
	modalityHint := ""
	switch strings.ToLower(strings.TrimSpace(req.Modality)) {
	case "video":
		modalityHint = "目标生成模态：视频生成（请补充运镜、动态与画面节奏）。\n"
	case "audio":
		modalityHint = "目标生成模态：音频生成（请补充音色氛围、环境细节与节奏）。\n"
	default:
		modalityHint = "目标生成模态：图片生成（请补充主体细节、光影、构图与质感）。\n"
	}

	payload, _ := json.Marshal(map[string]any{
		"model": targetModel,
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": modalityHint + "原始提示词：\n" + strings.TrimSpace(req.Prompt)},
		},
		"temperature": 0.7,
		"stream":      false,
	})

	rec := httptest.NewRecorder()
	innerCtx, _ := gin.CreateTestContext(rec)
	innerReq, err := http.NewRequestWithContext(
		identity.WithPreVerifiedAPIKey(ctx, key),
		http.MethodPost,
		"/v1/chat/completions",
		bytes.NewReader(payload),
	)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to build internal optimize request")
		return
	}
	innerReq.RemoteAddr = c.Request.RemoteAddr
	innerReq.Header.Set("Content-Type", "application/json")
	innerCtx.Request = innerReq

	s.relay.HandleChatCompletions(innerCtx)
	if rec.Code < 200 || rec.Code >= 300 {
		fail(c, rec.Code, "提示词优化失败: "+strings.TrimSpace(rec.Body.String()))
		return
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil || len(parsed.Choices) == 0 {
		fail(c, http.StatusBadGateway, "上游未返回有效优化结果")
		return
	}
	opt := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if opt == "" {
		fail(c, http.StatusBadGateway, "优化结果为空")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"optimized_prompt": opt,
		"model":            targetModel,
	})
}

// ── Admin M2 Endpoints: /api/v1/admin/playground-2026/* ─────────

func (s *Server) v1AdminPG2026GetConfig(c *gin.Context) {
	catalog, err := s.pg2026LoadCatalog(c)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load models")
		return
	}
	bindings, overrides, schemes := catalog.bindings, catalog.overrides, catalog.schemes
	typeNames, providerNames := catalog.typeNames, catalog.providerNames
	models := make([]gin.H, 0, len(bindings))
	for _, b := range bindings {
		mid := cmp.Or(strings.TrimSpace(b.Mid), b.Model)
		ov := s.pg2026LookupModelOverride(overrides, b)
		matched := playground.MatchScheme(b.Model, typeNames[b.TypeID], schemes)
		if matched.ID == "" && (ov == nil || strings.TrimSpace(ov.SchemeID) == "") {
			continue
		}
		enabled := true
		schemeID := matched.ID
		sortOrder := b.SortOrder
		isDefault := false
		if ov != nil {
			if ov.Enabled != nil {
				enabled = *ov.Enabled
			}
			if strings.TrimSpace(ov.SchemeID) != "" {
				schemeID = strings.TrimSpace(ov.SchemeID)
			}
			if ov.SortOrder != nil {
				sortOrder = *ov.SortOrder
			}
			isDefault = ov.IsDefault
		}
		models = append(models, gin.H{
			"mid":           mid,
			"model":         b.Model,
			"display_name":  cmp.Or(strings.TrimSpace(b.DisplayName), b.Model),
			"type_name":     typeNames[b.TypeID],
			"provider_name": providerNames[b.ProviderID],
			"enabled":       enabled,
			"scheme_id":     schemeID,
			"sort_order":    sortOrder,
			"is_default":    isDefault,
		})
	}

	grants, err := s.pg2026ListSpaceGrantViews(c)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load space grants")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"models":           models,
		"model_overrides":  overrides,
		"schemes":          schemes,
		"user_nav_modules": catalog.settings.navModules(),
		"prompt_optimize":  catalog.settings.promptConfig(),
		"error_mappings":   catalog.settings.errorMappings(),
		"default_quota_mb": catalog.settings.quotaMB(),
		"space_grants":     grants,
	})
}

func (s *Server) v1AdminPG2026PutConfig(c *gin.Context) {
	var req struct {
		ModelOverrides map[string]playground.ModelOverride `json:"model_overrides"`
		UserNavModules []playground.UserNavModule          `json:"user_nav_modules"`
		PromptOptimize *playground.PromptOptimizeConfig    `json:"prompt_optimize"`
		ErrorMappings  []playground.ErrorMapping           `json:"error_mappings"`
		DefaultQuotaMB *int64                              `json:"default_quota_mb"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid admin config payload")
		return
	}
	// Save all requested sections in a single statement. Omissions preserve
	// existing sections, while an empty array explicitly clears a list.
	rows := make([]Setting, 0, 5)
	if req.ModelOverrides != nil {
		b, _ := json.Marshal(req.ModelOverrides)
		rows = append(rows, Setting{Name: pg2026KeyModelOverrides, Value: string(b)})
	}
	if req.UserNavModules != nil {
		b, _ := json.Marshal(req.UserNavModules)
		rows = append(rows, Setting{Name: pg2026KeyNavModules, Value: string(b)})
	}
	if req.PromptOptimize != nil {
		b, _ := json.Marshal(req.PromptOptimize)
		rows = append(rows, Setting{Name: pg2026KeyPromptOptimize, Value: string(b)})
	}
	if req.ErrorMappings != nil {
		b, _ := json.Marshal(req.ErrorMappings)
		rows = append(rows, Setting{Name: pg2026KeyErrorMappings, Value: string(b)})
	}
	if req.DefaultQuotaMB != nil {
		if *req.DefaultQuotaMB <= 0 || *req.DefaultQuotaMB > pg2026MaxQuotaMB {
			fail(c, http.StatusBadRequest, "invalid default quota")
			return
		}
		rows = append(rows, Setting{Name: pg2026KeyDefaultQuotaMB, Value: strconv.FormatInt(*req.DefaultQuotaMB, 10)})
	}
	if len(rows) == 0 {
		fail(c, http.StatusBadRequest, "no config changes")
		return
	}
	if err := s.pg2026SaveSettings(c, rows); err != nil {
		fail(c, http.StatusInternalServerError, "failed to save config")
		return
	}
	s.writeAudit(c, "pg2026_config_update", "playground_2026", "updated playground 2026 config")
	c.JSON(http.StatusOK, gin.H{"saved": true})
}

func (s *Server) v1AdminPG2026ListSchemes(c *gin.Context) {
	settings, err := pg2026ReadSettings(s.db.WithContext(c.Request.Context()), pg2026KeySchemes)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load schemes")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": settings.schemes()})
}

// Serialize read-modify-write across API instances, including the first save.
func (s *Server) pg2026UpdateSchemes(
	c *gin.Context,
	change func([]playground.Scheme) ([]playground.Scheme, error),
) ([]playground.Scheme, error) {
	var saved []playground.Scheme
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		update := func(current *[]playground.Scheme) error {
			// Decode saved JSON into a fresh slice. Defaults on a reused backing
			// array would restore parameters that an admin explicitly removed.
			if *current == nil {
				*current = playground.OfficialSchemes17()
			}
			next, err := change(*current)
			if err != nil {
				return err
			}
			*current = next
			saved = next
			return nil
		}
		return updateSettingJSON(tx, pg2026KeySchemes, []playground.Scheme(nil), update)
	})
	if err != nil {
		return nil, err
	}
	s.invalidateSettingsCache()
	return saved, nil
}

func (s *Server) v1AdminPG2026UpsertScheme(c *gin.Context) {
	var sc playground.Scheme
	if err := c.ShouldBindJSON(&sc); err != nil {
		fail(c, http.StatusBadRequest, "invalid scheme payload")
		return
	}
	if idParam := strings.TrimSpace(c.Param("id")); idParam != "" {
		sc.ID = idParam
	}
	sc.ID = strings.TrimSpace(sc.ID)
	sc.Name = strings.TrimSpace(sc.Name)
	if sc.ID == "" || sc.Name == "" {
		fail(c, http.StatusBadRequest, "方案 ID 与名称不能为空")
		return
	}
	if sc.Params == nil {
		sc.Params = []playground.SchemeParam{}
	}
	schemes, err := s.pg2026UpdateSchemes(c, func(current []playground.Scheme) ([]playground.Scheme, error) {
		for i := range current {
			if current[i].ID == sc.ID {
				current[i] = sc
				return current, nil
			}
		}
		return append(current, sc), nil
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to save scheme")
		return
	}
	s.writeAudit(c, "pg2026_scheme_upsert", sc.ID, "upserted scheme "+sc.Name)
	c.JSON(http.StatusOK, gin.H{"scheme": sc, "data": schemes})
}

func (s *Server) v1AdminPG2026DeleteScheme(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	next, err := s.pg2026UpdateSchemes(c, func(current []playground.Scheme) ([]playground.Scheme, error) {
		for i, sc := range current {
			if sc.ID == id {
				return slices.Delete(current, i, i+1), nil
			}
		}
		return nil, gorm.ErrRecordNotFound
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "scheme not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to delete scheme")
		return
	}
	s.writeAudit(c, "pg2026_scheme_delete", id, "deleted scheme")
	c.JSON(http.StatusOK, gin.H{"deleted": true, "data": next})
}

func (s *Server) v1AdminPG2026SeedOfficialSchemes(c *gin.Context) {
	var req struct {
		Reset bool `json:"reset"`
	}
	_ = c.ShouldBindJSON(&req)
	official := playground.OfficialSchemes17()
	merged, err := s.pg2026UpdateSchemes(c, func(current []playground.Scheme) ([]playground.Scheme, error) {
		if req.Reset {
			return official, nil
		}
		seen := make(map[string]bool, len(current))
		for _, sc := range current {
			seen[sc.ID] = true
		}
		for _, sc := range official {
			if !seen[sc.ID] {
				current = append(current, sc)
			}
		}
		return current, nil
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to seed official schemes")
		return
	}
	s.writeAudit(c, "pg2026_schemes_seed", "official", "seeded official schemes")
	c.JSON(http.StatusOK, gin.H{"seeded_count": len(official), "data": merged})
}

func (s *Server) pg2026ListSpaceGrantViews(c *gin.Context) ([]gin.H, error) {
	rdb := s.db.WithContext(c.Request.Context())
	grants := make([]playground.SpaceGrant, 0)
	if err := rdb.Order("updated_at DESC").Find(&grants).Error; err != nil {
		return []gin.H{}, err
	}
	userIDs := make([]uint64, 0, len(grants))
	for _, g := range grants {
		userIDs = append(userIDs, g.UserID)
	}
	userMap := map[uint64]identity.User{}
	if len(userIDs) > 0 {
		users := make([]identity.User, 0, len(userIDs))
		if err := rdb.Select("id, uid, email, display_name").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return nil, err
		}
		for _, u := range users {
			userMap[u.ID] = u
		}
	}
	out := make([]gin.H, 0, len(grants))
	for _, g := range grants {
		u := userMap[g.UserID]
		out = append(out, gin.H{
			"id":          g.ID,
			"user_id":     g.UserID,
			"user_uid":    u.UID,
			"email":       u.Email,
			"name":        u.DisplayName,
			"quota_bytes": g.QuotaBytes,
			"quota_mb":    g.QuotaBytes / (1024 * 1024),
			"remark":      g.Remark,
			"updated_at":  g.UpdatedAt,
		})
	}
	return out, nil
}

func (s *Server) v1AdminPG2026ListSpaceGrants(c *gin.Context) {
	out, err := s.pg2026ListSpaceGrantViews(c)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load space grants")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (s *Server) v1AdminPG2026UpsertSpaceGrant(c *gin.Context) {
	var req struct {
		UserID    uint64 `json:"user_id"`
		UserQuery string `json:"user_query"` // email or uid or id
		QuotaMB   int64  `json:"quota_mb"`
		Remark    string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid space grant payload")
		return
	}
	if req.QuotaMB <= 0 || req.QuotaMB > pg2026MaxQuotaMB {
		fail(c, http.StatusBadRequest, "配额必须大于 0 MB")
		return
	}
	ctx := c.Request.Context()
	query := strings.TrimSpace(req.UserQuery)
	if req.UserID == 0 && query == "" {
		fail(c, http.StatusBadRequest, "请指定目标用户")
		return
	}
	// Both the edit form (numeric ID) and the add form (search term) need
	// an existing user. The space-grant table has no users foreign key.
	db := s.db.WithContext(ctx)
	var user identity.User
	var err error
	switch {
	case req.UserID > math.MaxInt64:
		err = gorm.ErrRecordNotFound
	case req.UserID != 0:
		err = db.Select("id").First(&user, req.UserID).Error
	default:
		err = db.Select("id").Where("LOWER(email) = ? OR uid = ?", strings.ToLower(query), query).First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if id, parseErr := strconv.ParseUint(query, 10, 63); parseErr == nil && id > 0 {
				err = db.Select("id").First(&user, id).Error
			}
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "未找到对应用户（支持邮箱 / UID / 用户ID）")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to look up space grant user")
		return
	}
	targetUserID := user.ID
	now := s.now().UTC()
	grant := playground.SpaceGrant{
		UserID:     targetUserID,
		QuotaBytes: req.QuotaMB * 1024 * 1024,
		Remark:     strings.TrimSpace(req.Remark),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"quota_bytes", "remark", "updated_at"}),
	}).Create(&grant).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to save space grant")
		return
	}
	s.writeAudit(c, "pg2026_space_grant_upsert", strconv.FormatUint(targetUserID, 10), "quota_mb="+strconv.FormatInt(req.QuotaMB, 10))
	out, err := s.pg2026ListSpaceGrantViews(c)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to reload space grants")
		return
	}
	c.JSON(http.StatusOK, gin.H{"saved": true, "data": out})
}

func (s *Server) v1AdminPG2026DeleteSpaceGrant(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("userId"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user_id")
		return
	}
	if err := s.db.WithContext(c.Request.Context()).Where("user_id = ?", uid).Delete(&playground.SpaceGrant{}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to delete space grant")
		return
	}
	s.writeAudit(c, "pg2026_space_grant_delete", strconv.FormatUint(uid, 10), "removed space grant")
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
