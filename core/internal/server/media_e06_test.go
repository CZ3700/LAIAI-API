package server

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
)

// Exercise the real HTTP handlers and read both the aggregate and attempts
// through a second PostgreSQL pool, after the async recorder has drained.
func TestE06MediaDelivery(t *testing.T) {
	const (
		images = "/v1/images/generations"
		edits  = "/v1/images/edits"
		speech = "/v1/audio/speech"
		embed  = "/v1/embeddings"
		rerank = "/v1/rerank"
	)
	inputs := map[string]string{
		images: `{"model":"test-model","prompt":"mix","n":2}`,
		edits:  `{"model":"test-model","prompt":"mix","image":["https://asset.invalid/src"],"n":2}`,
		speech: `{"model":"test-model","input":"hello"}`,
		embed:  `{"model":"test-model","input":"hi","dimensions":2}`,
		rerank: `{"model":"test-model","query":"q","documents":["hello"]}`,
	}
	frame := base64.StdEncoding.EncodeToString(append([]byte{0xff, 0xfb, 0x90, 0xc0}, make([]byte, 413)...))
	events := "data: {\"data\":\"" + frame + "\"}\n\n"
	cases := []struct {
		name, path, reply                string
		status                           int
		terminal, delivery, family, cost string
	}{
		{"edit_complete", edits, `{"data":[{"url":"https://asset.invalid/one"},{"url":"https://asset.invalid/two"}]}`, 200, "completed", "delivered", "", "0.08"},
		{"edit_partial", edits, `{"data":[{"url":"https://asset.invalid/one"}]}`, 200, "completed", "partial", "", "0.04"},
		{"one_of_two", images, `{"data":[{"url":"https://asset.invalid/one"}]}`, 200, "completed", "partial", "", "0.04"},
		{"no_images", images, `{"error":{"message":"bad"}}`, 502, "failed", "none", "invalid", "0"},
		{"pending", images, `{"output":{"task_id":"pending-1","task_status":"PENDING"}}`, 202, "pending", "none", "", "0"},
		{"refused", images, `{"promptFeedback":{"blockReason":"SAFETY"}}`, 400, "refused", "none", "refused", "0"},
		{"audio", speech, events + "data: [DONE]\n\n", 200, "completed", "delivered", "", "0.000075"},
		{"cut_short", speech, events, 200, "truncated", "partial", "truncated", "0"},
		{"invalid_first", speech, "data: {\"success\":false}\n\n", 502, "failed", "none", "invalid", "0"},
		{"zero_embed", embed, `{"data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":0,"total_tokens":0}}`, 200, "completed", "delivered", "", "0"},
		{"zero_tokens", rerank, `{"results":[{"index":0,"relevance_score":0.81}],"usage":{"total_tokens":0},"meta":{"billed_units":{"search_units":7}}}`, 200, "completed", "delivered", "", "0"},
		{"zero_units", rerank, `{"results":[{"index":0,"relevance_score":0.81}],"usage":{"total_tokens":0},"meta":{"billed_units":{"search_units":0}}}`, 200, "completed", "delivered", "", "0"},
		{"positive", embed, `{"data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":9000,"total_tokens":9000}}`, 200, "completed", "delivered", "", "0.018"},
	}
	var current, calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		tc := cases[current.Load()]
		if tc.path == speech {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		_, _ = io.WriteString(w, tc.reply)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 30)
	setupChannelAndPrice(t, r.app, up.URL)
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.04,tts_usd_per_1k_chars=0.015 WHERE model='test-model'`)
	cfg := fmt.Sprintf(`{"media_capabilities":[{"org_id":%d,"provider":"openai","model":"test-model","config_id":0,"adapter":"audio-v1","action":"speech","input":"json","output":"mp3","enabled":true}]}`, r.org)
	mediaSQL(t, r.db, `UPDATE channels SET config_json=? WHERE name='mock'`, cfg)
	ids := make([]string, len(cases))
	for i, tc := range cases {
		current.Store(int32(i))
		resp, _ := mediaReq(r.app, "POST", tc.path, r.key, inputs[tc.path], nil)
		ids[i] = resp.Header().Get("X-Request-ID")
		if resp.Code != tc.status || ids[i] == "" {
			t.Fatalf("%s: status=%d request=%q", tc.name, resp.Code, ids[i])
		}
		if tc.path == speech && resp.Code == 200 && resp.Body.Len() != 417 {
			t.Error("missing speech frame")
		}
	}
	rec := r.app.srv.relay.Rec
	rec.Close()
	if int(calls.Load()) != len(cases) || rec.AttemptDrops() != 0 {
		t.Fatalf("calls=%d drops=%d", calls.Load(), rec.AttemptDrops())
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv := waitInvocation(t, r.peer, "request_id=?", ids[i])
			rows, err := invocation.LoadAttempts(t.Context(), r.peer, r.org, ids[i])
			if err != nil || len(rows) != 1 {
				t.Fatalf("attempts=%d err=%v", len(rows), err)
			}
			a := rows[0]
			if !inv.CostUSD.Equal(decimal.RequireFromString(tc.cost)) || a.Terminal != tc.terminal || a.Delivery != tc.delivery || a.ErrorFamily != tc.family || a.ReleasedUs == 0 || a.RouteRevision == 0 {
				t.Errorf("cost=%s terminal=%s delivery=%s family=%s release=%d rev=%d", inv.CostUSD, a.Terminal, a.Delivery, a.ErrorFamily, a.ReleasedUs, a.RouteRevision)
			}
			if tc.path == speech {
				if !a.Stream || !inv.IsStream {
					t.Errorf("stream aggregate=%t attempt=%t", inv.IsStream, a.Stream)
				}
				if tc.status == 200 && (a.Frames != 1 || a.FirstContentUs == 0 || a.FirstWriteUs < a.FirstContentUs || a.LastWriteUs < a.FirstWriteUs) {
					t.Errorf("frames=%d content=%d write=%d last=%d", a.Frames, a.FirstContentUs, a.FirstWriteUs, a.LastWriteUs)
				}
				if tc.status >= 400 && (a.Frames != 0 || a.FirstContentUs != 0) {
					t.Error("counted error JSON as playable media")
				}
			}
			if tc.path == embed || tc.path == rerank {
				if !a.UsagePresent || inv.UsageSource != invocation.UsageSourceUpstream || tc.cost == "0" && inv.PromptTokens != 0 {
					t.Errorf("usage=%t source=%s tokens=%d", a.UsagePresent, inv.UsageSource, inv.PromptTokens)
				}
				if tc.name == "zero_units" && !strings.Contains(inv.ResponseContent, `"search_units":0`) || tc.name == "zero_tokens" && !strings.Contains(inv.ResponseContent, `"search_units":7`) {
					t.Error("search units not preserved")
				}
			}
		})
	}
}
