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
	"math"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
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

type pg2026Catalog struct {
	settings      pg2026Settings
	bindings      []pricing.ModelRuleBinding
	typeNames     map[uint64]string
	providerNames map[uint64]string
	schemes       []playground.Scheme
	overrides     map[string]playground.ModelOverride
}

func (s *Server) pg2026LoadCatalog(c *gin.Context) (*pg2026Catalog, error) {
	// Read listing, mappings and settings from the same primary as routing.
	db := s.db.WithContext(c.Request.Context())
	settings, err := pg2026ReadSettings(
		db,
		pg2026KeySchemes,
		pg2026KeyModelOverrides,
		pg2026KeyPromptOptimize,
		pg2026KeyNavModules,
		pg2026KeyErrorMappings,
		pg2026KeyDefaultQuotaMB,
	)
	if err != nil {
		return nil, err
	}
	catalog := &pg2026Catalog{
		settings:      settings,
		bindings:      make([]pricing.ModelRuleBinding, 0),
		typeNames:     make(map[uint64]string),
		providerNames: make(map[uint64]string),
		schemes:       settings.schemes(),
		overrides:     settings.overrides(),
	}
	if err := db.Where("is_listed = 1 AND is_active = 1").
		Order("sort_order DESC, uid ASC, model ASC").
		Find(&catalog.bindings).Error; err != nil {
		return nil, err
	}
	classes := make([]ModelClassificationRow, 0)
	if err := db.Select("id", "kind", "name").Find(&classes).Error; err != nil {
		return nil, err
	}
	for _, row := range classes {
		switch row.Kind {
		case "type":
			catalog.typeNames[row.ID] = row.Name
		case "provider":
			catalog.providerNames[row.ID] = row.Name
		}
	}
	return catalog, nil
}

func (s *Server) pg2026VisibleModels(catalog *pg2026Catalog, promptEnabled bool) []playground.PlaygroundModelView {
	models := make([]playground.PlaygroundModelView, 0, len(catalog.bindings))
	for _, b := range catalog.bindings {
		ov := s.pg2026LookupModelOverride(catalog.overrides, b)
		mv, ok := playground.BuildModelViewWithOverride(
			b,
			catalog.typeNames[b.TypeID],
			catalog.providerNames[b.ProviderID],
			catalog.schemes,
			ov,
			promptEnabled,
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
			return cmp.Compare(b.SortOrder, a.SortOrder)
		}
		return strings.Compare(a.Name, b.Name)
	})

	return models
}

func pg2026PromptModel(models []playground.PlaygroundModelView, target string) string {
	target = strings.TrimSpace(target)
	for _, model := range models {
		if model.SchemeType != "chat" || model.Endpoint != "/v1/chat/completions" {
			continue
		}
		if target == "" || target == model.ModelID || target == model.Mid {
			return model.ModelID
		}
	}
	return ""
}

func (s *Server) pg2026MemberModels(ctx context.Context, key *identity.APIKey, catalog *pg2026Catalog, prompt bool) ([]playground.PlaygroundModelView, error) {
	ent, err := identity.LoadEntitlements(s.db.WithContext(ctx), key.OrgID)
	if err != nil {
		return nil, err
	}
	models := s.pg2026VisibleModels(catalog, prompt)
	endpoints := make(map[string]string, len(models))
	for _, model := range models {
		video := model.SchemeType == "video" || model.SchemeType == "video_enhance"
		if model.SchemeType == "image" && !ent.FeatureImages || video && !ent.FeatureVideo {
			continue
		}
		endpoints[model.ModelID] = model.Endpoint
	}
	available, err := s.relay.StudioCatalog(ctx, key, endpoints)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(models, func(model playground.PlaygroundModelView) bool {
		_, ok := available[model.ModelID]
		return !ok
	}), nil
}

func (s *Server) v1PG2026PublicConfig(c *gin.Context) {
	catalog, err := s.pg2026LoadCatalog(c)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load models")
		return
	}
	cfg := catalog.settings.promptConfig()
	// Assets and saved work remain accessible even when generation is disabled.
	models := []playground.PlaygroundModelView{}
	unavailable := s.relay == nil && len(catalog.bindings) > 0
	if s.relay != nil && len(catalog.bindings) > 0 {
		claims := mustClaims(c)
		ctx := c.Request.Context()
		key, err := identity.PlaygroundCatalogScope(ctx, s.db, claims.OrgID, claims.UserID, s.now().UTC())
		if err == nil && key.AllowsIP(c.ClientIP()) {
			ctx, err = s.relay.PinStudioRoute(ctx)
			if err == nil {
				models, err = s.pg2026MemberModels(ctx, key, catalog, cfg.Enabled)
			}
		}
		if err != nil {
			models = []playground.PlaygroundModelView{}
			if !errors.Is(err, identity.ErrKeyRevoked) && !errors.Is(err, identity.ErrNotActiveMember) {
				unavailable = true
				s.Log().Warn("studio catalog unavailable", "org_id", claims.OrgID, "err", err)
			}
		}
	}
	promptEnabled := cfg.Enabled && pg2026PromptModel(models, cfg.ModelID) != ""
	if !promptEnabled {
		for i := range models {
			models[i].PromptOptimize = &promptEnabled
		}
	}
	navModules := catalog.settings.navModules()
	_, storageOK := s.loadSystemObjectStore()
	c.JSON(http.StatusOK, gin.H{
		"models":                  models,
		"catalog_unavailable":     unavailable,
		"schemes":                 catalog.schemes,
		"user_nav_modules":        navModules,
		"prompt_presets":          playground.DefaultPromptPresets(),
		"storage_configured":      storageOK,
		"prompt_optimize_enabled": promptEnabled,
		"error_mappings":          catalog.settings.errorMappings(),
		"default_quota_mb":        catalog.settings.quotaMB(),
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

func pg2026CheckQuota(
	ctx context.Context,
	db *gorm.DB,
	orgID, userID uint64,
	delta int64,
) (playground.StorageStats, bool, error) {
	settings, err := pg2026ReadSettings(db.WithContext(ctx), pg2026KeyDefaultQuotaMB)
	if err != nil {
		return playground.StorageStats{}, false, err
	}
	return playground.CheckQuotaWithDefault(
		ctx,
		db,
		orgID,
		userID,
		settings.quotaMB()<<20,
		delta,
	)
}

func (s *Server) v1PG2026StorageStats(c *gin.Context) {
	claims := mustClaims(c)
	_, storageOK := s.loadSystemObjectStore()
	stats, _, err := pg2026CheckQuota(c.Request.Context(), s.db, claims.OrgID, claims.UserID, 0)
	stats.StorageConfigured = storageOK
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

	if raw := strings.TrimSpace(c.Query("asset_id")); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 63)
		if err != nil || id == 0 {
			fail(c, http.StatusBadRequest, "invalid asset_id")
			return
		}
		q = q.Where("id = ?", id)
	}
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
	switch status := strings.ToLower(strings.TrimSpace(c.Query("status"))); status {
	case "", "all":
	case "pending", "done", "error":
		q = q.Where("status = ?", status)
	default:
		fail(c, http.StatusBadRequest, "invalid asset status")
		return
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

	out, err := s.pg2026AssetViews(c, rows)
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load asset albums")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"data":     out,
		"total":    total,
		"page":     page,
		"per_page": perPage,
	})
}

// Load memberships in one read for both the library and linked workflow assets.
func (s *Server) pg2026AssetViews(c *gin.Context, rows []playground.Asset) ([]playground.AssetView, error) {
	out := make([]playground.AssetView, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uint64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	type membership struct {
		AssetID uint64
		AlbumID uint64
		Kind    string
	}
	claims := mustClaims(c)
	links := make([]membership, 0)
	err := s.readOnly().WithContext(c.Request.Context()).
		Table("playground_2026_album_items AS i").
		Select("i.asset_id, i.album_id, a.kind").
		Joins("JOIN playground_2026_albums AS a ON a.id = i.album_id AND a.user_id = i.user_id").
		Where("a.org_id = ? AND i.user_id = ?", claims.OrgID, claims.UserID).
		Where("i.asset_id IN ?", ids).
		Order("i.album_id").
		Scan(&links).Error
	if err != nil {
		return nil, err
	}
	albumIDs := make(map[uint64][]uint64, len(rows))
	favorites := make(map[uint64]bool)
	for _, link := range links {
		albumIDs[link.AssetID] = append(albumIDs[link.AssetID], link.AlbumID)
		if link.Kind == "favorites" {
			favorites[link.AssetID] = true
		}
	}
	store, _ := s.loadSystemObjectStore()
	for _, row := range rows {
		s.pg2026SignAsset(store, &row)
		aids := albumIDs[row.ID]
		if aids == nil {
			aids = []uint64{}
		}
		out = append(out, playground.AssetView{Asset: row, AlbumIDs: aids, IsFavorite: favorites[row.ID]})
	}
	return out, nil
}

func pg2026ParamValues(value any) string {
	if raw, ok := value.(string); ok {
		if strings.TrimSpace(raw) == "" {
			return "{}"
		}
		return raw
	}
	if value != nil {
		if data, err := json.Marshal(value); err == nil {
			return string(data)
		}
	}
	return "{}"
}

var (
	errPG2026Quota  = errors.New("asset exceeds storage quota")
	errPG2026Stored = errors.New("asset already persisted")
)

// Reserve the final byte delta and write metadata together. Two uploads may
// both pass the initial size check, so serialize this short write per member.
// Downloads, uploads, signing and object cleanup stay outside the transaction.
func (s *Server) pg2026WriteAsset(ctx context.Context, row *playground.Asset, patch map[string]any) error {
	db := s.db.WithContext(ctx)
	if row.ID == 0 && row.FileSize == 0 && row.ObjectKey == "" {
		return db.Create(row).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var member identity.OrgMember
		if err := tx.Clauses(lock).Select("id").
			Where("org_id = ? AND user_id = ?", row.OrgID, row.UserID).Take(&member).Error; err != nil {
			return err
		}
		delta := row.FileSize
		owned := tx.Where("org_id = ? AND user_id = ? AND is_deleted = 0", row.OrgID, row.UserID)
		switch {
		case row.ID != 0:
			if err := owned.Clauses(lock).Take(row, row.ID).Error; err != nil {
				return err
			}
			// Never replace the canonical stored URL with a temporary signed link.
			if row.ObjectKey != "" {
				if _, saving := patch["object_key"]; saving {
					return errPG2026Stored
				}
				delete(patch, "file_size")
				delete(patch, "file_url")
			}
			delta = 0
			if size, ok := patch["file_size"].(int64); ok {
				delta = size - row.FileSize
			}
		case row.ObjectKey != "":
			var existing playground.Asset
			err := owned.Where("object_key = ?", row.ObjectKey).Take(&existing).Error
			if err == nil {
				*row = existing
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		if delta > 0 {
			_, fits, err := pg2026CheckQuota(ctx, tx, row.OrgID, row.UserID, delta)
			if err != nil {
				return err
			}
			if !fits {
				return errPG2026Quota
			}
		}
		if row.ID == 0 {
			return tx.Create(row).Error
		}
		return tx.Model(row).Clauses(clause.Returning{}).Updates(patch).Error
	})
}

// A lost COMMIT reply is not proof that the row was rolled back. Only known
// pre-write rejections allow cleanup. For ambiguous outcomes use the primary
// and retain the object if visibility is not yet conclusive.
func (s *Server) pg2026CommitObject(ctx context.Context, store *objectstore.ObjectStore, row *playground.Asset, patch map[string]any, key string) error {
	err := s.pg2026WriteAsset(ctx, row, patch)
	if err == nil {
		return nil
	}
	if errors.Is(err, errPG2026Stored) || errors.Is(err, errPG2026Quota) || errors.Is(err, gorm.ErrRecordNotFound) {
		if store != nil {
			s.pg2026RemoveUnreferenced(ctx, store, key)
		}
		return err
	}
	probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	var committed playground.Asset
	if check := s.db.WithContext(probe).Where("org_id=? AND user_id=? AND object_key=? AND is_deleted=0", row.OrgID, row.UserID, key).Take(&committed).Error; check == nil {
		*row = committed
		return nil
	}
	s.Log().Warn("studio object retained pending asset reconciliation", "org_id", row.OrgID, "asset_id", row.ID)
	return err
}

func (s *Server) pg2026RemoveUnreferenced(ctx context.Context, store *objectstore.ObjectStore, key string) {
	var refs int64
	err := s.db.WithContext(ctx).Model(&playground.Asset{}).
		Where("object_key = ? AND is_deleted = 0", key).Count(&refs).Error
	if err == nil && refs == 0 {
		_ = store.DeleteFile(ctx, key)
	}
}

func pg2026AssetWriteError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errPG2026Quota):
		fail(c, http.StatusRequestEntityTooLarge, "存储空间配额不足")
	case errors.Is(err, gorm.ErrRecordNotFound):
		fail(c, http.StatusNotFound, "asset not found")
	default:
		fail(c, http.StatusInternalServerError, "failed to save asset record")
	}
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
	if err := c.ShouldBindJSON(&req); err != nil || req.FileSize < 0 || strings.TrimSpace(req.ObjectKey) != "" {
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
	now := s.now().UTC()
	row := playground.Asset{
		OrgID:           claims.OrgID,
		UserID:          claims.UserID,
		UID:             s.pg2026CallerUID(c.Request.Context(), claims.UserID),
		SourceType:      src,
		MediaType:       media,
		Status:          status,
		FileName:        strings.TrimSpace(req.FileName),
		FileSize:        req.FileSize,
		FileURL:         strings.TrimSpace(req.FileURL),
		ThumbnailURL:    strings.TrimSpace(req.ThumbnailURL),
		Prompt:          req.Prompt,
		ModelMid:        strings.TrimSpace(req.ModelMid),
		ModelName:       strings.TrimSpace(req.ModelName),
		ParamValues:     pg2026ParamValues(req.ParamValues),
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
	if err := s.pg2026WriteAsset(c.Request.Context(), &row, nil); err != nil {
		pg2026AssetWriteError(c, err)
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
	existing := playground.Asset{ID: id, OrgID: claims.OrgID, UserID: claims.UserID}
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
	if status, ok := body["status"].(string); ok {
		switch status {
		case "done", "error", "pending":
			updates["status"] = status
		default:
			fail(c, http.StatusBadRequest, "invalid asset status")
			return
		}
	}
	if source, ok := body["source_type"].(string); ok {
		if source != "work" && source != "upload" {
			fail(c, http.StatusBadRequest, "invalid asset source")
			return
		}
		updates["source_type"] = source
	}
	if params, ok := body["param_values"]; ok {
		updates["param_values"] = pg2026ParamValues(params)
	}
	copyStr("prompt")
	copyStr("model_mid")
	copyStr("model_name")
	copyStr("file_name")
	copyStr("file_url")
	copyStr("thumbnail_url")
	copyStr("upstream_task_id")
	copyStr("sys_log_id")
	copyStr("error_message")
	copyStr("aspect_ratio")
	copyStr("resolution")
	if v, ok := body["file_size"].(float64); ok {
		if v < 0 || v >= math.MaxInt64 || math.Trunc(v) != v {
			fail(c, http.StatusBadRequest, "invalid file_size")
			return
		}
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
	if err := s.pg2026WriteAsset(c.Request.Context(), &existing, updates); err != nil {
		pg2026AssetWriteError(c, err)
		return
	}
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
		stats, fits, err := pg2026CheckQuota(ctx, s.db, claims.OrgID, claims.UserID, req.FileSize)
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
	name, prefixOK := strings.CutPrefix(req.ObjectKey, expectedPrefix)
	if !prefixOK || name == "" || path.Base(name) != name || name == "." || name == ".." {
		fail(c, http.StatusForbidden, "object key does not belong to current user")
		return
	}
	if req.FileSize <= 0 {
		fail(c, http.StatusBadRequest, "invalid file_size")
		return
	}
	size, err := store.FileSize(ctx, req.ObjectKey)
	switch {
	case errors.Is(err, objectstore.ErrObjectNotFound):
		fail(c, http.StatusNotFound, "uploaded object not found")
		return
	case err != nil:
		fail(c, http.StatusBadGateway, "failed to verify uploaded object")
		return
	case size != req.FileSize:
		fail(c, http.StatusConflict, "uploaded object size does not match")
		return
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
		FileSize:        req.FileSize,
		FileURL:         store.FileURL(req.ObjectKey),
		ObjectKey:       req.ObjectKey,
		Width:           max(0, req.Width),
		Height:          max(0, req.Height),
		DurationSeconds: max(0, req.DurationSeconds),
		FileHash:        strings.TrimSpace(req.FileHash),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.pg2026CommitObject(ctx, nil, &row, nil, req.ObjectKey); err != nil {
		pg2026AssetWriteError(c, err)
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
	if _, fits, err := pg2026CheckQuota(ctx, s.db, claims.OrgID, claims.UserID, fh.Size); err != nil {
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
	if err := s.pg2026CommitObject(ctx, store, &row, nil, key); err != nil {
		pg2026AssetWriteError(c, err)
		return
	}
	s.pg2026SignAsset(store, &row)
	c.JSON(http.StatusCreated, playground.AssetView{Asset: row, AlbumIDs: []uint64{}})
}

func pg2026ReadRemoteAsset(c *gin.Context, srcURL string) ([]byte, string, bool) {
	client := relay.NewGuardedMediaClient(60*time.Second, false)
	defer client.CloseIdleConnections()
	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, srcURL, nil)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid source_url")
		return nil, "", false
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "ssrf blocked") {
			fail(c, http.StatusBadRequest, "source_url blocked by security policy")
			return nil, "", false
		}
		fail(c, http.StatusBadGateway, "failed to download upstream asset")
		return nil, "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail(c, http.StatusBadGateway, fmt.Sprintf("upstream returned status %d", resp.StatusCode))
		return nil, "", false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, pg2026MaxPersistBytes+1))
	if err != nil {
		fail(c, http.StatusBadGateway, "failed to read upstream asset")
		return nil, "", false
	}
	if int64(len(data)) > pg2026MaxPersistBytes {
		fail(c, http.StatusRequestEntityTooLarge, "upstream asset exceeds persist limit")
		return nil, "", false
	}
	if len(data) == 0 {
		fail(c, http.StatusBadGateway, "empty upstream asset")
		return nil, "", false
	}
	return data, resp.Header.Get("Content-Type"), true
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
	remote := strings.HasPrefix(srcURL, "http://") || strings.HasPrefix(srcURL, "https://")
	if !remote && !pg2026ContentPath.MatchString(srcURL) {
		fail(c, http.StatusBadRequest, "invalid source_url")
		return
	}
	row := playground.Asset{ID: req.AssetID, OrgID: claims.OrgID, UserID: claims.UserID}
	if row.ID != 0 {
		err := s.db.WithContext(ctx).Where("org_id=? AND user_id=? AND is_deleted=0", claims.OrgID, claims.UserID).
			First(&row, row.ID).Error
		if err != nil {
			pg2026AssetWriteError(c, err)
			return
		}
	}
	store, ok := s.loadSystemObjectStore()
	if !ok {
		c.JSON(http.StatusOK, gin.H{"persisted": false, "file_url": srcURL, "reason": "storage_not_configured"})
		return
	}
	respond := func() {
		s.pg2026SignAsset(store, &row)
		c.JSON(http.StatusOK, gin.H{
			"persisted": true, "asset_id": row.ID, "file_url": row.FileURL,
			"object_key": row.ObjectKey, "file_size": row.FileSize,
		})
	}
	if row.ObjectKey != "" {
		respond()
		return
	}

	read := pg2026ReadRemoteAsset
	if !remote {
		read = s.pg2026ReadTaskContent
	}
	data, ct, ok := read(c, srcURL)
	if !ok {
		return
	}
	addedBytes := int64(len(data)) - row.FileSize
	if _, fits, err := pg2026CheckQuota(ctx, s.db, claims.OrgID, claims.UserID, addedBytes); err != nil {
		fail(c, http.StatusInternalServerError, "failed to check storage quota")
		return
	} else if !fits {
		c.JSON(http.StatusOK, gin.H{"persisted": false, "file_url": srcURL, "reason": "quota_exceeded"})
		return
	}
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
	now := s.now().UTC()
	var patch map[string]any
	if row.ID == 0 {
		row.UID, row.SourceType, row.MediaType, row.Status = uid, "work", media, "done"
		row.FileName = cmp.Or(strings.TrimSpace(req.FileName), path.Base(key))
		row.FileURL, row.ObjectKey, row.FileSize = urlStr, key, int64(len(data))
		row.CreatedAt, row.UpdatedAt = now, now
	} else {
		patch = map[string]any{
			"file_url": urlStr, "object_key": key, "file_size": int64(len(data)),
			"status": "done", "updated_at": now,
		}
	}
	if err := s.pg2026CommitObject(ctx, store, &row, patch, key); err != nil {
		switch {
		case errors.Is(err, errPG2026Stored):
			respond()
		case errors.Is(err, errPG2026Quota):
			c.JSON(http.StatusOK, gin.H{"persisted": false, "file_url": srcURL, "reason": "quota_exceeded"})
		default:
			pg2026AssetWriteError(c, err)
		}
		return
	}
	respond()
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
				s.pg2026RemoveUnreferenced(ctx, store, key)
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
	validIDs := make([]uint64, 0, len(req.AssetIDs))
	if err := s.db.WithContext(ctx).Model(&playground.Asset{}).
		Where("org_id = ? AND user_id = ? AND is_deleted = 0", claims.OrgID, claims.UserID).
		Where("id IN ?", req.AssetIDs).
		Pluck("id", &validIDs).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to validate album assets")
		return
	}
	if len(validIDs) == 0 {
		c.JSON(http.StatusOK, gin.H{"added": 0})
		return
	}
	now := s.now().UTC()
	items := make([]playground.AlbumItem, 0, len(validIDs))
	for _, aid := range validIDs {
		items = append(items, playground.AlbumItem{
			AlbumID: albumID, AssetID: aid, UserID: claims.UserID, CreatedAt: now,
		})
	}
	res := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&items, 100)
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "failed to add album assets")
		return
	}
	c.JSON(http.StatusOK, gin.H{"added": res.RowsAffected})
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
	if err := s.db.WithContext(c.Request.Context()).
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
	// The next turn may be sent immediately after saving the previous one.
	rdb := s.db.WithContext(ctx)
	var conv playground.Conversation
	if err := rdb.Where("id = ? AND org_id = ? AND user_id = ?", convID, claims.OrgID, claims.UserID).
		First(&conv).Error; err != nil {
		fail(c, http.StatusNotFound, "conversation not found")
		return
	}
	var msgs []playground.ConversationMessage
	if err := rdb.Where("conversation_id = ? AND user_id = ?", conv.ID, claims.UserID).
		Order("created_at ASC, id ASC").
		Find(&msgs).Error; err != nil {
		fail(c, http.StatusInternalServerError, "failed to load conversation messages")
		return
	}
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
		// Asset-backed images are signed on demand, never store their expiring URLs.
		items, _ := req.Parts.([]any)
		for _, item := range items {
			part, _ := item.(map[string]any)
			if part["type"] == "image" && part["asset_id"] != nil {
				delete(part, "url")
			}
		}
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
