package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Keep one request blocked while the other slot is returned. The third
// task must have no lease until then, and must not wait for the first.
func TestM03RefillWhileBusy(t *testing.T) {
	testM03Refill(t, false)
}

func TestM03RefillStopOnDrain(t *testing.T) {
	testM03Refill(t, true)
}

func TestM03SkipLockedPage(t *testing.T) {
	var polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			io.WriteString(w, `{"id":"locked-job"}`)
			return
		}
		polls.Add(1)
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 10)
	id := submitVideoTask(t, r.app, r.key)
	before := readRun(t, r.db, id)
	lock := r.db.Begin()
	if lock.Error != nil {
		t.Fatal(lock.Error)
	}
	defer lock.Rollback()
	var got string
	if err := lock.Raw("SELECT task_id FROM tasks WHERE task_id=? FOR UPDATE", id).Scan(&got).Error; err != nil || got != id {
		t.Fatalf("lock task: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	worker := r.other.srv.taskService
	if n := worker.PollOnce(ctx); n != 0 || ctx.Err() != nil || polls.Load() != 0 {
		t.Fatalf("locked page: claims=%d polls=%d err=%v", n, polls.Load(), ctx.Err())
	}
	if err := lock.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if after := readRun(t, r.db, id); after != before {
		t.Fatalf("locked row changed: %+v", after)
	}
	if n := worker.PollOnce(t.Context()); n != 1 || polls.Load() != 1 || readRun(t, r.db, id).PollCount != 1 {
		t.Fatalf("unlocked page: claims=%d polls=%d", n, polls.Load())
	}
}

// A row lock held only on the run must not stall a free sibling in the
// same claim. The unlocked sibling should never need to be dispatched twice.
func TestM03LockedSibling(t *testing.T) {
	for _, tc := range []struct {
		name, query string
	}{
		{"task", "SELECT task_id FROM tasks WHERE task_id=? FOR UPDATE"},
		{"run", "SELECT task_id FROM task_runs WHERE task_id=? FOR UPDATE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var creates, first, second atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodPost {
					fmt.Fprintf(w, `{"id":"sibling-%d"}`, creates.Add(1))
					return
				}
				switch path.Base(req.URL.Path) {
				case "sibling-1":
					first.Add(1)
				case "sibling-2":
					second.Add(1)
				default:
					t.Error("unexpected sibling")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Retry-After", "60")
				io.WriteString(w, `{"status":"running"}`)
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 10)
			blocked := submitVideoTask(t, r.app, r.key)
			free := submitVideoTask(t, r.app, r.key)
			mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()")
			before := readRun(t, r.db, blocked)
			tx := r.db.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			var got string
			if err := tx.Raw(tc.query, blocked).Scan(&got).Error; err != nil || got != blocked {
				t.Fatalf("lock %s: %v", tc.name, err)
			}
			worker := r.other.srv.taskService
			worker.PollConcurrency = 2
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if n := worker.PollOnce(ctx); n != 1 || ctx.Err() != nil || first.Load() != 0 || second.Load() != 1 {
				t.Fatalf("sibling held: claims=%d polls=%d/%d err=%v", n, first.Load(), second.Load(), ctx.Err())
			}
			if err := tx.Commit().Error; err != nil {
				t.Fatal(err)
			}
			advanced := readRun(t, r.db, free)
			if readRun(t, r.db, blocked) != before || advanced.PollCount != 1 || advanced.LeaseOwner != "" {
				t.Fatal("locked run changed or free sibling failed to advance")
			}
			if n := worker.PollOnce(t.Context()); n != 1 || first.Load() != 1 || second.Load() != 1 {
				t.Fatalf("sibling released: claims=%d polls=%d/%d", n, first.Load(), second.Load())
			}
			if readRun(t, r.db, blocked).PollCount != 1 || readRun(t, r.db, free) != advanced {
				t.Fatal("unlocked sibling not advanced exactly once")
			}
		})
	}
}

// The first claim can be smaller than the candidate list. A later
// refill must query precisely the remaining IDs, even for a partial batch.
func TestM03BatchTail(t *testing.T) {
	const total = 9
	var created atomic.Int32
	var mu sync.Mutex
	hits := make(map[string]int)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"batch-%d"}`, created.Add(1))
			return
		}
		mu.Lock()
		hits[path.Base(req.URL.Path)]++
		mu.Unlock()
		w.Header().Set("Retry-After", "60")
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 20)
	ids := make([]string, total)
	for i := range ids {
		ids[i] = submitVideoTask(t, r.app, r.key)
	}
	// Never claim the last two. Lock one of the seven due rows while the
	// worker refills its five slots and processes the six available tasks.
	mediaSQL(t, r.db, `UPDATE task_runs SET next_due=clock_timestamp()+
		CASE WHEN task_id IN ? THEN interval '1 hour' ELSE interval '0' END`, ids[7:])
	held := readRun(t, r.db, ids[0])
	later := []runState{readRun(t, r.db, ids[7]), readRun(t, r.db, ids[8])}
	tx := r.db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	var locked string
	if err := tx.Raw("SELECT task_id FROM task_runs WHERE task_id=? FOR UPDATE", ids[0]).Row().Scan(&locked); err != nil || locked != ids[0] {
		t.Fatalf("lock due row: %v", err)
	}
	worker := r.other.srv.taskService
	worker.PollConcurrency = 5
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if n := worker.PollOnce(ctx); n != 6 || ctx.Err() != nil {
		t.Fatalf("first scan: claimed %d, error %v", n, ctx.Err())
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if readRun(t, r.db, ids[0]) != held || worker.PollOnce(ctx) != 1 || ctx.Err() != nil {
		t.Fatal("released task was not deferred to the next scan")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 7 || created.Load() != total {
		t.Fatalf("distinct upstream queries=%d creates=%d", len(hits), created.Load())
	}
	for i, id := range ids[:7] {
		run := readRun(t, r.db, id)
		if hits[fmt.Sprintf("batch-%d", i+1)] != 1 || run.PollCount != 1 || run.LeaseOwner != "" {
			t.Fatalf("task %d did not advance exactly once", i+1)
		}
	}
	for i, id := range ids[7:] {
		if readRun(t, r.db, id) != later[i] {
			t.Fatalf("future task %d changed", i+1)
		}
	}
}

func TestM03TenantTurnsAndReschedule(t *testing.T) {
	var creates atomic.Int32
	var mu sync.Mutex
	var polls []string
	var delayed string
	var r *mediaRig
	ready := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"job-%d"}`, creates.Add(1))
			return
		}
		job := path.Base(req.URL.Path)
		mu.Lock()
		polls = append(polls, job)
		mu.Unlock()
		if job == "job-1" {
			<-ready
			// A concurrent Retry-After lands while the first slot is occupied.
			if err := r.db.Exec("UPDATE task_runs SET next_due=clock_timestamp()+interval '1 minute' WHERE task_id=?", delayed).Error; err != nil {
				t.Error(err)
			}
		}
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	r = newMediaRig(t, up.URL, 10)
	key2, org2 := seedUserWithCredit(t, r.app, "poll-other@example.com", "5000")
	r.policy["org_ids"] = []uint64{r.org, uint64(org2)}
	r.configure(t)
	for i, key := range []string{r.key, r.key, key2, r.key} {
		delayed = submitVideoTask(t, r.app, key)
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()-?*interval '1 minute' WHERE task_id=?", 4-i, delayed)
	}
	before := readRun(t, r.db, delayed)
	close(ready)
	worker := r.other.srv.taskService
	worker.PollConcurrency = 1
	n := worker.PollOnce(t.Context())
	mu.Lock()
	defer mu.Unlock()
	if n != 3 || !slices.Equal(polls, []string{"job-1", "job-3", "job-2"}) {
		t.Errorf("want one turn per tenant first and no delayed poll, claimed=%d got=%v", n, polls)
	}
	if after := readRun(t, r.db, delayed); after != before {
		t.Errorf("rescheduled job acquired a lease: before=%+v after=%+v", before, after)
	}
}

func testM03Refill(t *testing.T, drain bool) {
	var creates, polls atomic.Int32
	entered := make(chan struct{}, 3)
	release, fast := make(chan struct{}), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"job-%d"}`, creates.Add(1))
			return
		}
		n := polls.Add(1)
		entered <- struct{}{}
		if n == 2 {
			select {
			case <-fast:
			case <-release:
			}
		} else {
			<-release
		}
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 10)
	for range 3 {
		submitVideoTask(t, r.app, r.key)
	}
	mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()")
	s := r.other.srv.taskService
	s.PollConcurrency = 2
	done := make(chan int, 1)
	go func() { done <- s.PollOnce(t.Context()) }()
	want := 3
	if drain {
		want = 2
	}
	defer func() {
		close(release)
		select {
		case n := <-done:
			if n != want || int(polls.Load()) != want {
				t.Errorf("claimed=%d polls=%d want=%d", n, polls.Load(), want)
			}
		case <-time.After(5 * time.Second):
			t.Error("poller did not join its workers")
		}
	}()
	for n := 1; n <= want; n++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatalf("poll %d stalled behind an occupied slot", n)
		}
		if n == 1 {
			continue
		}
		var occupied int64
		if err := r.db.Table("task_runs").Where("lease_owner<>'' AND lease_until IS NOT NULL").Count(&occupied).Error; err != nil || occupied != 2 {
			t.Fatalf("after poll %d: occupied=%d err=%v", n, occupied, err)
		}
		if n == 2 {
			if drain {
				s.BeginDrain()
			}
			close(fast)
		}
	}
}
