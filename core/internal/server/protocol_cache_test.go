package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/relay"
)

const cacheAnswer = `{"type":"message","id":"msg_c","role":"assistant","model":"claude-a","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":20,"output_tokens":3,"cache_read_input_tokens":80,"cache_creation_input_tokens":2000,"cache_creation":{"ephemeral_5m_input_tokens":1000,"ephemeral_1h_input_tokens":1000}}}`
const aliasAnswer = `{"id":"cmpl-cache","object":"chat.completion","model":"physical-A","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":200,"completion_tokens":1,"total_tokens":201}}`

func cacheRecord(t *testing.T, s *gin999, w *httptest.ResponseRecorder) invocation.InvocationContent {
	t.Helper()
	inv := waitInvocation(t, s.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
	var data invocation.InvocationContent
	if err := s.srv.db.Table("logs").Where("id=?", inv.ID).Take(&data).Error; err != nil {
		t.Fatal(err)
	}
	return data
}

func TestP10CacheBoundaries(t *testing.T) {
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "cache-boundary@example.com", "20")
	var hits atomic.Int32
	marker := func(ttl string) wireMap { return wireMap{"type": "ephemeral", "ttl": ttl} }
	part := func(text string) wireMap { return wireMap{"type": "text", "text": text} }
	marked := func(text, ttl string) wireMap { v := part(text); v["cache_control"] = marker(ttl); return v }
	system := []any{marked("policy", "1h"), part("second")}
	last := []any{part("before"), marked("question", "5m")}
	tool := wireMap{"name": "lookup", "input_schema": wireMap{"type": "object"}, "cache_control": marker("1h")}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var got wireMap
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
			return
		}
		tools, _ := got["tools"].([]any)
		var first wireMap
		if len(tools) > 0 {
			first, _ = tools[0].(wireMap)
		}
		if !reflect.DeepEqual(got["system"], system) || !reflect.DeepEqual(first["cache_control"], marker("1h")) || !reflect.DeepEqual(got["messages"], []any{wireMap{"role": "user", "content": last}}) {
			t.Errorf("moved cache markers: %v", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, cacheAnswer)
	}))
	defer up.Close()
	vendorChannel(t, s, "anthropic", "claude-a", up.URL+"/v1")
	native := wireMap{"model": "claude-a", "max_tokens": 32, "system": system, "messages": []any{wireMap{"role": "user", "content": last}}, "tools": []any{tool}}
	chat := wireMap{"model": "claude-a", "max_tokens": 32, "messages": []any{wireMap{"role": "system", "content": system}, wireMap{"role": "user", "content": last}}, "tools": []any{wireMap{"type": "function", "function": wireMap{"name": "lookup", "parameters": tool["input_schema"]}, "cache_control": marker("1h")}}}
	for _, c := range []struct {
		path string
		body wireMap
	}{{"/v1/messages", native}, {"/v1/chat/completions", chat}} {
		w := vendorRequest(t, s, c.path, key, c.body, map[string]string{"anthropic-version": "2023-06-01"})
		if w.Code != 200 {
			t.Errorf("%s %d %s", c.path, w.Code, w.Body)
			continue
		}
		rec := cacheRecord(t, s, w)
		for _, v := range []string{w.Body.String(), rec.ResponseContent} {
			if !strings.Contains(v, `"ephemeral_5m_input_tokens":1000`) || !strings.Contains(v, `"ephemeral_1h_input_tokens":1000`) {
				t.Errorf("%s TTL lost: %s", c.path, v)
			}
		}
		if !strings.Contains(rec.ResponseContent, `"prompt_tokens":2100`) || !strings.Contains(rec.ResponseContent, `"cached_tokens":80`) {
			t.Errorf("wrong totals: %s", rec.ResponseContent)
		}
	}
	if hits.Load() != 2 {
		t.Errorf("hits=%d", hits.Load())
	}
	chat["prompt_cache_key"] = "other-protocol"
	w := vendorRequest(t, s, "/v1/chat/completions", key, chat, nil)
	if w.Code < 400 || w.Code > 499 || hits.Load() != 2 {
		t.Error("lossy mixed cache fields accepted or dispatched")
	}
}

func TestP10ScopedKey(t *testing.T) {
	s, db := setupRelayServer(t)
	if err := db.Exec(rulesAdminTestSchema).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO model_rule_bindings(model,is_active,enable_log_content) VALUES('test-model',1,1)`).Error; err != nil {
		t.Fatal(err)
	}
	keyA, _ := seedUserWithCredit(t, s, "cache-key-a@example.com", "20")
	keyB, _ := seedUserWithCredit(t, s, "cache-key-b@example.com", "20")
	var mu sync.Mutex
	var keys []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v wireMap
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			t.Error(err)
			return
		}
		k, _ := v["prompt_cache_key"].(string)
		mu.Lock()
		keys = append(keys, k)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, strings.Replace(aliasAnswer, `"ok"`, fmt.Sprintf("%q", k), 1))
	}))
	defer up.Close()
	ch := vendorChannel(t, s, "openai", "test-model", up.URL)
	const orig = "same-template-never-log"
	body := wireMap{"model": "test-model", "max_tokens": 32, "prompt_cache_key": orig, "messages": []any{wireMap{"role": "user", "content": "cache me"}}}
	for i, key := range []string{keyA, keyB, keyA, keyA} {
		if i == 3 {
			if err := db.Exec(`UPDATE channels SET model_mapping='{"test-model":"physical-B"}' WHERE id=?`, ch).Error; err != nil {
				t.Fatal(err)
			}
			s.srv.relay.InvalidateCache(relay.KindAll, "")
		}
		w := vendorRequest(t, s, "/v1/chat/completions", key, body, nil)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		rec := cacheRecord(t, s, w)
		mu.Lock()
		scoped := keys[i]
		mu.Unlock()
		data, _ := json.Marshal(rec)
		if len(scoped) != 64 || strings.Contains(string(data), orig) || strings.Contains(string(data), scoped) {
			t.Errorf("case %d raw or scoped key disclosed", i)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 4 || keys[0] == keys[1] || keys[0] != keys[2] || keys[2] == keys[3] {
		t.Error("cache scope must be stable and separated by organization and mapped model")
	}
}

func TestP10AliasWindow(t *testing.T) {
	s, db := setupRelayServer(t)
	var small, big atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		small.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, aliasAnswer)
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		big.Add(1)
		w.Header().Set("Content-Type", "application/json")
		var req wireMap
		if json.NewDecoder(r.Body).Decode(&req) != nil || req["model"] != "physical-B" || req["max_tokens"] != float64(36) {
			t.Error("mapped model or output changed")
		}
		fmt.Fprint(w, aliasAnswer)
	}))
	defer b.Close()
	setupTwoChannels(t, s, a.URL, b.URL)
	if err := db.Exec(`UPDATE channels SET model_mapping='{"test-model":"physical-A"}',config_json='{"context_windows":{"physical-A":{"limit":64,"tokenizer":"cl100k_base"}}}' WHERE name='primary'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE channels SET model_mapping='{"test-model":"physical-B"}' WHERE name='fallback'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO model_meta(model,context_length) VALUES ('physical-B',1000)`).Error; err != nil {
		t.Fatal(err)
	}
	s.srv.relay.InvalidateCache(relay.KindAll, "")
	key, _ := seedUserWithCredit(t, s, "cache-window@example.com", "20")
	req := wireMap{"model": "test-model", "max_tokens": 36, "messages": []any{wireMap{"role": "user", "content": strings.Repeat(" token", 40)}}}
	w := vendorRequest(t, s, "/v1/chat/completions", key, req, nil)
	if w.Code != 200 || small.Load() != 0 || big.Load() != 1 || w.Header().Get("X-LAIAI-Context-Check") != "estimated" {
		t.Errorf("alias selection %d small=%d big=%d context=%q", w.Code, small.Load(), big.Load(), w.Header().Get("X-LAIAI-Context-Check"))
	}
	req["max_tokens"] = 1001
	w = vendorRequest(t, s, "/v1/chat/completions", key, req, nil)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "context_length_exceeded") || small.Load() != 0 || big.Load() != 1 {
		t.Errorf("oversized %d %s small=%d big=%d", w.Code, w.Body, small.Load(), big.Load())
	}
}

func TestP10GeminiCacheGrant(t *testing.T) {
	s, db := setupRelayServer(t)
	key, org := seedUserWithCredit(t, s, "gem-cache-owner@example.com", "20")
	var kid uint64
	if err := db.Table("api_keys").Select("id").Scan(&kid).Error; err != nil {
		t.Fatal(err)
	}
	other, _ := seedUserWithCredit(t, s, "gem-cache-other@example.com", "20")
	const resource = "cachedContents/owned_123"
	const path = "/v1beta/models/g-proof:generateContent"
	body := strings.Replace(gemPlain, "{", `{"cachedContent":"`+resource+`",`, 1)
	var hits, proofs atomic.Int32
	var invalid atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req wireMap
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad body")
			return
		}
		reply := gemOne
		w.Header().Set("Content-Type", "application/json")
		if req["cachedContent"] != nil {
			hits.Add(1)
			if req["cachedContent"] != resource || r.URL.Path != path && r.URL.Path != strings.Replace(path, "generateContent", "streamGenerateContent", 1) {
				t.Error("wrong resource or endpoint")
			}
		} else {
			proofs.Add(1)
			if !invalid.Load() {
				parts := req["contents"].([]any)[0].(wireMap)["parts"].([]any)
				text := strings.TrimPrefix(parts[0].(wireMap)["text"].(string), "Reply with exactly ")
				reply = strings.Replace(reply, `"ok"`, fmt.Sprintf("%q", text), 1)
			}
		}
		if strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			if r.URL.Query().Get("alt") != "sse" {
				t.Error("stream path lacks alt")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", reply)
			return
		}
		fmt.Fprint(w, reply)
	}))
	defer up.Close()
	id := vendorChannel(t, s, "gemini", "g-proof", up.URL)
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	p := vendorProfile("gemini", "g-proof", "gemini.generate_content", "v1beta")
	grant := relay.ProtocolObjectGrant{OrgID: uint64(org), KeyID: kid, Type: "gemini.cachedContent", Digest: relay.ProtocolObjectDigest("gemini.cachedContent", resource)}
	p["object_grants"] = []relay.ProtocolObjectGrant{grant}
	deny := func(key, path, raw string) {
		t.Helper()
		before := hits.Load()
		w := vendorRequest(t, s, path, key, raw, nil)
		if w.Code != 400 || hits.Load() != before || strings.Contains(w.Body.String(), resource) {
			t.Errorf("expected local rejection got %d hits=%d", w.Code, hits.Load()-before)
		}
	}
	deny(key, path, body)
	invalid.Store(true)
	w, _ := s.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/protocols/probe", id), wireMap{"model": "g-proof", "profile": p})
	if w.Code != 502 || proofs.Load() != 1 {
		t.Fatalf("invalid enrollment status %d hits=%d", w.Code, proofs.Load())
	}
	invalid.Store(false)
	grant.KeyID++
	p["object_grants"] = []relay.ProtocolObjectGrant{grant}
	enrollClientModel(t, s, id, p)
	deny(key, path, body)
	grant.KeyID--
	p["object_grants"] = []relay.ProtocolObjectGrant{grant}
	enrollClientModel(t, s, id, p)
	w = vendorRequest(t, s, path, key, body, nil)
	if w.Code != 200 || hits.Load() != 1 {
		t.Fatalf("authorized grant %d %s", w.Code, w.Body)
	}
	if rec := cacheRecord(t, s, w); strings.Contains(fmt.Sprint(rec), resource) {
		t.Error("persisted cache name")
	}
	deny(other, path, body)
	deny(key, strings.Replace(path, "v1beta", "v1", 1), body)
	deny(key, strings.Replace(path, "generateContent", "streamGenerateContent", 1), body)
	deny(key, path, strings.Replace(body, resource, "cachedContents/other", 1))
	deny(key, path, strings.Replace(body, resource, "cachedContents/not/valid", 1))
	streamPath := strings.Replace(path, "generateContent", "streamGenerateContent", 1)
	p["features"].(wireMap)["stream"] = wireMap{"level": "native"}
	enrollClientModel(t, s, id, p)
	if w = vendorRequest(t, s, streamPath, key, body, nil); w.Code != 200 || hits.Load() != 2 || !strings.Contains(w.Body.String(), "STOP") {
		t.Fatalf("stream grant %d hits=%d %s", w.Code, hits.Load(), w.Body)
	}
	deny(key, strings.Replace(path, "generateContent", "countTokens", 1), `{"generateContentRequest":`+body+"}")
	if err := db.Exec("UPDATE channels SET model_mapping=? WHERE id=?", `{"g-proof":"other"}`, id).Error; err != nil {
		t.Fatal(err)
	}
	s.srv.relay.InvalidateCache(relay.KindAll, "")
	deny(key, path, body)
	if err := db.Exec("UPDATE channels SET model_mapping='' WHERE id=?", id).Error; err != nil {
		t.Fatal(err)
	}
	s.srv.relay.InvalidateCache(relay.KindAll, "")
	if w, _ := s.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/credentials", id), wireMap{"api_key": "second-test-key"}); w.Code != 201 {
		t.Fatal(w.Code)
	}
	deny(key, path, body)
	before := proofs.Load()
	w, _ = s.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/protocols/probe", id), wireMap{"model": "g-proof", "profile": p})
	if w.Code != 400 || proofs.Load() != before {
		t.Errorf("ambiguous account probe=%d", w.Code)
	}
}

func TestP10WindowRevision(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, aliasAnswer)
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 20)
	setupChannelAndPrice(t, rig.app, up.URL)
	req := wireMap{"model": "test-model", "max_tokens": 256, "messages": []any{wireMap{"role": "user", "content": "hi"}}}
	dispatch := func(code int, n int32) {
		t.Helper()
		w := vendorRequest(t, rig.other, "/v1/chat/completions", rig.key, req, nil)
		if w.Code != code || hits.Load() != n {
			t.Fatalf("want status=%d hits=%d got %d %d %s", code, n, w.Code, hits.Load(), w.Body)
		}
	}
	dispatch(200, 1)
	// A second gateway observes the database generation independently of
	// the admin writer. Do not force-invalidate its local cache in this test.
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); rig.other.srv.relay.RunRouteSync(ctx) }()
	defer func() { stop(); <-done }()
	refresh := func() {
		t.Helper()
		var rev uint64
		if err := rig.db.Table("route_generation").Select("revision").Scan(&rev).Error; err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(7 * time.Second); time.Now().Before(until); {
			if rig.other.srv.relay.RouteWatermark() >= rev {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("peer did not publish revision %d", rev)
	}
	mediaSQL(t, rig.db, `INSERT INTO model_meta(model,context_length) VALUES('test-model',100) ON CONFLICT(model) DO UPDATE SET context_length=100`)
	refresh()
	dispatch(400, 1)
	mediaSQL(t, rig.db, `UPDATE model_meta SET context_length=400 WHERE model='test-model'`)
	refresh()
	dispatch(200, 2)
	mediaSQL(t, rig.db, `DELETE FROM model_meta WHERE model='test-model'`)
	refresh()
	req["max_tokens"] = 1<<20 + 1
	dispatch(400, 2)
	var frozen int64
	if err := rig.db.Table("ledger_holds").Where("status=0").Count(&frozen).Error; err != nil || frozen != 0 {
		t.Fatalf("orphan holds=%d err=%v", frozen, err)
	}
}

func TestP10ResponsesScope(t *testing.T) {
	s, _ := setupRelayServer(t)
	keyA, _ := seedUserWithCredit(t, s, "cache-response-a@example.com", "20")
	keyB, _ := seedUserWithCredit(t, s, "cache-response-b@example.com", "20")
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, s, up.URL)
	testProfile(t, s, up.URL, responsesProfile("responses", "prompt_cache_key"))
	body := wireMap{"model": "test-model", "input": "hi", "prompt_cache_key": "same"}
	var scoped []string
	for _, key := range []string{keyA, keyB, keyA} {
		w := vendorRequest(t, s, "/v1/responses", key, body, nil)
		if w.Code != 200 {
			t.Fatalf("status=%d %s", w.Code, w.Body)
		}
		v, _ := last.Load().(wireMap)["prompt_cache_key"].(string)
		if len(v) != 64 {
			t.Fatal("missing scoped response key")
		}
		scoped = append(scoped, v)
	}
	if scoped[0] != scoped[2] || scoped[1] == scoped[0] {
		t.Fatal("incorrect organization isolation")
	}
}

func TestP10CacheRollback(t *testing.T) {
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "cache-rollback@example.com", "20")
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, cacheAnswer)
	}))
	defer up.Close()
	vendorChannel(t, s, "anthropic", "claude-a", up.URL)
	policy, err := relay.ParseProtocolPolicy("cache_mapping", "")
	if err != nil {
		t.Fatal(err)
	}
	s.srv.relay.SetProtocolPolicy(policy)
	chat := `{"model":"claude-a","max_tokens":32,"messages":[{"role":"user","content":[{"type":"text","text":"q","cache_control":{"type":"ephemeral"}}]}]}`
	if w := vendorRequest(t, s, "/v1/chat/completions", key, chat, nil); w.Code != 400 || hits.Load() != 0 {
		t.Fatal("bridge rollback did not apply")
	}
	if w := vendorRequest(t, s, "/v1/messages", key, chat, map[string]string{"anthropic-version": "2023-06-01"}); w.Code != 200 || hits.Load() != 1 {
		t.Fatal("rollback affected native")
	}
}
