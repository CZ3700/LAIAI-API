package server

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A lock-only transaction can delay a claim past the response lifetime or
// delay a terminal observation past its owner's lease without changing CAS
// fields. Only an acknowledged observation may consume the original hold.
func TestP04ResponseAfterWait(t *testing.T) {
	for _, mode := range []string{"valid", "lease", "locator"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			var posts, gets atomic.Int32
			f := setupBackground(t, true, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.Method + " " + req.URL.Path {
				case "POST /responses":
					posts.Add(1)
					fmt.Fprint(w, backgroundQueued)
				case "GET /responses/resp_a":
					if gets.Add(1) == 1 && mode != "locator" {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
							return
						}
					}
					fmt.Fprint(w, protocolResponseOK)
				default:
					t.Error("unexpected control request")
				}
			})
			f.submit(t, 200)
			f.check(t, "queued", false, true)
			f.execute(t, "UPDATE relay_response_jobs SET next_poll=0")
			var id string
			if err := f.db.Raw("SELECT request_id FROM relay_response_jobs").Row().Scan(&id); err != nil {
				t.Fatal(err)
			}
			done := make(chan int, 1)
			go func() {
				if mode == "locator" {
					select {
					case <-release:
					case <-ctx.Done():
						done <- -1
						return
					}
				}
				n, err := f.a.srv.relay.PollResponsesOnce(ctx, 1)
				if err != nil {
					t.Errorf("recovery: %v", err)
				}
				done <- n
			}()
			field := "lease_until"
			if mode == "locator" {
				field = "expires_at"
			} else {
				select {
				case <-entered:
				case <-done:
					t.Fatal("lookup did not start")
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if mode != "valid" {
				f.execute(t, "UPDATE relay_response_jobs SET "+field+"=floor(extract(epoch FROM clock_timestamp()))::bigint+2")
			}
			q := "SELECT floor((" + field + "-extract(epoch FROM clock_timestamp()))*1000)::bigint FROM relay_response_jobs WHERE request_id=?"
			holdWriterUntil(t, ctx, f.db, q, id, mode != "valid", unblock, done)
			select {
			case n := <-done:
				if n != 1 {
					t.Fatalf("worker selected %d jobs", n)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if posts.Load() != 1 {
				t.Fatalf("unexpected creates %d", posts.Load())
			}
			switch mode {
			case "locator":
				if gets.Load() != 0 {
					t.Fatal("claimed a locator after expiry")
				}
				f.check(t, "queued", false, true)
				if n, err := f.b.srv.relay.PollResponsesOnce(ctx, 1); err != nil || n != 0 {
					t.Fatalf("expiry sweep %d: %v", n, err)
				}
				f.check(t, "uncertain", false, true)
				if gets.Load() != 0 {
					t.Fatal("expired locator reused")
				}
				return
			case "lease":
				f.check(t, "queued", false, true)
				if n, err := f.b.srv.relay.PollResponsesOnce(ctx, 1); err != nil || n != 1 {
					t.Fatalf("replacement poll %d: %v", n, err)
				}
				if gets.Load() != 2 {
					t.Fatalf("retrieval count %d", gets.Load())
				}
			case "valid":
				if gets.Load() != 1 {
					t.Fatal("live observation repeated")
				}
			}
			f.check(t, "completed", true, false)
			if n, err := f.a.srv.relay.PollResponsesOnce(ctx, 1); err != nil || n != 0 || posts.Load() != 1 {
				t.Fatal("settled operation repeated")
			}
		})
	}
}
