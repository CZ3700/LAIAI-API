package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Submit a real video task and hold it immediately after reserving quota.
// PostgreSQL itself tells us when the other gateway is blocked by this
// transaction. If that gateway already owns the ledger row, continuing the
// submission creates a cycle. No SQL error is injected by the test.
func withMediaReservation(t *testing.T, r *mediaRig, call func() error) {
	t.Helper()
	ready := make(chan struct{})
	var once sync.Once
	if err := r.db.Callback().Raw().After("gorm:raw").Register("test:quota_order", func(tx *gorm.DB) {
		if tx.Error != nil || tx.RowsAffected != 1 || !strings.HasPrefix(tx.Statement.SQL.String(), "UPDATE api_keys") {
			return
		}
		once.Do(func() {
			close(ready)
			const waiting = `SELECT EXISTS (SELECT FROM pg_locks
				WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`
			for end := time.Now().Add(4 * time.Second); time.Now().Before(end); {
				var blocked bool
				if err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, waiting).Scan(&blocked); err != nil {
					t.Error(err)
					return
				}
				if blocked {
					return
				}
				time.Sleep(2 * time.Millisecond)
			}
			t.Error("other gateway did not wait on the video task reservation")
		})
	}); err != nil {
		t.Fatal(err)
	}
	onError := func(tx *gorm.DB) {
		if tx.Error != nil && strings.Contains(tx.Error.Error(), "40P01") {
			t.Error("PostgreSQL detected a deadlock (SQLSTATE 40P01)")
		}
	}
	for _, db := range []*gorm.DB{r.db, r.peer} {
		if err := db.Callback().Update().After("gorm:update").Register("test:deadlock", onError); err != nil {
			t.Fatal(err)
		}
		if err := db.Callback().Query().After("gorm:query").Register("test:deadlock", onError); err != nil {
			t.Fatal(err)
		}
		if err := db.Callback().Raw().After("gorm:raw").Register("test:deadlock", onError); err != nil {
			t.Fatal(err)
		}
	}
	status := make(chan int, 1)
	go func() {
		w, _ := createMedia(r, "cross-entry", mediaBody)
		status <- w.Code
	}()
	select {
	case <-ready:
	case code := <-status:
		t.Fatalf("video task returned %d before reserving quota", code)
	case <-time.After(5 * time.Second):
		t.Fatal("video task did not reserve quota")
	}
	err := call()
	if code := <-status; code != http.StatusAccepted || err != nil {
		t.Fatalf("video task status=%d, concurrent gateway error=%v", code, err)
	}
}

func realtimeQuotaCall(t *testing.T, r *mediaRig) func() error {
	t.Helper()
	up := newMockRealtimeUpstream(t, func([]byte) (string, bool) { return rtDoneFixture, true })
	setupRealtimeChannel(t, r.other, up.URL, "gpt-realtime")
	gw := newRealtimeTestServer(t, r.other.engine)
	ws, _, err := websocket.DefaultDialer.Dial(wsURL(gw.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + r.key}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	return func() error {
		if err := ws.WriteJSON(map[string]string{"type": "response.create"}); err != nil {
			return err
		}
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, raw, err := ws.ReadMessage()
		if err != nil || string(raw) != rtDoneFixture {
			return fmt.Errorf("missing response.done: %v", err)
		}
		return nil
	}
}

func backgroundQuotaCall(t *testing.T, r *mediaRig, operation string) func() error {
	t.Helper()
	var sends atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "POST" {
			sends.Add(1)
			fmt.Fprint(w, backgroundQueued)
		} else {
			fmt.Fprint(w, protocolResponseOK)
		}
	}))
	t.Cleanup(func() {
		up.Close()
		if n := sends.Load(); n != 1 {
			t.Errorf("background POSTs=%d, want 1", n)
		}
	})
	setupResponsesChannel(t, r.other, up.URL)
	p := storedProfile(float64(r.org))
	p["features"].(map[string]any)["background"] = map[string]any{"level": "native"}
	testProfile(t, r.other, up.URL, p)
	post := func() error {
		w, obj := mediaReq(r.other, "POST", "/v1/responses", r.key, `{"model":"test-model","input":"go","store":true,"background":true}`, nil)
		if w.Code != 200 || obj["status"] != "queued" {
			return fmt.Errorf("stage status=%d", w.Code)
		}
		return nil
	}
	if operation == "stage" {
		return post
	}
	if err := post(); err != nil {
		t.Fatal(err)
	}
	if operation == "release" {
		// A durable refusal left for the worker by a crashed submitter.
		mediaSQL(t, r.db, "UPDATE relay_response_jobs SET state='rejected', status_code=400, next_poll=0")
	} else {
		mediaSQL(t, r.db, "UPDATE relay_response_jobs SET next_poll=0")
	}
	return func() error {
		if n, err := r.other.srv.relay.PollResponsesOnce(t.Context(), 1); n != 1 || err != nil {
			return fmt.Errorf("poll count=%d: %v", n, err)
		}
		return nil
	}
}

func TestPGQuotaOrderAcrossGateways(t *testing.T) {
	for _, tc := range []struct {
		name, cost       string
		active, captures int
	}{
		{"stage", "0", 2, 0},
		{"capture", "0.000094", 1, 1},
		{"unlimited", "0.000094", 1, 1},
		{"release", "0", 1, 0},
		{"realtime", "3.04", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			if tc.name != "unlimited" {
				mediaSQL(t, r.db, "UPDATE api_keys SET quota_limit=100 WHERE org_id=?", r.org)
			}
			if tc.name == "realtime" {
				withMediaReservation(t, r, realtimeQuotaCall(t, r))
			} else {
				withMediaReservation(t, r, backgroundQuotaCall(t, r, tc.name))
			}
			var got struct {
				Spent, Held, Used decimal.Decimal
				Active, Captures  int
			}
			err := r.db.Raw(`SELECT 5000-posted_balance AS spent,held_amount AS held,used_amount AS used,
				(SELECT count(*) FROM ledger_holds WHERE status=?) AS active,
				(SELECT count(*) FROM ledger_journal WHERE hold_id IS NOT NULL) AS captures
				FROM ledger_accounts JOIN api_keys USING(org_id)
				WHERE org_id=? AND type=?`, ledger.HoldActive, r.org, ledger.AccountUserCredit).Scan(&got).Error
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("video submits=%d, posted cost=%s, held=%s, key usage=%s, active holds=%d, captures=%d", ark.submits.Load(), got.Spent, got.Held, got.Used, got.Active, got.Captures)
			if ark.submits.Load() != 1 || !got.Spent.Equal(decimal.RequireFromString(tc.cost)) || !got.Held.IsPositive() || !got.Used.Equal(got.Held.Add(got.Spent)) || got.Active != tc.active || got.Captures != tc.captures {
				t.Fatal("inconsistent ledger or quota")
			}
		})
	}
}
