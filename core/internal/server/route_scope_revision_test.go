package server

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestR01CatalogUsesRoutedPrice(t *testing.T) {
	up := newCountingUpstream(t, "test-model")
	f := newMediaRig(t, up.srv.URL, 60)
	addChannel(t, f.app, "visible", "openai", up.srv.URL, []string{"test-model"})
	stale := f.peer.Begin(&sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if stale.Error != nil {
		t.Fatal(stale.Error)
	}
	defer stale.Rollback()
	var n int64
	if err := stale.Table("model_prices").Where("model=?", "test-model").Count(&n).Error; err != nil || n != 0 {
		t.Fatal("bad initial fixture", err)
	}
	addPrice(t, f.app, "test-model")
	f.other.srv.readDB = stale
	defer func() { f.other.srv.readDB = nil }()
	w, _ := f.other.do(t, "GET", "/v1/models", f.key, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"test-model"`) {
		t.Errorf("stale price in model catalog: %d %.180s", w.Code, w.Body.String())
	}
	res, _ := mediaReq(f.other, "POST", "/v1/chat/completions", f.key, `{"model":"test-model","messages":[{"role":"user","content":"ok"}]}`, nil)
	if res.Code != 200 || up.hits.Load() != 1 {
		t.Errorf("dispatch=%d hits=%d", res.Code, up.hits.Load())
	}
}

func TestR12KeyOnlyChangeDuringFailover(t *testing.T) {
	for _, mode := range []string{"other", "same", "reissued", "missing-event", "different-channel-change"} {
		t.Run(mode, func(t *testing.T) {
			backup := newCountingUpstream(t, "test-model")
			f := newMediaRig(t, backup.srv.URL, 60)
			other := &identity.Organization{Name: "second", Slug: "second", Status: identity.StatusActive, Group: "default"}
			if err := f.db.Create(other).Error; err != nil {
				t.Fatal(err)
			}
			_, k, err := identity.IssueKey(f.db, identity.IssueKeyInput{OrgID: other.ID, GroupName: "default"})
			if err != nil {
				t.Fatal(err)
			}
			own, err := f.app.srv.relay.VerifyAPIKey(t.Context(), f.key)
			if err != nil {
				t.Fatal(err)
			}
			// The keys are created before channels, so start with no cached grant.
			f.app.srv.relay.InvalidateCache(relay.KindAll, "")
			var first atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				first.Add(1)
				id := k.ID
				if mode == "same" || mode == "reissued" {
					id = own.ID
				}
				if res := f.peer.Exec("UPDATE api_keys SET status=? WHERE id=?", identity.StatusDisabled, id); res.Error != nil || res.RowsAffected != 1 {
					t.Errorf("revoke: %v", res.Error)
				}
				var stmt string
				switch mode {
				case "reissued":
					if res := f.peer.Exec("UPDATE api_keys SET status=1 WHERE id=?", id); res.Error != nil || res.RowsAffected != 1 {
						t.Errorf("restore %v", res.Error)
					}
				case "missing-event":
					stmt = "DELETE FROM route_revisions WHERE revision=(SELECT access_revision FROM route_generation WHERE singleton=1)"
				case "different-channel-change":
					stmt = "UPDATE channels SET status=0 WHERE name='fallback'"
				}
				if stmt != "" {
					if res := f.peer.Exec(stmt); res.Error != nil || res.RowsAffected < 1 {
						t.Errorf("fixture %s err=%v", mode, res.Error)
					}
				}
				w.WriteHeader(503)
			}))
			defer primary.Close()
			setupTwoChannels(t, f.app, primary.URL, backup.srv.URL)
			res, _ := mediaReq(f.app, "POST", "/v1/chat/completions", f.key, `{"model":"test-model","messages":[{"role":"user","content":"test"}]}`, nil)
			want := mode == "other"
			if first.Load() != 1 || (res.Code == 200) != want || (backup.hits.Load() == 1) != want {
				t.Errorf("origin=%d fallback=%d status=%d", first.Load(), backup.hits.Load(), res.Code)
			}
		})
	}
}

func TestR12ChangingAdapterFlags(t *testing.T) {
	up := newCountingUpstream(t, "test-model")
	f := newMediaRig(t, up.srv.URL, 60)
	addChannel(t, f.app, "policy-only", "openai", up.srv.URL, []string{"test-model"})
	addPrice(t, f.app, "test-model")
	r := f.other.srv.relay
	key, err := r.VerifyAPIKey(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	view, err := r.PinRoute(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ch, err := r.PickRoutedChannel(view, key, "test-model", 0, nil, nil)
	if err != nil || ch.ThinkingToContent != 0 {
		t.Fatalf("fixture %v", err)
	}
	before := ch.RouteRevision()
	mediaSQL(t, f.db, "UPDATE channels SET thinking_to_content=1 WHERE id=?", ch.ID)
	var rev uint64
	if err := f.peer.Table("route_generation").Select("revision").Scan(&rev).Error; err != nil || rev <= before {
		t.Errorf("flag changed with no revision (%d to %d): %v", before, rev, err)
	}
	if err := r.CheckDispatch(view, key, ch); err != nil {
		t.Errorf("in-flight policy-only request was cancelled: %v", err)
	}
	if r.RouteReady(t.Context()) {
		t.Error("old view still ready")
	}
	mediaSQL(t, f.db, "UPDATE channels SET status=0 WHERE id=?", ch.ID)
	if err := r.CheckDispatch(view, key, ch); !errors.Is(err, relay.ErrRouteRevoked) {
		t.Errorf("revoked target: %v", err)
	}
}

func TestR12WarmChannelCreate(t *testing.T) {
	up := newCountingUpstream(t, "test-model")
	f := newMediaRig(t, up.srv.URL, 60)
	setupChannelAndPrice(t, f.app, up.srv.URL)
	for i, m := range []string{"test-model", "next-model"} {
		if i > 0 {
			addPrice(t, f.app, m)
			createTestV1Channel(t, f.app, map[string]any{"name": "next", "models": []string{m}, "provider_type": "openai", "base_url": up.srv.URL, "api_key": "synthetic-next", "status": 1})
		}
		w, _ := f.app.do(t, "POST", "/v1/chat/completions", f.key, wireMap{"model": m, "messages": []any{wireMap{"role": "user", "content": "hi"}}})
		if w.Code != 200 || up.hits.Load() != int64(i+1) {
			t.Errorf("first call after create model=%s status=%d hits=%d %.120s", m, w.Code, up.hits.Load(), w.Body.String())
		}
	}
}

// Fields used to render a binding, compute a hold, or compute an effective
// price must advance the snapshot. A remark never changes dispatch semantics.
func TestR12BindingInputsChangeGeneration(t *testing.T) {
	up := newCountingUpstream(t, "test-model")
	f := newMediaRig(t, up.srv.URL, 60)
	mediaSQL(t, f.db, "INSERT INTO model_rule_bindings(model,is_listed,is_active) VALUES('test-model',1,1)")
	read := func() uint64 {
		t.Helper()
		var rev uint64
		if err := f.peer.Table("route_generation").Select("revision").Scan(&rev).Error; err != nil {
			t.Fatal(err)
		}
		return rev
	}
	for _, assignment := range []string{"display_name='Public name'", "pre_deduction=0.022", "site_discount=0.8", "site_discount_enabled=1", "global_discount=0.91", "global_discount_enabled=1", "mid='test-mid'", "remark='no behavioural change'"} {
		before := read()
		mediaSQL(t, f.db, "UPDATE model_rule_bindings SET "+assignment+" WHERE model='test-model'")
		after := read()
		if (after > before) == strings.HasPrefix(assignment, "remark=") {
			t.Errorf("%s: revisions %d -> %d", assignment, before, after)
		}
		mediaSQL(t, f.db, "UPDATE model_rule_bindings SET "+assignment+" WHERE model='test-model'")
		if after != read() {
			t.Error("duplicate invalidation", assignment)
		}
	}
}
