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
	probe    string
	prior    *sql.Tx
	reads    atomic.Int32
}

// A separate read-only snapshot predating the real COMMIT models a primary
// read that starts while the outcome is still unknown to the client.
func (p *rtLostReplyPool) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	if strings.Contains(q, "j.idempotency_key") {
		n := p.reads.Add(1)
		switch p.probe {
		case "visibility":
			if n <= 2 {
				return p.prior.QueryContext(ctx, q, args...)
			}
		case "timeout":
			if n == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
		case "unavailable":
			return nil, io.ErrUnexpectedEOF
		case "blocked":
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	return p.DB.QueryContext(ctx, q, args...)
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
	if tx.pool.probe == "normal" {
		return tx.Tx.Commit()
	}
	if tx.pool.rollback {
		if err := tx.Tx.Rollback(); err != nil {
			return err
		}
	} else if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return fmt.Errorf("private-transport: %w", io.ErrUnexpectedEOF)
}

type rtCommitScenario struct {
	name                    string
	rollback, closeUpstream bool
	probe                   string
}

func TestM13CommitReply(t *testing.T) {
	for _, tc := range []rtCommitScenario{
		{"rolled_back_true", true, true, ""},
		{"rolled_back_false", false, true, ""},
		{"client_closes_first", false, false, ""},
		{"late_visibility", false, true, "visibility"},
		{"first_read_timeout", false, true, "timeout"},
		{"unavailable_read", false, true, "unavailable"},
		{"normal_commit", false, true, "normal"},
		{"blocked_reads", false, true, "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exerciseM13CommitReply(t, tc)
		})
	}
}

func exerciseM13CommitReply(t *testing.T, tc rtCommitScenario) *mediaRig {
	t.Helper()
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
	loss := &rtLostReplyPool{DB: pool, rollback: rollback, probe: tc.probe}
	if tc.probe == "visibility" {
		loss.prior, err = pool.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if err != nil {
			t.Fatal(err)
		}
		defer loss.prior.Rollback()
		var before int64
		if err := loss.prior.QueryRowContext(t.Context(), "SELECT count(*) FROM ledger_holds WHERE ref_type='realtime'").Scan(&before); err != nil || before != 0 {
			t.Fatalf("initial snapshot: %d, %v", before, err)
		}
	}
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
	reads := loss.reads.Load()
	if tc.probe == "normal" {
		if reads != 0 {
			t.Errorf("acknowledged COMMIT required %d extra queries", reads)
		}
	} else if reads < 1 || reads > 5 || tc.probe == "" && !rollback && reads != 1 {
		t.Errorf("commit read count %d", reads)
	}
	if rollback {
		if !websocket.IsCloseError(readErr, websocket.CloseInternalServerErr) || inv.FinishReason != "unknown" || turns[0].Terminal != "unknown" || captured != 0 || !inv.CostUSD.IsZero() || !key.UsedAmount.IsZero() || !acc.PostedBalance.Equal(decimal.NewFromInt(5000)) {
			t.Fatalf("rollback acknowledged or charged err=%v status=%q entries=%d", readErr, inv.FinishReason, captured)
		}
		if !strings.Contains(inv.ResponseContent, `"stage":"commit"`) || !strings.Contains(inv.ResponseContent, `"cause":"storage"`) || strings.Contains(inv.ResponseContent, "private-") {
			t.Error("expected bounded reconciliation evidence without transport or response text")
		}
		return r
	}
	cost := decimal.RequireFromString("3.04")
	if tc.probe == "unavailable" || tc.probe == "blocked" {
		if tc.probe == "unavailable" && reads != 5 || tc.probe == "blocked" && reads >= 5 {
			t.Errorf("unexpected number of %s probes: %d", tc.probe, reads)
		}
		if !strings.Contains(inv.ResponseContent, fmt.Sprintf(`"readbacks":%d`, reads)) || strings.Contains(inv.ResponseContent, "private-") {
			t.Error("missing probe count or unfiltered response content")
		}
		if !websocket.IsCloseError(readErr, websocket.CloseInternalServerErr) || inv.FinishReason != "unknown" || turns[0].Terminal != "unknown" ||
			captured != 1 || !inv.CostUSD.IsZero() || !key.UsedAmount.Equal(cost) || !acc.PostedBalance.Equal(decimal.NewFromInt(5000).Sub(cost)) {
			t.Fatalf("unverifiable result acknowledged or replayed: read=%v reason=%q captured=%d", readErr, inv.FinishReason, captured)
		}
		return r
	}
	if tc.probe == "visibility" && reads != 3 || tc.probe == "timeout" && reads != 2 {
		t.Errorf("expected to stop as soon as durable evidence appears, reads=%d", reads)
	}
	if inv.StatusCode != http.StatusOK || turns[0].Delivery != "delivered" {
		t.Errorf("settled turn response code=%d delivery=%q", inv.StatusCode, turns[0].Delivery)
	}
	if readErr != nil || !strings.Contains(string(msg), `"response.done"`) || inv.FinishReason != "completed" || turns[0].Terminal != "completed" || captured != 1 || !inv.CostUSD.Equal(cost) || !key.UsedAmount.Equal(cost) || !acc.PostedBalance.Equal(decimal.NewFromInt(5000).Sub(cost)) || strings.Contains(inv.ResponseContent, "pending_settlement") {
		t.Errorf("committed response err=%v status=%s turn=%s cost=%s key=%s entries=%d", readErr, inv.FinishReason, turns[0].Terminal, inv.CostUSD, key.UsedAmount, captured)
	}
	return r
}
