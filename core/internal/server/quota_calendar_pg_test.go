package server

import (
	"errors"
	"fmt"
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

func calendarKeyForOrg(t *testing.T, db *gorm.DB, org uint64) uint64 {
	t.Helper()
	var id uint64
	if err := db.Raw("SELECT id FROM api_keys WHERE org_id=?", org).Scan(&id).Error; err != nil || id == 0 {
		t.Fatal("no fixture key", err)
	}
	return id
}

func checkKeyCalendar(t *testing.T, db *gorm.DB, id uint64, at time.Time, total, day, week, month decimal.Decimal) {
	t.Helper()
	var k identity.APIKey
	if err := db.Take(&k, id).Error; err != nil {
		t.Fatal(err)
	}
	d, w, m := identity.QuotaPeriodKeys(at, nil)
	if k.LastResetDay != d || k.LastResetWeek != w || k.LastResetMonth != m ||
		!k.UsedAmount.Round(8).Equal(total) || !k.DailyQuotaUsed.Round(8).Equal(day) ||
		!k.WeeklyQuotaUsed.Round(8).Equal(week) || !k.MonthlyQuotaUsed.Round(8).Equal(month) {
		t.Fatalf("unexpected calendar %s %s %s and %s/%s/%s/%s expected %s %s %s and %s/%s/%s/%s", k.LastResetDay, k.LastResetWeek, k.LastResetMonth, k.UsedAmount, k.DailyQuotaUsed, k.WeeklyQuotaUsed, k.MonthlyQuotaUsed, d, w, m, total, day, week, month)
	}
}

func TestR14CoalescedUsageMixedCalendar(t *testing.T) {
	f := newMediaRig(t, "http://127.0.0.1:1", 60)
	id := calendarKeyForOrg(t, f.db, f.org)
	_, second, err := identity.IssueKey(f.db, identity.IssueKeyInput{OrgID: f.org, Name: "older"})
	if err != nil {
		t.Fatal(err)
	}
	_, third, err := identity.IssueKey(f.db, identity.IssueKeyInput{OrgID: f.org, Name: "newer"})
	if err != nil {
		t.Fatal(err)
	}
	var lost atomic.Bool
	if err := f.db.Callback().Raw().After("gorm:raw").Register("test:calendar-ack", func(q *gorm.DB) {
		if q.Error == nil && strings.Contains(q.Statement.SQL.String(), "INSERT INTO key_usage_checkpoints") && lost.CompareAndSwap(false, true) {
			q.AddError(errors.New("statement response unavailable"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 6, 30, 15, 59, 59, 999999999, time.UTC)
	current := old.Add(time.Nanosecond)
	at := old
	c := identity.NewKeyUsageCoalescer(f.db, time.Hour, func() time.Time { return at })
	defer c.Close()
	n := decimal.NewFromInt
	c.Record(id, n(5))
	c.Record(second.ID, n(4))
	at = current
	c.Record(id, n(3))
	c.Record(third.ID, n(6))
	if err := c.Flush(t.Context()); err == nil || !lost.Load() {
		t.Fatal("missing ambiguous acknowledgment")
	}
	stats, ok := c.WriteStats()
	if !ok || stats.Unconfirmed != 3 {
		t.Fatalf("expected one three-key statement %+v", stats)
	}
	checkKeyCalendar(t, f.peer, id, current, n(8), n(3), n(8), n(3))
	checkKeyCalendar(t, f.peer, second.ID, old, n(4), n(4), n(4), n(4))
	checkKeyCalendar(t, f.peer, third.ID, current, n(6), n(6), n(6), n(6))
	// A separate writer advances a key, then this writer receives an older
	// event and a new one before the unconfirmed statement is retried.
	if err := identity.RecordUnlimitedKeyUsage(f.peer, second.ID, n(7), current); err != nil {
		t.Fatal(err)
	}
	at = old
	c.Record(second.ID, n(1))
	at = current
	c.Record(id, n(2))
	at = current.AddDate(0, 0, 2)
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkKeyCalendar(t, f.peer, id, current, n(10), n(5), n(10), n(5))
	checkKeyCalendar(t, f.peer, second.ID, current, n(12), n(7), n(12), n(7))
	checkKeyCalendar(t, f.peer, third.ID, current, n(6), n(6), n(6), n(6))
	var seq int
	if err := f.peer.Raw("SELECT last_sequence FROM key_usage_checkpoints").Scan(&seq).Error; err != nil || seq != 2 {
		t.Fatalf("writer sequence %d %v", seq, err)
	}
	stats, _ = c.WriteStats()
	if stats.Unconfirmed != 0 || stats.Failures != 1 {
		t.Fatalf("final stats %+v", stats)
	}
}

// End one microsecond before a UTC+8 day boundary, so this is also
// representable in PostgreSQL. Keep "current" in the real current period.
func yesterdayAndToday() (time.Time, time.Time) {
	now := time.Now().In(time.FixedZone("UTC+8", 8*3600))
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Add(-time.Microsecond), now
}

// Another gateway has just made a reservation after midnight.
func reserveAfterMidnight(t *testing.T, db *gorm.DB, org, id uint64, current time.Time) {
	t.Helper()
	var before decimal.Decimal
	if err := db.Raw("SELECT used_amount FROM api_keys WHERE id=?", id).Scan(&before).Error; err != nil || !before.IsPositive() {
		t.Fatalf("expected a live reservation, got %s %v", before, err)
	}
	ok, err := identity.ReserveKeyQuotaForOrg(db, org, id, decimal.NewFromInt(3), current)
	if err != nil || !ok {
		t.Fatalf("new reservation accepted=%v err=%v", ok, err)
	}
}

func checkRolledCalendar(t *testing.T, db *gorm.DB, id uint64, old, current time.Time, cost decimal.Decimal) {
	t.Helper()
	three := decimal.NewFromInt(3)
	total := three.Add(cost)
	week, month := three, three
	_, ow, om := identity.QuotaPeriodKeys(old, nil)
	_, cw, cm := identity.QuotaPeriodKeys(current, nil)
	if ow == cw {
		week = total
	}
	if om == cm {
		month = total
	}
	checkKeyCalendar(t, db, id, current, total, three, week, month)
}

const quotaChatBody = `{"model":"test-model","messages":[{"role":"user","content":"fixture"}],"max_tokens":2048}`
const quotaChatSuccess = `{"id":"test","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"accepted"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`

func TestQuotaCalendarInflightChat(t *testing.T) {
	for _, code := range []int{200, 400} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			arrived, release := make(chan struct{}), make(chan struct{})
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if sends.Add(1) == 1 {
					close(arrived)
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				if code == 200 {
					io.WriteString(w, quotaChatSuccess)
				} else {
					io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"rejected"}}`)
				}
			}))
			defer up.Close()
			f := newMediaRig(t, up.URL, 60)
			setupChannelAndPrice(t, f.app, up.URL+"/v1")
			id := calendarKeyForOrg(t, f.db, f.org)
			mediaSQL(t, f.db, "UPDATE api_keys SET quota_limit=100 WHERE id=?", id)
			old, current := yesterdayAndToday()
			var crossed atomic.Bool
			f.app.srv.relay.Now = func() time.Time {
				if crossed.Load() {
					return current
				}
				return old
			}
			done := make(chan int, 1)
			go func() {
				w, _ := mediaReq(f.app, "POST", "/v1/chat/completions", f.key, quotaChatBody, nil)
				done <- w.Code
			}()
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			select {
			case <-arrived:
			case c := <-done:
				t.Fatalf("request ended before dispatch, status %d", c)
			case <-time.After(5 * time.Second):
				t.Fatal("dispatch timed out")
			}
			crossed.Store(true)
			reserveAfterMidnight(t, f.peer, f.org, id, current)
			close(release)
			select {
			case c := <-done:
				if c != code || sends.Load() != 1 {
					t.Fatalf("status %d sends %d", c, sends.Load())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("request did not finish")
			}
			cost := decimal.Zero
			if code == 200 {
				cost = decimal.RequireFromString("0.005")
			}
			checkRolledCalendar(t, f.peer, id, old, current, cost)
			var ok bool
			if err := f.peer.Raw("SELECT count(*)=1 AND bool_and(status=?) FROM ledger_holds", map[int]int{200: 1, 400: 2}[code]).Scan(&ok).Error; err != nil || !ok {
				t.Fatalf("incorrect settlement %v %v", ok, err)
			}
		})
	}
}

func TestQuotaCalendarMedia(t *testing.T) {
	for _, status := range []string{"failed", "succeeded", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			keyID := calendarKeyForOrg(t, r.db, r.org)
			mediaSQL(t, r.db, "UPDATE api_keys SET quota_limit=1000 WHERE id=?", keyID)
			old, current := yesterdayAndToday()
			r.app.srv.taskService.Now = func() time.Time { return old }
			id := submitVideoTask(t, r.app, r.key)
			var submitted time.Time
			if err := r.db.Raw("SELECT submitted_at FROM tasks WHERE task_id=?", id).Scan(&submitted).Error; err != nil || !submitted.Equal(old) {
				t.Fatalf("wrong reservation time %s err=%v", submitted, err)
			}
			reserveAfterMidnight(t, r.peer, r.org, keyID, current)
			for range 2 {
				postMediaEvent(t, r, id, "cgt-1", status)
			}
			assertTerminal(t, r, id, status)
			var cost decimal.Decimal
			if err := r.db.Raw("SELECT cost_usd FROM tasks WHERE task_id=?", id).Scan(&cost).Error; err != nil || cost.IsPositive() != (status == "succeeded") {
				t.Fatalf("cost=%s status=%s err=%v", cost, status, err)
			}
			checkRolledCalendar(t, r.peer, keyID, old, current, cost)
		})
	}
}

func TestQuotaCalendarResponseJob(t *testing.T) {
	for _, pg := range []bool{false, true} {
		for _, state := range []string{"rejected", "completed"} {
			t.Run(fmt.Sprintf("pg=%t/%s", pg, state), func(t *testing.T) {
				f, sends := quotaBackgroundFixture(t, pg)
				f.execute(t, "UPDATE api_keys SET quota_limit=100")
				f.submit(t, 200)
				var j struct{ OrgID, APIKeyID uint64 }
				if err := f.db.Raw("SELECT org_id,api_key_id FROM relay_response_jobs").Scan(&j).Error; err != nil || j.APIKeyID == 0 || j.OrgID == 0 {
					t.Fatal("missing job", err)
				}
				old, current := yesterdayAndToday()
				// Responses uses the database clock. Move only its persisted
				// submission and quota period to just before midnight.
				d, w, m := identity.QuotaPeriodKeys(old, nil)
				mediaSQL(t, f.db, "UPDATE api_keys SET last_reset_day=?,last_reset_week=?,last_reset_month=? WHERE id=?", d, w, m, j.APIKeyID)
				mediaSQL(t, f.db, "UPDATE relay_response_jobs SET submitted_at=?", old.Unix())
				reserveAfterMidnight(t, f.db, j.OrgID, j.APIKeyID, current)
				cost := decimal.Zero
				if state == "rejected" {
					f.execute(t, "UPDATE relay_response_jobs SET state='rejected', status_code=400, next_poll=0")
				} else {
					cost = decimal.RequireFromString("0.00008")
					f.execute(t, `UPDATE relay_response_jobs SET state='completed',status_code=200,usage_json='{"prompt_tokens":10,"completion_tokens":10}',next_poll=0`)
				}
				if n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 1); n != 1 || err != nil {
					t.Fatalf("settle %d %v", n, err)
				}
				if n, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 1); n != 0 || err != nil || sends.Load() != 1 {
					t.Fatalf("duplicate settlement %d %v, sends=%d", n, err, sends.Load())
				}
				checkRolledCalendar(t, f.db, j.APIKeyID, old, current, cost)
			})
		}
	}
}

func TestQuotaCalendarSyncLostAck(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, quotaChatSuccess)
	}))
	defer up.Close()
	f := newMediaRig(t, up.URL, 60)
	setupChannelAndPrice(t, f.app, up.URL+"/v1")
	id := calendarKeyForOrg(t, f.db, f.org)
	var writes atomic.Int32
	if err := f.db.Callback().Raw().After("gorm:raw").Register("test:quota-sync-ack", func(q *gorm.DB) {
		stmt := q.Statement.SQL.String()
		if q.Error == nil && strings.Contains(stmt, "UPDATE api_keys") && strings.Contains(stmt, "daily_quota_used") && writes.Add(1) == 1 {
			q.AddError(errors.New("fixture: acknowledgment unavailable"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	r := f.app.srv.relay
	if _, present := r.Metrics()["key_usage_sync_failures"]; present {
		t.Fatal("nonzero at start")
	}
	for i := 1; i <= 2; i++ {
		w, _ := mediaReq(f.app, "POST", "/v1/chat/completions", f.key, quotaChatBody, nil)
		count, _ := r.Metrics()["key_usage_sync_failures"].(int64)
		if w.Code != 200 || count != 1 || writes.Load() != int32(i) {
			t.Fatalf("http=%d failures=%d writes=%d", w.Code, count, writes.Load())
		}
		amount := decimal.RequireFromString("0.005").Mul(decimal.NewFromInt(int64(i)))
		assertUsagePeriods(t, f.peer, id, amount.String())
	}
}

// Multiplying the model price by a routing group ratio can add digits
// beyond the column scale. Compare key counters with actual ledger entries.
func TestQuotaCalendarStoredReservationPrecision(t *testing.T) {
	for _, code := range []int{200, 400} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sends.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				if code == 200 {
					io.WriteString(w, quotaChatSuccess)
				} else {
					io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"rejected"}}`)
				}
			}))
			defer up.Close()
			f := newMediaRig(t, up.URL, 60)
			setupChannelAndPrice(t, f.app, up.URL+"/v1")
			id := calendarKeyForOrg(t, f.db, f.org)
			mediaSQL(t, f.db, "UPDATE api_keys SET quota_limit=100 WHERE id=?", id)
			mediaSQL(t, f.db, `INSERT INTO group_ratios(name,ratio) VALUES ('default',0.5) ON CONFLICT(name) DO UPDATE SET ratio=0.5`)
			mediaSQL(t, f.db, `UPDATE model_prices SET per_call_usd=0.00100001 WHERE model='test-model'`)
			node := mediaServer(t, f.db, "all")
			unit := decimal.RequireFromString("0.00050001")
			for i := 1; i <= 3; i++ {
				w, _ := mediaReq(node, "POST", "/v1/chat/completions", f.key, quotaChatBody, nil)
				if w.Code != code || sends.Load() != int32(i) {
					t.Fatalf("status=%d sends=%d", w.Code, sends.Load())
				}
				cost := decimal.Zero
				if code == 200 {
					cost = unit.Mul(decimal.NewFromInt(int64(i)))
				}
				var check struct {
					Holds                   int
					Reserved, Debited, Held decimal.Decimal
				}
				if err := f.peer.Raw(`SELECT count(*) AS holds,sum(amount) AS reserved,
					(SELECT -COALESCE(sum(delta),0) FROM ledger_journal WHERE kind='capture') AS debited,
					(SELECT sum(held_amount) FROM ledger_accounts) AS held FROM ledger_holds`).Scan(&check).Error; err != nil || check.Holds != i || !check.Reserved.Equal(unit.Mul(decimal.NewFromInt(int64(i)))) || !check.Debited.Equal(cost) || !check.Held.IsZero() {
					t.Fatalf("ledger %+v err=%v expected %s", check, err, cost)
				}
				assertUsagePeriods(t, f.peer, id, cost.String())
			}
		})
	}
}

func TestQuotaCalendarJobLostAdjustment(t *testing.T) {
	f, sends := quotaBackgroundFixture(t, false)
	f.execute(t, "UPDATE api_keys SET quota_limit=100")
	f.submit(t, 200)
	f.execute(t, "UPDATE relay_response_jobs SET state='rejected', status_code=400, next_poll=0")
	f.execute(t, `CREATE TRIGGER ignore_quota_delta BEFORE UPDATE OF used_amount ON api_keys BEGIN SELECT RAISE(IGNORE); END`)
	if n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 1); n != 1 || err == nil {
		t.Fatalf("unconfirmed settlement %d %v", n, err)
	}
	var unchanged bool
	if err := f.db.Raw(`SELECT NOT j.settled AND h.status=0 AND h.amount=k.used_amount AND k.used_amount>0 AND l.status='pending'
		FROM relay_response_jobs j JOIN ledger_holds h ON h.id=j.hold_id JOIN api_keys k ON k.id=j.api_key_id JOIN logs l ON l.request_id=j.request_id`).Scan(&unchanged).Error; err != nil || !unchanged {
		t.Fatalf("partial commit %v %v", unchanged, err)
	}
	f.execute(t, "DROP TRIGGER ignore_quota_delta")
	// Failed settlement is deferred by 30 seconds. It must not busy-loop.
	if n, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 1); n != 0 || err != nil {
		t.Fatalf("early retry %d %v", n, err)
	}
	f.execute(t, "UPDATE relay_response_jobs SET next_poll=0")
	if n, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 1); n != 1 || err != nil {
		t.Fatalf("recovery %d %v", n, err)
	}
	var settled bool
	if err := f.db.Raw(`SELECT j.settled AND h.status=2 AND k.used_amount=0 AND l.status<>'pending'
		FROM relay_response_jobs j JOIN ledger_holds h ON h.id=j.hold_id JOIN api_keys k ON k.id=j.api_key_id JOIN logs l ON l.request_id=j.request_id`).Scan(&settled).Error; err != nil || !settled || sends.Load() != 1 {
		t.Fatalf("settled=%v sends=%d err=%v", settled, sends.Load(), err)
	}
}

func TestQuotaCalendarMJExplicitDuplicate(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var sends atomic.Int32
			arrived, release := make(chan struct{}), make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				code := 1
				if sends.Add(1) == 2 {
					close(arrived)
					select {
					case <-release:
					case <-req.Context().Done():
						return
					}
					code = 21
				}
				fmt.Fprintf(w, `{"code":%d,"result":"mj-calendar"}`, code)
			}))
			defer up.Close()
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			r := newMediaRig(t, up.URL, 100)
			setupMJEnv(t, r.app, r.db, up.URL)
			mediaSQL(t, r.db, "UPDATE channels SET max_concurrent_tasks=30 WHERE name='mj'")
			if version == 2 {
				r.policy["models"] = map[string]any{"mj_imagine": map[string]any{"create_rpm": 50}}
				r.configure(t)
			}
			id := calendarKeyForOrg(t, r.db, r.org)
			old, current := yesterdayAndToday()
			var crossed atomic.Bool
			r.other.srv.taskService.Now = func() time.Time {
				if crossed.Load() {
					return current
				}
				return old
			}
			type result struct {
				code int
				id   string
			}
			submit := func() result {
				w, body := mediaReq(r.other, "POST", "/mj/submit/imagine", r.key, `{"prompt":"same"}`, map[string]string{"mj-api-secret": r.key})
				id, _ := body["result"].(string)
				return result{w.Code, id}
			}
			original := submit()
			if original.code != 200 || original.id == "" {
				t.Fatalf("original %#v", original)
			}
			var amount decimal.Decimal
			if err := r.db.Raw("SELECT hold_amount_usd FROM tasks WHERE task_id=?", original.id).Scan(&amount).Error; err != nil || !amount.IsPositive() {
				t.Fatalf("missing hold %s %v", amount, err)
			}
			done := make(chan result, 1)
			go func() { done <- submit() }()
			select {
			case <-arrived:
			case v := <-done:
				t.Fatalf("unexpected status before duplicate %d", v.code)
			case <-time.After(5 * time.Second):
				t.Fatal("duplicate did not reach upstream")
			}
			crossed.Store(true)
			reserveAfterMidnight(t, r.db, r.org, id, current)
			close(release)
			select {
			case v := <-done:
				if v != original || sends.Load() != 2 {
					t.Fatalf("result=%+v want=%+v sends=%d", v, original, sends.Load())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("duplicate did not finish")
			}
			checkRolledCalendar(t, r.db, id, old, current, amount)
			var ok bool
			if err := r.db.Raw("SELECT count(*)=2 AND count(*) FILTER(WHERE status=2)=1 AND count(*) FILTER(WHERE status=0)=1 FROM ledger_holds").Scan(&ok).Error; err != nil || !ok {
				t.Fatalf("bad duplicate release %v %v", ok, err)
			}
		})
	}
}
