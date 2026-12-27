package relay

import (
	"errors"
	"io"

	"github.com/gin-gonic/gin"
)

func chatIntegerInRange(v any, low, high int) (int, bool) {
	n, ok := toInt(v)
	if f, isFloat := v.(float64); isFloat && float64(n) != f {
		return 0, false
	}
	return n, ok && n >= low && n <= high
}

type projectedChatChunk struct {
	done        bool
	textBytes   int
	data, usage []byte
}

func projectedChatEvent(data []byte) protocolEvent {
	ev := protocolEvent{data: data}
	ev.raw = append(ev.canonical(), '\n', '\n')
	return ev
}

// A converted Chat stream must still pass the common client-side terminal
// and delivery checks. A late usage observation may use a copy of state but
// cannot write client data or advance a partially delivered response.
func pipeProjectedChat(c *gin.Context, body io.Reader, d protocolFrameReader, suppressUsage bool, project func(*protocolEvent, bool) (projectedChatChunk, error)) (usage, int, error) {
	p := chatProgress{expected: 1}
	ctx := c.Request.Context()
	cfg := streamRuntimeFrom(ctx)
	if cfg.grace > 0 {
		cfg.tailUsage = func(ev *protocolEvent) {
			if !p.modelOutput || p.finished || len(ev.data) == 0 || len(ev.data) > ordinaryEventBytes {
				return
			}
			item, err := project(ev, true)
			if err == nil && item.done {
				_ = p.readUsage(item.usage)
			}
		}
		ctx = withStreamRuntime(ctx, cfg)
	}
	textBytes := 0
	err := pumpFrames(ctx, body, c.Writer, d, func(ev *protocolEvent) error {
		if len(ev.data) == 0 && len(ev.name) == 0 {
			return nil
		}
		item, err := project(ev, false)
		if err != nil || len(item.data) == 0 {
			return err
		}
		*ev = projectedChatEvent(item.data)
		if err := p.consume(c, ev); err != nil {
			return err
		}
		textBytes += item.textBytes
		if !item.done {
			return nil
		}
		if suppressUsage {
			if err := p.readUsage(item.usage); err != nil {
				return err
			}
		}
		done := projectedChatEvent(sseDoneMarkerBytes)
		err = p.consume(c, &done)
		if errors.Is(err, errTerminalRead) {
			ev.kind = eventCompleted
		}
		return err
	})
	if err == nil && !p.finished {
		err = errMissingTerminal
	}
	p.u.metadataOnly = !p.modelOutput && !p.u.completed
	return p.u, textBytes, endStream(c, err)
}
