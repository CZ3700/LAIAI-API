package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"gorm.io/gorm"
)

// nextval survives a rollback. Raising a PostgreSQL error AFTER each write
// exercises the real transaction boundary, not just a mock retry callback.
func TestR14RejectedUsageWrites(t *testing.T) {
	for _, tc := range []struct{ name, event, state string }{
		{"reserve", "INSERT ON ledger_holds", "53300"},
		{"capture", "INSERT ON ledger_journal", "40001"},
		{"log", "INSERT ON logs", "40P01"},
		{"attempt", "INSERT ON invocation_attempts", "55P03"},
		{"unlimited_key", "UPDATE OF used_amount ON api_keys", "57P03"},
		{"limited_reserve", "UPDATE OF used_amount ON api_keys", "53300"},
		{"limited_error", "UPDATE OF used_amount ON api_keys", "P0001"},
		{"limited_adjust", "UPDATE OF used_amount ON api_keys", "40001"},
		{"limited_refund", "UPDATE OF used_amount ON api_keys", "40P01"},
		{"hold_release", "UPDATE OF status ON ledger_holds", "55P03"},
		{"ordinary_error", "INSERT ON ledger_holds", "P0001"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reject := tc.name == "limited_refund" || tc.name == "hold_release"
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sends.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if reject {
					w.WriteHeader(http.StatusBadRequest)
					io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"rejected"}}`)
					return
				}
				io.WriteString(w, `{"id":"reply","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"delivered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`)
			}))
			defer up.Close()
			f := newMediaRig(t, up.URL, 60)
			setupChannelAndPrice(t, f.app, up.URL+"/v1")
			if strings.HasPrefix(tc.name, "limited_") || reject {
				f.key = issueControlledKey(t, f.app, f.token, map[string]any{"quota_limit": "100"})
			}
			mediaSQL(t, f.db, "CREATE SEQUENCE rejected_write_sequence")
			mediaSQL(t, f.db, fmt.Sprintf(`CREATE FUNCTION reject_one_write() RETURNS trigger LANGUAGE plpgsql AS $body$
 BEGIN
   IF nextval('rejected_write_sequence')=1 THEN
     RAISE EXCEPTION USING ERRCODE='%s', MESSAGE='synthetic rollback';
   END IF;
   RETURN NULL;
 END $body$`, tc.state))
			condition := "STATEMENT"
			switch tc.name {
			case "limited_refund", "limited_adjust":
				condition = "ROW WHEN (NEW.used_amount<OLD.used_amount)"
			case "limited_reserve", "limited_error":
				condition = "ROW WHEN (NEW.used_amount>OLD.used_amount)"
			}
			mediaSQL(t, f.db, fmt.Sprintf("CREATE TRIGGER reject_one_write AFTER %s FOR EACH %s EXECUTE FUNCTION reject_one_write()", tc.event, condition))
			w, _ := mediaReq(f.app, "POST", "/v1/chat/completions", f.key, `{"model":"test-model","messages":[{"role":"user","content":"fixture"}],"max_tokens":2048}`, nil)
			rec := f.app.srv.relay.Rec
			rec.Close()
			var attempts int
			if err := f.peer.Raw("SELECT last_value FROM rejected_write_sequence WHERE is_called").Scan(&attempts).Error; err != nil {
				t.Fatal(err)
			}
			id := w.Header().Get("X-Request-ID")
			if id == "" {
				t.Fatal("no request id")
			}
			var n struct {
				Holds, Captured, Journal, Logs, Attempts int
				Paid, Used                               bool
			}
			err := f.peer.Raw(`SELECT
 (SELECT count(*) FROM ledger_holds WHERE idempotency_key='relay:'||?) AS holds,
 (SELECT count(*) FROM ledger_holds WHERE idempotency_key='relay:'||? AND status=1 AND captured_amount=0.005) AS captured,
 (SELECT count(*) FROM ledger_journal j JOIN ledger_holds h ON h.id=j.hold_id
   WHERE h.idempotency_key='relay:'||? AND j.kind='capture' AND j.delta=-0.005) AS journal,
 (SELECT count(*) FROM logs WHERE request_id=? AND cost_usd=0.005 AND status_code=200) AS logs,
 (SELECT count(*) FROM invocation_attempts WHERE request_id=?) AS attempts,
 EXISTS(SELECT 1 FROM ledger_accounts WHERE org_id=? AND posted_balance=4999.995 AND held_amount=0) AS paid,
 EXISTS(SELECT 1 FROM api_keys WHERE org_id=? AND used_amount=0.005) AS used`, id, id, id, id, id, f.org, f.org).Scan(&n).Error
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "ordinary_error" {
				if w.Code != 500 || sends.Load() != 0 || attempts != 1 || n.Holds != 0 || n.Journal != 0 || n.Used {
					t.Fatalf("non-retryable rejection status=%d writes=%d sends=%d facts=%+v", w.Code, attempts, sends.Load(), n)
				}
				return
			}
			if reject || tc.name == "limited_error" {
				status, writes, dispatched := 400, 2, 1
				if !reject {
					status, writes, dispatched = 503, 1, 0
				}
				var released bool
				err = f.peer.Raw(`SELECT EXISTS(
				  SELECT 1 FROM ledger_holds h JOIN ledger_accounts a ON a.id=h.account_id
				  WHERE h.idempotency_key='relay:'||? AND h.status=? AND a.org_id=? AND a.held_amount=0 AND a.posted_balance=5000
				) AND NOT EXISTS(SELECT 1 FROM api_keys WHERE org_id=? AND used_amount<>0)`, id, ledger.HoldReleased, f.org, f.org).Scan(&released).Error
				if err != nil || !released || w.Code != status || int(sends.Load()) != dispatched || attempts != writes ||
					n.Holds != 1 || n.Captured != 0 || n.Journal != 0 || n.Attempts != dispatched {
					t.Fatalf("release status=%d writes=%d sends=%d released=%t facts=%+v err=%v", w.Code, attempts, sends.Load(), released, n, err)
				}
				return
			}
			if w.Code != 200 || !strings.Contains(w.Body.String(), "delivered") || sends.Load() != 1 || attempts != 2 ||
				n.Holds != 1 || n.Captured != 1 || n.Journal != 1 || n.Logs != 1 || n.Attempts != 1 || !n.Paid || !n.Used ||
				rec.Dropped() != 0 || rec.AttemptDrops() != 0 {
				t.Fatalf("status=%d writes=%d sends=%d facts=%+v dropped=%d/%d", w.Code, attempts, sends.Load(), n, rec.Dropped(), rec.AttemptDrops())
			}
		})
	}
}

func TestRetryRejectedInsideTransaction(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	cause := &pgconn.PgError{Code: "40001"}
	calls := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		return dberr.RetryRejected(tx, func() error { calls++; return cause })
	})
	if err != cause || calls != 1 {
		t.Fatalf("retried inside an outer transaction calls=%d err=%v", calls, err)
	}
}
