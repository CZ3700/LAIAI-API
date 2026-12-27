package task

import (
	"context"
	"sync"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// One claim batch only. Do not cache metadata across scans or share the
// credential selection, route check, dispatch permit or HTTP operation.
type pollReads struct {
	mu       sync.Mutex
	inFlight map[pollScope]*pollRead
}

type pollScope struct {
	org, key, channel, credential uint64
	provider, model, upstream     string
}

type pollRead struct {
	done    chan struct{}
	channel *relay.Channel
}

func (b *pollReads) channel(ctx context.Context, t *Task, load func() (*relay.Channel, error)) (*relay.Channel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	read := func() (*relay.Channel, error) {
		ch, err := load()
		if cause := ctx.Err(); cause != nil {
			return nil, cause
		}
		return ch, err
	}
	if b == nil || t.WorkflowVersion != 2 || t.Stage != 1 || t.ChannelConfigID != 0 || t.OrgID == 0 || t.APIKeyID == 0 || t.ChannelID == 0 {
		return read()
	}
	key := pollScope{
		org: t.OrgID, key: t.APIKeyID, channel: t.ChannelID, credential: t.CredentialID,
		provider: t.Provider, model: t.Model, upstream: t.UpstreamModel,
	}
	b.mu.Lock()
	if entry := b.inFlight[key]; entry != nil {
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-entry.done:
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.channel == nil {
			// The first task may have lost its lease. Retry the database
			// read in this task's own context, before any remote call.
			return read()
		}
		ch := *entry.channel
		return &ch, nil
	}
	if b.inFlight == nil {
		b.inFlight = make(map[pollScope]*pollRead)
	}
	entry := &pollRead{done: make(chan struct{})}
	b.inFlight[key] = entry
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.inFlight, key)
		close(entry.done)
		b.mu.Unlock()
	}()
	ch, err := read()
	if err == nil && ch != nil {
		// Compiled channel rules are immutable. Keep the leader's own
		// mutable struct separate from the snapshot copied by waiters.
		snapshot := *ch
		entry.channel = &snapshot
	}
	return ch, err
}
