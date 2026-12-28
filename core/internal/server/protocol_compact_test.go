package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

const compactWindow = `[{"type":"message","role":"user","content":"before"},{"type":"compaction","id":"cmp_1","encrypted_content":"opaque/A+b==\u003d"},{"type":"message","role":"user","content":"after"}]`

func TestP05CompactEndpoint(t *testing.T) {
	srv, db := setupRelayServer(t)
	var calls atomic.Int32
	var empty atomic.Bool
	var want []any
	if err := json.Unmarshal([]byte(compactWindow), &want); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
			t.Error("wrong credential")
		}
		w.Header().Set("Content-Type", "application/json")
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/responses/compact":
			if _, has := req["store"]; has {
				t.Error("compact should not add store")
			}
			if empty.Load() {
				fmt.Fprint(w, `{"id":"cmp_1","object":"response.compaction","output":[]}`)
				return
			}
			fmt.Fprint(w, `{"id":"cmp_1","object":"response.compaction","output":`+compactWindow+`,"usage":{"input_tokens":200,"output_tokens":10}}`)
		case "/responses":
			if !reflect.DeepEqual(req["input"], want) {
				t.Errorf("changed window %v", req["input"])
			}
			fmt.Fprint(w, protocolResponseOK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer up.Close()
	setupResponsesChannel(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "compact@example.com", "10")
	path := "/v1/responses/compact"
	req := map[string]any{"model": "test-model", "input": "summarize"}
	w, _ := srv.do(t, "POST", path, key, req)
	if w.Code != 400 || calls.Load() != 0 {
		t.Errorf("undeclared status=%d calls=%d", w.Code, calls.Load())
	}
	testProfile(t, srv, up.URL, responsesProfile("responses.compact", "compaction"), responsesProfile("responses", "compaction"))
	for _, stream := range []bool{true, false} {
		req["stream"] = stream
		w, _ = srv.do(t, "POST", path, key, req)
		if w.Code != 400 || calls.Load() != 0 {
			t.Errorf("stream present status=%d calls=%d", w.Code, calls.Load())
		}
	}
	delete(req, "stream")
	w, out := srv.do(t, "POST", path, key, req)
	if w.Code != 200 || !reflect.DeepEqual(out["output"], want) {
		t.Fatalf("compact %d %v", w.Code, out)
	}
	req["input"] = out["output"]
	w, _ = srv.do(t, "POST", "/v1/responses", key, req)
	if w.Code != 200 || calls.Load() != 2 {
		t.Fatalf("replay %d calls=%d", w.Code, calls.Load())
	}
	inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
	var n int64
	if err := db.Table("logs").Where("id=? AND (request_content LIKE ? OR upstream_req_content LIKE ? OR error_brief LIKE ?)", inv.ID, "%opaque%", "%opaque%", "%opaque%").Count(&n).Error; err != nil || n != 0 {
		t.Errorf("opaque content logged n=%d err=%v", n, err)
	}
	empty.Store(true)
	w, _ = srv.do(t, "POST", path, key, req)
	if w.Code != 502 || calls.Load() != 3 {
		t.Errorf("empty response status=%d calls=%d", w.Code, calls.Load())
	}
}

func TestP05AutoCompaction(t *testing.T) {
	srv, _ := setupRelayServer(t)
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "autocompact@example.com", "10")
	req := map[string]any{"model": "test-model", "input": "go", "context_management": []any{map[string]any{"type": "compaction", "compact_threshold": float64(8192)}}}
	for _, f := range [][]string{{}, {"context_management"}, {"context_management", "compact_threshold"}} {
		testProfile(t, srv, up.URL, responsesProfile("responses", f...))
		w, _ := srv.do(t, "POST", "/v1/responses", key, req)
		got := last.Load().(map[string]any)
		if len(f) < 2 {
			if w.Code != 400 || len(got) > 0 {
				t.Errorf("missing flags %v status=%d sent=%v", f, w.Code, got)
			}
		} else if w.Code != 200 || !reflect.DeepEqual(got["context_management"], req["context_management"]) {
			t.Errorf("auto management status=%d got=%v", w.Code, got)
		}
	}
}
