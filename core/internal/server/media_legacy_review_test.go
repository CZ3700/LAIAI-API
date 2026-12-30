package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestLegacyReviewRemoteRace(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v1-v%d", version), func(t *testing.T) {
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) { io.WriteString(w, `{"id":"one-account-one-id"}`) })
			oldKey, _ := seedUserWithCredit(t, r.app, "old@example.com", "100")
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()
			reached := sync.OnceFunc(func() { close(entered); <-release })
			if err := r.db.Callback().Update().Before("gorm:update").Register("review_legacy_binding", func(tx *gorm.DB) {
				if updates, ok := tx.Statement.Dest.(map[string]any); ok && tx.Statement.Table == "tasks" && updates["upstream_task_id"] == "one-account-one-id" {
					reached()
				}
			}); err != nil {
				t.Fatal(err)
			}
			first, second := make(chan int, 1), make(chan int, 1)
			go func() { w, _ := mediaReq(r.app, "POST", mediaPath, oldKey, mediaBody, nil); first <- w.Code }()
			select {
			case <-entered:
			case code := <-first:
				t.Fatalf("legacy bind hook did not run, status=%d", code)
			case <-time.After(5 * time.Second):
				t.Fatal("legacy bind hook timeout")
			}
			go func() {
				w, _ := mediaReq(r.other, "POST", mediaPath, r.key, strings.Replace(mediaBody, "sunset", "other-org", 1), nil)
				second <- w.Code
			}()
			var secondStatus int
			select {
			case secondStatus = <-second:
				resume()
			case <-time.After(2 * time.Second):
				resume()
				secondStatus = <-second
			}
			firstStatus := <-first
			var owners int
			if err := r.db.Raw("SELECT count(DISTINCT org_id) FROM tasks WHERE upstream_task_id='one-account-one-id'").Scan(&owners).Error; err != nil {
				t.Fatal(err)
			}
			if owners != 1 || !((firstStatus == 202 && secondStatus == 409) || (firstStatus == 409 && secondStatus == 202)) {
				t.Errorf("interleaved legacy bind and v%d creation accepted statuses=%d,%d distinct owners=%d", version, firstStatus, secondStatus, owners)
			}
		})
	}
}
func TestLegacyReviewDifferentRequests(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) { io.WriteString(w, `{"id":"unmarked-duplicate"}`) })
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			first, orig := createMedia(r, "", mediaBody)
			if first.Code != 202 {
				t.Fatalf("initial status %d", first.Code)
			}
			next, dup := mediaReq(r.other, "POST", mediaPath, r.key, strings.Replace(mediaBody, "sunset", "other-content", 1), nil)
			if next.Code != 409 {
				t.Errorf("different requests with no vendor duplicate marker status=%d platform id reused=%v", next.Code, dup["id"] == orig["id"])
			}
		})
	}
}
