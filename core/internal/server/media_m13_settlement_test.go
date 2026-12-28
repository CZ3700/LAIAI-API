package server

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
)

func realtimeKeyRig(t *testing.T, limited bool) (*mediaRig, *websocket.Conn, *atomic.Int32) {
	t.Helper()
	return realtimeKeyRigWith(t, limited, nil)
}

func realtimeKeyRigWith(t *testing.T, limited bool, setup func(*mediaRig)) (*mediaRig, *websocket.Conn, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	up := newMockRealtimeUpstream(t, func([]byte) (string, bool) {
		i := n.Add(1)
		// Duplicate the first terminal in response to a non-turn update.
		id := 1
		if i > 2 {
			id = 2
		}
		done := strings.Replace(rtDoneFixture, `"usage"`, fmt.Sprintf(`"id":"private-r%d","status":"completed","usage"`, id), 1)
		return done, i >= 3
	})
	r := newMediaRig(t, up.URL, 20)
	setupRealtimeChannel(t, r.app, up.URL, "gpt-realtime")
	if limited {
		mediaSQL(t, r.db, `UPDATE api_keys SET quota_limit=100,daily_quota_limit=100,weekly_quota_limit=100,monthly_quota_limit=100,used_amount=2.50,daily_quota_used=3,weekly_quota_used=4,monthly_quota_used=5 WHERE org_id=?`, r.org)
	}
	if setup != nil {
		setup(r)
	}
	gateway := newRealtimeTestServer(t, r.app.engine)
	cli, _, err := websocket.DefaultDialer.Dial(wsURL(gateway.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + r.key}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	_ = cli.SetReadDeadline(time.Now().Add(5 * time.Second))
	return r, cli, &n
}

func realtimeKeyResult(t *testing.T, r *mediaRig) (*invocation.Invocation, []invocation.Attempt, ledger.Account, identity.APIKey) {
	t.Helper()
	inv := waitInvocation(t, r.peer, "org_id=? AND modality=?", r.org, invocation.ModalityRealtime)
	if err := r.app.srv.relay.FlushKeyUsage(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.app.srv.relay.Rec.Close()
	turns, err := invocation.LoadAttempts(t.Context(), r.peer, r.org, inv.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	var account ledger.Account
	if err := r.peer.Where("org_id=? AND type=?", r.org, ledger.AccountUserCredit).First(&account).Error; err != nil {
		t.Fatal(err)
	}
	var key identity.APIKey
	if err := r.peer.Where("id=? AND org_id=?", inv.APIKeyID, r.org).First(&key).Error; err != nil {
		t.Fatal(err)
	}
	return inv, turns, account, key
}

func TestM13CommittedKeyUsage(t *testing.T) {
	for _, limited := range []bool{false, true} {
		t.Run(fmt.Sprintf("limited_%t", limited), func(t *testing.T) {
			r, cli, n := realtimeKeyRig(t, limited)
			for _, kind := range []string{"response.create", "session.update", "response.create"} {
				if err := cli.WriteJSON(map[string]any{"type": kind}); err != nil {
					t.Fatal(err)
				}
				if _, _, err := cli.ReadMessage(); err != nil {
					t.Fatal(err)
				}
			}
			inv, turns, acc, key := realtimeKeyResult(t, r)
			if n.Load() != 3 || len(turns) != 2 || !inv.CostUSD.Equal(decimal.RequireFromString("6.08")) || inv.FinishReason != "completed" || !acc.PostedBalance.Equal(decimal.RequireFromString("4993.92")) || !acc.HeldAmount.IsZero() {
				t.Fatalf("calls=%d turns=%d reason=%s cost=%s balance=%s held=%s", n.Load(), len(turns), inv.FinishReason, inv.CostUSD, acc.PostedBalance, acc.HeldAmount)
			}
			expected := inv.CostUSD
			if limited {
				expected = expected.Add(decimal.RequireFromString("2.50"))
			}
			if !key.UsedAmount.Equal(expected) || !key.DailyQuotaUsed.Equal(inv.CostUSD) || !key.WeeklyQuotaUsed.Equal(inv.CostUSD) || !key.MonthlyQuotaUsed.Equal(inv.CostUSD) || key.LastUsedAt == nil {
				t.Fatalf("key usage total=%s daily=%s weekly=%s monthly=%s last=%v", key.UsedAmount, key.DailyQuotaUsed, key.WeeklyQuotaUsed, key.MonthlyQuotaUsed, key.LastUsedAt)
			}
			d, w, m := identity.QuotaPeriodKeys(*key.LastUsedAt, nil)
			if key.LastResetDay != d || key.LastResetWeek != w || key.LastResetMonth != m {
				t.Fatal("wrong key usage periods")
			}
		})
	}
}

func TestM13CreditDisappearsMidSession(t *testing.T) {
	r, cli, sent := realtimeKeyRig(t, false)
	// Only the identity of the account changes between successful handshake
	// and the first completed turn. Its balance must remain untouched.
	mediaSQL(t, r.peer, "UPDATE ledger_accounts SET type='fixture_missing' WHERE org_id=? AND type=?", r.org, ledger.AccountUserCredit)
	if err := cli.WriteJSON(map[string]any{"type": "response.create"}); err != nil {
		t.Fatal(err)
	}
	_, _, err := cli.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseInternalServerErr) || sent.Load() != 1 {
		t.Errorf("unexpected terminal or repeat: err=%v sends=%d", err, sent.Load())
	}
	_ = cli.Close()
	mediaSQL(t, r.peer, "UPDATE ledger_accounts SET type=? WHERE org_id=? AND type='fixture_missing'", ledger.AccountUserCredit, r.org)
	inv, turns, acc, key := realtimeKeyResult(t, r)
	if inv.StatusCode != 503 || inv.FinishReason != "unknown" || inv.ErrorBrief != "billing_unknown" || !inv.CostUSD.IsZero() || !strings.Contains(inv.ResponseContent, `"pending_settlement"`) || !strings.Contains(inv.ResponseContent, `"stage":"account"`) || !strings.Contains(inv.ResponseContent, `"cause":"storage"`) {
		t.Errorf("missing account classified as %d %s %q", inv.StatusCode, inv.FinishReason, inv.ErrorBrief)
	}
	if len(turns) != 1 || turns[0].ErrorFamily != "billing" || turns[0].Terminal != "unknown" || !turns[0].UsagePresent || turns[0].ReleasedUs == 0 {
		t.Errorf("unexpected attempt state: %+v", turns)
	}
	if !key.UsedAmount.IsZero() || !acc.PostedBalance.Equal(decimal.NewFromInt(5000)) || !acc.HeldAmount.IsZero() {
		t.Errorf("unexpected charge: key=%s ledger=%s held=%s", key.UsedAmount, acc.PostedBalance, acc.HeldAmount)
	}
	var count int64
	if err := r.peer.Table("ledger_holds").Where("ref_id=?", inv.RequestID).Count(&count).Error; err != nil || count != 0 {
		t.Errorf("pending holds=%d err=%v", count, err)
	}
}

func TestM13PendingSettlement(t *testing.T) {
	r, cli, _ := realtimeKeyRig(t, false)
	// Force a real PG row lock after the socket has already authenticated.
	lock := r.peer.Begin()
	if lock.Error != nil {
		t.Fatal(lock.Error)
	}
	defer lock.Rollback()
	if err := lock.Exec("SELECT id FROM api_keys WHERE org_id=? FOR UPDATE", r.org).Error; err != nil {
		t.Fatal(err)
	}
	if err := cli.WriteJSON(map[string]any{"type": "response.create"}); err != nil {
		t.Fatal(err)
	}
	_ = cli.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := cli.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseInternalServerErr) {
		t.Errorf("unbounded or successful settlement: %v", err)
	}
	_ = cli.Close()
	if err := lock.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	inv, turns, acc, key := realtimeKeyResult(t, r)
	if inv.FinishReason != "unknown" || inv.StatusCode != 503 || inv.ErrorBrief != "billing_unknown" || inv.PromptTokens != 11000 || inv.CompletionTokens != 11000 || !inv.CostUSD.IsZero() {
		t.Errorf("reason=%s status=%d brief=%q prompt=%d completion=%d cost=%s", inv.FinishReason, inv.StatusCode, inv.ErrorBrief, inv.PromptTokens, inv.CompletionTokens, inv.CostUSD)
	}
	if !strings.Contains(inv.ResponseContent, `"pending_settlement"`) || !strings.Contains(inv.ResponseContent, `"turn":1`) || !strings.Contains(inv.ResponseContent, `"sequence":1`) || strings.Contains(inv.ResponseContent, "private-") || strings.Contains(inv.ResponseContent, r.key) {
		t.Error("missing numeric reconciliation details or unsafe content")
	}
	if !strings.Contains(inv.ResponseContent, `"stage":"key_lock"`) || !strings.Contains(inv.ResponseContent, `"cause":"timeout"`) {
		t.Error("missing bounded lock timeout classification")
	}
	if len(turns) != 1 || turns[0].Terminal != "unknown" || turns[0].StatusCode != 503 || turns[0].ErrorFamily != "billing" || !turns[0].UsagePresent || turns[0].OutputTokens != 11000 || turns[0].ReleasedUs == 0 {
		t.Errorf("attempts=%+v", turns)
	}
	if !key.UsedAmount.IsZero() || !acc.PostedBalance.Equal(decimal.NewFromInt(5000)) || !acc.HeldAmount.IsZero() {
		t.Errorf("partial commit: key=%s ledger=%s held=%s", key.UsedAmount, acc.PostedBalance, acc.HeldAmount)
	}
	var holds int64
	if err := r.peer.Table("ledger_holds").Where("ref_id=?", inv.RequestID).Count(&holds).Error; err != nil || holds != 0 {
		t.Errorf("pending transaction left %d holds: %v", holds, err)
	}
}
