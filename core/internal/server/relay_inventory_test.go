package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const legacyPrompt = `{"model":"test-model","prompt":"hello","max_tokens":5}`
const legacyResult = `{"id":"cmpl-one","object":"text_completion","model":"test-model","choices":[{"index":0,"text":"hello","finish_reason":"stop","logprobs":null}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`
const toolSearch = `{"results":[{"title":"fixture","url":"https://source.invalid/z","snippet":"a","rerank_score":1.25}],"future_field":9007199254740993}`
const modResult = `{"id":"mod-1","model":"test-model","results":[{"flagged":false,"categories":{"hate":false},"category_scores":{"hate":0.001}},{"flagged":true,"categories":{"hate":true},"category_scores":{"hate":0.99}}]}`

func inventoryFixture(t *testing.T, base string, enabled bool) (*gin999, string) {
	t.Helper()
	app, _ := setupRelayServer(t)
	setupChannelAndPrice(t, app, base)
	key, org := seedUserWithCredit(t, app, "inv@example.com", "30")
	configureInventory(t, app, uint64(org), base, enabled)
	return app, key
}

func configureInventory(t *testing.T, app *gin999, org uint64, base string, enabled bool) {
	t.Helper()
	db := app.srv.db
	mediaSQL(t, db, `UPDATE model_prices SET per_call_usd=0.1 WHERE model='test-model'`)
	mediaSQL(t, db, `UPDATE channels SET models='test-model,hidden-model' WHERE name='mock'`)
	for _, model := range []string{"deepseek-search", "deepseek-fetch", "hidden-model"} {
		mediaSQL(t, db, `INSERT INTO model_prices(model,input_usd_per_1m,output_usd_per_1m,per_call_usd) VALUES(?,0,0,0.1)`, model)
	}
	mediaSQL(t, db, `UPDATE api_keys SET model_limits='test-model,deepseek-search,deepseek-fetch' WHERE org_id=?`, org)
	if w, o := app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "tools", "provider": "deepseek", "base_url": base, "api_key": "sk-upstream-secret", "models": []string{"deepseek-search", "deepseek-fetch"}}); w.Code != 201 {
		t.Fatalf("setup %d %v", w.Code, o)
	}
	if enabled {
		for _, p := range []string{"openai", "deepseek"} {
			var ops []map[string]any
			for _, name := range []string{"completion", "edit", "moderation", "alpha_search", "search", "fetch"} {
				model := "test-model"
				if name == "search" || name == "fetch" {
					model = "deepseek-" + name
				}
				ops = append(ops, map[string]any{"operation": name, "provider": p, "org_id": org, "model": model, "config_id": 0, "enabled": true, "stream": true, "version": "v1"})
			}
			cfg, _ := json.Marshal(map[string]any{"relay_operations": ops})
			mediaSQL(t, db, `UPDATE channels SET config_json=? WHERE provider=?`, string(cfg), p)
		}
	}
}

func TestE05Inventory(t *testing.T) {
	var calls atomic.Int32
	bad := atomic.Bool{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" || r.Header.Get("X-Api-Key") != "" || r.Header.Get("Cookie") != "" || r.URL.RawQuery != "" {
			t.Error("customer headers/URL escaped the boundary")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/embeddings":
			if bad.Load() {
				fmt.Fprint(w, `{"data":[{"index":0,"embedding":[]}]}`)
				return
			}
			var obj map[string]any
			if json.Unmarshal(raw, &obj) != nil || obj["model"] != "test-model" {
				t.Errorf("engine model not applied")
			}
			fmt.Fprint(w, `{"data":[{"index":0,"embedding":[0.5,0.25]}],"usage":{"prompt_tokens":2,"total_tokens":2}}`)
		case "/v1/completions":
			if bytes.Contains(raw, []byte("messages")) || !bytes.Contains(raw, []byte("prompt")) {
				t.Error("prompt rewritten as chat")
			}
			if bytes.Contains(raw, []byte(`"stream":true`)) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\n", legacyResult)
				if !bad.Load() {
					fmt.Fprint(w, "data: [DONE]\n\n")
				}
				return
			}
			if bad.Load() {
				fmt.Fprint(w, `{"choices":[{"message":{"content":"wrong"},"index":0,"finish_reason":"stop"}]}`)
				return
			}
			fmt.Fprint(w, legacyResult)
		case "/v1/edits":
			if bad.Load() {
				fmt.Fprint(w, `{"choices":[{"message":{"content":"wrong"},"index":0}]}`)
				return
			}
			fmt.Fprint(w, `{"object":"edit","choices":[{"index":0,"text":"edited"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
		case "/v1/moderations":
			if bad.Load() {
				fmt.Fprint(w, `{"results":[{"flagged":false}]}`)
				return
			}
			fmt.Fprint(w, modResult)
		case "/v1/tools/search", "/v1/alpha/search":
			if bad.Load() {
				fmt.Fprint(w, `{"error":{"message":"private-result"},"results":[]}`)
				return
			}
			fmt.Fprint(w, toolSearch)
		case "/v1/tools/fetch":
			if bytes.Contains(raw, []byte("model")) {
				t.Error("caller overrode tool routing name")
			}
			if bad.Load() {
				fmt.Fprint(w, `{}`)
				return
			}
			fmt.Fprint(w, `{"title":"Test","content":"# Example","source":"https://source.invalid/z"}`)
		default:
			t.Errorf("unexpected up path %q", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(up.Close)
	app, key := inventoryFixture(t, up.URL+"/v1", true)
	cases := []struct{ path, body, result string }{
		{"/v1/completions", legacyPrompt, `"text":"hello"`},
		{"/v1/edits", `{"model":"test-model","input":"hi","instruction":"edit"}`, `"text":"edited"`},
		{"/v1/moderations", `{"model":"test-model","input":["a","b"]}`, `"flagged":true`},
		{"/v1/alpha/search", `{"model":"test-model","commands":{"search_query":[{"q":"news"}]}}`, `"future_field":9007199254740993`},
		{"/v1/tools/search", `{"query":"sample","type":"text"}`, `https://source.invalid/z`},
		{"/v1/tools/fetch", `{"url":"https://never-dial.invalid/private","model":"bypass"}`, `https://source.invalid/z`},
	}
	exerciseVendorIngress(t, app, func(t *testing.T, target string) {
		call := func(method, path, body, k string, want int) string {
			t.Helper()
			req, err := http.NewRequest(method, target+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			if k != "" {
				req.Header.Set("Authorization", "Bearer "+k)
			}
			req.Header.Set("Cookie", "user=private")
			req.Header.Set("Content-Type", "application/json")
			resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != want || !strings.HasPrefix(resp.Header.Get("X-Request-ID"), "log_") || bytes.Contains(b, []byte("private-")) {
				t.Fatalf("%s got %d want %d %.180s err=%v", path, resp.StatusCode, want, b, err)
			}
			return string(b)
		}
		list := call("GET", "/v1/models", "", key, 200)
		detail := call("GET", "/v1/models/test-model", "", key, 200)
		if !strings.Contains(list, detail) || strings.Contains(list, "hidden-model") {
			t.Fatalf("visibility mismatch %.180s %.180s", list, detail)
		}
		call("GET", "/v1/models/hidden-model", "", key, 404)
		call("GET", "/v1/models", "", "", 401)
		call("GET", "/v1/models/test-model", "", "", 401)
		call("GET", "/v1/models/unknown", "", key, 404)
		const embedURL = "/v1/engines/test-model/embeddings"
		const embedPayload = `{"input":"example"}`
		prior := calls.Load()
		call("POST", embedURL, embedPayload, "", 401)
		call("POST", "/v1/engines/hidden-model/embeddings", embedPayload, key, 403)
		if prior != calls.Load() {
			t.Fatal("unauthorized embedding dispatched")
		}
		if !strings.Contains(call("POST", embedURL, embedPayload, key, 200), `[0.5,0.25]`) {
			t.Fatal("missing vector")
		}
		bad.Store(true)
		call("POST", embedURL, embedPayload, key, 502)
		bad.Store(false)
		before := calls.Load()
		call("POST", "/v1/engines/test-model/embeddings", `{"input":"example","model":"hidden-model"}`, key, 400)
		if calls.Load() != before {
			t.Error("mismatched engine was dispatched")
		}
		for _, tc := range cases {
			n := calls.Load()
			call("POST", tc.path, tc.body, "", 401)
			if calls.Load() != n {
				t.Fatal("unauthenticated dispatch")
			}
			got := call("POST", tc.path, tc.body, key, 200)
			if calls.Load() != n+1 || !strings.Contains(got, tc.result) || strings.Contains(got, `"message":`) {
				t.Fatalf("%s %.220s calls=%d", tc.path, got, calls.Load()-n)
			}
			bad.Store(true)
			call("POST", tc.path, tc.body, key, 502)
			bad.Store(false)
		}
		stream := strings.TrimSuffix(legacyPrompt, "}") + `,"stream":true}`
		wire := call("POST", "/v1/completions", stream, key, 200)
		if strings.Count(wire, "[DONE]") != 1 || !strings.Contains(wire, `"text":"hello"`) {
			t.Fatalf("bad stream %.200s", wire)
		}
		bad.Store(true)
		wire = call("POST", "/v1/completions", stream, key, 200)
		if strings.Contains(wire, "[DONE]") || !strings.Contains(wire, "error") {
			t.Errorf("truncated wire %.260s", wire)
		}
		bad.Store(false)
		n := calls.Load()
		call("POST", "/v1/completions", `{"model":"test-model","model":"hidden-model","prompt":"a"}`, key, 400)
		call("POST", "/v1/completions", `{"model":"hidden-model","prompt":"a"}`, key, 403)
		call("POST", "/v1/tools/fetch", `{"url":"file:///test"}`, key, 400)
		call("POST", "/v1/tools/search", `{"query":""}`, key, 400)
		if calls.Load() != n {
			t.Fatal("invalid input dispatched")
		}
	})
	admin := New(setupRelayDBForTB(t), Options{Role: "admin", Keyring: testKeyring(t), AuthSecret: testSecret, AdminToken: []byte(testAdminToken)})
	for _, path := range []string{"/v1/completions", "/v1/edits", "/v1/moderations", "/v1/alpha/search", "/v1/tools/fetch", "/v1/tools/search", "/v1/engines/test-model/embeddings"} {
		w, _ := doReqHTTP(admin, "POST", path, "", "", nil)
		if w.Code != 404 {
			t.Errorf("data route on admin %s", path)
		}
	}
	app2, key2 := inventoryFixture(t, up.URL+"/v1", false)
	exerciseVendorIngress(t, app2, func(t *testing.T, target string) {
		n := calls.Load()
		for _, tc := range cases {
			vendorHTTP(t, target, "POST", tc.path, key2, tc.body, 503)
			if calls.Load() != n {
				t.Fatalf("%s missing grants still dispatched", tc.path)
			}
		}
	})

	// A model visible to this key may still lack an embeddings-capable
	// provider. Keep the no-candidate case distinct from a model-limit denial.
	plain, db := setupRelayServer(t)
	setupChannelAndPrice(t, plain, up.URL+"/v1")
	plainKey, _ := seedUserWithCredit(t, plain, "noengine@example.com", "3")
	mediaSQL(t, db, `UPDATE channels SET provider='anthropic' WHERE name='mock'`)
	exerciseVendorIngress(t, vendorServer(t, db, "gateway", nil), func(t *testing.T, target string) {
		n := calls.Load()
		vendorHTTP(t, target, "POST", "/v1/engines/test-model/embeddings", plainKey, `{"input":"example"}`, 400)
		if calls.Load() != n {
			t.Fatal("unsupported embeddings were sent upstream")
		}
	})
}

func TestE05LedgerEvidence(t *testing.T) {
	var n atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if n.Add(1) == 1 {
			fmt.Fprint(w, legacyResult)
			return
		}
		fmt.Fprint(w, `{"error":{"message":"do-not-persist"},"choices":[{"text":"incorrect","index":0}]}`)
	}))
	t.Cleanup(up.Close)
	rig := newMediaRig(t, up.URL, 30)
	setupChannelAndPrice(t, rig.app, up.URL+"/v1")
	cfg := fmt.Sprintf(`{"relay_operations":[{"enabled":true,"version":"v1","provider":"openai","config_id":0,"operation":"completion","model":"test-model","org_id":%d}]}`, rig.org)
	mediaSQL(t, rig.db, "UPDATE channels SET config_json=? WHERE name='mock'", cfg)
	mediaSQL(t, rig.db, "UPDATE model_prices SET per_call_usd=0.1 WHERE model='test-model'")
	for i, want := range []int{200, 502, 413} {
		input := legacyPrompt
		if i == 2 {
			input += strings.Repeat(" ", 10<<20)
		}
		w, _ := mediaReq(rig.other, "POST", "/v1/completions", rig.key, input, nil)
		if w.Code != want {
			t.Fatalf("request %d got %d want %d %.128s", i, w.Code, want, w.Body.String())
		}
	}
	rig.other.srv.relay.Rec.Close()
	if n.Load() != 2 {
		t.Fatalf("over-limit should not dispatch, calls %d", n.Load())
	}
	var counts struct{ Hits, Charged, LogRows, Attempts, Unsettled, KeyUpdates int }
	if err := rig.db.Raw(`SELECT
  (SELECT count(*) FROM ledger_holds WHERE idempotency_key LIKE 'op:%') AS hits,
  (SELECT count(*) FROM ledger_holds WHERE idempotency_key LIKE 'op:%' AND captured_amount=0.1) AS charged,
  (SELECT count(*) FROM logs WHERE org_id=? AND modality='completion') AS log_rows,
  (SELECT count(*) FROM invocation_attempts WHERE org_id=? AND operation='completion') AS attempts,
  (SELECT count(*) FROM ledger_holds WHERE status=0) AS unsettled,
  (SELECT count(*) FROM api_keys WHERE org_id=? AND used_amount=0.1) AS key_updates`, rig.org, rig.org, rig.org).Scan(&counts).Error; err != nil {
		t.Fatal(err)
	}
	if counts.Hits != 2 || counts.Charged != 1 || counts.LogRows != 2 || counts.Attempts != 2 || counts.Unsettled != 0 || counts.KeyUpdates != 1 {
		t.Fatalf("operation accounting mismatch %+v", counts)
	}
}
