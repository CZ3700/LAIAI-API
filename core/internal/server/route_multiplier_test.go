package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
)

// Publish a different price and a different group multiplier after admission.
// The two actual captures must be A/A and B/B, never A/B or B/A.
func TestR01PinnedPriceAndMultiplier(t *testing.T) {
	up := newCountingUpstream(t, "test-model")
	f := newMediaRig(t, up.srv.URL, 60)
	addChannel(t, f.app, "visible", "openai", up.srv.URL, []string{"test-model"})
	addPrice(t, f.app, "test-model")
	r := f.other.srv.relay
	key, err := r.VerifyAPIKey(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	group := key.GroupName
	if group == "" || group == "auto" {
		if err := f.db.Table("organizations").Where("id=?", key.OrgID).Select("group_name").Scan(&group).Error; err != nil {
			t.Fatal(err)
		}
	}
	mediaSQL(t, f.db, "INSERT INTO model_group_ratios(group_name,model,ratio) VALUES(?,'test-model',2) ON CONFLICT (group_name,model) DO UPDATE SET ratio=2", group)
	r.InvalidateCache(relay.KindAll, "")
	view, err := r.PinRoute(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	balance := func() decimal.Decimal {
		t.Helper()
		var a ledger.Account
		if err := f.db.Where("org_id=? AND type=?", key.OrgID, ledger.AccountUserCredit).First(&a).Error; err != nil || !a.HeldAmount.IsZero() {
			t.Fatal(err, a.HeldAmount)
		}
		return a.PostedBalance
	}
	mediaSQL(t, f.db, "UPDATE model_group_ratios SET ratio=3 WHERE model='test-model'")
	mediaSQL(t, f.db, "UPDATE model_prices SET input_usd_per_1m=20 WHERE model='test-model'")
	r.InvalidateCache(relay.KindAll, "")
	ch, err := r.PickRoutedChannel(view, key, "test-model", 0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{group, ""} {
		ratio, pinned := ch.RouteGroupRatio(key.OrgID, g, "test-model")
		if !pinned || !ratio.Equal(decimal.NewFromInt(2)) {
			t.Errorf("task group %q pinned=%v ratio=%s", g, pinned, ratio)
		}
	}
	for i, want := range []string{"0.0005", "0.00105"} {
		before := balance()
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"test-model","messages":[{"role":"user","content":"ok"}]}`))
		if i == 0 {
			req = req.WithContext(view)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.key)
		w := httptest.NewRecorder()
		f.other.engine.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%d %.150s", w.Code, w.Body.String())
		}
		if got := before.Sub(balance()); !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("generation %d charged %s, want %s", i, got, want)
		}
	}
}
