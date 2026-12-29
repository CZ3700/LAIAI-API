package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestR08ResetCAS(t *testing.T) {
	f, _ := setupRulesAdminTest(t)
	id := createTestV1Channel(t, f, map[string]any{"name": "breaker", "models": []string{"m"}, "status": 1})
	path := fmt.Sprintf("/api/v1/channels/%d/meltdown", id)
	tgt := &relay.Channel{ID: id}
	var stale *relay.CircuitPermit
	stale, _, _ = f.srv.relay.AdmitTarget(t.Context(), tgt)
	for range 5 {
		p, _, err := f.srv.relay.AdmitTarget(t.Context(), tgt)
		if err != nil || p == nil {
			t.Fatal("admit failed")
		}
		p.Finish(relay.CircuitFailure)
	}
	status := func() relay.CircuitStatus {
		w := adminDo(t, f, "GET", path, nil, true)
		var s struct {
			Parent relay.CircuitStatus   `json:"channel_meltdown"`
			Subs   []relay.CircuitStatus `json:"sub_channels"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &s) != nil || s.Subs == nil || s.Parent.Source == "" || s.Parent.ObservedAt.IsZero() {
			t.Fatalf("missing status %d %s", w.Code, w.Body.String())
		}
		return s.Parent
	}
	old := status()
	if !old.Melted || old.Failures != 5 || old.Remaining < 28 || old.Revision < 1 {
		t.Fatalf("bad status %+v", old)
	}
	if w := adminDo(t, f, "POST", path+"/reset", nil, true); w.Code != 428 {
		t.Fatalf("missing revision %d", w.Code)
	}
	if w := adminDo(t, f, "POST", path+"/reset", map[string]any{"config_id": 481, "expected_revision": old.Revision}, true); w.Code != 404 {
		t.Fatalf("unrelated target %d", w.Code)
	}
	req := map[string]any{"expected_revision": old.Revision}
	w := adminDo(t, f, "POST", path+"/reset", req, true)
	var ack struct {
		Count    int    `json:"cleared_count"`
		Revision uint64 `json:"revision"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ack) != nil || ack.Count != 1 || ack.Revision <= old.Revision {
		t.Fatalf("reset %d %s", w.Code, w.Body.String())
	}
	stale.Finish(relay.CircuitFailure)
	if got := status(); got.Melted || got.Failures != 0 || got.Revision != ack.Revision {
		t.Fatalf("stale failure survived reset %+v", got)
	}
	if w := adminDo(t, f, "POST", path+"/reset", req, true); w.Code != 409 {
		t.Fatal("duplicate reset admitted")
	}
	if w := adminDo(t, f, "GET", "/api/v1/channels/meltdowns", nil, true); w.Code != 200 {
		t.Fatalf("batch status %d", w.Code)
	}
	if w := adminDo(t, f, "POST", fmt.Sprintf("/api/v1/channels/%d/quota/reset", id), nil, true); w.Code != 501 {
		t.Fatal("false quota-reset acknowledgement")
	}
}

func TestR08RealDispatchStopsAtOpen(t *testing.T) {
	f, db := setupRelayServer(t)
	var hits atomic.Int64
	var mode atomic.Int32
	mode.Store(404)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch code := mode.Load(); code {
		case 404:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":"model_not_found"}}`)
		case 200:
			fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop","index":0}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
		default:
			fmt.Fprint(w, `{"error":{"message":"unusable"}}`)
		}
	}))
	defer up.Close()
	setupChannelAndPrice(t, f, up.URL)
	key, _ := seedUserWithCredit(t, f, "breaker@example.test", "40")
	var ch relay.Channel
	if err := db.First(&ch).Error; err != nil {
		t.Fatal(err)
	}
	post := func() *httptest.ResponseRecorder {
		w, _ := f.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "messages": []map[string]string{{"role": "user", "content": "input"}}})
		return w
	}
	if w := post(); w.Code != 404 {
		t.Fatalf("model status %d", w.Code)
	}
	if !f.srv.relay.ModelNeedsProbe(t.Context(), &ch, "test-model") || f.srv.relay.ModelNeedsProbe(t.Context(), &ch, "sibling") {
		t.Error("unavailable capability must be scoped to a model")
	}
	mode.Store(500)
	for i := range 5 {
		if w := post(); w.Code != 502 {
			t.Fatalf("invalid terminal %d status %d", i, w.Code)
		}
	}
	before := hits.Load()
	if w := post(); w.Code != 503 || w.Header().Get("Retry-After") == "" || hits.Load() != before {
		t.Fatalf("open circuit was bypassed: http=%d upstream=%d -> %d", w.Code, before, hits.Load())
	}
	st, err := f.srv.relay.ReadCircuit(t.Context(), &ch)
	if err != nil || st.Failures != 5 {
		t.Fatalf("unexpected failures %+v", st)
	}
	if _, count, err := f.srv.relay.ResetCircuit(t.Context(), &ch, st.Revision); err != nil || count != 1 {
		t.Fatal("failed to clear")
	}
	mode.Store(200)
	if w := post(); w.Code != 200 || hits.Load() != before+1 {
		t.Fatalf("after reset code %d", w.Code)
	}
	if counters, ok := f.srv.relay.Metrics()["dispatch_denials"].(map[string]int64); !ok || counters["circuit_open"] != 1 {
		t.Error("missing circuit denial after successful recovery")
	}
}
