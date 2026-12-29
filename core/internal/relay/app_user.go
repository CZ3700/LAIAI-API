package relay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/laiai/laiai-next/core/internal/identity"
)

const appUserOption = "app_user_mode"
const scopedAppUser = "scoped"

func (ch *Channel) AppUserMode() string {
	if !AppChatProvider(ch.Provider) {
		return ""
	}
	if raw := strings.TrimSpace(ch.ConfigJSON); raw != "" && raw != "{}" {
		cfg, valid := strictObject([]byte(raw))
		if !valid {
			return "invalid"
		}
		if v, set := cfg[appUserOption]; set {
			if v != "anonymous" && v != scopedAppUser {
				return "invalid"
			}
			return v.(string)
		}
	}
	return "anonymous"
}

// Merge only into the locked configuration. Preserve other fields, including
// integers outside the exact range of a JavaScript number.
func (ch *Channel) ConfigWithAppUserMode(mode string) (string, bool) {
	if !AppChatProvider(ch.Provider) || (mode != "anonymous" && mode != scopedAppUser) {
		return "", false
	}
	cfg := map[string]any{}
	if raw := strings.TrimSpace(ch.ConfigJSON); raw != "" {
		var valid bool
		if cfg, valid = strictObject([]byte(raw)); !valid {
			return "", false
		}
	}
	cfg[appUserOption] = mode
	b, err := json.Marshal(cfg)
	return string(b), err == nil
}

func validAppUser(v any) bool {
	raw, ok := v.(string)
	return ok && raw != "" && len(raw) <= 64 && utf8.ValidString(raw) && strings.TrimSpace(raw) == raw && strings.IndexFunc(raw, unicode.IsControl) < 0
}

type appUserIdentity struct{}

// The application identity has a dedicated namespace. Never retain the client
// identifier, the credential or a signing key on the upstream request context.
func (r *Relay) bindAppUser(ctx context.Context, key *identity.APIKey, ch *Channel, credID uint64, req map[string]any) context.Context {
	raw, found := req["user"]
	if !found || !validAppUser(raw) || key == nil || key.ID == 0 || key.OrgID == 0 || ch == nil || ch.ID == 0 || ch.AppUserMode() != scopedAppUser || len(r.affinitySecret) == 0 {
		return ctx
	}
	model, ok := req["model"].(string)
	if !ok || model == "" {
		return ctx
	}
	mac := hmac.New(sha256.New, r.affinitySecret)
	fmt.Fprintf(mac, "laiai/app-user/v1/%d/%d/%d/%d/%d/%q/%q/%q/%q", key.OrgID, key.ID, ch.ID, ch.SelectedConfigID, credID, ch.Provider, ch.BaseURL, model, raw)
	return context.WithValue(ctx, appUserIdentity{}, hex.EncodeToString(mac.Sum(nil)[:16]))
}

func upstreamAppUser(ctx context.Context, ch *Channel, req map[string]any) (string, error) {
	if _, present := req["user"]; !present {
		return newRequestID(), nil
	}
	id, _ := ctx.Value(appUserIdentity{}).(string)
	if id == "" || ch.AppUserMode() != scopedAppUser {
		return "", unavailableFeature("user")
	}
	return id, nil
}
