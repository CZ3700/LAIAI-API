package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestR02EndpointParity(t *testing.T) {
	f, _ := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, f)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var q struct {
			Model  string
			Stream bool
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Model != "vendor-v3" || r.URL.Path != "/models/vendor-v3/complete" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Errorf("unexpected route model=%s path=%s", q.Model, r.URL.Path)
		}
		if !q.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"model":"vendor-v3","choices":[{"index":0,"message":{"content":"ok"},"finish_reason":"stop"}],"n":9223372036854775807,"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: s\n"+`data:{"model":"vendor-v3","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}],"n":9223372036854775807,"usage":{"prompt_tokens":1,"completion_tokens":1}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	rule, _ := createTestForwardRule(t, f, "mapped", "openai", "聊天", map[string]any{"target_type": "openai", "auth_type": "bearer", "path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/models/{model}/complete"}})
	bill := createTestBillingRule(t, f, "mapped", 2, 6)
	upsertTestV1Model(t, f, map[string]any{"model_id": "vision-pro", "name": "vision-pro", "model_alias": "base-v", "billing_rule_id": bill, "forward_rule_ids": []uint64{rule}, "is_active": 1, "is_listed": 1})
	createTestV1Channel(t, f, map[string]any{"name": "vision", "provider_type": "openai", "base_url": up.URL, "api_key": "synthetic", "groups": []string{"default"}, "models": []string{"vision-pro"}, "model_mapping": map[string]string{"vision-*": "v1", "vision-pro": "vendor-v3"}, "status": 1})
	token, org := seedUserSession(t, f, "mapped@example.org")
	grantCredit(t, f, org, "10", "grant-mapped")
	_, key := issueTestV1Token(t, f, token, "mapped", "default")
	for _, stream := range []bool{false, true} {
		w, _ := f.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "vision-pro", "stream": stream, "messages": []map[string]string{{"role": "user", "content": "hello"}}})
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, `"model":"vision-pro"`) || strings.Contains(body, "vendor-v3") || !strings.Contains(body, "9223372036854775807") || (stream && (!strings.Contains(body, "id: s") || strings.Count(body, "[DONE]") != 1)) {
			t.Errorf("status=%d stream=%v response=%s", w.Code, stream, body)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("sent %d", calls.Load())
	}
}

func TestR02AdminConflictReport(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	const path = "/api/admin/model-mapping-conflicts"
	models := []string{"alpha", "alpine", "a", " beta"}
	mapping := map[string]string{"re:^a": "internal-a", "re:^al": "internal-other", "alpine": "stable"}
	create := func(name string) uint64 {
		return createTestV1Channel(t, f, map[string]any{"name": name, "provider_type": "openai", "base_url": "https://example.invalid", "api_key": "synthetic", "models": models, "model_mapping": mapping})
	}
	a, priv, b := create("first"), create("private"), create("last")
	if err := db.Exec("UPDATE channels SET owner_org_id = 88 WHERE id=?", priv).Error; err != nil {
		t.Fatal(err)
	}
	if w := adminDo(t, f, "GET", path, nil, false); w.Code != 401 {
		t.Fatalf("auth %d", w.Code)
	}
	for _, bad := range []string{"?limit=-1", "?limit=101", "?after=bad"} {
		if w := adminDo(t, f, "GET", path+bad, nil, true); w.Code != 400 {
			t.Fatalf("invalid pagination %s %d", bad, w.Code)
		}
	}
	for _, tc := range []struct{ after, id, next uint64 }{{0, a, a}, {a, b, 0}} {
		w := adminDo(t, f, "GET", fmt.Sprintf("%s?after=%d&limit=1", path, tc.after), nil, true)
		if w.Code != 200 {
			t.Fatalf("report HTTP %d %.150s", w.Code, w.Body.String())
		}
		var report struct {
			Next      uint64 `json:"next_after"`
			Conflicts []struct {
				ID     uint64   `json:"channel_id"`
				Models []string `json:"models"`
			} `json:"conflicts"`
		}
		if json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Next != tc.next || len(report.Conflicts) != 1 || report.Conflicts[0].ID != tc.id || fmt.Sprint(report.Conflicts[0].Models) != "[alpha]" {
			t.Fatalf("report %s", w.Body)
		}
		for _, word := range []string{"internal", "example.invalid", "synthetic", "re:"} {
			if strings.Contains(w.Body.String(), word) {
				t.Fatalf("forbidden report field %s", word)
			}
		}
	}
}
