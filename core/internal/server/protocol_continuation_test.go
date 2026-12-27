package server

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
)

func protocolNodes(t *testing.T) (*gin999, *gin999, *redis.Client) {
	t.Helper()
	a, db := setupRelayServer(t)
	for _, name := range []string{"response_jobs", "response_references"} {
		filenames, err := filepath.Glob("../../../migrations/*_" + name + "_pg.sql")
		if err != nil || len(filenames) != 1 {
			t.Fatalf("response migration: %v %v", filenames, err)
		}
		schema, err := os.ReadFile(filenames[0])
		if err != nil {
			t.Fatal(err)
		}
		ddl, _, _ := strings.Cut(string(schema), "COMMENT ON TABLE")
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	cli := testredis.Start(t)
	a.srv.relay.UseRedisRateLimiter(cli)
	engine, server := NewWithServer(db, Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t)})
	server.relay.UseRedisRateLimiter(cli)
	return a, &gin999{srv: server, engine: engine}, cli
}

func storedProfile(org float64) map[string]any {
	p := responsesProfile("responses", "store", "previous_response_id", "tools")
	p["store_orgs"] = []uint64{uint64(org)}
	p["retention_seconds"] = 60
	return p
}

func makeStoredResponse(t *testing.T, srv *gin999, key string) string {
	t.Helper()
	w, out := srv.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "input": "secret-input", "store": true})
	if w.Code != 200 || out["id"] == nil {
		t.Fatalf("store=%d %v", w.Code, out)
	}
	return out["id"].(string)
}
func continueResponse(t *testing.T, srv *gin999, key, id string) (int, any) {
	t.Helper()
	w, out := srv.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "input": "go", "previous_response_id": id})
	if e, ok := out["error"].(map[string]any); ok {
		return w.Code, e["code"]
	}
	return w.Code, out["id"]
}

func TestP04CrossNodeContinuation(t *testing.T) {
	a, b, cli := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "chain@example.com", "10")
	var n atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Error(err)
		}
		i := n.Add(1)
		if i == 1 && m["store"] != true || i > 1 && m["previous_response_id"] != "resp_1" {
			t.Errorf("context changed %v", m)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, strings.ReplaceAll(protocolResponseOK, "resp_a", fmt.Sprint("resp_", i)))
	}))
	defer up.Close()
	setupResponsesChannel(t, a, up.URL)
	testProfile(t, a, up.URL, storedProfile(org))
	id := makeStoredResponse(t, a, key)
	status, result := continueResponse(t, b, key, id)
	if status != 200 || result != "resp_2" || n.Load() != 2 {
		t.Errorf("continuation status=%d result=%v hits=%d", status, result, n.Load())
	}
	status, result = continueResponse(t, a, key, id)
	if status != 200 || result != "resp_3" || n.Load() != 3 {
		t.Errorf("branching status=%d result=%v hits=%d", status, result, n.Load())
	}
	keys, err := cli.Keys(t.Context(), "laiai:response:*").Result()
	if err != nil || len(keys) != 2 {
		t.Fatalf("expected forward and reverse keys, got %d err=%v", len(keys), err)
	}
	for _, k := range keys {
		data, err := cli.Get(t.Context(), k).Result()
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{id, "secret-input", key, "sk-upstream-secret", up.URL, "url_citation"} {
			if strings.Contains(data+k, secret) {
				t.Fatal("binding contained a secret or raw reference")
			}
		}
		if ttl := cli.TTL(t.Context(), k).Val(); ttl <= 0 || ttl > time.Minute {
			t.Errorf("bad TTL %s", ttl)
		}
	}
}

func TestP04BindingIsolation(t *testing.T) {
	for _, mode := range []string{"other-org", "other-key", "expired", "credential", "replacement", "outage", "missing", "unstored"} {
		t.Run(mode, func(t *testing.T) {
			a, b, cli := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "owner@example.com", "10")
			up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
			setupResponsesChannel(t, a, up.URL)
			testProfile(t, a, up.URL, storedProfile(org))
			id := "resp_a"
			if mode != "unstored" {
				id = makeStoredResponse(t, a, key)
			}
			last.Store(map[string]any{})
			db := a.srv.db
			switch mode {
			case "other-org":
				key, _ = seedUserWithCredit(t, a, "other@example.com", "10")
			case "other-key":
				_, login := a.do(t, "POST", "/api/auth/login", "", map[string]string{"email": "owner@example.com", "password": "longenough1"})
				_, ko := a.do(t, "POST", "/api/keys", login["token"].(string), map[string]string{"name": "different"})
				key = ko["key"].(string)
			case "expired":
				for _, k := range cli.Keys(t.Context(), "laiai:response:*").Val() {
					if err := cli.PExpire(t.Context(), k, time.Millisecond).Err(); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(60 * time.Millisecond)
			case "credential":
				if err := db.Exec("UPDATE channel_credentials SET status=2").Error; err != nil {
					t.Fatal(err)
				}
			case "replacement":
				if err := db.Exec("UPDATE channels SET base_url=base_url||'/replacement'").Error; err != nil {
					t.Fatal(err)
				}
			case "outage":
				_ = cli.Close()
			case "missing":
				id = "resp_missing"
			}
			status, result := continueResponse(t, b, key, id)
			if mode == "outage" {
				if status != 503 {
					t.Errorf("Redis outage got %d %v", status, result)
				}
			} else if status != 404 || result != "previous_response_not_found" {
				t.Errorf("different error got %d %v", status, result)
			}
			if len(last.Load().(map[string]any)) != 0 {
				t.Fatal("dispatched unbound request")
			}
		})
	}
}

func TestP04BackgroundLookup(t *testing.T) {
	a, b, _ := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "background@example.com", "10")
	var cancels, lookups atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /responses":
			fmt.Fprint(w, `{"id":"resp_a","object":"response","model":"private-model","status":"queued","output":[]}`)
		case "GET /responses/resp_a":
			lookups.Add(1)
			fmt.Fprint(w, `{"id":"resp_a","object":"response","model":"private-model","status":"in_progress","output":[]}`)
		case "POST /responses/resp_a/cancel":
			cancels.Add(1)
			fmt.Fprint(w, `{"id":"resp_a","object":"response","model":"private-model","status":"cancelled","output":[],"usage":{"input_tokens":5,"output_tokens":0}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer up.Close()
	setupResponsesChannel(t, a, up.URL)
	p := storedProfile(org)
	p["features"].(map[string]any)["background"] = map[string]any{"level": "native"}
	testProfile(t, a, up.URL, p)
	w, out := a.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "input": "go", "store": true, "background": true})
	if w.Code != 200 || out["status"] != "queued" {
		t.Fatalf("queued=%d %v", w.Code, out)
	}
	if status, _ := continueResponse(t, b, key, "resp_a"); status != 404 {
		t.Errorf("premature continuation=%d", status)
	}
	path := "/v1/responses/resp_a"
	_, login := a.do(t, "POST", "/api/auth/login", "", map[string]string{"email": "background@example.com", "password": "longenough1"})
	_, other := a.do(t, "POST", "/api/keys", login["token"].(string), map[string]string{"name": "different"})
	w, _ = b.do(t, "GET", path, other["key"].(string), nil)
	if w.Code != 404 || lookups.Load() != 0 {
		t.Errorf("cross-key lookup=%d", w.Code)
	}
	w, out = b.do(t, "GET", path, key, nil)
	if w.Code != 200 || out["status"] != "in_progress" || lookups.Load() != 1 {
		t.Errorf("lookup=%d %v", w.Code, out)
	}
	for _, s := range []*gin999{b, a} {
		w, out = s.do(t, "POST", path+"/cancel", key, nil)
		if w.Code != 200 || out["status"] != "cancelled" || cancels.Load() != 1 {
			t.Errorf("cancel=%d %v calls=%d", w.Code, out, cancels.Load())
		}
	}
}

func TestP04BackgroundDurable(t *testing.T) {
	a, b, cli := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "async@example.com", "10")
	var creates, gets, cancels atomic.Int32
	var complete atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
			t.Error("background work lost pinned authentication")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /responses":
			creates.Add(1)
			fmt.Fprint(w, `{"id":"resp_a","object":"response","model":"private-model","status":"queued","output":[]}`)
		case "GET /responses/resp_a":
			gets.Add(1)
			if complete.Load() {
				fmt.Fprint(w, protocolResponseOK)
			} else {
				fmt.Fprint(w, `{"id":"resp_a","object":"response","status":"in_progress","output":[]}`)
			}
		case "POST /responses/resp_a/cancel":
			cancels.Add(1)
			t.Error("cancel dispatched after completion")
			http.Error(w, "invalid cancel", 400)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer up.Close()
	setupResponsesChannel(t, a, up.URL)
	p := storedProfile(org)
	p["features"].(map[string]any)["background"] = map[string]any{"level": "native"}
	testProfile(t, a, up.URL, p)
	db := a.srv.db
	if err := db.Exec("UPDATE api_keys SET quota_limit=10").Error; err != nil {
		t.Fatal(err)
	}
	w, out := a.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "input": "secret-input", "background": true, "store": true})
	if w.Code != 200 || out["status"] != "queued" {
		t.Fatalf("create=%d %v", w.Code, out)
	}
	requestID := w.Header().Get("X-Request-Id")
	var held, used float64
	balances := func() {
		if err := db.Raw("SELECT coalesce(sum(held_amount),0) FROM ledger_accounts").Scan(&held).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Raw("SELECT coalesce(sum(used_amount),0) FROM api_keys").Scan(&used).Error; err != nil {
			t.Fatal(err)
		}
	}
	balances()
	if held <= 0 || used != held {
		t.Errorf("background hold=%f quota=%f", held, used)
	}
	if err := cli.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	w, out = b.do(t, "GET", "/v1/responses/resp_a", key, nil)
	if w.Code != 200 || out["status"] != "in_progress" || gets.Load() != 1 {
		t.Fatalf("durable lookup=%d %v", w.Code, out)
	}
	if err := db.Exec("UPDATE model_prices SET input_usd_per_1m=999").Error; err != nil {
		t.Fatal(err)
	}
	complete.Store(true)
	w, out = b.do(t, "GET", "/v1/responses/resp_a", key, nil)
	if w.Code != 200 || out["status"] != "completed" || out["model"] != "test-model" {
		t.Fatalf("completion=%d %v", w.Code, out)
	}
	w, out = a.do(t, "POST", "/v1/responses/resp_a/cancel", key, nil)
	if w.Code != 200 || out["status"] != "completed" || out["model"] != "test-model" || len(out["output"].([]any)) != 2 || cancels.Load() != 0 || creates.Load() != 1 {
		t.Fatal("completion changed on late cancel")
	}
	balances()
	if held != 0 || math.Abs(used-0.000094) > 1e-8 {
		t.Errorf("final hold=%f usage=%f", held, used)
	}
	var row struct {
		Status                         string
		CostUSD                        float64
		PromptTokens, CompletionTokens int64
	}
	if err := db.Table("logs").Where("request_id=?", requestID).Take(&row).Error; err != nil || row.Status != "success" || row.PromptTokens != 32 || row.CompletionTokens != 5 || math.Abs(row.CostUSD-used) > 1e-8 {
		t.Fatalf("log=%+v err=%v", row, err)
	}
	var count int64
	if err := db.Table("ledger_journal").Where("hold_id IS NOT NULL").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("posted %d charges err=%v", count, err)
	}
}

func TestP04UnconfirmedReferences(t *testing.T) {
	const created = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_a\",\"object\":\"response\",\"status\":\"in_progress\"}}\n\n"
	const done = "data: {\"type\":\"response.completed\",\"response\":" + protocolResponseOK + "}\n\n"
	for _, tc := range []struct{ name, wire string }{
		{"created-claims-success", strings.Replace(done, "response.completed", "response.created", 1)},
		{"duplicate-terminal", created + done + done},
		{"truncated-after-terminal", created + done + "data: {\"type\":\"error\""},
		{"failed-after-terminal", created + done + "data: {\"type\":\"error\",\"message\":\"private-upstream-error\"}\n\n"},
		{"other-id", created + strings.Replace(done, "resp_a", "resp_b", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, _ := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "invalid-terminal@example.com", "10")
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) > 1 {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, protocolResponseOK)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, tc.wire)
			}))
			defer up.Close()
			setupResponsesChannel(t, a, up.URL)
			p := storedProfile(org)
			p["features"].(map[string]any)["stream"] = map[string]any{"level": "native"}
			testProfile(t, a, up.URL, p)
			w, _ := a.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "input": "go", "stream": true, "store": true})
			if strings.Contains(w.Body.String(), "response.completed") || strings.Contains(w.Body.String(), "private-upstream-error") {
				t.Error("malformed stream exposed completion or upstream payload")
			}
			if w.Code == 200 && !strings.Contains(w.Body.String(), "response.failed") {
				t.Error("missing stream failure")
			}
			inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
			if inv.Status == "success" {
				t.Error("invalid stream was recorded as success")
			}
			status, code := continueResponse(t, b, key, "resp_a")
			if status != 404 || code != "previous_response_not_found" || hits.Load() != 1 {
				t.Errorf("invalid stream authorized continuation %d %v hits=%d", status, code, hits.Load())
			}
		})
	}
}

func TestP04PendingStreamThenContinue(t *testing.T) {
	a, b, cli := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "pending-reference@example.com", "10")
	var hits atomic.Int32
	release := make(chan struct{}, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch hits.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_a\",\"object\":\"response\",\"status\":\"in_progress\"}}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Second):
				return
			}
			fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":"+protocolResponseOK+"}\n\n")
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, strings.Replace(protocolResponseOK, "resp_a", "resp_child", 1))
		}
	}))
	defer up.Close()
	setupResponsesChannel(t, a, up.URL)
	p := storedProfile(org)
	p["features"].(map[string]any)["stream"] = map[string]any{"level": "native"}
	testProfile(t, a, up.URL, p)
	gateway := httptest.NewServer(a.engine)
	defer gateway.Close()
	req, err := http.NewRequestWithContext(t.Context(), "POST", gateway.URL+"/v1/responses", strings.NewReader(`{"model":"test-model","input":"go","stream":true,"store":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := gateway.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("stream start=%d", res.StatusCode)
	}
	keys, err := cli.Keys(t.Context(), "laiai:response:*").Result()
	if err != nil || len(keys) != 2 {
		t.Fatalf("pending binding keys=%d err=%v", len(keys), err)
	}
	if status, code := continueResponse(t, b, key, "resp_a"); status != 404 || code != "previous_response_not_found" || hits.Load() != 1 {
		t.Fatalf("premature branch status=%d code=%v", status, code)
	}
	release <- struct{}{}
	data, err := io.ReadAll(res.Body)
	if err != nil || !strings.Contains(string(data), "response.completed") {
		t.Fatalf("terminal missing: %v", err)
	}
	if status, code := continueResponse(t, b, key, "resp_a"); status != 200 || code != "resp_child" || hits.Load() != 2 {
		t.Fatalf("confirmed branch status=%d code=%v", status, code)
	}
}

func TestP03ContradictoryResponseCannotContinue(t *testing.T) {
	const text = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a"}]}`
	const custom = `{"type":"custom_tool_call","id":"item_c","call_id":"c_1","name":"lookup","input":"echo a"}`
	const added = `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"item_c","call_id":"c_1","name":"lookup","input":""}}

`
	const delta = `data: {"type":"response.custom_tool_call_input.delta","item_id":"item_c","output_index":0,"delta":"echo a"}

`
	for _, tc := range []struct {
		name, item, fields, stream string
		valid                      bool
	}{
		{"completed_with_incomplete_details", text, `,"incomplete_details":{"reason":"max_output_tokens"}`, "", false},
		{"total_token_mismatch", text, `,"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":999}`, "", false},
		{"total_zero_mismatch", text, `,"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":0}`, "", false},
		{"missing_call_id", strings.Replace(custom, `"call_id":"c_1",`, "", 1), "", "", false},
		{"missing_custom_name", strings.Replace(custom, `"name":"lookup",`, "", 1), "", "", false},
		{"missing_custom_input", strings.Replace(custom, `,"input":"echo a"`, "", 1), "", "", false},
		{"duplicate_across_tool_types", custom + `,{"type":"function_call","id":"item_f","name":"lookup","call_id":"c_1","arguments":"{}"}`, "", "", false},
		{"custom_stream_wrong_id", custom, "", added + strings.Replace(delta, "item_c", "item_x", 1), false},
		{"custom_stream_wrong_call", strings.Replace(custom, "c_1", "c_2", 1), "", added + delta, false},
		{"custom_stream_wrong_payload", custom, "", added + strings.Replace(delta, "echo a", "echo b", 1), false},
		{"custom_stream_wrong_kind", custom, "", added + strings.Replace(delta, "custom_tool_call_input", "function_call_arguments", 1), false},
		{"custom_ok", custom, `,"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}`, added + delta, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, _ := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "invalid-proof@example.com", "20")
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if hits.Add(1) > 1 {
					fmt.Fprint(w, strings.Replace(protocolResponseOK, "resp_a", "resp_b", 1))
					return
				}
				answer := fmt.Sprintf(`{"id":"resp_a","object":"response","status":"completed","output":[%s]%s}`, tc.item, tc.fields)
				if tc.stream != "" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"object\":\"response\",\"id\":\"resp_a\",\"status\":\"in_progress\"}}\n\n%sdata: {\"type\":\"response.completed\",\"response\":%s}\n\n", tc.stream, answer)
					return
				}
				fmt.Fprint(w, answer)
			}))
			defer up.Close()
			setupResponsesChannel(t, a, up.URL)
			p := storedProfile(org)
			for _, feature := range []string{"tools.custom", "stream"} {
				p["features"].(wireMap)[feature] = wireMap{"level": "native"}
			}
			testProfile(t, a, up.URL, p)
			w, _ := a.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": "go", "store": true, "stream": tc.stream != ""})
			inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
			status, id := continueResponse(t, b, key, "resp_a")
			if tc.valid {
				if status != 200 || inv.Status != "success" || hits.Load() != 2 {
					t.Errorf("valid custom rejected: status=%d log=%s child=%d id=%v hits=%d %s", w.Code, inv.Status, status, id, hits.Load(), w.Body)
				}
			} else if status != 404 || inv.Status == "success" || hits.Load() != 1 || strings.Contains(w.Body.String(), `"type":"response.completed"`) {
				t.Errorf("invalid evidence accepted: status=%d log=%s child=%d id=%v hits=%d %s", w.Code, inv.Status, status, id, hits.Load(), w.Body)
			}
		})
	}
}
