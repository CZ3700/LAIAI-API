package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestP05CompactContract(t *testing.T) {
	a, b, _ := protocolNodes(t)
	db := a.srv.db
	if err := db.Exec(rulesAdminTestSchema).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO model_rule_bindings(model,is_active,enable_log_content) VALUES('test-model',1,1)`).Error; err != nil {
		t.Fatal(err)
	}
	key, org := seedUserWithCredit(t, a, "compact-contract@example.com", "20")
	var hit, wrong atomic.Int32
	var status atomic.Value
	tools := []any{wireMap{"type": "function", "name": "lookup", "strict": false, "parameters": wireMap{"type": "object"}}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/responses" {
			fmt.Fprint(w, protocolResponseOK)
			return
		}
		var req wireMap
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/responses/compact" || req["previous_response_id"] != "resp_a" || !reflect.DeepEqual(req["tools"], tools) {
			t.Errorf("changed compact request %v %s", req, r.URL.Path)
		}
		window := compactWindow
		state := status.Load().(string)
		switch state {
		case "upstream-rejection":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"cannot decode opaque/A+b=="}}`)
			return
		case "empty-message":
			window = strings.Replace(window, `"content":"after"`, `"content":[]`, 1)
			state = "completed"
		case "bad-compaction":
			window = strings.Replace(window, `"type":"compaction"`, `"type":"compaction","status":"failed"`, 1)
			state = "completed"
		}
		fmt.Fprintf(w, `{"id":"cmp_1","object":"response.compaction","status":%q,"output":%s,"usage":{"input_tokens":8,"output_tokens":2}}`, state, window)
	}))
	defer upstream.Close()
	setupResponsesChannel(t, a, upstream.URL)
	profile := responsesProfile("responses.compact", "tools", "previous_response_id", "compaction")
	testProfile(t, a, upstream.URL, storedProfile(org), profile)
	parent := makeStoredResponse(t, a, key)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { wrong.Add(1); w.WriteHeader(503) }))
	defer other.Close()
	setupResponsesChannel(t, a, other.URL)
	testProfile(t, a, other.URL, storedProfile(org), profile)
	if err := db.Exec("UPDATE channels SET priority=100 WHERE base_url=?", other.URL).Error; err != nil {
		t.Fatal(err)
	}
	req := wireMap{"model": "test-model", "input": []any{wireMap{"type": "compaction", "encrypted_content": "opaque/A+b=="}}, "previous_response_id": parent, "tools": tools}
	path := "/v1/responses/compact"
	// The second node resolves an already stored parent even if another
	// endpoint is currently preferred for new requests.
	status.Store("completed")
	w, _ := b.do(t, "POST", path, key, req)
	if w.Code != 200 || hit.Load() != 2 || wrong.Load() != 0 {
		t.Errorf("pinned parent status=%d dispatches=%d other=%d", w.Code, hit.Load(), wrong.Load())
	}
	// Five consecutive malformed completions open the target circuit.
	// Exercise the real 400 before this threshold, then verify the pin
	// cannot escape to the healthy alternative once the circuit opens.
	for _, state := range []string{"completed", "upstream-rejection", "failed", "cancelled", "in_progress", "empty-message", "bad-compaction"} {
		t.Run(state, func(t *testing.T) {
			status.Store(state)
			before := hit.Load()
			w, _ := a.do(t, "POST", path, key, req)
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			want := 502
			switch state {
			case "completed":
				want = 200
			case "upstream-rejection":
				want = 400
			}
			if w.Code != want || hit.Load() != before+1 || wrong.Load() != 0 || (inv.Status == "success") != (want == 200) {
				t.Fatalf("expected %d, got %d invocation=%s dispatched=%d other=%d", want, w.Code, inv.Status, hit.Load()-before, wrong.Load())
			}
			if want != 200 && strings.Contains(w.Body.String(), "opaque") {
				t.Error("error echoed encrypted content")
			}
			var n int64
			if err := db.Table("logs").Where("id=? AND (request_content LIKE ? OR upstream_req_content LIKE ? OR response_content LIKE ? OR error_brief LIKE ?)", inv.ID, "%opaque%", "%opaque%", "%opaque%", "%opaque%").Count(&n).Error; err != nil || n != 0 {
				t.Errorf("encrypted content in logs rows=%d err=%v", n, err)
			}
		})
	}
	status.Store("completed")
	atOpen := hit.Load()
	w, _ = a.do(t, "POST", path, key, req)
	if w.Code != 503 || hit.Load() != atOpen || wrong.Load() != 0 {
		t.Fatalf("open compact target switched or dispatched: HTTP %d, calls=%d other=%d", w.Code, hit.Load()-atOpen, wrong.Load())
	}
	testProfile(t, a, upstream.URL, storedProfile(org), responsesProfile("responses.compact", "previous_response_id", "compaction"))
	before := hit.Load()
	w, out := a.do(t, "POST", path, key, req)
	e, _ := out["error"].(wireMap)
	if w.Code != 400 && w.Code != 404 || hit.Load() != before || wrong.Load() != 0 {
		t.Errorf("undeclared tools accepted status=%d error=%v", w.Code, e)
	}
}
