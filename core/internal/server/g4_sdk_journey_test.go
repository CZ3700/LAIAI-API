//go:build unix && g4restart

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

// Two real HTTP listeners use distinct PG pools and the same test Redis.
// A fixed SDK reads only a known fixture. A different organization must
// not be able to reuse the reference between the call and its response.
func TestG4SDKJourney(t *testing.T) {
	requireJourneyPG(t)
	python := os.Getenv("LAIAI_JOURNEY_PYTHON")
	if !filepath.IsAbs(python) {
		t.Fatal("set LAIAI_JOURNEY_PYTHON to the pinned local client venv/bin/python")
	}
	var hits atomic.Int32
	tool := wireMap{"type": "function", "name": "read_fixture", "parameters": wireMap{"type": "object", "properties": wireMap{"file": wireMap{"type": "string"}}, "required": []any{"file"}, "additionalProperties": false}, "strict": true}
	tools := []any{tool}
	output := []any{wireMap{"type": "function_call_output", "call_id": "call_local", "output": "copper-314159"}}
	compact := []any{wireMap{"type": "compaction", "id": "cmp_local", "encrypted_content": "opaque/A+b=="}}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var m wireMap
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer sk-upstream-secret" || json.NewDecoder(r.Body).Decode(&m) != nil || m["model"] != "test-model" {
			t.Error("unexpected SDK upstream envelope")
			w.WriteHeader(400)
			return
		}
		i := hits.Add(1)
		path := "/responses"
		want := true
		var result []any
		msg := func(text string) []any {
			return []any{wireMap{"id": fmt.Sprintf("msg_%d", i), "type": "message", "role": "assistant", "status": "completed", "content": []any{wireMap{"type": "output_text", "text": text, "annotations": []any{}}}}}
		}
		switch i {
		case 1:
			want = m["input"] == "read fixture" && m["store"] == true && reflect.DeepEqual(m["tools"], tools) && m["previous_response_id"] == nil
			result = []any{wireMap{"type": "function_call", "id": "fc_local", "call_id": "call_local", "arguments": `{"file":"sample.txt"}`, "name": "read_fixture", "status": "completed"}}
		case 2:
			want = m["previous_response_id"] == "resp_1" && m["store"] == true && reflect.DeepEqual(m["input"], output) && reflect.DeepEqual(m["tools"], tools)
			result = msg("received copper-314159")
		case 3:
			path = "/responses/compact"
			history := []any{wireMap{"role": "user", "content": strings.Repeat("history-", 8192)}}
			want = m["previous_response_id"] == "resp_2" && reflect.DeepEqual(m["input"], history) && reflect.DeepEqual(m["tools"], tools)
			result = compact
		case 4:
			want = m["previous_response_id"] == nil && reflect.DeepEqual(m["input"], append(compact, wireMap{"role": "user", "content": "continue"}))
			result = msg("continued copper-314159")
		default:
			want = false
		}
		if !want || r.URL.Path != path {
			t.Errorf("changed arguments or unexpected hop %d path_match=%t", i, r.URL.Path == path)
			w.WriteHeader(400)
			return
		}
		obj := wireMap{"id": fmt.Sprintf("resp_%d", i), "object": "response", "created_at": 1751600000, "status": "completed", "model": "test-model", "output": result, "usage": wireMap{"input_tokens": 30, "output_tokens": 10, "total_tokens": 40}}
		if i == 3 {
			obj["id"] = "cmp_local"
			obj["object"] = "response.compaction"
		}
		if err := json.NewEncoder(w).Encode(obj); err != nil {
			t.Error("writing SDK fixture")
		}
	}))
	t.Cleanup(up.Close)
	// The pre-existing video channel must not share the Responses URL.
	video := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("unexpected media route")
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(video.Close)
	r := newMediaRig(t, video.URL, 10)
	other, _ := seedUserWithCredit(t, r.app, "sdk-peer@example.invalid", "10")
	setupResponsesChannel(t, r.app, up.URL)
	profile := responsesProfile("responses", "store", "previous_response_id", "tools", "compaction")
	profile["store_orgs"] = []uint64{r.org}
	profile["retention_seconds"] = 60
	testProfile(t, r.app, up.URL, profile, responsesProfile("responses.compact", "tools", "previous_response_id", "compaction"))
	cli := testredis.Start(t)
	r.app.srv.relay.UseRedisRateLimiter(cli)
	r.other.srv.relay.UseRedisRateLimiter(cli)
	a, b := httptest.NewServer(r.app.engine), httptest.NewServer(r.other.engine)
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("copper-314159"), 0600); err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(wireMap{"a": a.URL, "b": b.URL, "owner": r.key, "other": other, "tools": tools}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-IB", "-c", sdkJourney)
	cmd.Stdin = &input
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "LANG=C"}
	data, err := cmd.Output()
	if err != nil || string(data) != "sdk-journey-ok\n" || hits.Load() != 4 {
		// Only emit the fixed stage number and HTTP code, never a traceback,
		// SDK diagnostics or the request body.
		var failure struct{ Step, Code int }
		_ = json.Unmarshal(data, &failure)
		t.Fatalf("SDK journey step=%d status=%d upstream=%d exit=%v", failure.Step, failure.Code, hits.Load(), err)
	}
	r.app.srv.relay.Rec.Close()
	r.other.srv.relay.Rec.Close()
	if !g4One[bool](t, r.peer, `WITH results AS (
        SELECT count(*) n, sum(cost_usd) total,
            bool_and(attempts=1 AND status='success' AND cost_usd>0) completed
        FROM logs WHERE org_id=?)
        SELECT n=4 AND completed AND k.used_amount=total AND a.posted_balance=5000-total
            AND a.held_amount=0 AND (SELECT count(*) FROM ledger_journal WHERE kind='capture')=4
            AND NOT EXISTS(SELECT 1 FROM logs WHERE org_id<>? AND cost_usd<>0)
        FROM ledger_accounts a JOIN api_keys k USING(org_id) CROSS JOIN results
        WHERE a.org_id=? AND a.type='user_credit' AND k.key_hash=?`, r.org, r.org, r.org, identity.KeyHash(r.key)) {
		t.Fatal("SDK calls, charges or quota disagree")
	}
	t.Log("G4_SDK openai-python=3.76.1 nodes=2 forwards=4 tools=1 history=65536 foreign=404 resumed=1 capture=4")
}

const sdkJourney = `
import json, sys
from pathlib import Path
import httpx2, openai

cfg = json.load(sys.stdin)
step = 0
try:
    assert openai.__version__ == "3.76.1"
    for key in ("a", "b"):
        prefix = "http://127.0.0.1:"
        assert cfg[key].startswith(prefix) and cfg[key][len(prefix):].isdigit()
    with httpx2.Client(trust_env=False, follow_redirects=False, timeout=10) as http:
        def node(which, key="owner"):
            return openai.OpenAI(base_url=cfg[which]+"/v1", api_key=cfg[key],
                                 http_client=http, max_retries=0).responses
        model = "test-model"
        step = 1
        a = node("a").create(model=model, input="read fixture", store=True, tools=cfg["tools"])
        assert a.id == "resp_1" and a.status == "completed" and len(a.output) == 1
        call = a.output[0]
        assert call.type == "function_call" and call.call_id == "call_local" and call.id == "fc_local"
        assert call.name == "read_fixture" and json.loads(call.arguments) == {"file":"sample.txt"}
        value = Path("sample.txt").read_text()
        result = [{"type":"function_call_output", "call_id":call.call_id, "output":value}]
        step = 2
        try:
            node("b", "other").create(model=model, input=result, previous_response_id=a.id)
        except openai.NotFoundError as e:
            assert e.status_code == 404 and e.code == "previous_response_not_found"
        else:
            raise AssertionError("wrong organization continued")
        step = 3
        b = node("b").create(model=model, input=result, previous_response_id=a.id, store=True, tools=cfg["tools"])
        assert b.id == "resp_2" and b.status == "completed" and b.output_text == "received "+value
        step = 4
        window = node("a").compact(model=model, previous_response_id=b.id, tools=cfg["tools"],
                                  input=[{"role":"user","content":"history-"*8192}])
        assert window.id == "cmp_local" and window.object == "response.compaction"
        assert len(window.output) == 1 and window.output[0].encrypted_content == "opaque/A+b=="
        step = 5
        answer = node("b").create(model=model, input=[*window.output, {"role":"user", "content":"continue"}])
        assert answer.id == "resp_4" and answer.status == "completed" and answer.output_text == "continued "+value
    print("sdk-journey-ok")
except Exception as exc:
    print(json.dumps({"Step":step, "Code":getattr(exc, "status_code", 0)}))
    sys.exit(1)
`
