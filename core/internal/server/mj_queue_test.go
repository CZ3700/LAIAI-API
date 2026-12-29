package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
)

func TestMJQueueReceipt(t *testing.T) {
	for _, mode := range []string{"legacy", "v2", "fast", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			async := mode == "ambiguous"
			path := "/mj/submit/imagine"
			if mode == "fast" {
				path = "/fast" + path
			}
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.Path != path {
					t.Errorf("unexpected method or route")
				}
				w.Header().Set("Content-Type", "application/json")
				if async {
					io.WriteString(w, `{"code":23,"result":"123456","description":"private-marker"}`)
				} else {
					io.WriteString(w, `{"code":23,"description":"private-marker"}`)
				}
			}))
			t.Cleanup(up.Close)
			rig := newMediaRig(t, up.URL, 100)
			app := rig.other
			headers := map[string]string{}
			attempts := 1
			if mode == "fast" {
				enableCreative(t, rig, up.URL, "midjourney", "mj_imagine")
				app = creativeApp(t, rig, "midjourney")
			} else {
				setupMJEnv(t, rig.app, rig.db, up.URL)
				if mode != "legacy" {
					rig.policy["models"] = map[string]any{"mj_imagine": map[string]any{"create_rpm": 10}}
					rig.configure(t)
				}
			}
			if mode != "legacy" {
				attempts = 2
				headers["Idempotency-Key"] = "queue-replay"
			}
			for n := 0; n < attempts; n++ {
				if n == 1 && mode != "fast" {
					app = rig.app // Replay from the other gateway pool.
				}
				w, body := mediaReq(app, "POST", path, rig.key, `{"prompt":"a mountain lake"}`, headers)
				if w.Code != 200 || strings.Contains(w.Body.String(), "private-marker") {
					t.Fatalf("invalid reply %d", w.Code)
				}
				if async {
					if body["description"] != "提交确认中" || !nativePlatformID.MatchString(fmt.Sprint(body["result"])) {
						t.Errorf("ambiguous response %v", body)
					}
				} else if body["code"] != float64(23) || body["result"] != "" {
					t.Errorf("reply %d %v", n, body)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("sent %d times", calls.Load())
			}
			expected := ledger.HoldReleased
			if async {
				expected = 0
			}
			var ok bool
			if err := rig.db.Raw(`SELECT count(*)=1 AND bool_and(h.status=? AND h.captured_amount=0 AND
                a.held_amount=CASE WHEN h.status=0 THEN h.amount ELSE 0 END AND a.posted_balance=5000 AND
                COALESCE(t.fail_reason,'') NOT LIKE '%private-marker%')
                FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id
                WHERE t.org_id=? AND t.model='mj_imagine'`, expected, rig.org).Scan(&ok).Error; err != nil || !ok {
				t.Fatalf("task or funds mismatch %v", err)
			}
		})
	}
}
