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

// A successful SQL exchange can still leave an empty insert result. A
// delivered response.done requires a durable debit AND its capture journal.
// Reject the insert with and without a SQL error, using the real PG driver.
func TestM13JournalReceipt(t *testing.T) {
	for _, mode := range []string{"valid", "suppressed", "error"} {
		t.Run(mode, func(t *testing.T) {
			r, client, calls := realtimeKeyRig(t, false)
			mediaSQL(t, r.peer, `CREATE FUNCTION check_capture() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF NEW.kind='capture' AND NEW.ref_type='realtime' THEN
					IF TG_ARGV[0]='suppressed' THEN RETURN NULL; END IF;
					IF TG_ARGV[0]='error' THEN RAISE EXCEPTION 'capture unavailable'; END IF;
				END IF;
				RETURN NEW;
			END $$`)
			mediaSQL(t, r.peer, "CREATE TRIGGER check_capture BEFORE INSERT ON ledger_journal FOR EACH ROW EXECUTE FUNCTION check_capture('"+mode+"')")
			if err := client.WriteJSON(map[string]string{"type": "response.create"}); err != nil {
				t.Fatal(err)
			}
			_, raw, readErr := client.ReadMessage()
			_ = client.Close()
			inv, turns, account, key := realtimeKeyResult(t, r)
			var holds, captures, matched int
			err := r.peer.Raw(`SELECT
				(SELECT COUNT(*) FROM ledger_holds WHERE ref_type='realtime'),
				(SELECT COUNT(*) FROM ledger_journal WHERE ref_type='realtime'),
				(SELECT COUNT(*) FROM ledger_holds h JOIN ledger_journal j ON h.id=j.hold_id
				WHERE h.ref_type='realtime' AND h.ref_id=? AND h.account_id=? AND h.status=?
				  AND h.amount=3.04 AND h.captured_amount=h.amount
				  AND j.ref_type=h.ref_type AND j.ref_id=h.ref_id AND j.account_id=h.account_id
				  AND j.idempotency_key='capture:'||h.id::text AND j.kind='capture'
				  AND j.delta=-h.amount AND j.balance_after=4996.96)`, inv.RequestID, account.ID, ledger.HoldCaptured).
				Row().Scan(&holds, &captures, &matched)
			if err != nil || calls.Load() != 1 || len(turns) != 1 || !account.HeldAmount.IsZero() {
				t.Fatalf("unexpected calls, turn, balance or observation error: %v", err)
			}
			if mode == "valid" {
				cost := decimal.RequireFromString("3.04")
				if readErr != nil || !strings.Contains(string(raw), `"response.done"`) ||
					turns[0].Delivery != "delivered" || turns[0].Terminal != "completed" || inv.StatusCode != 200 ||
					holds != 1 || captures != 1 || matched != 1 || !key.UsedAmount.Equal(cost) ||
					!inv.CostUSD.Equal(cost) || !account.PostedBalance.Equal(decimal.NewFromInt(5000).Sub(cost)) {
					t.Fatal("valid journal did not settle exactly once")
				}
				return
			}
			if !websocket.IsCloseError(readErr, websocket.CloseInternalServerErr) || inv.StatusCode != 503 ||
				inv.ErrorBrief != "billing_unknown" || turns[0].Terminal != "unknown" || turns[0].Delivery == "delivered" ||
				!strings.Contains(inv.ResponseContent, `"stage":"capture"`) || !strings.Contains(inv.ResponseContent, `"cause":"storage"`) ||
				holds != 0 || captures != 0 || matched != 0 || !key.UsedAmount.IsZero() || !inv.CostUSD.IsZero() ||
				!account.PostedBalance.Equal(decimal.NewFromInt(5000)) {
				t.Fatalf("capture receipt missing: delivered=%t holds=%d captures=%d charged=%t",
					turns[0].Delivery == "delivered", holds, captures, !key.UsedAmount.IsZero())
			}
		})
	}
}
