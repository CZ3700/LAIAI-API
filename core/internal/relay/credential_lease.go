package relay

// Managed credentials have a separate authority record. A channel snapshot is
// a candidate list only. It never authorizes a revoked or expired credential.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCredentialUnavailable = errors.New("credential unavailable")
	ErrCredentialConflict    = errors.New("credential version conflict")
	ErrCredentialReferenced  = errors.New("managed configuration still referenced")
	credentialProject        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

const (
	CredentialAPIKey = "api_key"
	CredentialVertex = "vertex_sa"
)

// CredentialTarget identifies a host-owned slot. ID 0 denotes only a legacy
// single credential or one explicitly selected channel_config, never a
// wildcard for a bound credential.
type CredentialTarget struct {
	ChannelID    uint64 `json:"channel_id"`
	ConfigID     uint64 `json:"config_id"`
	CredentialID uint64 `json:"credential_id"`
	OwnerOrgID   uint64 `json:"owner_org_id"`
}

func (t CredentialTarget) query(tx *gorm.DB) *gorm.DB {
	return tx.Where("channel_id = ? AND config_id = ? AND credential_id = ? AND owner_org_id = ?", t.ChannelID, t.ConfigID, t.CredentialID, t.OwnerOrgID)
}

func credentialTarget(ch *Channel, id uint64) CredentialTarget {
	if ch.inheritedCredential {
		return CredentialTarget{ChannelID: ch.ID, OwnerOrgID: ch.OwnerOrgID, CredentialID: ch.inheritedSlot}
	}
	return CredentialTarget{ChannelID: ch.ID, OwnerOrgID: ch.OwnerOrgID, ConfigID: ch.SelectedConfigID, CredentialID: id}
}

// The lease belongs to the authority that owns the key. The effective
// destination and the explicit inheritance grant are checked independently.
func leaseScope(ch *Channel) string {
	if ch.inheritedCredential {
		return ch.inheritedScope
	}
	return credentialScope(ch)
}

// CredentialState is the only projection exposed by management endpoints.
// Unknown quota stays null and is never converted to zero or unlimited.
type CredentialState struct {
	CredentialTarget
	Provider       string                 `json:"provider"`
	Project        string                 `json:"project"`
	Kind           string                 `json:"kind"`
	State          string                 `json:"state"`
	Version        uint64                 `json:"version"`
	IssuedAt       int64                  `json:"issued_at"`
	ExpiresAt      int64                  `json:"expires_at"`
	RefreshAt      int64                  `json:"refresh_at"`
	LastSuccess    int64                  `json:"last_success"`
	PreviousUntil  int64                  `json:"overlap_until"`
	CooldownUntil  int64                  `json:"cooldown_until"`
	ResetAt        int64                  `json:"reset_at"`
	QuotaRemaining *int64                 `json:"quota_remaining"`
	UsageSource    string                 `json:"usage_source"`
	ModelResets    []CredentialModelReset `gorm:"-" json:"model_resets,omitempty"`
}

type CredentialModelReset struct {
	Model   string `json:"model"`
	ResetAt int64  `json:"reset_at"`
}

type credentialLease struct {
	CredentialState
	LiveChannelID     *uint64 `json:"-"`
	AccountRef        string  `json:"-"`
	ScopeHash         string  `json:"-"`
	CredentialEnc     string  `json:"-"`
	TokenEnc          string  `json:"-"`
	PreviousEnc       string  `json:"-"`
	PreviousExpiresAt int64   `json:"-"`
	LeaseOwner        string  `json:"-"`
	LeaseUntil        int64   `json:"-"`
}

func (credentialLease) TableName() string { return "credential_leases" }

type credentialCooldown struct {
	OwnerOrgID uint64
	Provider   string
	Project    string
	AccountRef string
	Model      string
	ResetAt    int64
}

func (credentialCooldown) TableName() string { return "credential_cooldowns" }

type CredentialManager struct {
	db       *gorm.DB
	kr       *crypto.Keyring
	now      func() time.Time
	exchange func(context.Context, *gcpServiceAccount, time.Time) (string, int64, error)
	flights  singleflight.Group
}

func NewCredentialManager(db *gorm.DB, kr *crypto.Keyring) *CredentialManager {
	return &CredentialManager{db: db, kr: kr, exchange: exchangeGCPToken}
}

// PostgreSQL gives all nodes one clock for refresh fencing. A fake clock is
// injected only by isolated tests. No leases are acquired on a replica.
func (m *CredentialManager) clock(tx *gorm.DB) (int64, error) {
	if m.now != nil {
		return m.now().Unix(), nil
	}
	if tx.Dialector.Name() != "postgres" {
		return time.Now().Unix(), nil
	}
	var now int64
	if err := tx.Raw("SELECT floor(extract(epoch FROM clock_timestamp()))::bigint").Scan(&now).Error; err != nil {
		return 0, ErrCredentialUnavailable
	}
	return now, nil
}

func credentialScope(ch *Channel) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d\n%d\n%d\n%s\n%s", ch.OwnerOrgID, ch.ID, ch.SelectedConfigID, ch.Provider, ch.BaseURL)))
	return hex.EncodeToString(h[:])
}

func hasCredentialLeases(db *gorm.DB) bool {
	return db.Dialector.Name() != "sqlite" || db.Migrator().HasTable(&credentialLease{})
}

// An ownership change must not turn a managed (possibly revoked) slot
// back into an unmanaged key. For a shared upstream config, a lease on a
// different channel is not authority for this channel.
func conflictingAuthority(tx *gorm.DB, t CredentialTarget) bool {
	var n int64
	q := tx.Model(&credentialLease{})
	if t.ConfigID != 0 {
		q = q.Where("config_id = ? AND (live_channel_id IS NULL OR channel_id <> ? OR owner_org_id <> ?)", t.ConfigID, t.ChannelID, t.OwnerOrgID)
	} else {
		q = q.Where("channel_id = ? AND (config_id <> 0 OR owner_org_id <> ?)", t.ChannelID, t.OwnerOrgID)
	}
	return q.Limit(1).Count(&n).Error != nil || n != 0
}

// AllowsUnmanagedAccess gates older admin tools that work with raw API
// keys. Managed accounts use the versioned rotation and local test endpoints.
func (m *CredentialManager) AllowsUnmanagedAccess(ctx context.Context, channelID, configID uint64) bool {
	if m == nil || m.db == nil || channelID == 0 && configID == 0 {
		return false
	}
	tx := m.db.WithContext(ctx)
	if !hasCredentialLeases(tx) {
		return true
	}
	q := tx.Model(&credentialLease{})
	switch {
	case channelID == 0:
		q = q.Where("config_id=?", configID)
	case configID == 0:
		q = q.Where("channel_id=?", channelID)
	default:
		q = q.Where("channel_id=? OR config_id=?", channelID, configID)
	}
	var n int64
	return q.Count(&n).Error == nil && n == 0
}

// EraseCredentialLeases belongs in the same transaction as source deletion.
// Retain a revoked tombstone for a removed slot while its channel exists,
// otherwise an old channels.credential_enc mirror could become eligible.
func EraseCredentialLeases(tx *gorm.DB, target CredentialTarget) error {
	if target.ChannelID == 0 && (target.ConfigID == 0 || target.OwnerOrgID != 0 || target.CredentialID != 0) {
		return ErrCredentialUnavailable
	}
	if !hasCredentialLeases(tx) {
		return nil
	}
	q := tx.Model(&credentialLease{}).Where("owner_org_id = ?", target.OwnerOrgID)
	if target.ChannelID != 0 {
		q = q.Where("channel_id = ?", target.ChannelID)
	}
	switch {
	case target.ConfigID != 0:
		q = q.Where("config_id = ?", target.ConfigID)
	case target.CredentialID != 0:
		q = q.Where("config_id = 0 AND credential_id = ?", target.CredentialID)
	default:
		return detachChannelCredentials(tx, target)
	}
	var slots []credentialLease
	if err := q.Session(&gorm.Session{}).Clauses(clause.Locking{Strength: "UPDATE"}).Find(&slots).Error; err != nil {
		return err
	}
	for _, slot := range slots {
		if err := slot.clearSources(tx); err != nil {
			return err
		}
	}
	return q.Updates(map[string]any{"state": "revoked", "version": gorm.Expr("version + 1"), "credential_enc": "", "token_enc": "", "previous_enc": "",
		"previous_until": 0, "previous_expires_at": 0, "lease_owner": "", "lease_until": 0, "refresh_at": 0, "expires_at": 0}).Error
}

// Only erase envelopes from this exact slot. A late revocation cannot
// clear a newly configured credential or an unrelated sibling key.
func (slot credentialLease) clearSources(tx *gorm.DB) error {
	material := make([]string, 0, 2)
	if slot.CredentialEnc != "" {
		material = append(material, slot.CredentialEnc)
	}
	if slot.PreviousEnc != "" {
		material = append(material, slot.PreviousEnc)
	}
	if len(material) == 0 {
		return nil
	}
	if err := tx.Model(&Channel{}).Where("id = ? AND owner_org_id = ? AND credential_enc IN ?", slot.ChannelID, slot.OwnerOrgID, material).
		Update("credential_enc", "").Error; err != nil {
		return err
	}
	if slot.ConfigID != 0 {
		if err := tx.Table("channel_configs").Where("id = ? AND api_key_enc IN ?", slot.ConfigID, material).Update("api_key_enc", "").Error; err != nil {
			return err
		}
	}
	if slot.CredentialID != 0 || slot.ConfigID != 0 {
		q := tx.Model(&ChannelCredential{}).Where("channel_id = ? AND credential_enc IN ?", slot.ChannelID, material)
		if slot.CredentialID != 0 {
			q = q.Where("id = ?", slot.CredentialID)
		}
		if err := q.Updates(map[string]any{"credential_enc": "", "fingerprint": "", "status": CredentialDisabled}).Error; err != nil {
			return err
		}
	}
	return nil
}

func lockCredentialChannel(tx *gorm.DB, t CredentialTarget) error {
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
		Where("id = ? AND owner_org_id = ?", t.ChannelID, t.OwnerOrgID).Take(&Channel{}).Error; err != nil {
		return ErrCredentialUnavailable
	}
	if t.ConfigID != 0 {
		config := struct{ ID uint64 }{}
		if tx.Table("channel_configs").Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").Where("id = ?", t.ConfigID).Take(&config).Error != nil {
			return ErrCredentialUnavailable
		}
	}
	return nil
}

// Older presets could copy an encrypted envelope into multiple child keys
// or channels. A new lease must cover every mirror of that envelope. If it
// cannot, require the operator to separate the sources before enrollment.
func hasUnprotectedMirror(tx *gorm.DB, t CredentialTarget, enc string) bool {
	var n int64
	if tx.Model(&Channel{}).Where("id <> ? AND credential_enc = ?", t.ChannelID, enc).Count(&n).Error != nil || n != 0 {
		return true
	}
	children := tx.Model(&ChannelCredential{}).Where("credential_enc = ?", enc)
	if t.ConfigID != 0 {
		children = children.Where("channel_id <> ?", t.ChannelID)
	} else {
		children = children.Where("id <> ?", t.CredentialID)
	}
	if children.Count(&n).Error != nil || n != 0 {
		return true
	}
	if tx.Dialector.Name() == "sqlite" && !tx.Migrator().HasTable("channel_configs") {
		return false
	}
	return tx.Table("channel_configs").Where("id <> ? AND api_key_enc = ?", t.ConfigID, enc).Count(&n).Error != nil || n > 0
}

func vertexUsesNativeAuth(ch *Channel) bool {
	headers := strings.TrimSpace(ch.HeaderOverride)
	return ch.Provider == "vertex" && ch.OwnerOrgID == 0 && ch.Converter == "" && ch.UpstreamPath == "" && (headers == "" || headers == "{}")
}

func loadLease(db *gorm.DB, t CredentialTarget) (credentialLease, bool, error) {
	var row credentialLease
	if !hasCredentialLeases(db) {
		return row, false, nil
	}
	err := t.query(db).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, false, nil
	}
	if err != nil {
		return row, false, ErrCredentialUnavailable
	}
	return row, true, nil
}

func (m *CredentialManager) State(ctx context.Context, t CredentialTarget) (CredentialState, error) {
	db := m.db.WithContext(ctx)
	c, ok, err := loadLease(db, t)
	if err != nil || !ok {
		return CredentialState{}, ErrCredentialUnavailable
	}
	now, err := m.clock(db)
	if err != nil {
		return CredentialState{}, err
	}
	return c.projectState(db, now)
}

// With no provider reset timestamp, retain a quota observation briefly.
// The local observation period is not an upstream reset guarantee.
const quotaObservationSeconds = 60

func (c credentialLease) quotaKnown(now int64) bool {
	if c.QuotaRemaining == nil {
		return false
	}
	if c.ResetAt > 0 {
		return now < c.ResetAt
	}
	return now < c.LastSuccess+quotaObservationSeconds
}

func (c credentialLease) projectState(db *gorm.DB, now int64) (CredentialState, error) {
	if !c.quotaKnown(now) {
		c.QuotaRemaining, c.UsageSource, c.ResetAt = nil, "unknown", 0
	}
	if err := c.accountQuery(db.Model(&credentialCooldown{})).Select("model,reset_at").
		Where("model <> '' AND reset_at > ?", now).Order("model").Find(&c.ModelResets).Error; err != nil {
		return CredentialState{}, ErrCredentialUnavailable
	}
	return c.CredentialState, nil
}

func (m *CredentialManager) List(ctx context.Context, channelID, owner uint64) ([]CredentialState, error) {
	db := m.db.WithContext(ctx)
	var rows []credentialLease
	if err := db.Omit("credential_enc", "previous_enc", "token_enc", "lease_owner").
		Where("channel_id = ? AND owner_org_id = ?", channelID, owner).Order("config_id,credential_id").Find(&rows).Error; err != nil {
		return nil, ErrCredentialUnavailable
	}
	now, err := m.clock(db)
	if err != nil {
		return nil, err
	}
	states := make([]CredentialState, 0, len(rows))
	for _, row := range rows {
		state, err := row.projectState(db, now)
		if err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, nil
}

// credentialSource always uses an ownership predicate. A removed key never
// falls back to the old mirror on channels. A config must be an enabled child
// of exactly this channel, and BYOK cannot opt into a platform config.
func credentialSource(tx *gorm.DB, t CredentialTarget) (*Channel, string, error) {
	if t.ChannelID == 0 || t.ConfigID != 0 && (t.CredentialID != 0 || t.OwnerOrgID != 0) {
		return nil, "", ErrCredentialUnavailable
	}
	var ch Channel
	if tx.Where("id = ? AND owner_org_id = ?", t.ChannelID, t.OwnerOrgID).Take(&ch).Error != nil {
		return nil, "", ErrCredentialUnavailable
	}
	switch {
	case t.ConfigID != 0:
		var n int64
		if tx.Table("channel_sub_targets t").Joins("JOIN channel_configs c ON c.id=t.config_id").
			Where("t.channel_id = ? AND t.config_id = ? AND t.status = 1 AND c.status = 1 AND c.api_key_enc <> ''", t.ChannelID, t.ConfigID).Count(&n).Error != nil || n != 1 {
			return nil, "", ErrCredentialUnavailable
		}
		HydrateChannelConfig(tx, &ch, t.ConfigID)
		if ch.SelectedConfigID != t.ConfigID || ch.inheritedCredential || ch.credentialUnavailable {
			return nil, "", ErrCredentialUnavailable
		}
	case t.CredentialID != 0:
		var key ChannelCredential
		if tx.Where("id = ? AND channel_id = ? AND status = ?", t.CredentialID, t.ChannelID, CredentialActive).Take(&key).Error != nil {
			return nil, "", ErrCredentialUnavailable
		}
		return &ch, key.CredentialEnc, nil
	default:
		var n int64
		if tx.Model(&ChannelCredential{}).Where("channel_id = ?", ch.ID).Count(&n).Error != nil || n > 0 {
			return nil, "", ErrCredentialUnavailable
		}
	}
	if ch.CredentialEnc == "" {
		return nil, "", ErrCredentialUnavailable
	}
	return &ch, ch.CredentialEnc, nil
}

func (m *CredentialManager) Enroll(ctx context.Context, t CredentialTarget, kind, project, account string, expires int64) error {
	if m.kr == nil || !credentialProject.MatchString(project) || account == "" || len(account) > 256 {
		return ErrCredentialUnavailable
	}
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCredentialChannel(tx, t); err != nil {
			return err
		}
		ch, enc, err := credentialSource(tx, t)
		if err != nil || ch.Status != 1 || conflictingAuthority(tx, t) {
			return ErrCredentialUnavailable
		}
		if hasUnprotectedMirror(tx, t, enc) {
			return ErrCredentialConflict
		}
		now, err := m.clock(tx)
		if err != nil {
			return err
		}
		value, err := m.kr.Decrypt(enc)
		if err != nil || value == "" {
			return ErrCredentialUnavailable
		}
		switch kind {
		case CredentialAPIKey:
			if ch.Provider == "vertex" || ch.Provider == "bedrock" || expires < 0 || expires > 0 && expires <= now ||
				CloudKeyProvider(ch.Provider) && !ValidCloudCredential(ch.Provider, value) ||
				LegacyTextConverter(ch.Converter) && !ValidLegacyTextCredential(ch.Converter, value) {
				return ErrCredentialUnavailable
			}
		case CredentialVertex:
			_, sa, err := parseVertexCred(value)
			if err != nil || !vertexUsesNativeAuth(ch) || sa.Type != "service_account" || sa.ProjectID != project || sa.TokenURI != gcpDefaultTokenURI || expires != 0 {
				return ErrCredentialUnavailable
			}
			if _, err = parseRSAPrivateKey(sa.PrivateKey); err != nil {
				return ErrCredentialUnavailable
			}
			account = sa.ClientEmail
		default:
			return ErrCredentialUnavailable
		}
		c := credentialLease{LiveChannelID: &t.ChannelID, CredentialState: CredentialState{CredentialTarget: t, Provider: ch.Provider, Project: project, Kind: kind, State: "active", Version: 1, IssuedAt: now, ExpiresAt: expires, UsageSource: "unknown"},
			AccountRef: fmt.Sprintf("%x", sha256.Sum256([]byte(account))), ScopeHash: credentialScope(ch), CredentialEnc: enc}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&c)
		if res.Error != nil {
			return ErrCredentialUnavailable
		}
		if res.RowsAffected != 1 {
			return ErrCredentialConflict
		}
		return nil
	})
}

func (m *CredentialManager) mutate(ctx context.Context, t CredentialTarget, version uint64, fn func(*gorm.DB, *credentialLease, int64) error) error {
	if version == 0 {
		return ErrCredentialConflict
	}
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCredentialChannel(tx, t); err != nil {
			return err
		}
		var c credentialLease
		if err := t.query(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&c).Error; err != nil {
			return ErrCredentialUnavailable
		}
		if c.LiveChannelID == nil || c.Version != version || c.State == "revoked" {
			return ErrCredentialConflict
		}
		now, err := m.clock(tx)
		if err != nil {
			return err
		}
		if err = fn(tx, &c, now); err != nil {
			return err
		}
		c.LeaseOwner, c.LeaseUntil, c.Version = "", 0, version+1
		res := t.query(tx.Model(&credentialLease{})).Where("version = ?", version).Select("*").Updates(&c)
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrCredentialConflict
		}
		return nil
	})
}

func (m *CredentialManager) ChangeState(ctx context.Context, t CredentialTarget, version uint64, state string) error {
	return m.mutate(ctx, t, version, func(tx *gorm.DB, c *credentialLease, now int64) error {
		switch state {
		case "paused":
			if c.State != "active" {
				return ErrCredentialConflict
			}
		case "revoked":
			if err := c.clearSources(tx); err != nil {
				return ErrCredentialUnavailable
			}
			c.RefreshAt, c.ExpiresAt = 0, 0
			c.CredentialEnc, c.TokenEnc, c.PreviousEnc, c.PreviousUntil, c.PreviousExpiresAt = "", "", "", 0, 0
		case "active":
			if c.State != "paused" || c.Kind == CredentialAPIKey && c.ExpiresAt > 0 && c.ExpiresAt <= now {
				return ErrCredentialUnavailable
			}
		default:
			return ErrCredentialUnavailable
		}
		c.State = state
		return nil
	})
}

func (m *CredentialManager) Rotate(ctx context.Context, t CredentialTarget, version uint64, value string, expires, overlap int64) error {
	if m.kr == nil || strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\r\n") || overlap < 0 || overlap > 86400 {
		return ErrCredentialUnavailable
	}
	enc, err := m.kr.Encrypt(value)
	if err != nil {
		return ErrCredentialUnavailable
	}
	return m.mutate(ctx, t, version, func(tx *gorm.DB, c *credentialLease, now int64) error {
		if c.Kind != CredentialAPIKey || expires < 0 || expires > 0 && expires <= now ||
			CloudKeyProvider(c.Provider) && !ValidCloudCredential(c.Provider, value) {
			return ErrCredentialUnavailable
		}
		if err := replaceCredential(tx, c, enc, value); err != nil {
			return err
		}
		c.PreviousEnc, c.PreviousUntil, c.PreviousExpiresAt = c.CredentialEnc, now+overlap, c.ExpiresAt
		if c.ExpiresAt != 0 && c.PreviousUntil > c.ExpiresAt {
			c.PreviousUntil = c.ExpiresAt
		}
		if c.PreviousUntil <= now || c.State != "active" {
			c.PreviousEnc, c.PreviousUntil, c.PreviousExpiresAt = "", 0, 0
		}
		c.CredentialEnc, c.IssuedAt, c.ExpiresAt, c.State = enc, now, expires, "active"
		return nil
	})
}

func (m *CredentialManager) Rollback(ctx context.Context, t CredentialTarget, version uint64) error {
	if m.kr == nil {
		return ErrCredentialUnavailable
	}
	return m.mutate(ctx, t, version, func(tx *gorm.DB, c *credentialLease, now int64) error {
		if c.Kind != CredentialAPIKey || c.PreviousUntil <= now || c.PreviousEnc == "" {
			return ErrCredentialUnavailable
		}
		prior, err := m.kr.Decrypt(c.PreviousEnc)
		if err != nil {
			return ErrCredentialUnavailable
		}
		if err := replaceCredential(tx, c, c.PreviousEnc, prior); err != nil {
			return err
		}
		c.CredentialEnc, c.IssuedAt, c.ExpiresAt, c.State = c.PreviousEnc, now, c.PreviousExpiresAt, "active"
		c.PreviousEnc, c.PreviousUntil, c.PreviousExpiresAt = "", 0, 0
		return nil
	})
}

func replaceCredential(tx *gorm.DB, c *credentialLease, enc, value string) error {
	ch, existing, err := credentialSource(tx, c.CredentialTarget)
	if err != nil || existing != c.CredentialEnc || credentialScope(ch) != c.ScopeHash {
		return ErrCredentialConflict
	}
	if LegacyTextConverter(ch.Converter) && !ValidLegacyTextCredential(ch.Converter, value) {
		return ErrCredentialUnavailable
	}
	fingerprint := CredentialFingerprint(value)
	var update *gorm.DB
	switch {
	case c.ConfigID != 0:
		update = tx.Table("channel_configs").Where("id = ? AND api_key_enc = ?", c.ConfigID, existing).Update("api_key_enc", enc)
		if err := tx.Model(&ChannelCredential{}).Where("channel_id = ? AND credential_enc = ?", ch.ID, existing).
			Updates(map[string]any{"credential_enc": enc, "fingerprint": fingerprint}).Error; err != nil {
			return ErrCredentialConflict
		}
	case c.CredentialID != 0:
		update = tx.Model(&ChannelCredential{}).Where("id = ? AND channel_id = ? AND credential_enc = ?", c.CredentialID, ch.ID, existing).
			Updates(map[string]any{"credential_enc": enc, "fingerprint": fingerprint})
	default:
		update = tx.Model(&Channel{}).Where("id = ? AND owner_org_id = ? AND credential_enc = ?", ch.ID, ch.OwnerOrgID, existing).Update("credential_enc", enc)
	}
	if update.Error != nil || update.RowsAffected != 1 {
		return ErrCredentialConflict
	}
	if c.CredentialID != 0 || c.ConfigID != 0 {
		if err := tx.Model(&Channel{}).Where("id = ? AND owner_org_id = ? AND credential_enc = ?", ch.ID, ch.OwnerOrgID, existing).Update("credential_enc", enc).Error; err != nil {
			return ErrCredentialConflict
		}
	}
	return nil
}

func (c credentialLease) validAt(now int64) bool {
	if c.LiveChannelID == nil || c.State != "active" || c.CooldownUntil > now || c.CredentialEnc == "" {
		return false
	}
	if c.quotaKnown(now) && *c.QuotaRemaining <= 0 {
		return false
	}
	switch c.Kind {
	case CredentialAPIKey:
		return c.ExpiresAt == 0 || now < c.ExpiresAt
	case CredentialVertex:
		return c.Provider == "vertex" && c.OwnerOrgID == 0
	default:
		return false
	}
}

func (c credentialLease) accountQuery(db *gorm.DB) *gorm.DB {
	return db.Where("owner_org_id = ? AND provider = ? AND project = ? AND account_ref = ?", c.OwnerOrgID, c.Provider, c.Project, c.AccountRef)
}

// New observations use the deployment name. Read both that and the
// historical public name, plus any account-wide cooldown.
func (c credentialLease) available(tx *gorm.DB, now int64, models ...string) bool {
	if !c.validAt(now) {
		return false
	}
	var n int64
	err := c.accountQuery(tx.Model(&credentialCooldown{})).Where("model IN ? AND reset_at > ?", append([]string{""}, models...), now).Count(&n).Error
	return err == nil && n == 0
}

// test a credential locally, without disclosing a token or contacting an API.
func (m *CredentialManager) Test(ctx context.Context, t CredentialTarget) error {
	if m.kr == nil {
		return ErrCredentialUnavailable
	}
	db := m.db.WithContext(ctx)
	ch, enc, err := credentialSource(db, t)
	if err != nil {
		return err
	}
	c, managed, err := loadLease(db, t)
	if err != nil || !managed || ch.Status != 1 || c.CredentialEnc != enc || c.ScopeHash != credentialScope(ch) || conflictingAuthority(db, t) {
		return ErrCredentialUnavailable
	}
	now, err := m.clock(db)
	if err != nil || !c.available(db, now) {
		return ErrCredentialUnavailable
	}
	value, err := m.kr.Decrypt(enc)
	if err != nil || value == "" {
		return ErrCredentialUnavailable
	}
	if CloudKeyProvider(ch.Provider) && (!ch.validCloudKeyRoute() || !ValidCloudCredential(ch.Provider, value)) ||
		LegacyTextConverter(ch.Converter) && (!ValidLegacyTextTarget(ch) || !ValidLegacyTextCredential(ch.Converter, value)) {
		return ErrCredentialUnavailable
	}
	if ch.Provider == "vertex" {
		_, sa, e := parseVertexCred(value)
		if e != nil || sa.TokenURI != gcpDefaultTokenURI {
			return ErrCredentialUnavailable
		}
		if _, e = parseRSAPrivateKey(sa.PrivateKey); e != nil {
			return ErrCredentialUnavailable
		}
	}
	return nil
}
