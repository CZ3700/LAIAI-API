package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Only the realtime journal transaction loses its COMMIT reply. Both cases
// present the same transport error. The gateway must consult durable state.
type rtLostReplyPool struct {
	*sql.DB
	rollback bool
	commits  atomic.Int32
}

type rtLostReplyTx struct {
	*sql.Tx
	pool    *rtLostReplyPool
	capture bool
}

func (p *rtLostReplyPool) BeginTx(ctx context.Context, opt *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opt)
	if err != nil {
		return nil, err
	}
	return &rtLostReplyTx{Tx: tx, pool: p}, nil
}

func (tx *rtLostReplyTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	if strings.Contains(q, `INSERT INTO "ledger_journal"`) {
		tx.capture = true
	}
	return tx.Tx.QueryContext(ctx, q, args...)
}

func (tx *rtLostReplyTx) Commit() error {
	if !tx.capture {
		return tx.Tx.Commit()
	}
	tx.pool.commits.Add(1)
	if tx.pool.rollback {
		if err := tx.Tx.Rollback(); err != nil {
			return err
		}
	} else if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return fmt.Errorf("private-transport: %w", io.ErrUnexpectedEOF)
}

func TestM13CommitReply(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		rollback, closeUpstream bool
	}{
		{"rolled_back_true", true, true},
		{"rolled_back_false", false, true},
		{"client_closes_first", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rollback := tc.rollback
			var calls atomic.Int32
			up := newMockRealtimeUpstream(t, func([]byte) (string, bool) {
				calls.Add(1)
				return strings.Replace(rtDoneFixture, `"usage"`, `"id":"private-receipt-1","status":"completed","usage"`, 1), tc.closeUpstream
			})
			r := newMediaRig(t, up.URL, 20)
			setupRealtimeChannel(t, r.app, up.URL, "gpt-realtime")
			db := r.db.Session(&gorm.Session{Context: t.Context()})
			pool, err := r.db.DB()
			if err != nil {
				t.Fatal(err)
			}
			loss := &rtLostReplyPool{DB: pool, rollback: rollback}
			db.Statement.ConnPool = loss
			r.app.srv.relay.DB = db
			gateway := newRealtimeTestServer(t, r.app.engine)
			cli, _, err := websocket.DefaultDialer.Dial(wsURL(gateway.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + r.key}})
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			if err := cli.WriteJSON(map[string]string{"type": "response.create"}); err != nil {
				t.Fatal(err)
			}
			_ = cli.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, msg, readErr := cli.ReadMessage()
			_ = cli.Close()
			inv, turns, acc, key := realtimeKeyResult(t, r)
			if loss.commits.Load() != 1 || calls.Load() != 1 || len(turns) != 1 || !acc.HeldAmount.IsZero() {
				t.Fatalf("commits=%d sends=%d turns=%d held=%s", loss.commits.Load(), calls.Load(), len(turns), acc.HeldAmount)
			}
			var captured int64
			if err := r.peer.Table("ledger_journal").Where("ref_type='realtime'").Count(&captured).Error; err != nil {
				t.Fatal(err)
			}
			if rollback {
				if !websocket.IsCloseError(readErr, websocket.CloseInternalServerErr) || inv.FinishReason != "unknown" || turns[0].Terminal != "unknown" || captured != 0 || !inv.CostUSD.IsZero() || !key.UsedAmount.IsZero() || !acc.PostedBalance.Equal(decimal.NewFromInt(5000)) {
					t.Fatalf("rollback acknowledged or charged err=%v status=%q entries=%d", readErr, inv.FinishReason, captured)
				}
				if !strings.Contains(inv.ResponseContent, `"stage":"commit"`) || !strings.Contains(inv.ResponseContent, `"cause":"storage"`) || strings.Contains(inv.ResponseContent, "private-") {
					t.Error("expected bounded reconciliation evidence without transport or response text")
				}
				return
			}
			cost := decimal.RequireFromString("3.04")
			if inv.StatusCode != http.StatusOK || turns[0].Delivery != "delivered" {
				t.Errorf("settled turn response code=%d delivery=%q", inv.StatusCode, turns[0].Delivery)
			}
			if readErr != nil || !strings.Contains(string(msg), `"response.done"`) || inv.FinishReason != "completed" || turns[0].Terminal != "completed" || captured != 1 || !inv.CostUSD.Equal(cost) || !key.UsedAmount.Equal(cost) || !acc.PostedBalance.Equal(decimal.NewFromInt(5000).Sub(cost)) || strings.Contains(inv.ResponseContent, "pending_settlement") {
				t.Errorf("committed response err=%v status=%s turn=%s cost=%s key=%s entries=%d", readErr, inv.FinishReason, turns[0].Terminal, inv.CostUSD, key.UsedAmount, captured)
			}
		})
	}
}
