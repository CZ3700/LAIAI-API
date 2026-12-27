package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestP11Ark(t *testing.T) {
	t.Run("chat", checkP11ArkChat)
	srv, db := setupRelayServer(t)
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var request map[string]any
		if r.URL.Path != "/api/v3/responses" || r.Header.Get("Authorization") != "Bearer sk-upstream-secret" || json.NewDecoder(r.Body).Decode(&request) != nil || request["store"] != false || request["thinking"] == nil {
			t.Error("Ark deployment mismatch")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, protocolResponseOK)
	}))
	defer up.Close()
	ep := up.URL + "/api/v3"
	setupResponsesChannel(t, srv, ep)
	if err := db.Exec("UPDATE channels SET provider='volcengine' WHERE base_url=?", ep).Error; err != nil {
		t.Fatal(err)
	}
	key, _ := seedUserWithCredit(t, srv, "ark@example.com", "10")
	input := map[string]any{"model": "test-model", "input": "go", "thinking": map[string]string{"type": "disabled"}}
	w, _ := srv.do(t, "POST", "/api/v3/responses", key, input)
	if w.Code != 400 || hits.Load() != 0 {
		t.Fatal("Ark native capability inferred from URL alone")
	}
	profile := responsesProfile("ark.responses", "ext.thinking")
	profile["provider"], profile["version"], profile["region"] = "volcengine", "v3", "cn-beijing"
	testProfile(t, srv, ep, profile)
	w, out := srv.do(t, "POST", "/api/v3/responses", key, input)
	if w.Code != 200 || out["id"] != "resp_a" || out["model"] != "test-model" || hits.Load() != 1 {
		t.Fatalf("Ark status=%d %v hits=%d", w.Code, out, hits.Load())
	}
	for _, path := range []string{"/v1/responses", "/api/v3/responses"} {
		w, _ = srv.do(t, "POST", path, key, managedSearch())
		if w.Code != 400 || hits.Load() != 1 {
			t.Fatalf("undeclared managed tool reached Ark: %s", path)
		}
	}
}
