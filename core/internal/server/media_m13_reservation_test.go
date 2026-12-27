package server

import (
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
)

// Hold the actual credit row, not the key or a completed transaction's
// acknowledgement. Release only once PostgreSQL confirms a blocked writer.
func TestM13AccountReservationWait(t *testing.T) {
	for _, mode := range []string{"release", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			r, client, calls := realtimeKeyRig(t, false)
			lock := r.peer.Begin()
			if lock.Error != nil {
				t.Fatal(lock.Error)
			}
			defer lock.Rollback()
			var accountID uint64
			if err := lock.Raw("SELECT id FROM ledger_accounts WHERE org_id=? AND type=? AND shard=0 FOR NO KEY UPDATE",
				r.org, ledger.AccountUserCredit).Row().Scan(&accountID); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if err := client.WriteJSON(map[string]string{"type": "response.create"}); err != nil {
				t.Fatal(err)
			}
			const blocked = `SELECT EXISTS (SELECT FROM pg_locks
				WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`
			for {
				var waiting bool
				if err := lock.Raw(blocked).Row().Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				if time.Since(start) > time.Second {
					t.Fatal("credit reservation did not wait on the locked account")
				}
				time.Sleep(2 * time.Millisecond)
			}
			unlock := func() {
				if err := lock.Rollback().Error; err != nil {
					t.Fatal(err)
				}
			}
			if mode == "release" {
				unlock()
			}
			_ = client.SetReadDeadline(start.Add(2 * time.Second))
			_, result, err := client.ReadMessage()
			elapsed := time.Since(start)
			_ = client.Close()
			if mode == "timeout" {
				unlock()
			}
			// Wait for any abandoned transaction before auditing independent
			// reads. The gateway must not send a second model request.
			mediaSQL(t, r.peer, "SELECT id FROM api_keys WHERE org_id=? FOR UPDATE", r.org)
			inv, turns, account, key := realtimeKeyResult(t, r)
			var holds, captures int
			if e := r.peer.Raw(`SELECT
				(SELECT count(*) FROM ledger_holds WHERE account_id=? AND ref_type='realtime'),
				(SELECT count(*) FROM ledger_journal WHERE account_id=? AND kind='capture' AND ref_type='realtime')`,
				accountID, accountID).Row().Scan(&holds, &captures); e != nil {
				t.Fatal(e)
			}
			t.Logf("elapsed=%s calls=%d status=%d turns=%d holds=%d captures=%d cost=%s", elapsed, calls.Load(), inv.StatusCode, len(turns), holds, captures, inv.CostUSD)
			if calls.Load() != 1 || len(turns) != 1 || !account.HeldAmount.IsZero() || account.ID != accountID ||
				!turns[0].UsagePresent || turns[0].OutputTokens != 11000 || turns[0].ReleasedUs == 0 {
				t.Fatal("unexpected dispatch, accounting identity, usage, or lease")
			}
			if mode == "release" {
				cost := decimal.RequireFromString("3.04")
				if err != nil || !strings.Contains(string(result), `"response.done"`) || inv.StatusCode != 200 ||
					turns[0].Delivery != "delivered" || turns[0].Terminal != "completed" || holds != 1 || captures != 1 ||
					!key.UsedAmount.Equal(cost) || !inv.CostUSD.Equal(cost) || !account.PostedBalance.Equal(decimal.NewFromInt(5000).Sub(cost)) ||
					strings.Contains(inv.ResponseContent, "pending_settlement") {
					t.Fatalf("release did not result in one delivered and settled turn: %v", err)
				}
				return
			}
			if !websocket.IsCloseError(err, websocket.CloseInternalServerErr) || inv.StatusCode != 503 ||
				inv.ErrorBrief != "billing_unknown" || turns[0].Terminal != "unknown" || turns[0].Delivery == "delivered" ||
				!strings.Contains(inv.ResponseContent, `"stage":"hold"`) || !strings.Contains(inv.ResponseContent, `"cause":"timeout"`) ||
				holds != 0 || captures != 0 || !key.UsedAmount.IsZero() || !inv.CostUSD.IsZero() ||
				!account.PostedBalance.Equal(decimal.NewFromInt(5000)) {
				t.Fatalf("blocked reservation must roll back and remain undelivered: %v", err)
			}
		})
	}
}
