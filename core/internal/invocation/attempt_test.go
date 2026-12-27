package invocation

import (
	"github.com/laiai/laiai-next/core/internal/idgen"
	"sync"
	"testing"
)

func TestE06BoundedQueue(t *testing.T) {
	r := &Recorder{}
	r.attempts.input = make(chan Attempt, 1)
	a := Attempt{OrgID: 1, RequestID: idgen.NewLogID(), Attempt: 1, EventSeq: 1}
	r.RecordAttempt(a)
	a.Terminal = "not in immutable snapshot"
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			for range 128 {
				r.RecordAttempt(a)
			}
		})
	}
	wg.Wait()
	if len(r.attempts.input) != 1 || r.AttemptDrops() != 8192 {
		t.Fatalf("queue=%d drops=%d", len(r.attempts.input), r.AttemptDrops())
	}
	if v := <-r.attempts.input; v.Terminal != "" {
		t.Fatal("producer modified queued event")
	}
	for range 16 {
		wg.Go(func() {
			for range 100 {
				r.RecordAttempt(a)
			}
		})
	}
	r.Close()
	wg.Wait()
	r.Close()
}
