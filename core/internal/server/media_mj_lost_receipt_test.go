package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// The two New API labels in the comparison reuse the same seven LAIAI
// observations. Exercise each unique path once per database, not twice.
func TestM02LostMJHoldAcrossGateways(t *testing.T) {
	for _, versioned := range []bool{false, true} {
		profile := "default"
		if versioned {
			profile = "configured"
		}
		for _, tc := range []struct {
			name, reply    string
			fast, accepted bool
		}{
			{"missing_id", `{"code":1,"description":"synthetic"}`, false, false},
			{"full_with_id", `{"code":23,"description":"synthetic","result":"001234","properties":{"discordInstanceId":"demo"}}`, false, false},
			{"full_positive_header", `{"code":23,"description":"synthetic"}`, false, true},
			{"fast_missing_id", `{"code":1,"description":"synthetic"}`, true, false},
		} {
			if !versioned && tc.fast {
				continue
			}
			t.Run(profile+"/"+tc.name, func(t *testing.T) {
				var sends atomic.Int32
				path := "/mj/submit/imagine"
				if tc.fast {
					path = "/fast" + path
				}
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					sends.Add(1)
					if q.Method != "POST" || q.URL.Path != path {
						t.Errorf("unexpected path %s %s", q.Method, q.URL.Path)
					}
					w.Header().Set("Content-Type", "application/json")
					if tc.accepted {
						w.Header().Set("X-Task-Accepted", "true")
					}
					_, _ = io.WriteString(w, tc.reply)
				}))
				defer origin.Close()
				r := newMediaRig(t, origin.URL, 100)
				app, peer := r.app, r.other
				if versioned {
					enableCreative(t, r, origin.URL, "midjourney", "mj_imagine")
					if tc.fast {
						active, err := ParseVendorIngress("midjourney")
						if err != nil {
							t.Fatal(err)
						}
						app = vendorServer(t, r.db, "gateway", active)
						peer = vendorServer(t, r.peer, "gateway", active)
					}
				} else {
					setupMJEnv(t, r.app, r.db, origin.URL)
				}
				const body = `{"prompt":"a sunset"}`
				headers := map[string]string{"Idempotency-Key": "pending-mj"}
				if !versioned {
					refusal, _ := mediaReq(app, "POST", path, r.key, body, headers)
					if refusal.Code != 422 || sends.Load() != 0 {
						t.Fatalf("unexpected legacy idempotency response http=%d sends=%d", refusal.Code, sends.Load())
					}
					headers = nil
				}
				post := func(a *gin999, prior string) string {
					t.Helper()
					w, out := mediaReq(a, "POST", path, r.key, body, headers)
					id, _ := out["result"].(string)
					want, code := 200, 1.0
					if tc.fast {
						want, code = 202, 22
					}
					if w.Code != want || out["code"] != code || out["description"] != "提交确认中" || id == "" || id == "001234" || prior != "" && prior != id || sends.Load() != 1 {
						t.Fatalf("pending submit http=%d code=%v description=%v id match=%t calls=%d", w.Code, out["code"], out["description"], id == prior, sends.Load())
					}
					return id
				}
				id := post(app, "")
				if versioned {
					assertLostMediaHold(t, r, id, false)
					post(peer, id)
					r.other.srv.taskService.PollOnce(t.Context())
					assertLostMediaHold(t, r, id, false)
					mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
				} else {
					// No idempotency guarantee on the old interface. Do not resend.
					assertUnboundFunds(t, r, id, 1, false)
					r.other.srv.taskService.PollOnce(t.Context())
					assertUnboundFunds(t, r, id, 1, false)
					mediaSQL(t, r.db, "UPDATE tasks SET submitted_at=clock_timestamp()-interval '16 minutes' WHERE task_id=?", id)
				}
				for _, node := range []*gin999{r.other, r.app} {
					node.srv.taskService.PollOnce(t.Context())
					if versioned {
						assertLostMediaHold(t, r, id, true)
					} else {
						assertUnboundFunds(t, r, id, 1, true)
					}
				}
				if sends.Load() != 1 {
					t.Fatalf("unexpected dispatches after expiry: %d", sends.Load())
				}
			})
		}
	}
}
