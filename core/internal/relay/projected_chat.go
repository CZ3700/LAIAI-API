package relay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

func chatHasOnlyFields(m map[string]any, names ...string) bool {
	for key := range m {
		if !slices.Contains(names, key) {
			return false
		}
	}
	return m != nil
}

func chatSampleInRange(value any, max float64) bool {
	var v float64
	switch n := value.(type) {
	case int:
		v = float64(n)
	case float64:
		v = n
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return false
		}
		v = f
	default:
		return false
	}
	return v >= 0 && v <= max
}

// The reader owns the backing buffer until the single downstream writer
// acknowledges this record. Even whitespace consumes the line budget.
type chatLineDecoder struct {
	br *bufio.Reader
	eventBuffer
}

func (d *chatLineDecoder) next() (protocolEvent, error) {
	d.release()
	d.raw = d.raw[:0]
	for {
		line, err := d.br.ReadSlice('\n')
		if len(d.raw)+len(line) > forward.MaxAdapterMetadata+2 {
			return protocolEvent{}, errEventTooLarge
		}
		if e := d.append(line); e != nil {
			return protocolEvent{}, e
		}
		switch err {
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			if len(d.raw) == 0 {
				return protocolEvent{}, io.EOF
			}
		case nil:
		default:
			return protocolEvent{}, errStreamReadFail
		}
		data := trimLineCRLF(d.raw)
		if len(data) > forward.MaxAdapterMetadata {
			return protocolEvent{}, errEventTooLarge
		}
		return protocolEvent{data: bytes.Trim(data, " \t\r"), kind: eventMetadata}, nil
	}
}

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
	sseHeaders(c)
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
