package relay

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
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

// CredentialForVertexOmni narrows only new, unpinned jobs. Apply the region
// check to current authorized slots before weighting or advancing the cursor.
// No token is requested. AuthorizeVeo still verifies the selected account.
func CredentialForVertexOmni(ctx context.Context, db *gorm.DB, ch *Channel, orgID uint64, model string, open func(string) (string, error)) (uint64, string, bool) {
	if ch == nil || !ch.AllowsVertexOmni(model) || open == nil {
		return 0, "", false
	}
	global := func(enc string) bool {
		plain, err := open(enc)
		if err != nil {
			return false
		}
		region, sa, err := parseVertexCred(plain)
		return err == nil && region == "global" && cloudProject.MatchString(sa.ProjectID)
	}
	return NewCredentialManager(db, nil).selectEligible(ctx, ch, orgID, 0, model, global)
}

// CredentialForContinuation pins a historical single-key task to the
// original channel mirror. If a migration created child keys, exactly one
// must have the same encrypted value. Never sample a new account to resume.
func CredentialForContinuation(ctx context.Context, db *gorm.DB, ch *Channel, orgID, pin uint64, model string) (uint64, string, bool) {
	if ch == nil || ch.credentialUnavailable || ch.SelectedConfigID != 0 && strings.TrimSpace(ch.CredentialEnc) == "" || ch.ID == 0 || (ch.OwnerOrgID != 0 && ch.OwnerOrgID != orgID) {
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

// PreviousContinuationCredential is only for a durable task whose saved
// account proof rejected the current value. Selection never offers a previous
// key for new work, and a suspended or expired lease cannot be revived here.
func PreviousContinuationCredential(ctx context.Context, db *gorm.DB, ch *Channel, orgID, id uint64, model, current string) (string, bool) {
	if ch == nil || current == "" {
		return "", false
	}
	lease, ok, err := loadLease(db.WithContext(ctx), credentialTarget(ch, id))
	if err != nil || !ok || lease.Kind != CredentialAPIKey || lease.CredentialEnc != current || lease.PreviousEnc == "" {
		return "", false
	}
	if ValidateDispatchCredential(ctx, db, ch, orgID, id, model, lease.PreviousEnc) != nil {
		return "", false
	}
	return lease.PreviousEnc, true
}

// directSlot is one read of the current, unmanaged single-account case.
// Selection and final validation intentionally perform separate primary
// reads. The value must not be cached or reused across that boundary.
type directSlot struct {
	parentStatus      int8
	provider, baseURL string
	id                uint64
	status            int8
	enc               string
}

// directSlotQuery writes the fixed parts in blocks. AddVar still delegates
// both parameters to GORM and the active PostgreSQL binder.
type directSlotQuery struct {
	channelID, ownerOrgID uint64
	withGeneration        bool
}

const directSlotColumns = `SELECT c.status,c.provider,c.base_url,COALESCE(k.id,0),
            CASE WHEN k.id IS NULL THEN 1 ELSE k.status END,
            CASE WHEN k.id IS NULL THEN c.credential_enc ELSE k.credential_enc END`
const directSlotSource = ` channels c LEFT JOIN channel_credentials k ON k.channel_id=c.id
        WHERE c.id=`

// Include disabled entries when testing cardinality. A revoked lease,
// another owner's lease or even an inactive child forbids the mirror.
const directSlotUnmanaged = ` AND (k.id IS NULL OR k.id>0)
          AND NOT EXISTS (SELECT 1 FROM credential_leases WHERE channel_id=c.id)
          AND NOT EXISTS (SELECT 1 FROM channel_credentials WHERE channel_id=c.id OFFSET 1)`

func (q directSlotQuery) Build(b clause.Builder) {
	if q.withGeneration {
		b.WriteString(directSlotColumns + ",g.revision,g.access_revision FROM route_generation g CROSS JOIN" + directSlotSource)
	} else {
		b.WriteString(directSlotColumns + " FROM" + directSlotSource)
	}
	b.AddVar(b, q.channelID)
	b.WriteString(" AND c.owner_org_id=")
	b.AddVar(b, q.ownerOrgID)
	if q.withGeneration {
		b.WriteString(directSlotUnmanaged + " AND g.singleton=1")
	} else {
		b.WriteString(directSlotUnmanaged)
	}
}

func readDirectSlot(db *gorm.DB, ch *Channel, generation *routeGeneration) (directSlot, bool, error) {
	var slot directSlot
	if db.Dialector.Name() != "postgres" || ch.SelectedConfigID != 0 || ch.inheritedCredential || len(ch.Credentials) > 1 {
		return slot, false, nil
	}
	row := db.Raw("?", directSlotQuery{
		channelID: ch.ID, ownerOrgID: ch.OwnerOrgID, withGeneration: generation != nil,
	}).Row()
	if row == nil {
		return slot, false, ErrCredentialUnavailable
	}
	fields := []any{&slot.parentStatus, &slot.provider, &slot.baseURL, &slot.id, &slot.status, &slot.enc}
	if generation != nil {
		fields = append(fields, &generation.Revision, &generation.AccessRevision)
	}
	err := row.Scan(fields...)
	if errors.Is(err, sql.ErrNoRows) {
		return slot, false, nil
	}
	if err != nil {
		return slot, false, ErrCredentialUnavailable
	}
	return slot, true, nil
}

func (s directSlot) selectKey(ch *Channel, pin uint64) (uint64, string, bool) {
	if s.status != CredentialActive || pin != 0 && pin != s.id {
		return 0, "", false
	}
	if len(ch.Credentials) > 0 {
		requested := ch.Credentials[0]
		if s.id == 0 || requested.ID != s.id || requested.ChannelID != ch.ID || requested.Status != CredentialActive {
			return 0, "", false
		}
	}
	if s.id == 0 {
		// A legacy channel's key belongs to the pinned routing snapshot.
		if ch.CredentialEnc == "" || ch.CredentialEnc != s.enc {
			return 0, "", false
		}
	}
	return s.id, s.enc, true
}

func (m *CredentialManager) selectForDispatch(ctx context.Context, ch *Channel, orgID, pin uint64, model string) (uint64, string, bool) {
	return m.selectEligible(ctx, ch, orgID, pin, model, nil)
}

func (m *CredentialManager) selectEligible(ctx context.Context, ch *Channel, orgID, pin uint64, model string, accepts func(string) bool) (uint64, string, bool) {
	if ch == nil || ch.credentialUnavailable || ch.SelectedConfigID != 0 && strings.TrimSpace(ch.CredentialEnc) == "" || ch.ID == 0 || ch.OwnerOrgID != 0 && ch.OwnerOrgID != orgID || ctx.Err() != nil {
		return 0, "", false
	}
	db := m.db.WithContext(ctx)
	if slot, direct, err := readDirectSlot(db, ch, nil); err != nil {
		return 0, "", false
	} else if direct {
		id, enc, ok := slot.selectKey(ch, pin)
		if ok && accepts != nil && !accepts(enc) {
			return 0, "", false
		}
		return id, enc, ok
	}
	var choices []ChannelCredential
	if ch.SelectedConfigID != 0 {
		if pin != 0 || ch.CredentialEnc == "" || ch.OwnerOrgID != 0 {
			return 0, "", false
		}
		if ch.inheritedCredential {
			if _, _, err := m.dispatchSource(db, ch, 0); err != nil {
				return 0, "", false
			}
		}
		choices = []ChannelCredential{{ChannelID: ch.ID, CredentialEnc: ch.CredentialEnc, Status: CredentialActive}}
	} else {
		query := db.Where("channel_id = ? AND status = ?", ch.ID, CredentialActive)
		if pin != 0 {
			query = query.Where("id = ?", pin)
		}
		// The live lookup can revoke an account; it must not add a key that
		// the attempt cursor already removed (or a newly enrolled account).
		if len(ch.Credentials) > 0 {
			ids := make([]uint64, 0, len(ch.Credentials))
			for _, slot := range ch.Credentials {
				if slot.ID != 0 && slot.ChannelID == ch.ID && slot.Status == CredentialActive {
					ids = append(ids, slot.ID)
				}
			}
			if len(ids) == 0 {
				return 0, "", false
			}
			query = query.Where("id IN ?", ids)
		}
		if err := query.Order("id").Find(&choices).Error; err != nil {
			return 0, "", false
		}
		if len(choices) == 0 {
			if pin != 0 || len(ch.Credentials) > 0 {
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
		target := credentialTarget(ch, pin)
		if conflictingAuthority(db, target) {
			return 0, "", false
		}
		var leases []credentialLease
		if db.Where("channel_id = ? AND config_id = ? AND owner_org_id = ?", ch.ID, target.ConfigID, ch.OwnerOrgID).Find(&leases).Error != nil {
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
				slot := credentialTarget(ch, key.ID).CredentialID
				lease, managed := byKey[slot]
				if !managed {
					if slot == 0 {
						continue
					} // a removed managed child cannot revive the mirror
				} else if lease.Provider != ch.Provider || lease.ScopeHash != leaseScope(ch) || ch.inheritedCredential && key.CredentialEnc != lease.CredentialEnc || !lease.available(db, now, model, ch.UpstreamModel(model)) {
					continue
				} else {
					key.CredentialEnc = lease.CredentialEnc
				}
				eligible = append(eligible, key)
			}
			choices = eligible
		}
	}
	if accepts != nil {
		suitable := choices[:0]
		for _, entry := range choices {
			if accepts(entry.CredentialEnc) {
				suitable = append(suitable, entry)
			}
		}
		choices = suitable
	}
	return selectCredentialFrom(ch, choices)
}

// Reconstruct the grant from primary storage, including membership and the
// exact backing slot. A child with its own key never falls back to this path.
func (m *CredentialManager) dispatchSource(tx *gorm.DB, ch *Channel, id uint64) (*Channel, string, error) {
	source, enc, err := credentialSource(tx, credentialTarget(ch, id))
	if err != nil || !ch.inheritedCredential {
		return source, enc, err
	}
	if id != 0 || ch.SelectedConfigID == 0 || ch.OwnerOrgID != 0 || source.Status != 1 ||
		source.CredentialEnc != enc || ch.CredentialEnc != enc || credentialScope(source) != ch.inheritedScope ||
		!m.AllowsUnmanagedAccess(tx.Statement.Context, 0, ch.SelectedConfigID) {
		return nil, "", ErrCredentialUnavailable
	}
	current := *source
	HydrateChannelConfig(tx, &current, ch.SelectedConfigID)
	if current.credentialUnavailable || !current.inheritedCredential || current.inheritedSlot != ch.inheritedSlot ||
		credentialScope(&current) != credentialScope(ch) {
		return nil, "", ErrCredentialUnavailable
	}
	return source, enc, nil
}

func ValidateDispatchCredential(ctx context.Context, db *gorm.DB, ch *Channel, orgID, credentialID uint64, model, enc string) error {
	return NewCredentialManager(db, nil).validate(ctx, ch, orgID, credentialID, model, enc)
}

func (m *CredentialManager) validate(ctx context.Context, ch *Channel, orgID, id uint64, model, enc string) error {
	return m.validateSource(ctx, ch, orgID, id, model, enc, false, nil)
}

// CredentialDispatch binds only the response observation to the last check.
// It cannot grant a permit. Use one value per attempt and never share it
// between concurrent requests. The zero value uses full response validation.
type CredentialDispatch struct {
	// The fast path is reserved for a single slot verified atomically.
	unmanaged CredentialTarget
	// Multiple accounts and configurations require the full authority check.
	// Remember a missing lease only after that check has succeeded.
	unleasedAfterCheck *CredentialTarget
}

func (d *CredentialDispatch) Validate(ctx context.Context, db *gorm.DB, ch *Channel, orgID, id uint64, model, enc string) error {
	return NewCredentialManager(db, nil).validateSource(ctx, ch, orgID, id, model, enc, false, d)
}

func validCredentialInput(ctx context.Context, ch *Channel, orgID uint64, enc string) bool {
	return ctx.Err() == nil && ch != nil && ch.ID != 0 && enc != "" && (ch.OwnerOrgID == 0 || ch.OwnerOrgID == orgID)
}

func (s directSlot) validate(ch *Channel, id uint64, enc string, diagnostic bool) error {
	if s.id != id || s.status != CredentialActive || s.enc != enc ||
		s.parentStatus == 0 && !(diagnostic && ch.OwnerOrgID == 0) ||
		s.provider != ch.Provider || s.baseURL != ch.BaseURL {
		return ErrCredentialUnavailable
	}
	return nil
}

// The existing admin diagnostic may reach a disabled platform channel with
// unmanaged credentials. Production, BYOK and managed slots never opt in.
func (m *CredentialManager) validateSource(ctx context.Context, ch *Channel, orgID, id uint64, model, enc string, diagnostic bool, observation *CredentialDispatch) error {
	if observation != nil {
		*observation = CredentialDispatch{}
	}
	if !validCredentialInput(ctx, ch, orgID, enc) {
		return ErrCredentialUnavailable
	}
	tx := m.db.WithContext(ctx)
	if slot, direct, err := readDirectSlot(tx, ch, nil); err != nil {
		return err
	} else if direct {
		err = slot.validate(ch, id, enc, diagnostic)
		if err == nil && observation != nil {
			observation.unmanaged = credentialTarget(ch, id)
		}
		return err
	}
	target := credentialTarget(ch, id)
	lease, managed, err := loadLease(tx, target)
	if err != nil {
		return err
	}
	current, credential, err := m.dispatchSource(tx, ch, id)
	allowDisabled := diagnostic && !managed && ch.OwnerOrgID == 0 && ch.SelectedConfigID == 0
	if err != nil || current.Status == 0 && !allowDisabled || credentialScope(current) != leaseScope(ch) || hasCredentialLeases(tx) && conflictingAuthority(tx, target) {
		return ErrCredentialUnavailable
	}
	if !managed {
		if enc != credential {
			return ErrCredentialUnavailable
		}
		if target.CredentialID == 0 && target.ConfigID == 0 && hasCredentialLeases(tx) {
			var children int64
			if tx.Model(&credentialLease{}).Where("channel_id = ? AND owner_org_id = ? AND config_id = 0", ch.ID, ch.OwnerOrgID).Count(&children).Error != nil || children > 0 {
				return ErrCredentialUnavailable
			}
		}
		if observation != nil {
			observation.unleasedAfterCheck = &target
		}
		return nil
	}
	now, err := m.clock(tx)
	if err != nil || current.Status != 1 || lease.ScopeHash != leaseScope(ch) || lease.Provider != ch.Provider || lease.CredentialEnc != credential || !lease.available(tx, now, model, ch.UpstreamModel(model)) {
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

func throttleScope(response *http.Response, expected string) bool {
	values := response.Header.Values("X-RateLimit-Scope")
	return len(values) == 1 && strings.EqualFold(strings.TrimSpace(values[0]), expected)
}
func isModelThrottle(response *http.Response) bool { return throttleScope(response, "model") }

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

// Only the authenticated upstream is authoritative for credential state.
// A CDN may reject its own signed link after a credential-free redirect.
func (ch *Channel) AuthorizesMediaResponse(req *http.Request) bool {
	if ch == nil || req == nil || req.Header.Get("Authorization") == "" && req.Header.Get("X-Goog-Api-Key") == "" {
		return false
	}
	base, err := url.Parse(ch.BaseURL)
	if err != nil {
		return false
	}
	origin, ok := redirectOrigin(base)
	actual, valid := redirectOrigin(req.URL)
	return ok && valid && origin == actual
}

func (b *retryBudget) recordCredentialResponse(ctx context.Context, db *gorm.DB, ch *Channel, id uint64, model, enc string, response *http.Response) bool {
	return b.CredentialDispatch.Record(ctx, db, ch, id, model, enc, response)
}

// Record never transfers a pre-enrollment success to a new lease. A 401
// or 429 still reaches the existing revocation and throttle handling.
func (d CredentialDispatch) Record(ctx context.Context, db *gorm.DB, ch *Channel, id uint64, model, enc string, response *http.Response) bool {
	if response != nil && ch != nil && (response.StatusCode == http.StatusSwitchingProtocols || response.StatusCode >= 200 && response.StatusCode < 300) {
		target := credentialTarget(ch, id)
		if target.ChannelID != 0 && (d.unmanaged == target || d.unleasedAfterCheck != nil && *d.unleasedAfterCheck == target) {
			return false
		}
	}
	return RecordCredentialResponse(ctx, db, ch, id, model, enc, response)
}

// RecordCredentialResponse consumes status and allowlisted headers only. No
// caller should parse or log an upstream error body to infer quota scope.
// RecordCredentialResponse returns true only when an explicit account
// throttle was durably enforced for this exact managed identity. Ambiguous
// or unavailable state cannot narrow the origin-wide cooldown.
func RecordCredentialResponse(ctx context.Context, db *gorm.DB, ch *Channel, id uint64, model, enc string, response *http.Response) (accountLimited bool) {
	if response == nil || ch == nil {
		return false
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	limited, err := NewCredentialManager(db, nil).record(writeCtx, ch, id, model, enc, response)
	return err == nil && limited
}

// A current key and its overlap predecessor can each fail independently.
// Serialize the changes with rotation and rollback. A pause of the current
// version must not discard a late rejection of the previous one.
func recordUnauthorized(db *gorm.DB, ch *Channel, target CredentialTarget, enc string, response *http.Response) error {
	if enc == "" {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		c, managed, err := loadLease(tx.Clauses(clause.Locking{Strength: "UPDATE"}), target)
		if err != nil || !managed || c.ScopeHash != leaseScope(ch) || c.State != "active" && c.State != "paused" {
			return err
		}
		if c.Kind == CredentialVertex && (response.Request == nil || !vertexGrantMatches(response.Request.Context(), c)) {
			return nil
		}
		updates := map[string]any{"version": gorm.Expr("version + 1")}
		switch {
		case enc == c.PreviousEnc:
			updates["previous_until"], updates["previous_enc"], updates["previous_expires_at"] = 0, "", 0
		case enc == c.CredentialEnc && c.State == "active":
			updates["state"], updates["lease_owner"], updates["lease_until"] = "paused", "", 0
			if c.Kind == CredentialVertex {
				updates["token_enc"], updates["expires_at"], updates["refresh_at"] = "", 0, 0
			}
		default:
			return nil
		}
		res := target.query(tx.Model(&credentialLease{})).Where("version = ? AND state = ?", c.Version, c.State).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrCredentialConflict
		}
		return nil
	})
}

func (m *CredentialManager) record(ctx context.Context, ch *Channel, id uint64, model, enc string, response *http.Response) (accountLimited bool, err error) {
	if response == nil || ch == nil {
		return false, nil
	}
	status := response.StatusCode
	if status != http.StatusSwitchingProtocols && status != 401 && status != 429 && (status < 200 || status >= 300) {
		return false, nil
	}
	tx := m.db.WithContext(ctx)
	target := credentialTarget(ch, id)
	if status == http.StatusUnauthorized {
		return false, recordUnauthorized(tx, ch, target, enc, response)
	}
	c, managed, err := loadLease(tx, target)
	if err != nil || !managed || c.State != "active" || c.ScopeHash != leaseScope(ch) {
		return false, err
	}
	if c.Kind == CredentialVertex && (response.Request == nil || !vertexGrantMatches(response.Request.Context(), c)) {
		return false, nil // a delayed response for a superseded token
	}
	now, err := m.clock(tx)
	if err != nil {
		return false, err
	}
	updates := map[string]any{}
	if status == http.StatusTooManyRequests {
		if enc != c.CredentialEnc && enc != c.PreviousEnc {
			return false, nil
		}
		if model != "" && isModelThrottle(response) {
			model = ch.UpstreamModel(model)
		} else {
			model = ""
		}
		reset := credentialReset(response, now)
		if reset == 0 {
			reset = now + quotaObservationSeconds
		}
		row := credentialCooldown{OwnerOrgID: ch.OwnerOrgID, Provider: c.Provider, Project: c.Project, AccountRef: c.AccountRef, Model: model, ResetAt: reset}
		err = tx.Transaction(func(db *gorm.DB) error {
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
		return err == nil && c.AccountRef != "" && throttleScope(response, "account"), err
	}
	if enc != c.CredentialEnc {
		return false, nil
	}
	updates["last_success"] = now
	if n, e := strconv.ParseInt(response.Header.Get("X-RateLimit-Remaining"), 10, 64); e == nil && n >= 0 && !strings.EqualFold(response.Header.Get("X-RateLimit-Scope"), "model") {
		updates["quota_remaining"], updates["usage_source"], updates["reset_at"] = n, "response_headers", credentialReset(response, now)
	} else if c.ResetAt <= now {
		// A response lacking quota evidence cannot renew the old observation.
		updates["quota_remaining"], updates["usage_source"], updates["reset_at"] = nil, "unknown", 0
	}
	return false, target.query(tx.Model(&credentialLease{})).Where("version = ? AND state = ?", c.Version, "active").Updates(updates).Error
}
