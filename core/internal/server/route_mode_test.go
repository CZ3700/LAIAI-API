package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestR03FilterBeforeFunding(t *testing.T) {
	var impossible, capable atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		impossible.Add(1)
		w.WriteHeader(500)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		capable.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(req.URL.Path, "/embeddings"):
			fmt.Fprint(w, `{"model":"test-model","data":[{"object":"embedding","index":0,"embedding":[0.2,0.8]}],"usage":{"prompt_tokens":5,"total_tokens":5}}`)
		case strings.HasSuffix(req.URL.Path, "/rerank"):
			fmt.Fprint(w, `{"model":"test-model","results":[{"index":0,"relevance_score":0.9}],"usage":{"total_tokens":5}}`)
		case strings.HasSuffix(req.URL.Path, "/images/generations"):
			fmt.Fprint(w, `{"created":1723456789,"data":[{"url":"https://media.invalid/render.png"}]}`)
		default:
			t.Errorf("unexpected upstream operation %s", req.URL.Path)
		}
	}))
	defer fallback.Close()
	f := newMediaRig(t, primary.URL, 60)
	setupTwoChannels(t, f.app, primary.URL, fallback.URL)
	mediaSQL(t, f.db, "UPDATE model_prices SET image_usd=0.04 WHERE model='test-model'")
	mediaSQL(t, f.db, "UPDATE channels SET provider='anthropic' WHERE name='primary'")
	f.other.srv.relay.InvalidateCache(relay.KindAll, "")
	f.other.srv.relay.ConfigureDispatchLimit(1)
	countHolds := func() int64 {
		t.Helper()
		var rows int64
		if err := f.peer.Table("ledger_holds").Count(&rows).Error; err != nil {
			t.Fatal(err)
		}
		return rows
	}
	for _, tc := range []struct{ path, body string }{
		{"/v1/embeddings", `{"model":"test-model","input":"search"}`},
		{"/v1/rerank", `{"model":"test-model","query":"a","documents":["a"]}`},
		{"/v1/images/generations", `{"model":"test-model","prompt":"a leaf"}`},
	} {
		t.Run(strings.TrimPrefix(tc.path, "/v1/"), func(t *testing.T) {
			before, h := capable.Load(), countHolds()
			w, _ := mediaReq(f.other, "POST", tc.path, f.key, tc.body, nil)
			if w.Code != 200 || impossible.Load() != 0 || capable.Load() != before+1 || countHolds() != h+1 {
				t.Fatalf("expected one capable call and one hold. HTTP %d incompatible=%d valid=%d holds=%d %.150s", w.Code, impossible.Load(), capable.Load()-before, countHolds()-h, w.Body.String())
			}
		})
	}
	mediaSQL(t, f.db, "UPDATE channels SET status=0 WHERE name='fallback'")
	f.other.srv.relay.InvalidateCache(relay.KindAll, "")
	before, h := capable.Load(), countHolds()
	w, _ := mediaReq(f.other, "POST", "/v1/embeddings", f.key, `{"model":"test-model","input":"search"}`, nil)
	if w.Code != 400 || impossible.Load() != 0 || capable.Load() != before || countHolds() != h {
		t.Errorf("all unsupported: status=%d extra holds=%d", w.Code, countHolds()-h)
	}
}

func TestR03CapabilitiesUseCurrentCatalog(t *testing.T) {
	up := newCountingUpstream(t, "test-model")
	f := newMediaRig(t, up.srv.URL, 60)
	addChannel(t, f.app, "catalog", "openai", up.srv.URL, []string{"test-model"})
	addPrice(t, f.app, "test-model")
	query := func(want int) {
		t.Helper()
		w, _ := f.other.do(t, "GET", "/v1/capabilities?model=test-model&operation=chat", f.key, nil)
		if w.Code != want {
			t.Errorf("got %d want %d %.120s", w.Code, want, w.Body.String())
		}
	}
	query(200)
	mediaSQL(t, f.db, "DELETE FROM model_prices WHERE model='test-model'")
	query(404)
	addPrice(t, f.app, "test-model")
	query(200)
	mediaSQL(t, f.db, "UPDATE channels SET status=0 WHERE name='catalog'")
	query(404)
	if up.hits.Load() != 0 {
		t.Fatal("a read-only capability query dispatched a request")
	}
}

// A model-specific forward rule can deliberately supply a compatible
// endpoint on a provider with no built-in OpenAI embeddings endpoint.
func TestR03ExplicitEndpointAndDimensions(t *testing.T) {
	var chosen atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/vector/search") {
			t.Errorf("wrong adapter endpoint: %s", r.URL.Path)
		}
		chosen.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"test-model","data":[{"object":"embedding","index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":3,"total_tokens":3}}`)
	}))
	defer up.Close()
	f := newMediaRig(t, up.URL, 60)
	setupTwoChannels(t, f.app, up.URL, up.URL)
	rid, _ := createTestForwardRule(t, f.app, "custom-vector", "openai", "向量", wireMap{"target_type": "openai", "auth_type": "bearer", "path_accept": []string{"/v1/embeddings"}, "path_rewrite": map[string]string{"old": "/v1/embeddings", "new": "/vector/search"}})
	cfg := fmt.Sprintf(`{"media_capabilities":[{"enabled":true,"provider":"openai","org_id":%d,"config_id":0,"model":"test-model","adapter":"retrieval-v1","action":"embeddings","input":"text","output":"float","dimensions":3}]}`, f.org)
	mediaSQL(t, f.db, "UPDATE channels SET config_json=? WHERE name='primary'", cfg)
	mediaSQL(t, f.db, "UPDATE channels SET provider='anthropic',default_forward_rule_id=? WHERE name='fallback'", rid)
	f.other.srv.relay.InvalidateCache(relay.KindAll, "")
	w, _ := mediaReq(f.other, "POST", "/v1/embeddings", f.key, `{"model":"test-model","input":"hello","dimensions":2}`, nil)
	if w.Code != 200 || chosen.Load() != 1 {
		t.Fatalf("status=%d chosen=%d %.145s", w.Code, chosen.Load(), w.Body.String())
	}
}
