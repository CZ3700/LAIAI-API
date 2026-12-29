package relay

import (
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
)

func TestE05AppUserScopes(t *testing.T) {
	r := &Relay{}
	r.ConfigureAffinity(nil, []byte("server-fixture-key-for-scope"))
	c := Channel{ID: 12, SelectedConfigID: 17, Provider: ProviderCozeChat, BaseURL: "https://api.coze.cn", ConfigJSON: `{"app_user_mode":"scoped"}`}
	k := identity.APIKey{OrgID: 8, ID: 21}
	req := map[string]any{"model": "100", "user": "opaque-person"}
	derive := func(r *Relay, key *identity.APIKey, ch *Channel, cred uint64) string {
		t.Helper()
		ctx := r.bindAppUser(t.Context(), key, ch, cred, req)
		id, err := upstreamAppUser(ctx, ch, req)
		if err != nil || len(id) != 32 || strings.Contains(id, "opaque-person") {
			t.Fatal("missing scope")
		}
		return id
	}
	base := derive(r, &k, &c, 30)
	if base != derive(r, &k, &c, 30) {
		t.Fatal("not stable")
	}
	seen := map[string]bool{base: true}
	distinct := func(id string) {
		t.Helper()
		if seen[id] {
			t.Fatal("identity reused")
		}
		seen[id] = true
	}
	next := k
	next.ID++
	distinct(derive(r, &next, &c, 30))
	next = k
	next.OrgID++
	distinct(derive(r, &next, &c, 30))
	distinct(derive(r, &k, &c, 31))
	for _, change := range []func(*Channel){
		func(ch *Channel) { ch.ID++ }, func(ch *Channel) { ch.SelectedConfigID++ },
		func(ch *Channel) { ch.BaseURL = "https://api.coze.com" }, func(ch *Channel) { ch.Provider = ProviderDifyChat },
	} {
		copy := c
		change(&copy)
		distinct(derive(r, &k, &copy, 30))
	}
	req["model"] = "101"
	distinct(derive(r, &k, &c, 30))
	r.ConfigureAffinity(nil, []byte("different-server-key"))
	distinct(derive(r, &k, &c, 30))
	reject := func(r *Relay, key *identity.APIKey, ch *Channel) {
		t.Helper()
		ctx := r.bindAppUser(t.Context(), key, ch, 30, req)
		if id, err := upstreamAppUser(ctx, ch, req); id != "" || err == nil {
			t.Fatal("missing scope accepted")
		}
	}
	reject(r, nil, &c)
	reject(&Relay{}, &k, &c)
	reject(r, &identity.APIKey{ID: 1}, &c)
	reject(r, &identity.APIKey{OrgID: 1}, &c)
	for _, raw := range []string{"", "{}", "[]", `{"app_user_mode":"raw"}`, `{"app_user_mode":true}`,
		`{"app_user_mode":null}`, `{"app_user_mode":"anonymous","app_user_mode":"scoped"}`} {
		copy := c
		copy.ConfigJSON = raw
		reject(r, &k, &copy)
	}
	c.ConfigJSON = `{"capacity":9007199254740993}`
	updated, ok := c.ConfigWithAppUserMode("scoped")
	if !ok || !strings.Contains(updated, "9007199254740993") {
		t.Fatal("config lost precision")
	}
}
