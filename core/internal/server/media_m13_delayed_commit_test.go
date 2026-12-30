package server

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// The server may continue a COMMIT after losing the response socket. This
// test pool lets the database finish the real transaction while preserving
// the original caller's deadline on its wait for the acknowledgement.
type delayedAckPool struct {
	*sql.DB
	server context.Context
}
type delayedAckTx struct {
	*sql.Tx
	caller context.Context
}

func (p *delayedAckPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(p.server, opts)
	if err != nil {
		return nil, err
	}
	return &delayedAckTx{tx, ctx}, nil
}

func (t *delayedAckTx) Commit() error {
	done := make(chan error, 1)
	go func() { done <- t.Tx.Commit() }()
	select {
	case err := <-done:
		return err
	case <-t.caller.Done():
		return t.caller.Err()
	}
}

func delayAcknowledgement(t *testing.T, r *mediaRig) {
	t.Helper()
	db := r.db.Session(&gorm.Session{Context: t.Context()})
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	db.Statement.ConnPool = &delayedAckPool{pool, t.Context()}
	r.app.srv.relay.DB = db
}

// A PostgreSQL deferred constraint runs during COMMIT, after the application
// has finished every write. The same delay inside INSERT must instead abort.
func TestM13DelayedPostgresCommit(t *testing.T) {
	for _, tc := range []struct {
		name, trigger, delay string
		wantDone             bool
	}{
		{"delayed_commit", "CREATE CONSTRAINT TRIGGER rt_wait AFTER INSERT ON ledger_journal DEFERRABLE INITIALLY DEFERRED", "1.21", true},
		{"durable_after_timeout", "CREATE CONSTRAINT TRIGGER rt_wait AFTER INSERT ON ledger_journal DEFERRABLE INITIALLY DEFERRED", "1.21", true},
		{"after_budget", "CREATE CONSTRAINT TRIGGER rt_wait AFTER INSERT ON ledger_journal DEFERRABLE INITIALLY DEFERRED", "1.70", false},
		{"delayed_statement", "CREATE TRIGGER rt_wait AFTER INSERT ON ledger_journal", "0.78", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, cli, n := realtimeKeyRigWith(t, false, func(r *mediaRig) {
				if tc.name == "durable_after_timeout" || tc.name == "after_budget" {
					delayAcknowledgement(t, r)
				}
			})
			mediaSQL(t, r.peer, `CREATE FUNCTION wait_capture() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN
        IF NEW.ref_type='realtime' AND NEW.kind='capture' THEN
           PERFORM pg_sleep(`+tc.delay+`);
        END IF;
        RETURN NEW;
    END $$`)
			mediaSQL(t, r.peer, tc.trigger+` FOR EACH ROW EXECUTE FUNCTION wait_capture()`)
			at := time.Now()
			if err := cli.WriteJSON(map[string]string{"type": "response.create"}); err != nil {
				t.Fatal(err)
			}
			_ = cli.SetReadDeadline(at.Add(2 * time.Second))
			_, out, err := cli.ReadMessage()
			elapsed := time.Since(at)
			_ = cli.Close()
			// Once the key can be locked again, inspect the committed result from
			// a fresh primary snapshot, even if the socket was already closed.
			mediaSQL(t, r.peer, `SELECT id FROM api_keys WHERE org_id=? FOR UPDATE`, r.org)
			inv, turns, account, key := realtimeKeyResult(t, r)
			var captures int64
			if e := r.peer.Table("ledger_journal").Where("ref_type='realtime' AND kind='capture'").Count(&captures).Error; e != nil {
				t.Fatal(e)
			}
			t.Logf("elapsed=%s calls=%d status=%d turns=%d captures=%d used=%s cost=%s", elapsed, n.Load(), inv.StatusCode, len(turns), captures, key.UsedAmount, inv.CostUSD)
			if n.Load() != 1 || len(turns) != 1 || !account.HeldAmount.IsZero() {
				t.Fatal("extra request, turn or held amount")
			}
			if tc.name == "after_budget" {
				// The late receipt becomes visible only after delivery has failed.
				// Never replay a second charge or mark that turn as delivered.
				expected := decimal.RequireFromString("3.04")
				if !websocket.IsCloseError(err, websocket.CloseInternalServerErr) || inv.StatusCode != 503 ||
					inv.ErrorBrief != "billing_unknown" || turns[0].Terminal != "unknown" || turns[0].Delivery == "delivered" ||
					!strings.Contains(inv.ResponseContent, `"stage":"commit"`) || !strings.Contains(inv.ResponseContent, `"cause":"timeout"`) ||
					!inv.CostUSD.IsZero() || captures != 1 || !key.UsedAmount.Equal(expected) || !account.PostedBalance.Equal(decimal.NewFromInt(5000).Sub(expected)) {
					t.Errorf("unconfirmed result was replayed, delivered or not recorded: %v", err)
				}
			} else if tc.wantDone {
				expected := decimal.RequireFromString("3.04")
				if err != nil || !strings.Contains(string(out), `"response.done"`) || turns[0].Terminal != "completed" || turns[0].Delivery != "delivered" ||
					inv.StatusCode != 200 || !inv.CostUSD.Equal(expected) || !key.UsedAmount.Equal(expected) || captures != 1 ||
					!account.PostedBalance.Equal(decimal.NewFromInt(5000).Sub(expected)) || strings.Contains(inv.ResponseContent, "pending_settlement") {
					t.Errorf("late settlement mismatch: %v terminal=%s", err, turns[0].Terminal)
				}
			} else if !websocket.IsCloseError(err, websocket.CloseInternalServerErr) || inv.StatusCode != 503 || turns[0].Terminal != "unknown" ||
				!strings.Contains(inv.ResponseContent, `"stage":"capture"`) || !inv.CostUSD.IsZero() || !key.UsedAmount.IsZero() || captures != 0 ||
				!account.PostedBalance.Equal(decimal.NewFromInt(5000)) {
				t.Errorf("late statement must not settle: %v", err)
			}
		})
	}
}
