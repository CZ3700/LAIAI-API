package dberr

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// The lifecycle test never runs SQL or opens a network connection.
type slotConnector struct {
	count atomic.Int32
	fail  atomic.Bool
}

func (c *slotConnector) Connect(context.Context) (driver.Conn, error) {
	c.count.Add(1)
	return &slotProbe{parent: c}, nil
}

func (*slotConnector) Driver() driver.Driver { return nil }

type slotProbe struct {
	driver.Conn
	parent *slotConnector
}

func (*slotProbe) Close() error { return nil }
func (p *slotProbe) Ping(ctx context.Context) error {
	if p.parent.fail.Load() {
		return driver.ErrBadConn
	}
	return ctx.Err()
}

func TestCompletionReserveRefresh(t *testing.T) {
	c := &slotConnector{}
	pool := sql.OpenDB(c)
	defer pool.Close()
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(0)
	r := &CompletionReserve{pool: pool}
	defer r.discard()
	if err := r.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := r.conn
	if first == nil || !r.ready.Load() || pool.Stats().InUse != 1 {
		t.Fatal("not ready")
	}
	if err := r.refresh(t.Context()); err != nil || r.conn != first {
		t.Fatal("replaced healthy connection")
	}
	r.opened = time.Now().Add(-6 * time.Minute)
	r.mu.Lock()
	err := r.refresh(t.Context())
	r.mu.Unlock()
	if err != nil || r.conn != first {
		t.Fatal("interrupted a running write")
	}
	if err := r.refresh(t.Context()); err != nil || r.conn == first || c.count.Load() != 2 || pool.Stats().InUse != 1 {
		t.Fatalf("expired slot not recycled: %v", err)
	}
	c.fail.Store(true)
	if err := r.refresh(t.Context()); err == nil || r.conn != nil || r.ready.Load() || pool.Stats().InUse != 0 {
		t.Fatalf("failed connection advertised as ready: %v", err)
	}
	c.fail.Store(false)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := r.refresh(ctx); !errors.Is(err, context.Canceled) || r.ready.Load() {
		t.Fatalf("canceled refresh: %v", err)
	}
	if err := r.refresh(t.Context()); err != nil || !r.ready.Load() || pool.Stats().InUse != 1 {
		t.Fatalf("did not recover: %v", err)
	}
	r.discard()
	if r.conn != nil || r.ready.Load() || pool.Stats().InUse != 0 {
		t.Fatal("reserved slot left behind")
	}
}
