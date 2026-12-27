package relay

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"unicode/utf8"
)

// A frame occupies the same bounded large-event pool as SSE. The consumer
// acknowledges the last frame before next can reuse any payload memory.
type awsFrameReader struct {
	src   io.Reader
	buf   []byte
	large bool
}

func (r *awsFrameReader) release() {
	if r.large {
		r.large = false
		largeEventsInUse.Add(-1)
		r.buf = nil
	}
}

func (r *awsFrameReader) next() (protocolEvent, error) {
	r.release()
	var empty protocolEvent
	var pre [12]byte
	if _, err := io.ReadFull(r.src, pre[:]); err != nil {
		return empty, err
	}
	be := binary.BigEndian
	if crc32.ChecksumIEEE(pre[:8]) != be.Uint32(pre[8:]) {
		return empty, errInvalidOutput
	}
	length, headers := be.Uint32(pre[:4]), be.Uint32(pre[4:8])
	if length < 16 || headers > length-16 || headers > 128<<10 {
		return empty, errInvalidOutput
	}
	if length > sseMaxEventBytes {
		return empty, errEventTooLarge
	}
	if length > ordinaryEventBytes {
		if largeEventsInUse.Add(1) > maxLargeEvents {
			largeEventsInUse.Add(-1)
			return empty, errEventCapacity
		}
		r.large = true
	}
	n := int(length) - 12
	if cap(r.buf) < n {
		r.buf = make([]byte, n)
	}
	body := r.buf[:n]
	if _, err := io.ReadFull(r.src, body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return empty, err
	}
	crc := crc32.Update(crc32.ChecksumIEEE(pre[:]), crc32.IEEETable, body[:n-4])
	if crc != be.Uint32(body[n-4:]) {
		return empty, errInvalidOutput
	}
	event, kind, ok := awsStreamHeaders(body[:headers])
	if !ok {
		return empty, errInvalidOutput
	}
	if kind == "exception" || kind == "error" {
		return empty, fmt.Errorf("%w: bedrock stream %s", errUpstreamReported, kind)
	}
	if kind != "event" || event == "" || int(headers) == n-4 {
		return empty, errInvalidOutput
	}
	return protocolEvent{kind: eventMetadata, name: []byte(event), data: body[headers : n-4]}, nil
}

// Decode the standard event-stream header types. Unrelated typed metadata
// must not hide a later :message-type exception or skip checksum validation.
func awsStreamHeaders(in []byte) (string, string, bool) {
	var event, kind string
	for len(in) > 0 {
		size := int(in[0])
		if size == 0 || len(in) < size+2 || !utf8.Valid(in[1:size+1]) {
			return "", "", false
		}
		name, typ := string(in[1:1+size]), in[size+1]
		in = in[size+2:]
		var n int
		switch typ {
		case 0, 1:
		case 2:
			n = 1
		case 3:
			n = 2
		case 4:
			n = 4
		case 5, 8:
			n = 8
		case 9:
			n = 16
		case 6, 7:
			if len(in) < 2 {
				return "", "", false
			}
			n = int(binary.BigEndian.Uint16(in[:2]))
			in = in[2:]
		default:
			return "", "", false
		}
		if n > len(in) {
			return "", "", false
		}
		if name == ":event-type" || name == ":message-type" {
			if typ != 7 || n == 0 || !utf8.Valid(in[:n]) {
				return "", "", false
			}
			field := &event
			if name == ":message-type" {
				field = &kind
			}
			if *field != "" {
				return "", "", false
			}
			*field = string(in[:n])
		}
		in = in[n:]
	}
	return event, kind, true
}

// Kept for callers that only need verified AWS frames, without the HTTP
// watchdog. A clean EOF at a frame boundary is not a protocol terminal.
func decodeAWSEventStream(ctx context.Context, body io.Reader, onEvent func(string, []byte)) error {
	frames := awsFrameReader{src: body}
	defer frames.release()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		event, err := frames.next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		onEvent(string(event.name), event.data)
	}
}
