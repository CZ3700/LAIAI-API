package relay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"unicode/utf8"
)

const (
	sseMaxEventBytes   = 2 << 20
	ordinaryEventBytes = 256 << 10
	maxLargeEvents     = 32
)

var (
	errEventTooLarge = errors.New("relay: SSE frame limit exceeded")
	errEventCapacity = errors.New("relay: SSE large event pool full")
	errFirstProgress = errors.New("relay: no upstream progress before first-frame deadline")
	errTerminalRead  = errors.New("relay: terminal received")
	largeEventsInUse atomic.Int64
)

type eventKind uint8

const (
	eventKeepAlive eventKind = iota
	eventMetadata
	eventDelta
	eventTool
	eventUsage
	eventCompleted
	eventIncomplete
	eventFailed
)

func (k eventKind) hasContent() bool { return k == eventDelta || k == eventTool }

func (k eventKind) progresses() bool {
	return k.hasContent() || k == eventCompleted || k == eventIncomplete
}

type protocolEvent struct {
	raw, data, name []byte
	kind            eventKind
	multiline       bool
	legacy          bool
	implicitEnd     bool
	// Telemetry is independent of the progress/terminal classification.
	// A terminal may carry output, and some parsers hold it until EOF.
	content, held bool
}

// next returns one complete event. Acknowledgement from the single writer is
// required before the next read, so even a slow client holds at most one
// frame. Delimiters are not part of the line size. A large frame takes an
// exclusive global slot before growing beyond the normal per-stream bound.
type eventDecoder struct {
	br *bufio.Reader
	eventBuffer
}

// Pending terminal/tool frames use the same per-stream cap and global
// large-buffer budget as incoming events.
type eventBuffer struct {
	raw, joined []byte
	large       bool
}

func (d *eventBuffer) release() {
	if d.large {
		d.raw, d.joined = nil, nil
		d.large = false
		largeEventsInUse.Add(-1)
	}
}
func (d *eventBuffer) append(part []byte) error {
	n := len(d.raw) + len(part)
	if n > sseMaxEventBytes+4 {
		return errEventTooLarge
	}
	if n > ordinaryEventBytes && !d.large {
		if largeEventsInUse.Add(1) > maxLargeEvents {
			largeEventsInUse.Add(-1)
			return errEventCapacity
		}
		d.large = true
	}
	if cap(d.raw) < n {
		b := make([]byte, len(d.raw), min(sseMaxEventBytes+4, max(n, 2*cap(d.raw), 256)))
		copy(b, d.raw)
		d.raw = b
	}
	d.raw = append(d.raw, part...)
	return nil
}

func (d *eventDecoder) next() (protocolEvent, error) {
	d.release()
	d.raw, d.joined = d.raw[:0], d.joined[:0]
	var ev protocolEvent
	var lineStart int
	for {
		part, err := d.br.ReadSlice('\n')
		if len(d.raw)-lineStart+len(part) > sseMaxLineBytes+2 {
			return protocolEvent{}, errEventTooLarge
		}
		if e := d.append(part); e != nil {
			return protocolEvent{}, e
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return protocolEvent{}, errStreamReadFail
			}
			if len(d.raw) == 0 {
				return protocolEvent{}, io.EOF
			}
			// A small number of legacy Chat servers separate complete JSON
			// records with LF only. Accept only a complete, explicitly ended
			// sequence. Never dispatch a truncated final JSON fragment.
			if ev.multiline && validLegacyRecords(d.raw) {
				ev.raw, ev.legacy = d.raw, true
				return ev, nil
			}
			// Some providers omit the last blank line. A fully delimited
			// and valid final record is still passed through the protocol
			// terminal check. EOF alone never completes a stream.
			if lineStart == len(d.raw) && len(trimLineCRLF(d.raw)) <= sseMaxEventBytes && utf8.Valid(d.raw) {
				if ev.multiline {
					ev.data = d.joined
				}
				if json.Valid(ev.data) || bytes.Equal(ev.data, sseDoneMarkerBytes) {
					ev.raw = append(d.raw, '\n')
					ev.implicitEnd = true
					return ev, nil
				}
			}
			return protocolEvent{}, errMissingTerminal
		}
		line := trimLineCRLF(d.raw[lineStart:])
		if len(line) > sseMaxLineBytes {
			return protocolEvent{}, errEventTooLarge
		}
		if len(line) == 0 {
			if lineStart > 0 && len(trimLineCRLF(d.raw[:lineStart])) > sseMaxEventBytes {
				return protocolEvent{}, errEventTooLarge
			}
			ev.raw = d.raw
			if ev.multiline {
				ev.data = d.joined
			}
			if !utf8.Valid(d.raw) {
				return protocolEvent{}, errInvalidOutput
			}
			return ev, nil
		}
		lineStart = len(d.raw)
		if line[0] == ':' {
			continue
		}
		key, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(key) {
		case "event":
			ev.name = value
		case "data":
			if ev.data == nil {
				ev.data = value
			} else {
				if !ev.multiline {
					d.joined = append(d.joined, ev.data...)
				}
				ev.multiline = true
				d.joined = append(d.joined, '\n')
				d.joined = append(d.joined, value...)
			}
			ev.kind = eventMetadata
		}
	}
}

func validLegacyRecords(raw []byte) bool {
	seen, end := false, false
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		data, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok || end {
			return false
		}
		data = bytes.TrimSpace(data)
		if bytes.Equal(data, sseDoneMarkerBytes) {
			end = true
			continue
		}
		if !json.Valid(data) || !utf8.Valid(data) {
			return false
		}
		seen = true
	}
	return seen && end
}

func (e *protocolEvent) canonical() []byte {
	if len(e.data) == 0 {
		return nil
	}
	data := e.data
	if e.multiline {
		var buf bytes.Buffer
		if json.Compact(&buf, data) != nil {
			return nil
		}
		data = buf.Bytes()
	}
	if !e.multiline && bytes.HasPrefix(e.raw, sseDataPrefixBytes) && len(e.raw) >= len(sseDataPrefixBytes)+len(data) && bytes.Equal(e.raw[len(sseDataPrefixBytes):len(sseDataPrefixBytes)+len(data)], data) {
		return e.raw[:len(sseDataPrefixBytes)+len(data)]
	}
	out := make([]byte, 0, len(sseDataPrefixBytes)+len(data))
	out = append(out, sseDataPrefixBytes...)
	return append(out, data...)
}
