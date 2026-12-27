package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func testProfile(t *testing.T, srv *gin999, ep string, declarations ...map[string]any) {
	t.Helper()
	var ch relay.Channel
	if err := srv.srv.db.Where("base_url=?", ep).First(&ch).Error; err != nil {
		t.Fatal(err)
	}
	if err := srv.srv.db.Where("channel_id=? AND status=?", ch.ID, relay.CredentialActive).Order("id").Find(&ch.Credentials).Error; err != nil {
		t.Fatal(err)
	}
	var profiles []relay.ProtocolProfile
	for _, decl := range declarations {
		raw, err := json.Marshal(decl)
		if err != nil {
			t.Fatal(err)
		}
		var p relay.ProtocolProfile
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		sealed, err := relay.ProbeProtocol(t.Context(), &ch, p, time.Now(), func(ctx context.Context, op relay.RelayMode, model, feature string) error {
			if model != decl["model"] || string(op) != decl["operation"] || decl["features"].(map[string]any)[feature] == nil {
				return errors.New("wrong fixture profile")
			}
			return ctx.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		profiles = append(profiles, sealed)
	}
	raw, err := json.Marshal(map[string]any{"protocols": profiles})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.srv.db.Exec("UPDATE channels SET config_json=? WHERE base_url=?", string(raw), ep).Error; err != nil {
		t.Fatal(err)
	}
	srv.srv.relay.InvalidateCache(relay.KindChannel, "")
}

func responsesProfile(operation string, features ...string) map[string]any {
	levels := map[string]any{"text": map[string]any{"level": "native"}}
	for _, f := range features {
		levels[f] = map[string]any{"level": "native"}
	}
	return map[string]any{
		"operation": operation, "model": "test-model", "provider": "openai-responses", "version": "v1", "project": "sample-project", "region": "local", "deployment": "fixture-1", "features": levels,
	}
}

func managedSearch() map[string]any {
	return map[string]any{"model": "test-model", "input": "go", "tools": []any{map[string]any{"type": "web_search_preview"}}}
}

func TestP01CapabilityIntersection(t *testing.T) {
	srv, db := setupRelayServer(t)
	chat, a := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, srv, chat.URL)
	native, b := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, srv, native.URL)
	if err := db.Exec("UPDATE channels SET priority=50 WHERE base_url=?", chat.URL).Error; err != nil {
		t.Fatal(err)
	}
	testProfile(t, srv, native.URL, responsesProfile("responses", "tools", "tools.web_search_preview"))
	key, _ := seedUserWithCredit(t, srv, "p01@example.com", "10")
	w, capability := srv.do(t, "GET", "/v1/capabilities?model=test-model&operation=responses&requires=tools,tools.web_search_preview", key, nil)
	if w.Code != 200 || capability["support"] != "native" || capability["verified"] != true || capability["evidence_date"] == "" {
		t.Errorf("capability=%d %v", w.Code, capability)
	}
	for _, secret := range []string{"channel", "fixture-1", "sample-project", native.URL, "openai-responses", "credential"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("capability disclosed %q", secret)
		}
	}
	w, _ = srv.do(t, "POST", "/v1/responses", key, managedSearch())
	if w.Code != 200 || len(a.Load().(map[string]any)) != 0 || b.Load().(map[string]any)["tools"] == nil {
		t.Errorf("routing status=%d a=%v b=%v", w.Code, a.Load(), b.Load())
	}
	a.Store(map[string]any{})
	b.Store(map[string]any{})
	for _, q := range []struct{ params, level string }{
		{"operation=responses&requires=tools.web_search_preview,stream", "unsupported"},
		{"operation=unregistered&requires=tools", "unknown"},
	} {
		w, capability = srv.do(t, "GET", "/v1/capabilities?model=test-model&"+q.params, key, nil)
		if w.Code != 200 || capability["support"] != q.level {
			t.Errorf("expected %s, got %d %v", q.level, w.Code, capability)
		}
	}
	m := managedSearch()
	m["stream"] = true
	w, _ = srv.do(t, "POST", "/v1/responses", key, m)
	if w.Code != 400 || len(a.Load().(map[string]any))+len(b.Load().(map[string]any)) != 0 {
		t.Errorf("incompatible set=%d a=%v b=%v", w.Code, a.Load(), b.Load())
	}
	if err := db.Exec("UPDATE channels SET status=0 WHERE base_url=?", native.URL).Error; err != nil {
		t.Fatal(err)
	}
	srv.srv.relay.InvalidateCache(relay.KindChannel, "")
	w, _ = srv.do(t, "POST", "/v1/responses", key, managedSearch())
	if w.Code != 400 || len(a.Load().(map[string]any))+len(b.Load().(map[string]any)) != 0 {
		t.Errorf("disabled target=%d a=%v b=%v", w.Code, a.Load(), b.Load())
	}
}

func TestP01HiddenTarget(t *testing.T) {
	srv, db := setupRelayServer(t)
	chat, a := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, srv, chat.URL)
	native, b := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, srv, native.URL)
	if err := db.Exec("UPDATE channels SET user_groups_csv='private' WHERE base_url=?", native.URL).Error; err != nil {
		t.Fatal(err)
	}
	testProfile(t, srv, native.URL, responsesProfile("responses", "tools", "tools.web_search_preview"))
	key, _ := seedUserWithCredit(t, srv, "hidden@example.com", "10")
	path := "/v1/capabilities?model=test-model&operation=responses&requires=tools.web_search_preview"
	w, _ := srv.do(t, "GET", path, "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("missing auth %d", w.Code)
	}
	w, obj := srv.do(t, "GET", path, key, nil)
	if w.Code != 200 || obj["support"] != "unsupported" {
		t.Errorf("hidden support exposed: %d %v", w.Code, obj)
	}
	w, _ = srv.do(t, "POST", "/v1/responses", key, managedSearch())
	if w.Code != 400 || len(a.Load().(map[string]any))+len(b.Load().(map[string]any)) != 0 {
		t.Errorf("unauthorized target=%d a=%v b=%v", w.Code, a.Load(), b.Load())
	}
	if err := db.Exec("UPDATE api_keys SET model_limits='elsewhere'").Error; err != nil {
		t.Fatal(err)
	}
	srv.srv.relay.InvalidateCache(relay.KindAPIKey, "")
	for _, method := range []string{"GET", "POST"} {
		url := path
		if method == "POST" {
			url = "/v1/responses"
		}
		w, _ = srv.do(t, method, url, key, managedSearch())
		if w.Code != 403 {
			t.Errorf("model permission %s=%d", method, w.Code)
		}
	}
}
