package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Simulate a lost statement acknowledgement only after PostgreSQL has
// committed the entire increment. The peer connection proves persistence.
func TestR14CoalescedUsageAcknowledgement(t *testing.T) {
	t.Run("single", func(t *testing.T) { checkUsageAcknowledgement(t, false) })
	t.Run("batch", func(t *testing.T) { checkUsageAcknowledgement(t, true) })
}

func checkUsageAcknowledgement(t *testing.T, batch bool) {
	f := newMediaRig(t, "http://127.0.0.1:1", 60)
	var id uint64
	if err := f.peer.Raw("SELECT id FROM api_keys WHERE org_id=?", f.org).Scan(&id).Error; err != nil || id == 0 {
		t.Fatal("missing fixture key")
	}
	var second uint64
	if batch {
		_, key, err := identity.IssueKey(f.db, identity.IssueKeyInput{OrgID: f.org, Name: "batch"})
		if err != nil {
			t.Fatal(err)
		}
		second = key.ID
	}
	var lost atomic.Bool
	if err := f.db.Callback().Raw().After("gorm:raw").Register("test:usage-ack", func(q *gorm.DB) {
		if q.Error != nil || !strings.Contains(q.Statement.SQL.String(), "UPDATE api_keys") || !lost.CompareAndSwap(false, true) {
			return
		}
		var committed int
		if err := f.peer.Raw("SELECT COUNT(*) FROM api_keys WHERE id=? AND used_amount=0.125", id).Scan(&committed).Error; err != nil || committed != 1 {
			t.Error("injection failed to confirm initial commit")
		}
		q.AddError(errors.New("fixture: acknowledgement missing"))
	}); err != nil {
		t.Fatal(err)
	}
	c := identity.NewKeyUsageCoalescer(f.db, time.Hour, time.Now)
	t.Cleanup(c.Close)
	c.Record(id, decimal.RequireFromString("0.125"))
	if batch {
		c.Record(second, decimal.RequireFromString("0.25"))
	}
	_ = c.Flush(context.Background())
	if !lost.Load() {
		t.Fatal("did not interrupt acknowledgment")
	}
	if err := c.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertUsagePeriods(t, f.peer, id, "0.125")
	if batch {
		assertUsagePeriods(t, f.peer, second, "0.25")
	}
	c.Record(id, decimal.RequireFromString("0.01"))
	c.Close()
	assertUsagePeriods(t, f.peer, id, "0.135")
}

func assertUsagePeriods(t *testing.T, db *gorm.DB, id uint64, raw string) {
	t.Helper()
	var key identity.APIKey
	if err := db.Where("id=?", id).Take(&key).Error; err != nil {
		t.Fatal(err)
	}
	want := decimal.RequireFromString(raw)
	if !key.UsedAmount.Equal(want) || !key.DailyQuotaUsed.Equal(want) || !key.WeeklyQuotaUsed.Equal(want) || !key.MonthlyQuotaUsed.Equal(want) {
		t.Fatalf("usage total=%s day=%s week=%s month=%s want=%s", key.UsedAmount, key.DailyQuotaUsed, key.WeeklyQuotaUsed, key.MonthlyQuotaUsed, want)
	}
}

// Prove that a lost reply does not merge later usage into the old statement,
// or swallow the tail of a batch that did not fit in one 200-key statement.
func TestR14CoalescedUsageChunkBoundaries(t *testing.T) {
	f := newMediaRig(t, "http://127.0.0.1:1", 60)
	mediaSQL(t, f.db, `INSERT INTO api_keys (org_id, prefix, key_hash)
	 SELECT ?, 'fixture', 'fixture-'||n FROM generate_series(1,200) n`, f.org)
	var ids []uint64
	if err := f.peer.Raw("SELECT id FROM api_keys WHERE org_id=? ORDER BY id", f.org).Scan(&ids).Error; err != nil || len(ids) != 201 {
		t.Fatalf("keys=%d err=%v", len(ids), err)
	}
	var attempts atomic.Int32
	if err := f.db.Callback().Raw().After("gorm:raw").Register("test:usage-dropped", func(q *gorm.DB) {
		if q.Error == nil && strings.Contains(q.Statement.SQL.String(), "UPDATE api_keys") && attempts.Add(1) <= 2 {
			q.AddError(errors.New("fixture: repeated acknowledgement loss"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	c := identity.NewKeyUsageCoalescer(f.db, time.Hour, time.Now)
	t.Cleanup(c.Close)
	for _, id := range ids {
		c.Record(id, decimal.NewFromInt(1))
	}
	for i := 1; i <= 2; i++ {
		if c.Flush(t.Context()) == nil {
			t.Fatal("unknown write reported success")
		}
		stats, on := c.WriteStats()
		if !on || stats.Unconfirmed != 200 || stats.Failures != uint64(i) || c.FlushOps.Load() != 0 {
			t.Fatalf("unconfirmed stats %+v", stats)
		}
		assertUsagePeriods(t, f.peer, ids[0], "1")
		assertUsagePeriods(t, f.peer, ids[200], "0")
		c.Record(ids[0], decimal.NewFromInt(1))
		c.Record(ids[200], decimal.NewFromInt(1))
	}
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if stats, _ := c.WriteStats(); stats.Unconfirmed != 0 || stats.Failures != 2 || c.FlushOps.Load() != 202 {
		t.Fatalf("confirmed stats=%+v ops=%d", stats, c.FlushOps.Load())
	}
	var matches int
	err := f.peer.Raw(`SELECT count(*) FROM api_keys
	 WHERE used_amount=CASE WHEN id IN (?,?) THEN 3 ELSE 1 END
	 AND used_amount=daily_quota_used AND used_amount=weekly_quota_used AND used_amount=monthly_quota_used`, ids[0], ids[200]).Scan(&matches).Error
	if err != nil || matches != 201 {
		t.Fatalf("matched=%d err=%v", matches, err)
	}
	var seq []int64
	if err := f.peer.Raw("SELECT last_sequence FROM key_usage_checkpoints").Scan(&seq).Error; err != nil || len(seq) != 1 || seq[0] != 2 {
		t.Fatalf("cursors=%v err=%v", seq, err)
	}
}

// A transaction refusal leaves no watermark. Even if a peer already moved
// into another week/month, a late statement may add only to the correct period.
func TestR14CoalescedUsageDelayedWriter(t *testing.T) {
	f := newMediaRig(t, "http://127.0.0.1:1", 60)
	var id uint64
	if err := f.peer.Raw("SELECT id FROM api_keys WHERE org_id=?", f.org).Scan(&id).Error; err != nil || id == 0 {
		t.Fatal("missing key")
	}
	mediaSQL(t, f.db, `CREATE SEQUENCE usage_write_once`)
	mediaSQL(t, f.db, `CREATE FUNCTION test_refuse_once() RETURNS trigger LANGUAGE plpgsql AS $$
	 BEGIN IF nextval('usage_write_once')=1 THEN RAISE EXCEPTION 'refuse write' USING ERRCODE='40001'; END IF; RETURN NEW; END; $$`)
	mediaSQL(t, f.db, `CREATE TRIGGER refuse_first AFTER UPDATE OF used_amount ON api_keys FOR EACH ROW EXECUTE FUNCTION test_refuse_once()`)
	then := time.Date(2026, 12, 31, 15, 59, 59, 0, time.UTC)
	now := then.Add(time.Second)
	slow := identity.NewKeyUsageCoalescer(f.db, time.Hour, func() time.Time { return then })
	fast := identity.NewKeyUsageCoalescer(f.peer, time.Hour, func() time.Time { return now })
	t.Cleanup(slow.Close)
	t.Cleanup(fast.Close)
	slow.Record(id, decimal.RequireFromString("0.125"))
	if err := slow.Flush(t.Context()); err == nil {
		t.Fatal("expected failed statement")
	}
	var checkpoints int
	if err := f.peer.Raw("SELECT count(*) FROM key_usage_checkpoints").Scan(&checkpoints).Error; err != nil || checkpoints != 0 {
		t.Fatalf("rolled back cursor %d %v", checkpoints, err)
	}
	assertUsagePeriods(t, f.peer, id, "0")
	fast.Record(id, decimal.RequireFromString("0.25"))
	if err := fast.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertUsagePeriods(t, f.db, id, "0.25")
	if err := slow.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var k identity.APIKey
	if err := f.peer.Where("id=?", id).Take(&k).Error; err != nil {
		t.Fatal(err)
	}
	d, w, m := identity.QuotaPeriodKeys(now, nil)
	cost := decimal.RequireFromString("0.25")
	if !k.UsedAmount.Equal(decimal.RequireFromString("0.375")) || !k.DailyQuotaUsed.Equal(cost) || !k.WeeklyQuotaUsed.Equal(cost) || !k.MonthlyQuotaUsed.Equal(cost) || k.LastResetDay != d || k.LastResetWeek != w || k.LastResetMonth != m {
		t.Fatalf("total=%s daily=%s weekly=%s monthly=%s", k.UsedAmount, k.DailyQuotaUsed, k.WeeklyQuotaUsed, k.MonthlyQuotaUsed)
	}
	if err := f.peer.Raw("SELECT count(*) FROM key_usage_checkpoints").Scan(&checkpoints).Error; err != nil || checkpoints != 2 {
		t.Fatalf("writer count %d %v", checkpoints, err)
	}
}

func TestR14CoalescedUsageConstraintIsolated(t *testing.T) {
	f := newMediaRig(t, "http://127.0.0.1:1", 60)
	mediaSQL(t, f.db, `INSERT INTO api_keys (org_id, prefix, key_hash)
	 SELECT ?, 'fixture', 'fixture-'||n FROM generate_series(1,2) n`, f.org)
	var ids []uint64
	if err := f.peer.Raw("SELECT id FROM api_keys WHERE org_id=? ORDER BY id", f.org).Scan(&ids).Error; err != nil || len(ids) != 3 {
		t.Fatal("keys")
	}
	mediaSQL(t, f.db, `ALTER TABLE api_keys ADD CONSTRAINT usage_test_only CHECK (key_hash<>'fixture-1' OR used_amount=0)`)
	c := identity.NewKeyUsageCoalescer(f.db, time.Hour, time.Now)
	t.Cleanup(c.Close)
	for _, id := range ids {
		c.Record(id, decimal.NewFromInt(1))
	}
	if c.Flush(t.Context()) == nil {
		t.Fatal("missing rejected key")
	}
	assertUsagePeriods(t, f.peer, ids[0], "1")
	assertUsagePeriods(t, f.peer, ids[1], "0")
	assertUsagePeriods(t, f.peer, ids[2], "1")
	mediaSQL(t, f.db, "ALTER TABLE api_keys DROP CONSTRAINT usage_test_only")
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		assertUsagePeriods(t, f.peer, id, "1")
	}
}

func TestR14CoalescedUsageConcurrentFlush(t *testing.T) {
	f := newMediaRig(t, "http://127.0.0.1:1", 60)
	var id uint64
	if err := f.db.Raw("SELECT id FROM api_keys WHERE org_id=?", f.org).Scan(&id).Error; err != nil || id == 0 {
		t.Fatal("missing key")
	}
	c := identity.NewKeyUsageCoalescer(f.db, time.Hour, time.Now)
	t.Cleanup(c.Close)
	entered, release := make(chan struct{}), make(chan struct{})
	var pause atomic.Bool
	if err := f.db.Callback().Raw().Before("gorm:raw").Register("test:usage-pause", func(q *gorm.DB) {
		if strings.Contains(q.Statement.SQL.String(), "UPDATE api_keys") && pause.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
				q.AddError(errors.New("fixture barrier timeout"))
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	c.Record(id, decimal.NewFromInt(1))
	result := make(chan error, 1)
	go func() { result <- c.Flush(t.Context()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("write not started")
	}
	c.Record(id, decimal.NewFromInt(2))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := c.Flush(ctx)
	close(release)
	if first := <-result; first != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first=%v competing=%v", first, err)
	}
	assertUsagePeriods(t, f.peer, id, "1")
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertUsagePeriods(t, f.peer, id, "3")
}

func TestR14CoalescedUsageEndToEnd(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"test","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"accepted"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`)
	}))
	defer up.Close()
	f := newMediaRig(t, up.URL, 60)
	setupChannelAndPrice(t, f.app, up.URL+"/v1")
	var lost atomic.Bool
	if err := f.db.Callback().Raw().After("gorm:raw").Register("test:after-ledger", func(q *gorm.DB) {
		if q.Error == nil && strings.Contains(q.Statement.SQL.String(), "INSERT INTO key_usage_checkpoints") && lost.CompareAndSwap(false, true) {
			q.AddError(errors.New("fixture: statement reply unavailable"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	f.app.srv.EnableUsageCoalescing(time.Hour)
	t.Cleanup(f.app.srv.CloseUsageCoalescer)
	w, _ := mediaReq(f.app, "POST", "/v1/chat/completions", f.key, `{"model":"test-model","messages":[{"role":"user","content":"fixture"}],"max_tokens":2048}`, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "accepted") {
		t.Fatalf("delivery=%d", w.Code)
	}
	r := f.app.srv.relay
	r.Rec.Close()
	if r.FlushKeyUsage(t.Context()) == nil || !lost.Load() {
		t.Fatal("lost response not injected")
	}
	checkMetrics := func(want int64) {
		t.Helper()
		s, ok := r.Metrics()["usage_writes"].(identity.UsageWriteStats)
		if !ok || s.Unconfirmed != want || s.Failures != 1 {
			t.Fatalf("stats=%+v", s)
		}
	}
	checkMetrics(1)
	f.app.srv.CloseUsageCoalescer()
	checkMetrics(0)
	var ids []uint64
	err := f.peer.Raw(`SELECT l.api_key_id
	 FROM logs l JOIN invocation_attempts a ON a.request_id=l.request_id
	 JOIN ledger_holds h ON h.idempotency_key='relay:'||l.request_id
	 JOIN ledger_journal j ON j.hold_id=h.id AND j.kind='capture'
	 JOIN ledger_accounts b ON h.account_id=b.id
	 WHERE l.request_id=? AND l.status_code=200 AND l.cost_usd=0.005 AND h.status=1
	   AND h.captured_amount=0.005 AND j.delta=-0.005 AND b.posted_balance=4999.995 AND b.held_amount=0`, w.Header().Get("X-Request-Id")).Scan(&ids).Error
	if err != nil || len(ids) != 1 || calls.Load() != 1 {
		t.Fatalf("receipts=%d sends=%d err=%v", len(ids), calls.Load(), err)
	}
	assertUsagePeriods(t, f.peer, ids[0], "0.005")
}

func TestR14CoalescedUsageShutdown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lose   int32
		failed bool
	}{
		{"first_ack_lost", 1, false}, {"both_acks_lost", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMediaRig(t, "http://127.0.0.1:1", 60)
			var id uint64
			if err := f.peer.Raw("SELECT id FROM api_keys WHERE org_id=?", f.org).Scan(&id).Error; err != nil || id == 0 {
				t.Fatal("missing key")
			}
			var attempted atomic.Int32
			if err := f.db.Callback().Raw().After("gorm:raw").Register("test:shutdown", func(q *gorm.DB) {
				if q.Error == nil && strings.Contains(q.Statement.SQL.String(), "UPDATE api_keys") && attempted.Add(1) <= tc.lose {
					q.AddError(errors.New("fixture: lost final acknowledgement"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			c := identity.NewKeyUsageCoalescer(f.db, time.Hour, time.Now)
			c.Record(id, decimal.NewFromInt(1))
			c.Close()
			c.Close()
			stats, ok := c.WriteStats()
			if !ok || stats.DrainFailed != tc.failed || stats.Failures != uint64(tc.lose) || (stats.Unconfirmed > 0) != tc.failed || attempted.Load() != 2 {
				t.Fatalf("attempts=%d stats=%+v", attempted.Load(), stats)
			}
			assertUsagePeriods(t, f.peer, id, "1")
		})
	}
}
