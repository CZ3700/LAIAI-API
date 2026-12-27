package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func quotaBackgroundFixture(t *testing.T, pg bool) (*taskFixture, *atomic.Int32) {
	t.Helper()
	var sends atomic.Int32
	f := setupBackground(t, pg, func(w http.ResponseWriter, _ *http.Request) {
		sends.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, backgroundQueued)
	})
	return f, &sends
}

func TestP04BackgroundQuotaRollback(t *testing.T) {
	for _, tc := range []struct {
		name, fault string
		code        int
	}{
		{"quota", "UPDATE api_keys SET daily_quota_limit=0", 402},
		{"reserve", "CREATE TRIGGER unavailable BEFORE UPDATE OF used_amount ON api_keys BEGIN SELECT RAISE(IGNORE); END", 402},
		{"storage", "CREATE TRIGGER unavailable BEFORE UPDATE OF used_amount ON api_keys BEGIN SELECT RAISE(ABORT,'quota store unavailable'); END", 503},
		{"job", "CREATE TRIGGER unavailable BEFORE INSERT ON relay_response_jobs BEGIN SELECT RAISE(ABORT,'job store unavailable'); END", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, sends := quotaBackgroundFixture(t, false)
			f.execute(t, "UPDATE api_keys SET quota_limit=100")
			f.execute(t, tc.fault)
			f.submit(t, tc.code)
			var untouched bool
			err := f.db.Raw(`SELECT NOT EXISTS (SELECT 1 FROM relay_response_jobs)
				AND NOT EXISTS (SELECT 1 FROM ledger_holds)
				AND NOT EXISTS (SELECT 1 FROM ledger_accounts WHERE held_amount<>0)
				AND NOT EXISTS (SELECT 1 FROM api_keys WHERE used_amount<>0 OR daily_quota_used<>0 OR weekly_quota_used<>0 OR monthly_quota_used<>0)`).Scan(&untouched).Error
			if err != nil || !untouched || sends.Load() != 0 {
				t.Fatalf("rollback=%t sends=%d err=%v", untouched, sends.Load(), err)
			}
		})
	}
}

func TestP04BackgroundSettlementScope(t *testing.T) {
	for _, tc := range []struct {
		name, sql                    string
		unlimited, refused, conflict bool
	}{
		{name: "limited key reassigned", sql: "UPDATE api_keys SET org_id=org_id+1", refused: true, conflict: true},
		{name: "unlimited key reassigned", sql: "UPDATE api_keys SET org_id=org_id+1", unlimited: true, conflict: true},
		{name: "foreign account", sql: "UPDATE ledger_accounts SET org_id=org_id+1", conflict: true},
		{name: "foreign reference", sql: "UPDATE ledger_holds SET ref_id='foreign'", refused: true, conflict: true},
		{name: "different amount", sql: "UPDATE ledger_holds SET amount=amount/2", conflict: true},
		{name: "deleted key release", sql: "DELETE FROM api_keys", refused: true},
		{name: "deleted key capture", sql: "DELETE FROM api_keys", unlimited: true},
		{name: "revoked key capture", sql: "UPDATE api_keys SET status=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, sends := quotaBackgroundFixture(t, false)
			if !tc.unlimited {
				f.execute(t, "UPDATE api_keys SET quota_limit=100")
			}
			f.submit(t, 200)
			if tc.refused {
				f.execute(t, "UPDATE relay_response_jobs SET state='rejected', status_code=400, next_poll=0")
			} else {
				f.execute(t, `UPDATE relay_response_jobs SET state='completed', status_code=200, usage_json='{"prompt_tokens":10,"completion_tokens":10}',next_poll=0`)
			}
			f.execute(t, tc.sql)
			type state struct {
				Used, Held, Posted decimal.Decimal
				Settled            bool
				LogStatus          string
				Status             int8
				Captures           int
			}
			read := func() state {
				var s state
				if err := f.db.Raw(`SELECT COALESCE((SELECT SUM(used_amount) FROM api_keys),0) AS used,
					(SELECT SUM(held_amount) FROM ledger_accounts) AS held,
					(SELECT SUM(posted_balance) FROM ledger_accounts) AS posted,
					(SELECT count(*) FROM ledger_journal WHERE hold_id IS NOT NULL) AS captures,
					j.settled, h.status, l.status AS log_status
					FROM relay_response_jobs j JOIN ledger_holds h ON h.id=j.hold_id JOIN logs l ON l.request_id=j.request_id`).Scan(&s).Error; err != nil {
					t.Fatal(err)
				}
				return s
			}
			before := read()
			if !before.Held.IsPositive() || tc.conflict && (before.Used.IsPositive() == tc.unlimited) {
				t.Fatalf("wrong starting reservation: %+v", before)
			}
			n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 1)
			after := read()
			if n != 1 || (err != nil) != tc.conflict || sends.Load() != 1 {
				t.Fatalf("settlement count=%d err=%v sends=%d before=%+v after=%+v", n, err, sends.Load(), before, after)
			}
			if tc.conflict {
				if after.Settled || after.LogStatus != "pending" || after.Status != ledger.HoldActive || after.Captures != 0 || !before.Used.Equal(after.Used) || !before.Held.Equal(after.Held) || !before.Posted.Equal(after.Posted) {
					t.Fatalf("conflicting settlement partially committed: %+v", after)
				}
				return
			}
			if n, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 1); n != 0 || err != nil || !after.Settled || after.LogStatus == "pending" || !after.Held.IsZero() {
				t.Fatalf("historical settlement failed or replayed: n=%d err=%v after=%+v", n, err, after)
			}
			if tc.refused {
				if after.Status != ledger.HoldReleased || after.Captures != 0 || !before.Posted.Equal(after.Posted) {
					t.Fatalf("release=%+v", after)
				}
			} else {
				cost := decimal.RequireFromString("0.00008")
				if after.Status != ledger.HoldCaptured || after.Captures != 1 || !before.Posted.Sub(after.Posted).Equal(cost) || before.Used.IsPositive() && !after.Used.Round(8).Equal(cost) {
					t.Fatalf("capture=%+v", after)
				}
			}
		})
	}
}

type quotaBody struct {
	data   *strings.Reader
	before func()
}

func (b *quotaBody) Read(buf []byte) (int, error) {
	if b.before != nil {
		b.before()
		b.before = nil
	}
	return b.data.Read(buf)
}

func TestP04StageOwnership(t *testing.T) {
	compareStageOwnership(t, false, "limited", "unlimited", "replay", "stale account")
}

func TestPGResponseStageOwnership(t *testing.T) {
	compareStageOwnership(t, true, "stale account")
}

func compareStageOwnership(t *testing.T, pg bool, cases ...string) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc, func(t *testing.T) {
			f, sends := quotaBackgroundFixture(t, pg)
			if tc != "unlimited" {
				f.execute(t, "UPDATE api_keys SET quota_limit=100")
			}
			ctx, id := invocation.WithRequestID(t.Context(), false)
			b := &quotaBody{data: strings.NewReader(`{"model":"test-model","input":"go","store":true,"background":true}`)}
			if tc == "replay" || tc == "stale account" {
				var a ledger.Account
				if err := f.db.Where("type=?", ledger.AccountUserCredit).First(&a).Error; err != nil {
					t.Fatal(err)
				}
				if err := f.db.Transaction(func(tx *gorm.DB) error {
					hold, _, err := ledger.CreateHoldSharded(tx, a.OrgID, ledger.AccountUserCredit, id, ledger.HoldInput{
						IdempotencyKey: "response:" + id, Amount: decimal.NewFromInt(1), RefType: "response", RefID: id,
					})
					if err == nil && tc == "stale account" {
						return ledger.Release(tx, hold.ID)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if tc == "stale account" {
					f.execute(t, "UPDATE ledger_accounts SET org_id=org_id+1")
					ctx, _ = invocation.WithFreshRequestID(t.Context(), false)
				}
			} else {
				// The key changes hands after authentication but before staging.
				b.before = func() { f.execute(t, "UPDATE api_keys SET org_id=org_id+1") }
			}
			req := httptest.NewRequestWithContext(ctx, "POST", "/v1/responses", b)
			req.Header.Set("Authorization", "Bearer "+f.key)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.a.engine.ServeHTTP(w, req)
			held := 0
			if tc == "replay" {
				held = 1
			}
			var untouched bool
			err := f.db.Raw(`SELECT NOT EXISTS (SELECT 1 FROM relay_response_jobs)
				AND NOT EXISTS (SELECT 1 FROM api_keys WHERE used_amount<>0)
				AND (SELECT SUM(held_amount) FROM ledger_accounts)=?
				AND (SELECT count(*) FROM ledger_holds WHERE status=?)=?`, held, ledger.HoldActive, held).Scan(&untouched).Error
			if w.Code != 503 || err != nil || !untouched || sends.Load() != 0 {
				t.Fatalf("status=%d sends=%d untouched=%t err=%v", w.Code, sends.Load(), untouched, err)
			}
		})
	}
}

func TestP04HistoricalQuotaPrecision(t *testing.T) {
	f, _ := quotaBackgroundFixture(t, true)
	f.execute(t, "UPDATE api_keys SET quota_limit=100")
	f.submit(t, 200)
	// Legacy plans retained the unrounded estimate. A half-unit tie in the
	// ninth decimal place rounds up when written to the hold and the key.
	f.execute(t, `UPDATE relay_response_jobs SET state='rejected', status_code=400, next_poll=0,
		funds=jsonb_set(funds::jsonb,'{Hold}',to_jsonb(((funds::jsonb->>'Hold')::numeric - 0.000000005)::text))::text`)
	if n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 1); n != 1 || err != nil {
		t.Fatalf("recovery count=%d err=%v", n, err)
	}
	var got struct{ Held, Used, Daily, Weekly, Monthly decimal.Decimal }
	if err := f.db.Raw(`SELECT held_amount AS held,used_amount AS used,daily_quota_used AS daily,weekly_quota_used AS weekly,monthly_quota_used AS monthly
	FROM api_keys JOIN ledger_accounts USING(org_id) WHERE type=?`, ledger.AccountUserCredit).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if !got.Held.IsZero() || !got.Used.IsZero() || !got.Daily.IsZero() || !got.Weekly.IsZero() || !got.Monthly.IsZero() {
		t.Fatalf("refunded reservation has a residual amount: %+v", got)
	}
}
