package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"sync/atomic"
	"time"
)

// Refresh between 75% and 85% of the lifetime. Per-slot jitter keeps
// independent projects from renewing on exactly the same second.
func refreshAt(now, ttl int64, seed string) int64 {
	h := sha256.Sum256([]byte(seed))
	return now + max(int64(1), ttl*(75+int64(h[0]%11))/100)
}

// Refresh is a versioned operator action. Normal traffic may use a
// still-valid token after a failed exchange. That fallback must never be
// reported to an operator as a successful renewal.
func (m *CredentialManager) Refresh(ctx context.Context, target CredentialTarget, version uint64) error {
	if version == 0 {
		return ErrCredentialConflict
	}
	current, ok, err := loadLease(m.db.WithContext(ctx), target)
	if err != nil || !ok || current.Kind != CredentialVertex {
		return ErrCredentialUnavailable
	}
	if current.Version != version {
		return ErrCredentialConflict
	}
	if _, err = m.accessToken(ctx, target, true, version); err != nil {
		return err
	}
	latest, ok, err := loadLease(m.db.WithContext(ctx), target)
	if err != nil || !ok || latest.Version <= version || latest.State != "active" || latest.TokenEnc == "" {
		return ErrCredentialUnavailable
	}
	return nil
}

func (m *CredentialManager) AccessToken(ctx context.Context, target CredentialTarget, force bool) (string, error) {
	return m.accessToken(ctx, target, force, 0)
}

func (m *CredentialManager) accessToken(ctx context.Context, target CredentialTarget, force bool, expected uint64) (string, error) {
	if m.kr == nil {
		return "", ErrCredentialUnavailable
	}
	id := fmt.Sprintf("%d/%d/%d/%d", target.OwnerOrgID, target.ChannelID, target.ConfigID, target.CredentialID)
	result := m.flights.DoChan(id, func() (any, error) {
		deadline, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		return m.refreshToken(deadline, target, force, expected)
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	}
}

func (m *CredentialManager) usableToken(c credentialLease, now int64) (string, error) {
	if !c.validAt(now) || c.ExpiresAt <= now || c.TokenEnc == "" {
		return "", ErrCredentialUnavailable
	}
	token, err := m.kr.Decrypt(c.TokenEnc)
	if err != nil || token == "" {
		return "", ErrCredentialUnavailable
	}
	return token, nil
}

func (m *CredentialManager) refreshToken(ctx context.Context, target CredentialTarget, force bool, expected uint64) (string, error) {
	tx := m.db.WithContext(ctx)
	for {
		c, ok, err := loadLease(tx, target)
		if err != nil || !ok || c.Kind != CredentialVertex {
			return "", ErrCredentialUnavailable
		}
		if expected != 0 && c.Version != expected {
			return "", ErrCredentialConflict
		}
		source, enc, err := credentialSource(tx, target)
		if err != nil || source.Status != 1 || !vertexUsesNativeAuth(source) || credentialScope(source) != c.ScopeHash || enc != c.CredentialEnc || conflictingAuthority(tx, target) {
			return "", ErrCredentialUnavailable
		}
		now, err := m.clock(tx)
		if err != nil || !c.available(tx, "", now) {
			return "", ErrCredentialUnavailable
		}
		if !force && now < c.RefreshAt {
			return m.usableToken(c, now)
		}
		owner := rand.Text()
		res := target.query(tx.Model(&credentialLease{})).
			Where("version = ? AND state = 'active' AND lease_until <= ? AND refresh_at = ?", c.Version, now, c.RefreshAt).
			Updates(map[string]any{"lease_until": now + 20, "lease_owner": owner})
		if res.Error != nil {
			return "", ErrCredentialUnavailable
		}
		if res.RowsAffected == 1 {
			return m.exchangeAndCommit(ctx, c, owner, now)
		}
		// Another gateway owns the lease. Never use an expired token while
		// waiting, and never start a second refresh when its version arrives.
		force = false
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(8 * time.Millisecond):
		}
	}
}

func (m *CredentialManager) exchangeAndCommit(ctx context.Context, c credentialLease, owner string, issued int64) (string, error) {
	value, err := m.kr.Decrypt(c.CredentialEnc)
	if err != nil {
		return "", ErrCredentialUnavailable
	}
	_, sa, err := parseVertexCred(value)
	if err != nil || sa.ProjectID != c.Project || sa.TokenURI != gcpDefaultTokenURI || sa.Type != "service_account" || fmt.Sprintf("%x", sha256.Sum256([]byte(sa.ClientEmail))) != c.AccountRef {
		return "", ErrCredentialUnavailable
	}
	token, ttl, exchangeErr := m.exchange(ctx, sa, time.Unix(issued, 0))
	tx := m.db.WithContext(ctx)
	now, err := m.clock(tx)
	if err != nil {
		return "", err
	}
	fence := c.query(tx.Model(&credentialLease{})).Where("state = 'active' AND version = ? AND lease_owner = ? AND lease_until > ?", c.Version, owner, now)
	if exchangeErr != nil || token == "" || ttl <= 0 || ttl > 86400 || issued+ttl <= now {
		retry := now + 15
		if c.ExpiresAt > now {
			retry = min(retry, c.ExpiresAt)
		}
		res := fence.Updates(map[string]any{"lease_owner": "", "lease_until": 0, "refresh_at": retry})
		if res.Error != nil || res.RowsAffected != 1 {
			return "", ErrCredentialUnavailable
		}
		return m.usableToken(c, now)
	}
	enc, err := m.kr.Encrypt(token)
	if err != nil {
		return "", ErrCredentialUnavailable
	}
	res := fence.Updates(map[string]any{"lease_owner": "", "lease_until": 0, "issued_at": issued, "expires_at": issued + ttl,
		"refresh_at": refreshAt(issued, ttl, owner), "version": c.Version + 1, "token_enc": enc, "last_success": now})
	if res.Error != nil || res.RowsAffected != 1 {
		return "", ErrCredentialUnavailable
	}
	return token, nil
}

// Only the Vertex adapter can turn a service account into a short-lived token.
// The signed extension worker never receives either credential.
type vertexGrant struct {
	version atomic.Uint64
	manager *CredentialManager
	target  CredentialTarget
}
type vertexGrantKey struct{}

func (r *Relay) credentialContext(ctx context.Context, ch *Channel, id uint64) context.Context {
	if ch.Provider != "vertex" || r.CredentialLeases == nil {
		return ctx
	}
	return context.WithValue(ctx, vertexGrantKey{}, &vertexGrant{manager: r.CredentialLeases, target: credentialTarget(ch, id)})
}

func vertexGrantMatches(ctx context.Context, c credentialLease) bool {
	grant, ok := ctx.Value(vertexGrantKey{}).(*vertexGrant)
	return ok && grant.target == c.CredentialTarget && grant.version.Load() == c.Version
}

func managedVertexToken(ctx context.Context, sa *gcpServiceAccount) (string, bool, error) {
	grant, ok := ctx.Value(vertexGrantKey{}).(*vertexGrant)
	if !ok {
		return "", false, nil
	}
	c, managed, err := loadLease(grant.manager.db.WithContext(ctx), grant.target)
	if err != nil || !managed {
		return "", managed, err
	}
	if c.Kind != CredentialVertex || c.Project != sa.ProjectID || c.AccountRef != fmt.Sprintf("%x", sha256.Sum256([]byte(sa.ClientEmail))) {
		return "", true, ErrCredentialUnavailable
	}
	token, err := grant.manager.AccessToken(ctx, grant.target, false)
	if err != nil {
		return "", true, err
	}
	// Associate this particular native request with the version that issued
	// its token. Old responses cannot pause the replacement credential.
	latest, ok, err := loadLease(grant.manager.db.WithContext(ctx), grant.target)
	if err != nil || !ok || latest.State != "active" || latest.TokenEnc == "" {
		return "", true, ErrCredentialUnavailable
	}
	current, err := grant.manager.kr.Decrypt(latest.TokenEnc)
	if err != nil || current != token {
		return "", true, ErrCredentialUnavailable
	}
	grant.version.Store(latest.Version)
	return token, true, nil
}
