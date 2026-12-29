package adapterhost

import (
	"context"
	"os"
	"time"
)

// One watcher per worker. The session lock permits exactly one outstanding
// frame. A buffered start lets the host write without a scheduler handoff.
type frameWatch struct {
	start    chan frameWindow
	finished chan struct{}
	result   chan error
}

type frameWindow struct {
	ctx      context.Context
	deadline time.Time
}

func newFrameWatch(process *os.Process) *frameWatch {
	w := &frameWatch{make(chan frameWindow, 1), make(chan struct{}, 1), make(chan error)}
	go func() {
		defer close(w.result)
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		for frame := range w.start {
			w.result <- w.wait(process, timer, frame)
		}
	}()
	return w
}

func (w *frameWatch) close() {
	close(w.start)
	<-w.result
}

func (w *frameWatch) wait(process *os.Process, timer *time.Timer, frame frameWindow) error {
	cancelled := frame.ctx.Done()
	for {
		timer.Reset(min(2*time.Millisecond, time.Until(frame.deadline)))
		var err error
		select {
		case <-w.finished:
			return nil
		case <-cancelled:
			err = frame.ctx.Err()
		case <-timer.C:
			if !time.Now().Before(frame.deadline) {
				err = ErrTimeout
			} else if !withinMemoryLimit(process.Pid) {
				err = ErrUnavailable
			} else {
				continue
			}
		}
		select {
		case <-w.finished:
			if err == ErrTimeout {
				return nil // the caller checks the exact completion timestamp
			}
			return err
		default:
			// Unblock either half of the pipe. Always consume the matching
			// finish signal before returning this frame's verdict.
			_ = process.Kill()
			<-w.finished
			return err
		}
	}
}
