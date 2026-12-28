package server

// 渠道多 key 管理（商用迭代指令 §3.5；设计 §4.4 Multi-key Channel）。
// 列/增/禁/启/删 channel_credentials。明文/密文永不回显；审计只记 fingerprint + channel_id。

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const legacyChannelPlaceholder = "placeholder-key"

var errChannelKeyScope = errors.New("edit the channel credentials or bound configuration directly")
var errCloudKeyFormat = errors.New("invalid cloud API key format")

func usableChannelKey(raw string) bool {
	key := strings.TrimSpace(raw)
	return key != "" && key != legacyChannelPlaceholder && !isMaskedSecret(key)
}

// A blank or masked edit form leaves the key alone. A placeholder is never
// a real identity. Keep key material out of responses and transaction errors.
func (s *Server) channelKeyEdit(c *gin.Context, raw *string) (*relay.ChannelCredential, bool) {
	if raw == nil || strings.TrimSpace(*raw) == "" || isMaskedSecret(*raw) {
		return nil, true
	}
	plain := strings.TrimSpace(*raw)
	if plain == legacyChannelPlaceholder {
		fail(c, http.StatusBadRequest, "invalid api_key")
		return nil, false
	}
	if s.keyring == nil {
		fail(c, http.StatusServiceUnavailable, "keyring unavailable")
		return nil, false
	}
	enc, err := s.keyring.Encrypt(plain)
	if err != nil {
		fail(c, http.StatusInternalServerError, "credential encrypt failed")
		return nil, false
	}
	return &relay.ChannelCredential{CredentialEnc: enc, Fingerprint: relay.CredentialFingerprint(plain), Status: relay.CredentialActive, ModeWeight: 1}, true
}

func hasBoundChannelTargets(tx *gorm.DB, id uint64) (bool, error) {
	var targets int64
	err := tx.Model(&ChannelSubTargetRow{}).Where("channel_id=? AND status<>?", id, relationDetached).Count(&targets).Error
	return targets != 0, err
}

func validateStandaloneKeyEdit(tx *gorm.DB, ch *relay.Channel) error {
	if !relay.NewCredentialManager(tx, nil).AllowsUnmanagedAccess(tx.Statement.Context, ch.ID, 0) {
		return relay.ErrCredentialUnavailable
	}
	if ch.PresetID != 0 || len(parseSubChannelIDsJSON(ch.ConfigJSON)) > 0 {
		return errChannelKeyScope
	}
	bound, err := hasBoundChannelTargets(tx, ch.ID)
	if err != nil {
		return err
	}
	if bound {
		return errChannelKeyScope
	}
	return nil
}

func syncSingleChannelKey(tx *gorm.DB, ch *relay.Channel, key *relay.ChannelCredential) error {
	if err := validateStandaloneKeyEdit(tx, ch); err != nil {
		return err
	}
	return syncChannelKeySlot(tx, ch.ID, key, true)
}

// Direct presets traditionally have a mirror only. A channel converted to
// a preset may already have a key slot, which takes precedence on dispatch.
func (s *Server) syncPresetKeySlot(tx *gorm.DB, id uint64, enc string) error {
	// A parent can reference both a primary preset and independent child
	// configurations. Their key slots belong to those child configurations.
	bound, err := hasBoundChannelTargets(tx, id)
	if err != nil || bound {
		return err
	}
	key := &relay.ChannelCredential{CredentialEnc: enc}
	if enc != "" {
		if s.keyring == nil {
			return relay.ErrCredentialUnavailable
		}
		plain, err := s.keyring.Decrypt(enc)
		if err != nil || !usableChannelKey(plain) {
			return errChannelKeyScope
		}
		key.Fingerprint = relay.CredentialFingerprint(plain)
	}
	return syncChannelKeySlot(tx, id, key, false)
}

// The caller holds the channel lock and updates its mirror in the same
// transaction. Count disabled slots too: a single edit must never rotate a
// different account or silently reactivate a disabled credential.
func syncChannelKeySlot(tx *gorm.DB, id uint64, key *relay.ChannelCredential, create bool) error {
	var slots []relay.ChannelCredential
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id,status").Where("channel_id=?", id).Order("id").Limit(2).Find(&slots).Error; err != nil {
		return err
	}
	if len(slots) == 0 {
		if !create {
			return nil
		}
		key.ChannelID = id
		return tx.Create(key).Error
	}
	if len(slots) != 1 || slots[0].Status != relay.CredentialActive {
		return errChannelKeyScope
	}
	res := tx.Model(&relay.ChannelCredential{}).Where("id=? AND channel_id=? AND status=?", slots[0].ID, id, relay.CredentialActive).
		Updates(map[string]any{"credential_enc": key.CredentialEnc, "fingerprint": key.Fingerprint})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errChannelKeyScope
	}
	return nil
}

// adminListChannelKeys：GET /api/admin/channels/:id/credentials —— 列该渠道全部 key（含禁用）。
// 只回 fingerprint/status/权重/时间，绝不回明文或密文。
func (s *Server) adminListChannelKeys(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return
	}
	var creds []relay.ChannelCredential
	if e := s.db.WithContext(c.Request.Context()).
		Where("channel_id = ? AND EXISTS (SELECT 1 FROM channels WHERE id = ? AND owner_org_id = 0)", id, id).Order("id").Find(&creds).Error; e != nil {
		fail(c, http.StatusInternalServerError, "list failed")
		return
	}
	out := make([]gin.H, 0, len(creds))
	for _, cr := range creds {
		out = append(out, gin.H{
			"id": cr.ID, "fingerprint": cr.Fingerprint, "status": cr.Status,
			"disabled_reason": cr.DisabledReason, "disabled_at": cr.DisabledAt,
			"last_used_at": cr.LastUsedAt, "mode_weight": cr.ModeWeight, "created_at": cr.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"credentials": out})
}

type addKeyReq struct {
	APIKey     string `json:"api_key" binding:"required"`
	ModeWeight int    `json:"mode_weight"` // weighted 模式权重，默认 1
}

// adminAddChannelKey：POST /api/admin/channels/:id/credentials —— 给渠道加一把上游 key。
func (s *Server) adminAddChannelKey(c *gin.Context) {
	if s.keyring == nil {
		fail(c, http.StatusServiceUnavailable, "LAIAI_DATA_KEYS not configured")
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return
	}
	var req addKeyReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "api_key required")
		return
	}
	if !usableChannelKey(req.APIKey) {
		fail(c, http.StatusBadRequest, "api_key required")
		return
	}
	cred, ok := s.channelKeyEdit(c, &req.APIKey)
	if !ok {
		return
	}
	cred.ChannelID = id
	cred.ModeWeight = max(1, req.ModeWeight)
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var ch relay.Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND owner_org_id=0", id).Take(&ch).Error; err != nil {
			return err
		}
		if relay.CloudKeyProvider(ch.Provider) && !relay.ValidCloudCredential(ch.Provider, strings.TrimSpace(req.APIKey)) ||
			relay.LegacyTextConverter(ch.Converter) && !relay.ValidLegacyTextCredential(ch.Converter, strings.TrimSpace(req.APIKey)) {
			return errCloudKeyFormat
		}
		if err := s.preserveLegacyChannelKey(tx, &ch, cred.CredentialEnc); err != nil {
			return err
		}
		if err := tx.Create(cred).Error; err != nil {
			return err
		}
		if ch.Status == 2 {
			return tx.Model(&ch).Where("status=2").Update("status", 1).Error
		}
		return nil
	})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		fail(c, http.StatusNotFound, "channel not found")
		return
	case errors.Is(err, errCloudKeyFormat):
		fail(c, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, relay.ErrCredentialUnavailable), errors.Is(err, errChannelKeyScope):
		fail(c, http.StatusConflict, "use credential rotation or edit the bound configuration")
		return
	case err != nil:
		fail(c, http.StatusInternalServerError, "add key failed")
		return
	}
	s.writeAudit(c, "channel_key_add", strconv.FormatUint(id, 10), "added key "+cred.Fingerprint)
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusCreated, gin.H{"id": cred.ID, "fingerprint": cred.Fingerprint})
}

// A mirror-only channel must keep its first key when a second is added.
// Unconfigured and historical placeholder mirrors have no identity to keep.
func (s *Server) preserveLegacyChannelKey(tx *gorm.DB, ch *relay.Channel, newEnc string) error {
	var count int64
	if err := tx.Model(&relay.ChannelCredential{}).Where("channel_id=?", ch.ID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	if err := validateStandaloneKeyEdit(tx, ch); err != nil {
		return err
	}
	if ch.CredentialEnc != "" {
		plain, err := s.keyring.Decrypt(ch.CredentialEnc)
		if err != nil {
			return relay.ErrCredentialUnavailable
		}
		if usableChannelKey(plain) {
			return tx.Create(&relay.ChannelCredential{
				ChannelID: ch.ID, CredentialEnc: ch.CredentialEnc, Fingerprint: relay.CredentialFingerprint(plain),
				Status: relay.CredentialActive, ModeWeight: 1,
			}).Error
		}
	}
	return tx.Model(ch).Update("credential_enc", newEnc).Error
}

// adminSetChannelKeyStatus：禁用/启用一把 key（enable 参数决定方向）。
func (s *Server) adminSetChannelKeyStatus(c *gin.Context, enable bool) {
	channelID, cid, ok := parseChannelKeyIDs(c)
	if !ok {
		return
	}
	target := relay.CredentialDisabled
	updates := map[string]any{"status": relay.CredentialDisabled, "disabled_reason": "manually disabled", "disabled_at": s.now()}
	action := "channel_key_disable"
	if enable {
		target = relay.CredentialActive
		updates = map[string]any{"status": relay.CredentialActive, "disabled_reason": "", "disabled_at": nil}
		action = "channel_key_enable"
	}
	res := s.db.Model(&relay.ChannelCredential{}).
		Where("id = ? AND channel_id = ? AND EXISTS (SELECT 1 FROM channels WHERE id = ? AND owner_org_id = 0)", cid, channelID, channelID).Updates(updates)
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "update failed")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "key not found")
		return
	}
	// 禁用最后一把 key → 渠道无 active key，连带禁渠道（与 relay 侧 disableKey 同语义）；
	// 启用则把 auto-disabled 渠道拉回。
	if !enable {
		var active int64
		s.db.Model(&relay.ChannelCredential{}).Where("channel_id = ? AND status = ?", channelID, relay.CredentialActive).Count(&active)
		if active == 0 {
			s.db.Model(&relay.Channel{}).Where("id = ? AND status = 1", channelID).Update("status", 2)
		}
	} else {
		s.db.Model(&relay.Channel{}).Where("id = ? AND status = 2", channelID).Update("status", 1)
	}
	s.writeAudit(c, action, strconv.FormatUint(channelID, 10), "key #"+strconv.FormatUint(cid, 10)+" → status "+strconv.Itoa(int(target)))
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"id": cid, "status": target})
}

func (s *Server) adminDisableChannelKey(c *gin.Context) { s.adminSetChannelKeyStatus(c, false) }
func (s *Server) adminEnableChannelKey(c *gin.Context)  { s.adminSetChannelKeyStatus(c, true) }

// adminDeleteChannelKey：DELETE /api/admin/channels/:id/credentials/:cid —— 硬删一把 key。
// 拒绝删最后一把 active key（渠道会无 key 可用；先加新 key 或禁渠道）。
func (s *Server) adminDeleteChannelKey(c *gin.Context) {
	channelID, cid, ok := parseChannelKeyIDs(c)
	if !ok {
		return
	}
	if e := s.db.Transaction(func(tx *gorm.DB) error {
		// 锁渠道行串行化同渠道的并发 key 变更（对抗 review：非锁读的 count-then-delete 可让
		// 两个并发删除都通过"至少剩 1 把"检查、把最后两把都删空）。SQLite 单连接天然串行。
		lockTx := tx
		if tx.Dialector.Name() != "sqlite" {
			lockTx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var ch relay.Channel
		if err := lockTx.Where("owner_org_id = 0").First(&ch, channelID).Error; err != nil {
			return errNotFound
		}
		var cred relay.ChannelCredential
		if err := tx.Where("id = ? AND channel_id = ?", cid, channelID).First(&cred).Error; err != nil {
			return errNotFound
		}
		if cred.Status == relay.CredentialActive {
			var active int64
			tx.Model(&relay.ChannelCredential{}).Where("channel_id = ? AND status = ?", channelID, relay.CredentialActive).Count(&active)
			if active <= 1 {
				return errLastKey
			}
		}
		if err := relay.EraseCredentialLeases(tx, relay.CredentialTarget{ChannelID: channelID, CredentialID: cid}); err != nil {
			return err
		}
		return tx.Where("channel_id = ?", channelID).Delete(&relay.ChannelCredential{}, cid).Error
	}); e != nil {
		switch e {
		case errNotFound:
			fail(c, http.StatusNotFound, "key not found")
		case errLastKey:
			fail(c, http.StatusBadRequest, "cannot delete the last active key — add another key or disable the channel first")
		default:
			fail(c, http.StatusInternalServerError, "delete failed")
		}
		return
	}
	s.writeAudit(c, "channel_key_delete", strconv.FormatUint(channelID, 10), "deleted key #"+strconv.FormatUint(cid, 10))
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"deleted": cid})
}

// parseChannelKeyIDs：解析 :id 与 :cid，非法即写 400 并返回 ok=false。
func parseChannelKeyIDs(c *gin.Context) (channelID, cid uint64, ok bool) {
	var err error
	if channelID, err = strconv.ParseUint(c.Param("id"), 10, 64); err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return 0, 0, false
	}
	if cid, err = strconv.ParseUint(strings.TrimSpace(c.Param("cid")), 10, 64); err != nil {
		fail(c, http.StatusBadRequest, "invalid credential id")
		return 0, 0, false
	}
	return channelID, cid, true
}

var (
	errNotFound = gorm.ErrRecordNotFound
	errLastKey  = errSentinel("last active key")
)

type errSentinel string

func (e errSentinel) Error() string { return string(e) }
