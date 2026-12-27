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

func TestM13MissingCreditAfterConnect(t *testing.T) {
	g := rtPeers(t)
	if err := g.DB.Exec("UPDATE ledger_accounts SET type='fixture_missing'").Error; err != nil {
		t.Fatal(err)
	}
	ledger.InvalidateOrgMetaCache(g.DB, 1)
	for _, id := range []string{"cold", "retry"} {
		s, err := fixtureRealtimeCharge(t, g, id)
		if err == nil || errors.Is(err, ledger.ErrInsufficientBalance) || s.pending == nil || s.pending.Stage != "account" || s.pending.Cause != "storage" {
			t.Errorf("%s missing account not tracked for reconciliation: err=%v pending=%v", id, err, s.pending)
		}
	}
	if err := g.DB.Exec("UPDATE ledger_accounts SET type='user_credit' WHERE type='fixture_missing'").Error; err != nil {
		t.Fatal(err)
	}
	g.checkCost(t, "0")
	s := &realtimeSession{orgID: 1, keyID: 1, reqID: "over", ratio: decimal.NewFromInt(1), price: &ModelPrice{InputUSDPer1M: decimal.NewFromInt(1)}}
	if err := g.chargeRealtimeTurn(t.Context(), s, 1, RealtimeUsage{TextInput: 11000000}); !errors.Is(err, ledger.ErrInsufficientBalance) || s.pending != nil {
		t.Errorf("ordinary balance shortfall changed: err=%v pending=%v", err, s.pending)
	}
	g.checkCost(t, "0")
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

func TestM13CommitReadback(t *testing.T) {
	g := rtPeers(t)
	s, err := fixtureRealtimeCharge(t, g, "first")
	if err != nil {
		t.Fatal(err)
	}
	var hold ledger.Hold
	if err := g.DB.Where("ref_type='realtime'").Take(&hold).Error; err != nil {
		t.Fatal(err)
	}
	ok := func() bool {
		return g.confirmRealtimeCommit(t.Context(), s, &hold, "rt:first:1", decimal.RequireFromString("0.125"))
	}
	if !ok() {
		t.Fatal("valid receipt rejected")
	}
	for _, fault := range []string{
		"UPDATE ledger_journal SET delta=-0.25 WHERE ref_type='realtime'",
		"UPDATE ledger_journal SET ref_id='other' WHERE ref_type='realtime'",
		"UPDATE ledger_journal SET idempotency_key='other' WHERE ref_type='realtime'",
		"DELETE FROM ledger_journal WHERE ref_type='realtime'",
		"UPDATE ledger_holds SET status=0 WHERE ref_type='realtime'",
		"UPDATE ledger_holds SET idempotency_key='rt:first:2' WHERE ref_type='realtime'",
		"UPDATE ledger_holds SET captured_amount=0.10 WHERE ref_type='realtime'",
		"UPDATE ledger_accounts SET org_id=2",
	} {
		if err := g.DB.Exec("SAVEPOINT disturb").Error; err != nil {
			t.Fatal(err)
		}
		if err := g.DB.Exec(fault).Error; err != nil {
			t.Fatal(err)
		}
		if ok() {
			t.Errorf("accepted contradictory state: %s", fault)
		}
		if err := g.DB.Exec("ROLLBACK TO disturb").Error; err != nil {
			t.Fatal(err)
		}
		if err := g.DB.Exec("RELEASE disturb").Error; err != nil {
			t.Fatal(err)
		}
		if !ok() {
			t.Fatal("proof did not recover after fixture rollback")
		}
	}
	g.checkCost(t, "0.125")
}
