package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/ark"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"gorm.io/gorm"
)

var allowedArkAssetActions = map[string]bool{
	"CreateAsset":      true,
	"GetAsset":         true,
	"ListAssets":       true,
	"UpdateAsset":      true,
	"DeleteAsset":      true,
	"CreateAssetGroup": true,
	"GetAssetGroup":    true,
	"ListAssetGroups":  true,
	"UpdateAssetGroup": true,
	"DeleteAssetGroup": true,
}

func (s *Server) arkClientForNamespace(ns string) (*ark.Client, string, error) {
	cfgMap := s.loadPluginExtConfigMap(ns)
	ak := strings.TrimSpace(cfgMap["volc_access_key"])
	skRaw := strings.TrimSpace(cfgMap["volc_secret_key"])
	if ak == "" || skRaw == "" {
		return nil, "", errMissingAssetCred(ns)
	}
	sk := skRaw
	if s.keyring != nil && strings.HasPrefix(skRaw, "enc:v1:") {
		dec, err := s.keyring.Decrypt(skRaw)
		if err != nil {
			return nil, "", err
		}
		sk = dec
	}
	region := cmp.Or(strings.TrimSpace(cfgMap["volc_region"]), ark.DefaultVolcRegion)
	project := cmp.Or(strings.TrimSpace(cfgMap["volc_project_name"]), "default")
	baseOverride := cmp.Or(s.arkOpenAIOverride, strings.TrimSpace(cfgMap["volc_endpoint"]))
	cl := ark.NewClient(ark.ClientConfig{
		AccessKey:       ak,
		SecretKey:       sk,
		Region:          region,
		ProjectName:     project,
		GroupID:         strings.TrimSpace(cfgMap["volc_group_id"]),
		BaseURLOverride: baseOverride,
		ThrottleScope:   ns,
	}, s.arkHTTPClient)
	return cl, project, nil
}

type errMissingAssetCred string

func (e errMissingAssetCred) Error() string {
	return "系统未配置素材管理凭证(" + string(e) + ")"
}

func (s *Server) ensurePositiveOrgBalance(c *gin.Context, orgID uint64) bool {
	avail, err := ledger.OrgAvailable(s.db.WithContext(c.Request.Context()), orgID, ledger.AccountUserCredit)
	if err != nil {
		fail(c, http.StatusInternalServerError, "balance check failed")
		return false
	}
	if !avail.IsPositive() {
		fail(c, http.StatusPaymentRequired, "insufficient available balance")
		return false
	}
	return true
}

func (s *Server) isAdminUserID(c *gin.Context, userID uint64) bool {
	if userID == 0 {
		return false
	}
	var u identity.User
	if err := s.db.WithContext(c.Request.Context()).Select("role").First(&u, userID).Error; err != nil {
		return false
	}
	return identity.RoleRank(u.Role) >= identity.RoleRank(identity.PlatRoleAdmin)
}

func (s *Server) loadPluginExtConfigMap(pluginNS string) map[string]string {
	prefix := "plugin_cfg:" + pluginNS + ":"
	var rows []Setting
	_ = s.db.Where("name LIKE ?", prefix+"%").Find(&rows).Error
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[strings.TrimPrefix(r.Name, prefix)] = r.Value
	}
	return out
}

func (s *Server) savePluginExtSetting(pluginNS, key, val string) error {
	name := "plugin_cfg:" + pluginNS + ":" + key
	return s.upsertRawSetting(name, val)
}

func apiKeyUserID(key *identity.APIKey) uint64 {
	if key == nil || key.UserID == nil {
		return 0
	}
	return *key.UserID
}

// handleArkAssetProxy handles POST /api?Action=...&Version=2024-01-01[&ns=asset_manager|asset_manager_intl].
func (s *Server) handleArkAssetProxy(c *gin.Context) {
	key, ok := s.taskService.AuthKeyFlexible(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	requestDB := s.db.WithContext(ctx)
	userID := apiKeyUserID(key)
	action := cmp.Or(strings.TrimSpace(c.Query("Action")), strings.TrimSpace(c.Query("action")))
	version := cmp.Or(strings.TrimSpace(c.Query("Version")), strings.TrimSpace(c.Query("version")), ark.DefaultArkAPIVersion)
	if !allowedArkAssetActions[action] {
		fail(c, http.StatusBadRequest, "unsupported Ark asset action")
		return
	}
	pluginNS := ark.PluginAssetManager
	if strings.TrimSpace(c.Query("ns")) == ark.PluginAssetManagerIntl {
		pluginNS = ark.PluginAssetManagerIntl
	}

	isAdmin := s.isAdminUserID(c, userID)
	if !isAdmin && !s.ensurePositiveOrgBalance(c, key.OrgID) {
		return
	}

	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	if body == nil {
		body = map[string]any{}
	}

	client, projectName, err := s.arkClientForNamespace(pluginNS)
	if err != nil {
		s.Log().Warn("load Ark asset credentials", "namespace", pluginNS, "err", err)
		fail(c, http.StatusBadRequest, "asset credentials are unavailable")
		return
	}

	// Force configured ProjectName & clamp 64-char Name limits before forwarding.
	body["ProjectName"] = cmp.Or(projectName, "default")
	if rawName, ok := body["Name"].(string); ok {
		switch action {
		case "CreateAsset", "UpdateAsset":
			body["Name"] = ark.ClampCreateAssetName(rawName)
		case "CreateAssetGroup", "UpdateAssetGroup":
			body["Name"] = ark.ClampArkName(rawName)
		}
	}

	bodyID, _ := body["Id"].(string)
	bodyGroupID, _ := body["GroupId"].(string)
	bodyAssetType, _ := body["AssetType"].(string)
	bodyURL, _ := body["URL"].(string)
	bodyName, _ := body["Name"].(string)
	bodyDesc, _ := body["Description"].(string)

	var ownedSet map[string]struct{}
	if !isAdmin {
		switch action {
		case "GetAsset", "UpdateAsset", "DeleteAsset":
			if oerr := ark.EnsureOwnedOrClaimAssetOrGroup(requestDB, "asset", bodyID, key.OrgID, userID, pluginNS); oerr != nil {
				fail(c, http.StatusForbidden, "asset or group is outside this organization")
				return
			}
		case "GetAssetGroup", "UpdateAssetGroup", "DeleteAssetGroup":
			if oerr := ark.EnsureOwnedOrClaimAssetOrGroup(requestDB, "group", bodyID, key.OrgID, userID, pluginNS); oerr != nil {
				fail(c, http.StatusForbidden, "asset or group is outside this organization")
				return
			}
		case "CreateAsset":
			if strings.TrimSpace(bodyGroupID) == "" {
				fail(c, http.StatusBadRequest, "缺少必需参数 GroupId")
				return
			}
			if oerr := ark.EnsureOwnedOrClaimAssetOrGroup(requestDB, "group", bodyGroupID, key.OrgID, userID, pluginNS); oerr != nil {
				fail(c, http.StatusForbidden, "asset or group is outside this organization")
				return
			}
		case "ListAssets":
			ownedSet = s.loadOwnedIDs(ctx, "plugin_assets", "asset_id", key.OrgID, pluginNS)
			if len(ownedSet) == 0 {
				c.JSON(http.StatusOK, emptyArkListEnvelope(action, version))
				return
			}
		case "ListAssetGroups":
			ownedSet = s.loadOwnedIDs(ctx, "plugin_asset_groups", "group_id", key.OrgID, pluginNS)
			if len(ownedSet) == 0 {
				c.JSON(http.StatusOK, emptyArkListEnvelope(action, version))
				return
			}
		}
	}
	if !s.guardManagedAssetMutation(c, requestDB, pluginNS, action, bodyID) {
		return
	}
	if !isAdmin && action == "DeleteAsset" {
		if handled, ok := s.handleSharedAssetDeleteGuard(c, requestDB, pluginNS, key.OrgID, bodyID, version); !ok || handled {
			return
		}
	}

	rawResp, status, cerr := client.CallAPI(ctx, http.MethodPost, "ark", "", action, version, body, nil)
	if cerr != nil {
		code := status
		if code < 400 || code >= 600 {
			code = http.StatusBadGateway
		}
		s.Log().Warn("Ark asset request failed", "action", action, "status", status)
		fail(c, code, "upstream asset request failed")
		return
	}

	var parsed map[string]any
	if uerr := json.Unmarshal(rawResp, &parsed); uerr == nil && parsed != nil {
		if ownedSet != nil {
			filterArkListEnvelope(parsed, ownedSet)
		}
		if meta, ok := parsed["ResponseMetadata"].(map[string]any); ok && meta["Error"] != nil {
			c.JSON(http.StatusOK, parsed)
			return
		}
		var saveErr error
		switch action {
		case "CreateAsset":
			if aid := ark.ExtractResultField(parsed, "Id"); aid != "" {
				saveErr = requestDB.Create(&ark.PluginAsset{
					OrgID:           key.OrgID,
					UserID:          userID,
					AssetType:       cmp.Or(strings.ToLower(bodyAssetType), "image"),
					Source:          ark.SourceAPIProxy,
					Status:          "approved",
					FileName:        ark.DeriveCreateAssetName(bodyURL, cmp.Or(bodyAssetType, "Image")),
					FileURL:         bodyURL,
					AssetID:         aid,
					GroupID:         bodyGroupID,
					Category:        "API素材",
					PluginNS:        pluginNS,
					StorageProvider: "tos",
				}).Error
			}
		case "CreateAssetGroup":
			if gid := ark.ExtractResultField(parsed, "Id"); gid != "" {
				saveErr = requestDB.Create(&ark.PluginAssetGroup{
					OrgID:       key.OrgID,
					UserID:      userID,
					GroupID:     gid,
					Name:        cmp.Or(bodyName, "未命名"),
					Description: bodyDesc,
					PluginNS:    pluginNS,
				}).Error
			}
		case "DeleteAsset":
			if strings.TrimSpace(bodyID) != "" {
				saveErr = requestDB.Where("asset_id = ? AND org_id = ? AND plugin_ns = ? AND source = ?",
					strings.TrimSpace(bodyID), key.OrgID, pluginNS, ark.SourceAPIProxy).
					Delete(&ark.PluginAsset{}).Error
			}
		case "DeleteAssetGroup":
			if strings.TrimSpace(bodyID) != "" {
				saveErr = requestDB.Where("group_id = ? AND org_id = ? AND plugin_ns = ?",
					strings.TrimSpace(bodyID), key.OrgID, pluginNS).
					Delete(&ark.PluginAssetGroup{}).Error
			}
		}
		if saveErr != nil {
			s.Log().Error("persist ark asset action", "action", action, "org", key.OrgID, "err", saveErr)
			fail(c, http.StatusInternalServerError, "could not save ark asset changes")
			return
		}
		c.JSON(http.StatusOK, parsed)
		return
	}

	c.Data(http.StatusOK, "application/json", rawResp)
}

func (s *Server) loadOwnedIDs(ctx context.Context, table, col string, orgID uint64, pluginNS string) map[string]struct{} {
	var vals []string
	_ = s.db.WithContext(ctx).Table(table).Where("org_id = ? AND plugin_ns = ? AND "+col+" <> ''", orgID, pluginNS).Pluck(col, &vals).Error
	out := make(map[string]struct{}, len(vals))
	for _, v := range vals {
		out[v] = struct{}{}
	}
	return out
}

func (s *Server) guardManagedAssetMutation(c *gin.Context, db *gorm.DB, pluginNS, action, id string) bool {
	var kind string
	switch action {
	case "DeleteAsset", "UpdateAsset":
		kind = "asset"
	case "DeleteAssetGroup", "UpdateAssetGroup":
		kind = "group"
	default:
		return true
	}
	managed, err := ark.ManagedAsset(db, pluginNS, kind, id)
	if err != nil {
		fail(c, 503, "asset reference check unavailable")
		return false
	}
	if managed {
		fail(c, 409, "asset is managed by the task service")
		return false
	}
	return true
}

func (s *Server) handleSharedAssetDeleteGuard(c *gin.Context, requestDB *gorm.DB, pluginNS string, orgID uint64, assetID, version string) (handled bool, ok bool) {
	cleanID := strings.TrimSpace(assetID)
	if cleanID == "" {
		return false, true
	}
	var otherRefs int64
	if err := requestDB.Model(&ark.PluginAsset{}).
		Where("asset_id = ? AND plugin_ns = ? AND (org_id <> ? OR source = ?)",
			cleanID, pluginNS, orgID, ark.SourceRelayConvert).
		Count(&otherRefs).Error; err != nil {
		s.Log().Error("check shared asset references", "asset_id", cleanID, "err", err)
		fail(c, http.StatusInternalServerError, "asset reference check failed")
		return false, false
	}
	if otherRefs == 0 {
		return false, true
	}
	if err := requestDB.Where("asset_id = ? AND org_id = ? AND plugin_ns = ?",
		cleanID, orgID, pluginNS).Delete(&ark.PluginAsset{}).Error; err != nil {
		s.Log().Error("delete org asset reference", "asset_id", cleanID, "org", orgID, "err", err)
		fail(c, http.StatusInternalServerError, "could not delete asset reference")
		return false, false
	}
	c.JSON(http.StatusOK, gin.H{
		"ResponseMetadata": gin.H{
			"Action":  "DeleteAsset",
			"Version": version,
			"Service": "ark",
		},
		"Result": gin.H{},
	})
	return true, true
}

func emptyArkListEnvelope(action, version string) map[string]any {
	return map[string]any{
		"ResponseMetadata": map[string]any{
			"Action":  action,
			"Version": version,
			"Service": "ark",
		},
		"Result": map[string]any{
			"Items":      []any{},
			"TotalCount": 0,
		},
	}
}

func filterArkListEnvelope(parsed map[string]any, owned map[string]struct{}) {
	res, _ := parsed["Result"].(map[string]any)
	items, _ := res["Items"].([]any)
	if items == nil {
		items, _ = res["List"].([]any)
	}
	filtered := make([]any, 0, len(items))
	for _, entry := range items {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["Id"].(string)
		if id == "" {
			id, _ = m["assetId"].(string)
		}
		if id == "" {
			id, _ = m["groupId"].(string)
		}
		if _, ok := owned[id]; ok {
			filtered = append(filtered, entry)
		}
	}
	parsed["Result"] = map[string]any{"Items": filtered, "TotalCount": len(filtered)}
}

// handleUpstreamAssetProxy handles POST /v1/plugin/:rid/assets?Action=...&Version=...
// Routing via 5-char rid in upstream_asset_bindings.
func (s *Server) handleUpstreamAssetProxy(c *gin.Context) {
	key, ok := s.taskService.AuthKeyFlexible(c)
	if !ok {
		return
	}
	userID := apiKeyUserID(key)
	rid := strings.TrimSpace(c.Param("rid"))
	action := cmp.Or(strings.TrimSpace(c.Query("Action")), strings.TrimSpace(c.Query("action")))
	version := cmp.Or(strings.TrimSpace(c.Query("Version")), strings.TrimSpace(c.Query("version")), ark.DefaultArkAPIVersion)
	if !allowedArkAssetActions[action] {
		fail(c, http.StatusBadRequest, "unsupported Ark asset action")
		return
	}
	isAdmin := s.isAdminUserID(c, userID)
	if !isAdmin && !s.ensurePositiveOrgBalance(c, key.OrgID) {
		return
	}

	var binding ark.UpstreamAssetBinding
	if err := s.db.WithContext(c.Request.Context()).Where("rid = ?", rid).First(&binding).Error; err != nil {
		fail(c, http.StatusNotFound, "找不到指定的素材上游渠道 [rid: "+rid+"]")
		return
	}
	if binding.IsActive != 1 {
		fail(c, http.StatusBadRequest, "上游素材渠道["+binding.Name+"]已被停用")
		return
	}

	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	if body == nil {
		body = map[string]any{}
	}

	ctx := c.Request.Context()
	pluginNS := ark.BindingNS(binding.ID)
	requestDB := s.db.WithContext(ctx)
	bodyID, _ := body["Id"].(string)
	bodyGroupID, _ := body["GroupId"].(string)
	var ownedSet map[string]struct{}
	if !isAdmin {
		var table, column, id string
		switch action {
		case "GetAsset", "UpdateAsset", "DeleteAsset":
			table, column, id = "plugin_assets", "asset_id", bodyID
		case "GetAssetGroup", "UpdateAssetGroup", "DeleteAssetGroup":
			if strings.TrimSpace(bodyID) == strings.TrimSpace(binding.GroupID) {
				fail(c, http.StatusForbidden, "asset group is managed by the system")
				return
			}
			table, column, id = "plugin_asset_groups", "group_id", bodyID
		case "CreateAsset":
			if strings.TrimSpace(bodyGroupID) != "" {
				table, column, id = "plugin_asset_groups", "group_id", bodyGroupID
			}
		case "ListAssets":
			ownedSet = s.loadOwnedIDs(ctx, "plugin_assets", "asset_id", key.OrgID, pluginNS)
		case "ListAssetGroups":
			ownedSet = s.loadOwnedIDs(ctx, "plugin_asset_groups", "group_id", key.OrgID, pluginNS)
		}
		if table != "" {
			id = strings.TrimSpace(id)
			if id == "" {
				fail(c, http.StatusBadRequest, "asset or group ID is required")
				return
			}
			var count int64
			if err := requestDB.Table(table).Where("org_id = ? AND plugin_ns = ? AND "+column+" = ?", key.OrgID, pluginNS, id).Count(&count).Error; err != nil {
				s.Log().Error("check upstream asset ownership", "binding", binding.ID, "err", err)
				fail(c, http.StatusInternalServerError, "asset ownership check failed")
				return
			}
			if count == 0 {
				fail(c, http.StatusForbidden, "asset or group is outside this organization")
				return
			}
		}
		if ownedSet != nil && len(ownedSet) == 0 {
			c.JSON(http.StatusOK, emptyArkListEnvelope(action, version))
			return
		}
	}
	if !s.guardManagedAssetMutation(c, requestDB, pluginNS, action, bodyID) {
		return
	}
	if !isAdmin && action == "DeleteAsset" {
		if handled, ok := s.handleSharedAssetDeleteGuard(c, requestDB, pluginNS, key.OrgID, bodyID, version); !ok || handled {
			return
		}
	}

	if rawName, ok := body["Name"].(string); ok {
		switch action {
		case "CreateAsset", "UpdateAsset":
			body["Name"] = ark.ClampCreateAssetName(rawName)
		case "CreateAssetGroup", "UpdateAssetGroup":
			body["Name"] = ark.ClampArkName(rawName)
		}
	} else if action == "CreateAsset" {
		if u, _ := body["URL"].(string); u != "" {
			at, _ := body["AssetType"].(string)
			body["Name"] = ark.DeriveCreateAssetName(u, cmp.Or(at, "Image"))
		}
	}

	createAutoGroup, invokeAction, ok := s.buildUpstreamAssetInvoker(c, binding, action, version, body)
	if !ok {
		return
	}

	usedAutoGroup := false
	if action == "CreateAsset" && strings.TrimSpace(bodyGroupID) == "" {
		gid, gerr := s.ensureUpstreamBindingGroup(ctx, requestDB, &binding, "", createAutoGroup)
		if gerr != nil {
			s.Log().Warn("create default upstream asset group", "binding", binding.ID, "err", gerr)
			fail(c, http.StatusBadGateway, "upstream asset group creation failed")
			return
		}
		usedAutoGroup = true
		bodyGroupID = gid
		body["GroupId"] = gid
	}

	rawResp, statusCode, cerr := invokeAction(ctx)
	if usedAutoGroup && isUpstreamGroupNotFound(statusCode, rawResp, cerr) {
		newGID, gerr := s.ensureUpstreamBindingGroup(ctx, requestDB, &binding, bodyGroupID, createAutoGroup)
		if gerr == nil && newGID != "" {
			bodyGroupID = newGID
			body["GroupId"] = newGID
			rawResp, statusCode, cerr = invokeAction(ctx)
		}
	}
	if cerr != nil || statusCode < 200 || statusCode >= 300 {
		s.Log().Warn("upstream asset request failed", "action", action, "binding", binding.ID, "status", statusCode)
		if statusCode < 400 || statusCode >= 600 {
			statusCode = http.StatusBadGateway
		}
		fail(c, statusCode, "upstream asset request failed")
		return
	}

	var parsed map[string]any
	if err := json.Unmarshal(rawResp, &parsed); err != nil || parsed == nil {
		fail(c, http.StatusBadGateway, "invalid upstream asset response")
		return
	}
	if meta, ok := parsed["ResponseMetadata"].(map[string]any); ok && meta["Error"] != nil {
		fail(c, http.StatusBadGateway, "upstream asset request failed")
		return
	}

	if ownedSet != nil {
		filterArkListEnvelope(parsed, ownedSet)
		c.JSON(statusCode, parsed)
		return
	}

	var saveErr error
	switch action {
	case "CreateAsset":
		if aid := ark.ExtractResultField(parsed, "Id"); aid != "" {
			urlVal, _ := body["URL"].(string)
			at, _ := body["AssetType"].(string)
			saveErr = requestDB.Create(&ark.PluginAsset{
				OrgID: key.OrgID, UserID: userID, AssetID: aid, GroupID: bodyGroupID,
				AssetType: cmp.Or(strings.ToLower(at), "image"), Source: ark.SourceUpstreamRelay,
				Status: "approved", FileName: ark.DeriveCreateAssetName(urlVal, cmp.Or(at, "Image")),
				FileURL: urlVal, Category: "API", PluginNS: pluginNS, StorageProvider: "tos",
			}).Error
		}
	case "CreateAssetGroup":
		if gid := ark.ExtractResultField(parsed, "Id"); gid != "" {
			name, _ := body["Name"].(string)
			description, _ := body["Description"].(string)
			saveErr = requestDB.Create(&ark.PluginAssetGroup{
				OrgID: key.OrgID, UserID: userID, GroupID: gid, Name: name, Description: description, PluginNS: pluginNS,
			}).Error
		}
	case "DeleteAsset", "DeleteAssetGroup":
		scope := requestDB.Where("plugin_ns = ?", pluginNS)
		if !isAdmin {
			scope = scope.Where("org_id = ?", key.OrgID)
		}
		if action == "DeleteAsset" {
			saveErr = scope.Where("asset_id = ?", strings.TrimSpace(bodyID)).Delete(&ark.PluginAsset{}).Error
		} else {
			saveErr = scope.Where("group_id = ?", strings.TrimSpace(bodyID)).Delete(&ark.PluginAssetGroup{}).Error
		}
	}
	if saveErr != nil {
		s.Log().Error("persist upstream asset action", "action", action, "binding", binding.ID, "err", saveErr)
		fail(c, http.StatusInternalServerError, "could not save upstream asset changes")
		return
	}
	c.Data(statusCode, "application/json", rawResp)
}

func (s *Server) buildUpstreamAssetInvoker(
	c *gin.Context,
	binding ark.UpstreamAssetBinding,
	action, version string,
	body map[string]any,
) (createGroup func(context.Context) (string, error), invoke func(context.Context) ([]byte, int, error), ok bool) {
	pluginNS := ark.BindingNS(binding.ID)
	if binding.SourceType == "volc_account" {
		sk := binding.VolcSKEnc
		if s.keyring != nil && strings.HasPrefix(sk, "enc:v1:") {
			dec, derr := s.keyring.Decrypt(sk)
			if derr != nil {
				s.Log().Error("decrypt upstream asset volc secret", "binding", binding.ID, "err", derr)
				fail(c, http.StatusInternalServerError, "解密上游素材凭证失败")
				return nil, nil, false
			}
			sk = dec
		}
		if strings.TrimSpace(binding.VolcAK) == "" || strings.TrimSpace(sk) == "" {
			fail(c, http.StatusBadRequest, "绑定关联的火山凭证不完整")
			return nil, nil, false
		}
		project := cmp.Or(strings.TrimSpace(binding.VolcProjectName), "default")
		baseOverride := strings.TrimSpace(s.arkOpenAIOverride)
		if baseOverride == "" {
			if rel := strings.TrimSpace(binding.AssetBasePath); strings.HasPrefix(rel, "http://") || strings.HasPrefix(rel, "https://") {
				baseOverride = strings.TrimRight(rel, "/")
			}
		}
		cl := ark.NewClient(ark.ClientConfig{
			AccessKey:       binding.VolcAK,
			SecretKey:       sk,
			Region:          cmp.Or(strings.TrimSpace(binding.VolcRegion), ark.DefaultVolcRegion),
			ProjectName:     project,
			GroupID:         binding.GroupID,
			BaseURLOverride: baseOverride,
			ThrottleScope:   pluginNS,
		}, s.arkHTTPClient)
		body["ProjectName"] = project
		createGroup = func(gctx context.Context) (string, error) {
			return cl.CreateAssetGroup(gctx, "laiai_upstream_auto_group", "由火山视频转素材ID自动创建的素材组")
		}
		invoke = func(ictx context.Context) ([]byte, int, error) {
			return cl.CallAPI(ictx, http.MethodPost, "ark", "", action, version, body, nil)
		}
		return createGroup, invoke, true
	}

	var cfgRow channelConfigRow
	if err := s.db.WithContext(c.Request.Context()).First(&cfgRow, binding.ChannelConfigID).Error; err != nil {
		fail(c, http.StatusBadRequest, "绑定关联的上游渠道配置不存在")
		return nil, nil, false
	}
	if !s.credentialLeases.AllowsUnmanagedAccess(c.Request.Context(), 0, binding.ChannelConfigID) {
		fail(c, http.StatusConflict, "managed credentials require an authorized dispatch")
		return nil, nil, false
	}
	bearerKey := cfgRow.APIKeyEnc
	if s.keyring != nil && strings.HasPrefix(bearerKey, "enc:v1:") {
		dec, derr := s.keyring.Decrypt(bearerKey)
		if derr != nil {
			fail(c, http.StatusInternalServerError, "解密上游渠道密钥失败")
			return nil, nil, false
		}
		bearerKey = dec
	}
	proxyBase := strings.TrimRight(strings.TrimSpace(cfgRow.BaseURL), "/")
	if rel := strings.TrimSpace(binding.AssetBasePath); rel != "" {
		if strings.HasPrefix(rel, "http://") || strings.HasPrefix(rel, "https://") {
			proxyBase = strings.TrimRight(rel, "/")
		} else if u, uerr := forward.JoinUpstreamURL(proxyBase, rel); uerr == nil {
			proxyBase = strings.TrimRight(u.String(), "/")
		}
	}
	createGroup = func(gctx context.Context) (string, error) {
		rawGroup, status, err := ark.CallUpstreamActionRaw(gctx, s.arkHTTPClient, proxyBase, bearerKey,
			"CreateAssetGroup", version, map[string]any{
				"Name":      "laiai_upstream_auto_group",
				"GroupType": "AIGC",
			}, 10*time.Millisecond)
		if err != nil {
			return "", err
		}
		var group map[string]any
		if status < 200 || status >= 300 || json.Unmarshal(rawGroup, &group) != nil {
			return "", errors.New("upstream asset group creation failed")
		}
		if meta, ok := group["ResponseMetadata"].(map[string]any); ok && meta["Error"] != nil {
			return "", errors.New("upstream asset group creation failed")
		}
		gid := ark.ExtractResultField(group, "Id")
		if gid == "" {
			return "", errors.New("upstream asset group response missing ID")
		}
		return gid, nil
	}
	invoke = func(ictx context.Context) ([]byte, int, error) {
		return ark.CallUpstreamActionRaw(ictx, s.arkHTTPClient, proxyBase, bearerKey, action, version, body, 10*time.Millisecond)
	}
	return createGroup, invoke, true
}

func (s *Server) ensureUpstreamBindingGroup(
	ctx context.Context,
	requestDB *gorm.DB,
	binding *ark.UpstreamAssetBinding,
	staleGID string,
	createGroup func(context.Context) (string, error),
) (string, error) {
	s.upstreamAssetGroupMu.Lock()
	defer s.upstreamAssetGroupMu.Unlock()

	var latest ark.UpstreamAssetBinding
	if err := requestDB.Select("group_id").Where("id = ?", binding.ID).Take(&latest).Error; err == nil {
		if cur := strings.TrimSpace(latest.GroupID); cur != "" && cur != staleGID {
			binding.GroupID = cur
			return cur, nil
		}
	}
	gid, err := createGroup(ctx)
	if err != nil {
		return "", err
	}
	if err := requestDB.Model(&ark.UpstreamAssetBinding{}).Where("id = ?", binding.ID).Update("group_id", gid).Error; err != nil {
		return "", err
	}
	binding.GroupID = gid
	return gid, nil
}

func isUpstreamGroupNotFound(statusCode int, rawResp []byte, err error) bool {
	if err != nil && ark.IsGroupNotFoundErr(err.Error()) {
		return true
	}
	if len(rawResp) > 0 && (statusCode >= 400 || ark.IsResponseBusinessFailed(rawResp)) {
		return ark.IsGroupNotFoundErr(string(rawResp))
	}
	return false
}
