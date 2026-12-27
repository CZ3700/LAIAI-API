package relay

import (
	"errors"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
)

func fixtureRealtimeCharge(t *testing.T, g *rtPeerFixture, id string) (*realtimeSession, error) {
	s := &realtimeSession{orgID: 1, keyID: 1, reqID: id, ratio: decimal.NewFromInt(1), price: &ModelPrice{InputUSDPer1M: decimal.NewFromInt(1)}}
	return s, g.chargeRealtimeTurn(t.Context(), s, 1, RealtimeUsage{TextInput: 125000})
}

func TestM13ReplayAtQuotaLimit(t *testing.T) {
	g := rtPeers(t)
	exec := func(q string) {
		t.Helper()
		if err := g.DB.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE api_keys SET quota_limit=0.125")
	for range 2 {
		if s, err := fixtureRealtimeCharge(t, g, "first"); err != nil || s.pending != nil {
			t.Fatalf("original charge or replay: %v", err)
		}
	}
	if s, err := fixtureRealtimeCharge(t, g, "second"); !errors.Is(err, errRealtimeQuota) || s.pending != nil {
		t.Fatalf("new turn must respect the quota: %v", err)
	}
	exec("UPDATE api_keys SET org_id=2")
	for _, request := range []string{"first", "second"} {
		if s, err := fixtureRealtimeCharge(t, g, request); err == nil || s.pending == nil || errors.Is(err, errRealtimeQuota) {
			t.Errorf("cross-organization %s, err=%v pending=%v", request, err, s.pending)
		}
	}
	var k identity.APIKey
	if err := g.DB.First(&k).Error; err != nil || !k.UsedAmount.Equal(decimal.RequireFromString("0.125")) {
		t.Fatalf("usage=%s err=%v", k.UsedAmount, err)
	}
	exec("DELETE FROM api_keys")
	if s, err := fixtureRealtimeCharge(t, g, "first"); err != nil || s.pending != nil {
		t.Errorf("deleted key must not hide an already recorded payment: %v", err)
	}
	if s, err := fixtureRealtimeCharge(t, g, "second"); err == nil || s.pending == nil {
		t.Error("new payment accepted after key deletion")
	}
	g.checkCost(t, "0.125")
	for _, m := range []any{&ledger.Hold{}, &ledger.JournalEntry{}} {
		var n int64
		if err := g.DB.Model(m).Where("ref_type='realtime'").Count(&n).Error; err != nil || n != 1 {
			t.Errorf("%T count=%d err=%v", m, n, err)
		}
	}
}

func TestM13SettlementRollback(t *testing.T) {
	for _, tc := range []struct{ name, fault, restore string }{
		{"stale account", "UPDATE ledger_accounts SET org_id=2", "UPDATE ledger_accounts SET org_id=1"},
		{"journal", "CREATE TRIGGER unavailable BEFORE INSERT ON ledger_journal BEGIN SELECT RAISE(ABORT,'journal unavailable'); END", "DROP TRIGGER unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := rtPeers(t)
			if _, err := fixtureRealtimeCharge(t, g, "first"); err != nil {
				t.Fatal(err)
			}
			if err := g.DB.Exec(tc.fault).Error; err != nil {
				t.Fatal(err)
			}
			if s, err := fixtureRealtimeCharge(t, g, "next"); err == nil || s.pending == nil {
				t.Fatalf("settlement fault accepted, err=%v", err)
			}
			g.checkCost(t, "0.125")
			var k identity.APIKey
			if err := g.DB.First(&k).Error; err != nil || !k.UsedAmount.Equal(decimal.RequireFromString("0.125")) || !k.DailyQuotaUsed.Equal(k.UsedAmount) {
				t.Fatalf("quota after rollback=%s err=%v", k.UsedAmount, err)
			}
			if err := g.DB.Exec(tc.restore).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := fixtureRealtimeCharge(t, g, "next"); err != nil {
				t.Fatal(err)
			}
			g.checkCost(t, "0.25")
		})
	}
}
