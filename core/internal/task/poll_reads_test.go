package task

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestM03ConcurrentChannelReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var batch pollReads
		task := Task{OrgID: 1, APIKeyID: 2, ChannelID: 3, Provider: "fixture", CredentialID: 4, Model: "public", UpstreamModel: "actual", Stage: 1, WorkflowVersion: 2}
		gate := make(chan struct{})
		var calls atomic.Int32
		read := func() (*relay.Channel, error) {
			if calls.Add(1) == 1 {
				<-gate
			}
			return &relay.Channel{ID: 3, Provider: "fixture", BaseURL: "present"}, nil
		}
		const group = 8
		results := make(chan *relay.Channel, group)
		for i := range group {
			go func() {
				ch, err := batch.channel(t.Context(), &task, read)
				if err != nil {
					t.Error(err)
				}
				results <- ch
			}()
			if i == 0 {
				synctest.Wait()
			}
		}
		synctest.Wait()
		if calls.Load() != 1 || len(results) != 0 {
			t.Errorf("overlapping read count=%d returned=%d", calls.Load(), len(results))
		}
		other := task
		for i, alter := range []func(*Task){
			func(v *Task) { v.OrgID++ }, func(v *Task) { v.APIKeyID++ }, func(v *Task) { v.ChannelID++ },
			func(v *Task) { v.CredentialID++ }, func(v *Task) { v.Provider = "different" }, func(v *Task) { v.Model = "different" },
			func(v *Task) { v.UpstreamModel = "different" }, func(v *Task) { v.ChannelConfigID = 1 },
			func(v *Task) { v.WorkflowVersion = 1 }, func(v *Task) { v.Stage = 2 },
		} {
			other = task
			alter(&other)
			var own atomic.Bool
			go func(row Task) {
				_, _ = batch.channel(t.Context(), &row, func() (*relay.Channel, error) { own.Store(true); return &relay.Channel{ID: row.ChannelID}, nil })
			}(other)
			synctest.Wait()
			if !own.Load() {
				t.Errorf("shared channel across scope %d", i)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled := make(chan error, 1)
		go func() { _, err := batch.channel(ctx, &task, read); canceled <- err }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-canceled:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("wait error %v", err)
			}
		default:
			t.Error("canceled waiter blocked")
		}
		close(gate)
		synctest.Wait()
		for range group {
			ch := <-results
			if ch == nil || ch.BaseURL != "present" {
				t.Fatal("shared mutable channel")
			}
			ch.BaseURL = "changed"
		}
		_, err := batch.channel(t.Context(), &task, read)
		if err != nil || calls.Load() != 2 {
			t.Errorf("completed read was cached: calls=%d err=%v", calls.Load(), err)
		}
	})
}

func TestM03CanceledChannelReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var batch pollReads
		task := &Task{WorkflowVersion: 2, Stage: 1, OrgID: 1, APIKeyID: 2, ChannelID: 3, Model: "a", Provider: "mock"}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var first, second error
		var fresh *relay.Channel
		go func() {
			_, first = batch.channel(ctx, task, func() (*relay.Channel, error) { <-ctx.Done(); return nil, ctx.Err() })
		}()
		synctest.Wait()
		go func() {
			fresh, second = batch.channel(t.Context(), task, func() (*relay.Channel, error) { return &relay.Channel{ID: 3, BaseURL: "new"}, nil })
		}()
		synctest.Wait()
		if fresh != nil {
			t.Error("second request did not wait")
		}
		cancel()
		synctest.Wait()
		if !errors.Is(first, context.Canceled) || second != nil || fresh == nil || fresh.BaseURL != "new" {
			t.Errorf("failed read propagated: %v %v", first, second)
		}
	})
}

func TestM03ChannelLoadReturnsAfterCancellation(t *testing.T) {
	var batch pollReads
	row := &Task{WorkflowVersion: 2, Stage: 1, OrgID: 1, APIKeyID: 2, ChannelID: 3}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch, err := batch.channel(ctx, row, func() (*relay.Channel, error) {
		cancel()
		return &relay.Channel{ID: row.ChannelID}, nil
	})
	if ch != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("channel retained=%v error=%v", ch != nil, err)
	}
}
