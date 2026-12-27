package invocation

import (
	"sync"
	"testing"
)

func TestE06AggregateLoss(t *testing.T) {
	db := setup(t)
	if err := db.Exec("ALTER TABLE logs RENAME TO missing_logs").Error; err != nil {
		t.Fatal(err)
	}
	rec := NewRecorder(db, testLog())
	for i := range batchSize + 3 {
		rec.Record(&Invocation{RequestID: reqID(i), OrgID: 1})
	}
	rec.Close()
	if got := rec.Dropped(); got != batchSize+3 {
		t.Fatalf("lost aggregate rows = %d", got)
	}
	rec.Record(nil)
	rec.Record(&Invocation{OrgID: 1})
	if got := rec.Dropped(); got != batchSize+4 {
		t.Fatalf("post-close aggregate loss = %d", got)
	}
}

func TestE06AggregateCloseRace(t *testing.T) {
	db := setup(t)
	rec := NewRecorder(db, testLog())
	const workers, each = 12, 80
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Go(func() {
			<-start
			for j := range each {
				rec.Record(&Invocation{RequestID: reqID(i*each + j), OrgID: 1})
			}
		})
	}
	close(start)
	rec.Close()
	wg.Wait()
	var n int64
	if err := db.Model(&Invocation{}).Count(&n).Error; err != nil || n+rec.Dropped() != workers*each {
		t.Fatalf("stored=%d dropped=%d err=%v", n, rec.Dropped(), err)
	}
}
