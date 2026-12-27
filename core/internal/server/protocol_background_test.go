package server

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"gorm.io/gorm"
)

type taskFixture struct {
	a, b *gin999
	key  string
	db   *gorm.DB
}

func setupBackground(t *testing.T, pg bool, handler http.HandlerFunc) *taskFixture {
	t.Helper()
	var a, b *gin999
	if pg {
		db := openIsolatedPGTestDB(t)
		if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO ext_settings (name,value) VALUES ('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value='false'").Error; err != nil {
			t.Fatal(err)
		}
		cli := testredis.Start(t)
		newNode := func() *gin999 {
			engine, s := NewWithServer(db, Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), AuthRateBurst: 100000})
			s.relay.UseRedisRateLimiter(cli)
			return &gin999{engine: engine, srv: s}
		}
		a, b = newNode(), newNode()
	} else {
		a, b, _ = protocolNodes(t)
	}
	key, org := seedUserWithCredit(t, a, "queued@example.com", "10")
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	setupResponsesChannel(t, a, upstream.URL)
	p := storedProfile(org)
	p["features"].(map[string]any)["background"] = map[string]any{"level": "native"}
	testProfile(t, a, upstream.URL, p)
	return &taskFixture{a: a, b: b, db: a.srv.db, key: key}
}
func (f *taskFixture) execute(t *testing.T, sql string) {
	t.Helper()
	if err := f.db.Exec(sql).Error; err != nil {
		t.Fatal(err)
	}
}
func (f *taskFixture) submit(t *testing.T, want int) {
	t.Helper()
	w, out := f.a.do(t, "POST", "/v1/responses", f.key, map[string]any{"model": "test-model", "input": "SECRET-PROMPT", "store": true, "background": true})
	if w.Code != want || want == 200 && out["status"] != "queued" {
		t.Fatalf("create status=%d want=%d body=%v", w.Code, want, out)
	}
}

func (f *taskFixture) check(t *testing.T, state string, settled, held bool) {
	t.Helper()
	var job struct {
		State, Funds, Route, ResponseEnc string
		Settled                          bool
	}
	if err := f.db.Table("relay_response_jobs").Take(&job).Error; err != nil {
		t.Fatal(err)
	}
	if job.State != state || job.Settled != settled {
		t.Fatalf("got %s settled=%t, want %s settled=%t", job.State, job.Settled, state, settled)
	}
	for _, s := range []string{"resp_a", "SECRET-PROMPT", "sk-upstream-secret", f.key, "private-model", "url_citation"} {
		if strings.Contains(job.Route+job.ResponseEnc+job.Funds, s) {
			t.Fatal("plaintext application data in response job")
		}
	}
	var balances struct{ Held, Used float64 }
	if err := f.db.Raw("SELECT (SELECT SUM(held_amount) FROM ledger_accounts) AS held, (SELECT SUM(used_amount) FROM api_keys) AS used").Scan(&balances).Error; err != nil {
		t.Fatal(err)
	}
	if (balances.Held > 0) != held {
		t.Fatalf("held=%v want positive=%t", balances.Held, held)
	}
	if state == "completed" && settled && math.Abs(balances.Used-0.000094) > 1e-8 {
		t.Fatalf("wrong quota %v", balances.Used)
	}
	var n int64
	if err := f.db.Table("ledger_journal").Where("hold_id IS NOT NULL").Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if (state == "completed" && settled && n != 1) || (!settled && n != 0) {
		t.Fatalf("unexpected postings=%d", n)
	}
}

const backgroundQueued = `{"id":"resp_a","model":"private-model","object":"response","status":"queued","output":[]}`

func TestP04BackgroundRecovery(t *testing.T) {
	for _, pg := range []bool{false, true} {
		if pg && os.Getenv("LAIAI_PG_TEST_DSN") == "" {
			continue
		}
		name := "sqlite"
		if pg {
			name = "postgres"
		}
		t.Run(name, func(t *testing.T) {
			gets, posts := atomic.Int32{}, atomic.Int32{}
			started, release := make(chan struct{}), make(chan struct{})
			f := setupBackground(t, pg, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST /responses":
					posts.Add(1)
					fmt.Fprint(w, backgroundQueued)
				case "GET /responses/resp_a":
					if gets.Add(1) == 1 {
						close(started)
						select {
						case <-release:
						case <-time.After(4 * time.Second):
							t.Error("slow worker timed out")
							return
						}
					}
					fmt.Fprint(w, protocolResponseOK)
				default:
					t.Error("unexpected network operation")
				}
			})
			f.submit(t, 200)
			f.check(t, "queued", false, true)
			f.execute(t, "UPDATE relay_response_jobs SET next_poll=0")
			done := make(chan error, 1)
			go func() { _, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 10); done <- err }()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("worker didn't attempt retrieval: %v", err)
			case <-time.After(4 * time.Second):
				t.Fatal("no retrieval")
			}
			if n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 10); err != nil || n != 0 {
				t.Fatalf("duplicate recovery: %d %v", n, err)
			}
			w, _ := f.b.do(t, "POST", "/v1/responses/resp_a/cancel", f.key, nil)
			if w.Code != 409 {
				t.Errorf("unfenced cancellation: %d", w.Code)
			}
			// Simulate an expired lock and a new epoch while old I/O is in flight.
			f.execute(t, "UPDATE relay_response_jobs SET lease_until=0, epoch=epoch+1, owner='reclaimed', next_poll=0")
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			f.check(t, "queued", false, true)
			if n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 10); err != nil || n != 1 {
				t.Fatalf("next worker: %d %v", n, err)
			}
			f.check(t, "completed", true, false)
			if n, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 10); err != nil || n != 0 || gets.Load() != 2 || posts.Load() != 1 {
				t.Fatalf("replayed: %d %v gets=%d posts=%d", n, err, gets.Load(), posts.Load())
			}
			f.execute(t, "UPDATE relay_response_jobs SET submitted_at=submitted_at-300, expires_at=expires_at-120")
			if _, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 10); err != nil {
				t.Fatal(err)
			}
			w, _ = f.a.do(t, "GET", "/v1/responses/resp_a", f.key, nil)
			if w.Code != 404 || gets.Load() != 2 {
				t.Fatalf("expired locator reused: %d", w.Code)
			}
		})
	}
}

func TestP04ResponseRecoveryAfterSettlementRollback(t *testing.T) {
	var calls atomic.Int32
	f := setupBackground(t, false, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			fmt.Fprint(w, backgroundQueued)
		} else {
			fmt.Fprint(w, protocolResponseOK)
		}
	})
	f.submit(t, 200)
	f.execute(t, `CREATE TRIGGER fail_response_log BEFORE UPDATE OF status ON logs WHEN NEW.status='success' BEGIN SELECT RAISE(ABORT,'injected failure'); END`)
	w, _ := f.a.do(t, "GET", "/v1/responses/resp_a", f.key, nil)
	if w.Code != 503 {
		t.Fatalf("rollback status=%d", w.Code)
	}
	f.check(t, "completed", false, true)
	f.execute(t, "DROP TRIGGER fail_response_log")
	_, worker := NewWithServer(f.db, Options{Role: "worker", Keyring: testKeyring(t), AuthSecret: testSecret})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { worker.RunResponseRecovery(ctx); close(done) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("leaked recovery job")
		}
	}()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var settled bool
		if err := f.db.Raw("SELECT settled FROM relay_response_jobs").Scan(&settled).Error; err != nil {
			t.Fatal(err)
		}
		if settled {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.check(t, "completed", true, false)
	if calls.Load() != 2 {
		t.Fatalf("recovery replayed network %d", calls.Load())
	}
}

func TestP04BackgroundUncertainAcceptance(t *testing.T) {
	for _, code := range []int{307, 400, 502, 200} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var n atomic.Int32
			f := setupBackground(t, false, func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				if r.Method != "POST" || r.URL.Path != "/responses" {
					t.Error("unexpected retry or redirect")
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Location", "/redirect")
				w.WriteHeader(code)
				fmt.Fprint(w, `{"status":"invalid","secret":"SERVER_SECRET"}`)
			})
			if code == 400 {
				f.submit(t, 400)
				f.check(t, "rejected", true, false)
			} else {
				f.submit(t, 502)
				f.check(t, "uncertain", false, true)
			}
			if _, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 10); err != nil || n.Load() != 1 {
				t.Fatalf("network replay=%d err=%v", n.Load(), err)
			}
		})
	}
}

func TestP04UnknownReceiptPreservesFunds(t *testing.T) {
	for _, name := range []string{"sqlite", "postgres", "log-rollback"} {
		if name == "postgres" && os.Getenv("LAIAI_PG_TEST_DSN") == "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			f := setupBackground(t, name == "postgres", func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.Method != "POST" || r.URL.Path != "/responses" {
					t.Error("unexpected dispatch")
				}
				// The provider received the body, then lost the reply.
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
					return
				}
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
			})
			f.execute(t, "UPDATE api_keys SET quota_limit=10")
			if name == "log-rollback" {
				f.execute(t, `CREATE TRIGGER fail_pending_update BEFORE UPDATE OF finish_reason ON logs WHEN NEW.finish_reason='acceptance_unknown' BEGIN SELECT RAISE(ABORT,'synthetic outage'); END`)
			}
			w, out := f.a.do(t, "POST", "/v1/responses", f.key, map[string]any{"model": "test-model", "input": "SECRET-PROMPT", "store": true, "background": true})
			id := w.Header().Get("X-Request-Id")
			detail, _ := out["error"].(map[string]any)
			if (w.Code != 502 && w.Code != 503) || w.Header().Get("X-Should-Retry") != "false" || id == "" || detail["code"] != "response_acceptance_unknown" || detail["request_id"] != id {
				t.Errorf("ambiguous submission status=%d retry=%q detail=%v", w.Code, w.Header().Get("X-Should-Retry"), detail)
			}
			if name == "log-rollback" {
				f.check(t, "submitting", false, true)
				f.execute(t, "DROP TRIGGER fail_pending_update")
				f.execute(t, "UPDATE relay_response_jobs SET lease_until=0, next_poll=0")
				if n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 5); n != 1 || err != nil {
					t.Fatalf("recover uncertain send=%d %v", n, err)
				}
			}
			f.check(t, "uncertain", false, true)
			var row struct {
				Status, FinishReason, UpstreamErrorCode, ErrorBrief string
				StatusCode                                          int
			}
			if err := f.db.Table("logs").Where("request_id=?", id).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			if row.Status != "pending" || row.StatusCode != 502 || row.FinishReason != "acceptance_unknown" || row.UpstreamErrorCode != "response_acceptance_unknown" || row.ErrorBrief == "" || strings.Contains(row.ErrorBrief, "SECRET-PROMPT") {
				t.Errorf("uncertain invocation not traceable: %+v", row)
			}
			// The ordinary startup and periodic sweep use ref_type=usage.
			// Make the response hold older than the candidate cutoff.
			if n, err := ledger.SweepStuckHolds(f.db, "usage", time.Now().Add(48*time.Hour), 500); err != nil || n != 0 {
				t.Fatalf("swept live background hold: n=%d err=%v", n, err)
			}
			var hold ledger.Hold
			if err := f.db.Where("ref_id=?", id).Take(&hold).Error; err != nil {
				t.Fatal(err)
			}
			if hold.RefType != "response" || hold.Status != ledger.HoldActive {
				t.Errorf("unexpected hold %s %v", hold.RefType, hold.Status)
			}
			var quota float64
			if err := f.db.Raw("SELECT SUM(used_amount) FROM api_keys").Scan(&quota).Error; err != nil || quota <= 0 {
				t.Fatalf("reservation lost: %f %v", quota, err)
			}
			if n, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 5); err != nil || n != 0 || hits.Load() != 1 {
				t.Fatalf("unknown submission replayed: retries=%d hits=%d err=%v", n, hits.Load(), err)
			}
			f.check(t, "uncertain", false, true)
		})
	}
}
