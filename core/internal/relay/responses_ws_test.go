package relay

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestP06QueuedStreamDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := &responseSocket{ctx: ctx, cancel: cancel, lanes: make(map[string]*responseLane), gate: make(chan struct{}), toClient: make(chan socketPacket, 1), maxStreams: 2}
		defer func() { cancel(); s.wg.Wait() }()
		if !s.enqueue("wait", []byte("{}")) {
			t.Fatal("queue unavailable")
		}
		time.Sleep(responseWSQueueWait + time.Second)
		synctest.Wait()
		select {
		case packet := <-s.toClient:
			packet.result <- nil
			if !strings.Contains(string(packet.payload), "stream_queue_expired") {
				t.Fatal("wrong rejection")
			}
		default:
			t.Fatal("expired turn still waits for another handshake")
		}
	})
}
