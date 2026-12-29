package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
)

func TestM14Retrieval(t *testing.T) {
	for _, tc := range []struct {
		path, answer string
		req          map[string]any
	}{
		{"/v1/embeddings", `"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":7000}}`, map[string]any{"model": "embed-test", "input": "one"}},
		{"/v1/rerank", `"results":[{"index":0,"relevance_score":0.7}],"meta":{"billed_units":{"search_units":777777}}}`, map[string]any{"model": "embed-test", "query": "q", "documents": []string{"test"}}},
	} {
		t.Run(strings.TrimPrefix(tc.path, "/v1/"), func(t *testing.T) {
			srv, db := setupRelayServer(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, "{")
				w.(http.Flusher).Flush()
				time.Sleep(120 * time.Millisecond)
				fmt.Fprint(w, tc.answer)
			}))
			defer up.Close()
			setupEmbeddingsChannel(t, srv, up.URL)
			key, _ := seedUserWithCredit(t, srv, "retrieval@example.com", "10")
			w, out := srv.do(t, "POST", tc.path, key, tc.req)
			if w.Code != 200 {
				t.Fatalf("status=%d %v", w.Code, out)
			}
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			t.Logf("first_byte_ms=%d duration_ms=%d prompt_tokens=%d source=%s", inv.FRTMs, inv.DurationMs, inv.PromptTokens, inv.UsageSource)
			if inv.DurationMs-inv.FRTMs < 85 {
				t.Errorf("first response byte measured at end of body")
			}
			if tc.path == "/v1/rerank" {
				if inv.UsageSource != invocation.UsageSourceEstimated || inv.PromptTokens <= 0 || inv.PromptTokens >= 100 || !strings.Contains(inv.ResponseContent, `"search_units":777777`) {
					t.Fatalf("units misattributed: %s", inv.ResponseContent)
				}
			}
		})
	}
}

func TestM14StoredSearchUnits(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"model":"test-model","model_version":"v1","data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":50,"total_tokens":%d,"search_units":%d}}`, 50+i, i-1)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 30)
	setupChannelAndPrice(t, r.app, up.URL)
	cfg := fmt.Sprintf(`{"media_capabilities":[{"enabled":true,"provider":"openai","org_id":%d,"config_id":0,"model":"test-model","adapter":"retrieval-v1","action":"embeddings","input":"text","output":"float","dimensions":2,"allow_split":true,"batch_size":1,"model_version":"v1"}]}`, r.org)
	mediaSQL(t, r.db, `UPDATE channels SET config_json=? WHERE name='mock'`, cfg)
	var ids []string
	for i, in := range []string{`"a"`, `["b","c"]`} {
		w, _ := mediaReq(r.app, "POST", "/v1/embeddings", r.key, `{"model":"test-model","dimensions":2,"input":`+in+"}", nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"search_units":%d`, i*3)) {
			t.Errorf("HTTP %d body=%s", w.Code, w.Body)
		}
		ids = append(ids, w.Header().Get("X-Request-Id"))
	}
	r.app.srv.relay.Rec.Close()
	for i, id := range ids {
		inv := waitInvocation(t, r.peer, "request_id=?", id)
		wantTotal := []int{51, 105}[i]
		if !strings.Contains(inv.ResponseContent, fmt.Sprintf(`"total_tokens":%d`, wantTotal)) ||
			!strings.Contains(inv.ResponseContent, fmt.Sprintf(`"search_units":%d`, i*3)) || inv.PromptTokens != int64(50*(i+1)) || !inv.CostUSD.Equal(decimal.New(int64(i+1), -4)) {
			t.Errorf("tokens=%d cost=%s usage=%s", inv.PromptTokens, inv.CostUSD, inv.ResponseContent)
		}
	}
}

func TestM14RerankReportedUsage(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"index":0,"relevance_score":0.9}],"usage":{"prompt_tokens":17,"total_tokens":25},"meta":{"billed_units":{"search_units":2}}}`)
	}))
	defer up.Close()
	srv, db := setupRelayServer(t)
	setupEmbeddingsChannel(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "rerank-usage@example.com", "10")
	w, _ := srv.do(t, "POST", "/v1/rerank", key, map[string]any{"model": "embed-test", "query": "q", "documents": []string{"test"}})
	if w.Code != 200 {
		t.Fatalf("rerank status %d", w.Code)
	}
	inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
	// The existing tariff consumes total tokens. The audit record retains
	// the reported prompt and search-unit values separately.
	if inv.PromptTokens != 25 || !strings.Contains(inv.ResponseContent, `"prompt_tokens":17`) || !strings.Contains(inv.ResponseContent, `"total_tokens":25`) || !strings.Contains(inv.ResponseContent, `"search_units":2`) {
		t.Errorf("metered=%d observed=%s", inv.PromptTokens, inv.ResponseContent)
	}
}
