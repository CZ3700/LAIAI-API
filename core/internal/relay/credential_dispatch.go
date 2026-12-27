package relay

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CredentialForDispatch returns only an encrypted value. A non-zero pin is
// strict: never change account, channel or project to salvage a continuation.
func CredentialForDispatch(ctx context.Context, db *gorm.DB, ch *Channel, orgID, pinnedCredentialID uint64, model string) (uint64, string, bool) {
	return NewCredentialManager(db, nil).selectForDispatch(ctx, ch, orgID, pinnedCredentialID, model)
}

// CredentialForContinuation pins a historical single-key task to the
// original channel mirror. If a migration created child keys, exactly one
// must have the same encrypted value. Never sample a new account to resume.
func CredentialForContinuation(ctx context.Context, db *gorm.DB, ch *Channel, orgID, pin uint64, model string) (uint64, string, bool) {
	if ch == nil || ch.ID == 0 || (ch.OwnerOrgID != 0 && ch.OwnerOrgID != orgID) {
		return 0, "", false
	}
	if pin != 0 || ch.SelectedConfigID != 0 {
		return CredentialForDispatch(ctx, db, ch, orgID, pin, model)
	}
	var matches []ChannelCredential
	if ch.CredentialEnc == "" || db.WithContext(ctx).Select("id,status").
		Where("channel_id = ? AND credential_enc = ?", ch.ID, ch.CredentialEnc).
		Limit(2).Find(&matches).Error != nil || len(matches) > 1 {
		return 0, "", false
	}
	if len(matches) == 1 {
		if matches[0].Status != CredentialActive {
			return 0, "", false
		}
		pin = matches[0].ID
	}
	id, enc, ok := CredentialForDispatch(ctx, db, ch, orgID, pin, model)
	if !ok || id != pin || enc != ch.CredentialEnc {
		return 0, "", false
	}
	return id, enc, true
}

func (m *CredentialManager) selectForDispatch(ctx context.Context, ch *Channel, orgID, pin uint64, model string) (uint64, string, bool) {
	if ch == nil || ch.ID == 0 || ch.OwnerOrgID != 0 && ch.OwnerOrgID != orgID || ctx.Err() != nil {
		return 0, "", false
	}
	db := m.db.WithContext(ctx)
	var choices []ChannelCredential
	if ch.SelectedConfigID != 0 {
		if pin != 0 || ch.CredentialEnc == "" {
			return 0, "", false
		}
		choices = []ChannelCredential{{ChannelID: ch.ID, CredentialEnc: ch.CredentialEnc, Status: CredentialActive}}
	} else {
		query := db.Where("channel_id = ? AND status = ?", ch.ID, CredentialActive)
		if pin != 0 {
			query = query.Where("id = ?", pin)
		}
		if err := query.Order("id").Find(&choices).Error; err != nil {
			return 0, "", false
		}
		if len(choices) == 0 {
			if pin != 0 {
				return 0, "", false
			}
			_, enc, ok := legacyCredential(db, ch)
			if !ok {
				return 0, "", false
			}
			choices = []ChannelCredential{{ChannelID: ch.ID, CredentialEnc: enc, Status: CredentialActive}}
		}
	}
	if hasCredentialLeases(db) {
		if conflictingAuthority(db, credentialTarget(ch, pin)) {
			return 0, "", false
		}
		var leases []credentialLease
		if db.Where("channel_id = ? AND config_id = ? AND owner_org_id = ?", ch.ID, ch.SelectedConfigID, ch.OwnerOrgID).Find(&leases).Error != nil {
			return 0, "", false
		}
		if len(leases) > 0 {
			now, err := m.clock(db)
			if err != nil {
				return 0, "", false
			}
			byKey := make(map[uint64]credentialLease, len(leases))
			for _, c := range leases {
				byKey[c.CredentialID] = c
			}
			eligible := choices[:0]
			for _, key := range choices {
				lease, managed := byKey[key.ID]
				if !managed {
					if key.ID == 0 {
						continue
					} // a removed managed child cannot revive the mirror
				} else if lease.Provider != ch.Provider || lease.ScopeHash != credentialScope(ch) || !lease.available(db, model, now) {
					continue
				} else {
					key.CredentialEnc = lease.CredentialEnc
				}
				eligible = append(eligible, key)
			}
			choices = eligible
		}
	}
	return selectCredentialFrom(ch, choices)
}

func ValidateDispatchCredential(ctx context.Context, db *gorm.DB, ch *Channel, orgID, credentialID uint64, model, enc string) error {
	return NewCredentialManager(db, nil).validate(ctx, ch, orgID, credentialID, model, enc)
}

func (m *CredentialManager) validate(ctx context.Context, ch *Channel, orgID, id uint64, model, enc string) error {
	return m.validateSource(ctx, ch, orgID, id, model, enc, false)
}

// The existing admin diagnostic may reach a disabled platform channel with
// unmanaged credentials. Production, BYOK and managed slots never opt in.
func (m *CredentialManager) validateSource(ctx context.Context, ch *Channel, orgID, id uint64, model, enc string, diagnostic bool) error {
	if ctx.Err() != nil || ch == nil || ch.ID == 0 || enc == "" || ch.OwnerOrgID != 0 && ch.OwnerOrgID != orgID {
		return ErrCredentialUnavailable
	}
	tx := m.db.WithContext(ctx)
	target := credentialTarget(ch, id)
	lease, managed, err := loadLease(tx, target)
	if err != nil {
		return err
	}
	current, credential, err := credentialSource(tx, target)
	allowDisabled := diagnostic && !managed && ch.OwnerOrgID == 0 && ch.SelectedConfigID == 0
	if err != nil || current.Status == 0 && !allowDisabled || credentialScope(current) != credentialScope(ch) || hasCredentialLeases(tx) && conflictingAuthority(tx, target) {
		return ErrCredentialUnavailable
	}
	if !managed {
		if enc != credential {
			return ErrCredentialUnavailable
		}
		if id == 0 && ch.SelectedConfigID == 0 && hasCredentialLeases(tx) {
			var children int64
			if tx.Model(&credentialLease{}).Where("channel_id = ? AND owner_org_id = ? AND config_id = 0", ch.ID, ch.OwnerOrgID).Count(&children).Error != nil || children > 0 {
				return ErrCredentialUnavailable
			}
		}
		return nil
	}
	now, err := m.clock(tx)
	if err != nil || current.Status != 1 || lease.ScopeHash != credentialScope(ch) || lease.Provider != ch.Provider || lease.CredentialEnc != credential || !lease.available(tx, model, now) {
		return ErrCredentialUnavailable
	}
	if lease.Kind == CredentialVertex && (!vertexUsesNativeAuth(current) || !vertexUsesNativeAuth(ch) || lease.ExpiresAt <= now || lease.TokenEnc == "" || !vertexGrantMatches(ctx, lease)) {
		return ErrCredentialUnavailable
	}
	if enc == lease.CredentialEnc || enc == lease.PreviousEnc && lease.PreviousUntil > now {
		return nil
	}
	return ErrCredentialUnavailable
}

func credentialReset(response *http.Response, now int64) int64 {
	raw := strings.TrimSpace(response.Header.Get("Retry-After"))
	if n, e := strconv.ParseInt(raw, 10, 32); e == nil && n > 0 {
		return now + min(n, int64(86400))
	}
	if t, e := http.ParseTime(raw); e == nil && t.Unix() > now {
		return min(t.Unix(), now+86400)
	}
	if n, e := strconv.ParseInt(response.Header.Get("X-RateLimit-Reset"), 10, 64); e == nil && n > now {
		return min(n, now+86400)
	}
	return 0
}

// RecordCredentialResponse consumes status and allowlisted headers only. No
// caller should parse or log an upstream error body to infer quota scope.
func RecordCredentialResponse(ctx context.Context, db *gorm.DB, ch *Channel, id uint64, model, enc string, response *http.Response) {
	if response == nil || ch == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = NewCredentialManager(db, nil).record(writeCtx, ch, id, model, enc, response)
}

func (m *CredentialManager) record(ctx context.Context, ch *Channel, id uint64, model, enc string, response *http.Response) error {
	if response == nil || ch == nil {
		return nil
	}
	status := response.StatusCode
	if status != 401 && status != 429 && (status < 200 || status >= 300) {
		return nil
	}
	tx := m.db.WithContext(ctx)
	target := credentialTarget(ch, id)
	c, managed, err := loadLease(tx, target)
	if err != nil || !managed || c.State != "active" || c.ScopeHash != credentialScope(ch) {
		return err
	}
	if c.Kind == CredentialVertex && (response.Request == nil || !vertexGrantMatches(response.Request.Context(), c)) {
		return nil // e.g. a delayed 401 for a superseded token
	}
	now, err := m.clock(tx)
	if err != nil {
		return err
	}
	updates := map[string]any{}
	switch {
	case status == 401:
		if enc == c.PreviousEnc && enc != "" {
			updates["previous_until"], updates["previous_enc"], updates["previous_expires_at"] = 0, "", 0
		} else if enc == c.CredentialEnc {
			updates["state"], updates["lease_owner"], updates["lease_until"] = "paused", "", 0
			if c.Kind == CredentialVertex {
				updates["token_enc"], updates["expires_at"], updates["refresh_at"] = "", 0, 0
			}
		} else {
			return nil
		}
		updates["version"] = gorm.Expr("version + 1")
	case status == 429:
		if enc != c.CredentialEnc && enc != c.PreviousEnc {
			return nil
		}
		if !strings.EqualFold(response.Header.Get("X-RateLimit-Scope"), "model") {
			model = ""
		}
		reset := credentialReset(response, now)
		if reset == 0 {
			reset = now + quotaObservationSeconds
		}
		row := credentialCooldown{OwnerOrgID: ch.OwnerOrgID, Provider: c.Provider, Project: c.Project, AccountRef: c.AccountRef, Model: model, ResetAt: reset}
		return tx.Transaction(func(db *gorm.DB) error {
			res := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "owner_org_id"}, {Name: "provider"}, {Name: "project"}, {Name: "account_ref"}, {Name: "model"}},
				DoUpdates: clause.Assignments(map[string]any{"reset_at": gorm.Expr("CASE WHEN credential_cooldowns.reset_at > EXCLUDED.reset_at THEN credential_cooldowns.reset_at ELSE EXCLUDED.reset_at END")})}).Create(&row)
			if res.Error != nil {
				return res.Error
			}
			if model != "" {
				return nil
			}
			return c.accountQuery(db.Model(&credentialLease{})).Where("cooldown_until < ?", reset).Update("cooldown_until", reset).Error
		})
	default:
		if enc != c.CredentialEnc {
			return nil
		}
		updates["last_success"] = now
		if n, e := strconv.ParseInt(response.Header.Get("X-RateLimit-Remaining"), 10, 64); e == nil && n >= 0 && !strings.EqualFold(response.Header.Get("X-RateLimit-Scope"), "model") {
			updates["quota_remaining"], updates["usage_source"], updates["reset_at"] = n, "response_headers", credentialReset(response, now)
		} else if c.ResetAt <= now {
			// A response lacking quota evidence cannot renew the old observation.
			updates["quota_remaining"], updates["usage_source"], updates["reset_at"] = nil, "unknown", 0
		}
	}
	return target.query(tx.Model(&credentialLease{})).Where("version = ? AND state = ?", c.Version, "active").Updates(updates).Error
}
