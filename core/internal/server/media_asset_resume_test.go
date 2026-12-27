package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func submitAssetKeyed(r *mediaAssetRig, app *gin999, names ...string) (*httptest.ResponseRecorder, map[string]any) {
	return mediaReq(app, "POST", mediaPath, r.key, r.assetBody(names...), map[string]string{"Idempotency-Key": "one-upload"})
}

func TestMediaUnresolvedAssetFence(t *testing.T) {
	for _, kind := range []string{"asset", "group"} {
		for _, disable := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s-disable-%v", kind, disable), func(t *testing.T) {
				r := setupAssetRig(t)
				r.policy["disable_asset_reuse"] = disable
				r.configure(t)
				if kind == "group" {
					r.dropGroup.Store(true)
				} else {
					r.dropResponse.Store(true)
				}
				first, _ := submitAssetKeyed(r, r.app, "lost")
				if first.Code < 400 || r.groups.Load() != 1 || r.creates.Load() != 0 {
					t.Fatalf("unknown fixture %d", first.Code)
				}
				expected := r.assets.Load()
				r.count(t, `SELECT count(*) FROM task_runs r JOIN asset_claims c ON c.dispatch_task_id=r.task_id
      WHERE r.phase='reserved' AND r.idempotency_key IS NOT NULL AND c.state='confirming' AND c.kind=?`, 1, kind)
				r.policy["disable_asset_reuse"] = !disable
				r.configure(t)
				retry := func() {
					t.Helper()
					replay, _ := submitAssetKeyed(r, r.other, "lost")
					if replay.Code != 503 || replay.Header().Get("Retry-After") == "" || strings.Contains(replay.Body.String(), "private") || r.assets.Load() != expected || r.groups.Load() != 1 || r.creates.Load() != 0 {
						t.Fatalf("unsafe replay status=%d groups=%d assets=%d generations=%d", replay.Code, r.groups.Load(), r.assets.Load(), r.creates.Load())
					}
				}
				retry()
				other, _ := submitAssetKeyed(r, r.other, "changed")
				if other.Code != 409 {
					t.Fatalf("changed body=%d", other.Code)
				}
				// Simulate a crash after dispatch but before recording its outcome.
				mediaSQL(t, r.db, `UPDATE asset_claims SET state='dispatching',lease_until=clock_timestamp()-interval '1 second' WHERE kind=?`, kind)
				mediaSQL(t, r.db, `UPDATE task_runs SET reason_code='',lease_until=clock_timestamp()-interval '1 second'`)
				retry()
				mediaSQL(t, r.db, `UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '2 seconds',deadline=clock_timestamp()-interval '1 second'`)
				r.other.srv.taskService.PollOnce(t.Context())
				retry()
				r.count(t, "SELECT count(*) FROM task_runs WHERE idempotency_key IS NOT NULL", 1)
				r.count(t, "SELECT count(*) FROM ledger_holds WHERE ref_type='task'", 0)
				r.count(t, "SELECT count(*) FROM task_steps", 0)
			})
		}
	}
}

func TestMediaResumeKnownAsset(t *testing.T) {
	for _, partial := range []bool{true, false} {
		t.Run(fmt.Sprintf("partial=%v", partial), func(t *testing.T) {
			r := setupAssetRig(t)
			r.policy["disable_asset_reuse"] = true
			r.configure(t)
			names := []string{"first"}
			var want int64 = 1
			if partial {
				names = append(names, "second")
				r.failSecond.Store(true)
				want = 3
			} else {
				r.failedQuery.Store(true)
			}
			first, _ := submitAssetKeyed(r, r.app, names...)
			if first.Code < 400 || r.creates.Load() != 0 {
				t.Fatalf("fixture %d", first.Code)
			}
			var id string
			if err := r.db.Raw("SELECT task_id FROM task_runs WHERE idempotency_key IS NOT NULL").Scan(&id).Error; err != nil || id == "" {
				t.Fatalf("lost first claim %v", err)
			}
			r.policy["disable_asset_reuse"] = false
			r.configure(t)
			retry, body := submitAssetKeyed(r, r.other, names...)
			if retry.Code != 202 || body["id"] != id || r.assets.Load() != want || r.creates.Load() != 1 || r.groups.Load() != 1 {
				t.Fatalf("failed resume status=%d original=%v groups=%d uploads=%d generations=%d", retry.Code, body["id"] == id, r.groups.Load(), r.assets.Load(), r.creates.Load())
			}
			r.count(t, "SELECT sum(used) FROM task_create_windows WHERE bucket='model:seedance-test'", 1)
		})
	}
}

type rejectMediaSlot struct{}

func (rejectMediaSlot) AcquireDispatch(context.Context, *relay.Channel, string, int, string) (func(), int) {
	return nil, 429
}

func TestMediaCapacityIdempotency(t *testing.T) {
	for _, asset := range []bool{false, true} {
		t.Run(fmt.Sprintf("uploaded=%v", asset), func(t *testing.T) {
			r := setupAssetRig(t)
			r.app.srv.taskService.Dispatch = rejectMediaSlot{}
			r.policy["disable_asset_reuse"] = true
			r.configure(t)
			submit := func(app *gin999) (*httptest.ResponseRecorder, map[string]any) {
				if asset {
					return submitAssetKeyed(r, app, "first")
				}
				return mediaReq(app, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "non-upload"})
			}
			first, _ := submit(r.app)
			if first.Code != 429 || r.creates.Load() != 0 {
				t.Fatalf("capacity reject status=%d generations=%d", first.Code, r.creates.Load())
			}
			r.count(t, "SELECT count(*) FROM ledger_holds WHERE ref_type='task' AND status=?", 1, ledger.HoldReleased)
			r.count(t, "SELECT count(*) FROM task_steps", 0)
			r.count(t, "SELECT count(*) FROM task_events WHERE kind='terminal'", 1)
			if asset {
				if r.assets.Load() != 1 {
					t.Fatalf("fixture uploads=%d", r.assets.Load())
				}
				r.count(t, "SELECT count(*) FROM task_runs WHERE idempotency_key IS NOT NULL", 1)
				_, _ = submit(r.other)
				if r.assets.Load() != 1 || r.creates.Load() != 0 {
					t.Fatalf("capacity replay repeated side effects: uploads=%d generations=%d", r.assets.Load(), r.creates.Load())
				}
				return
			}
			r.count(t, "SELECT count(*) FROM task_runs WHERE idempotency_key IS NOT NULL", 0)
			// The same gateway can now admit this same key. Use a plain video-only
			// fixture for the actual dispatch in TestSpecR09SharedCapacity.
		})
	}
}

func TestMediaMixedCreationWindowReverse(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 1)
	legacy, _ := seedUserWithCredit(t, r.app, "old-window@example.com", "100")
	first, _ := createMedia(r, "single", mediaBody)
	blocked, _ := mediaReq(r.other, "POST", mediaPath, legacy, mediaBody, nil)
	if first.Code != 202 || blocked.Code != 429 || blocked.Header().Get("Retry-After") == "" || ark.submits.Load() != 1 {
		t.Fatalf("v2=%d v1=%d shared model sends=%d", first.Code, blocked.Code, ark.submits.Load())
	}
}
