package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Base64 is not necessarily aligned with SSE frames. Keep at most three
// characters between events. Independent padded chunks are valid too.
type audioEvents struct {
	carry    string
	decoded  int
	terminal bool
}

func (a *audioEvents) decode(payload []byte) ([]byte, error) {
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 {
		return nil, nil
	}
	if bytes.Equal(payload, sseDoneMarkerBytes) {
		a.terminal = true
		return nil, nil
	}
	var event struct {
		Type  string          `json:"type"`
		Code  int             `json:"code"`
		Data  string          `json:"data"`
		Delta string          `json:"delta"`
		Audio string          `json:"audio"`
		Error json.RawMessage `json:"error"`
	}
	if payload[0] != '{' || json.Unmarshal(payload, &event) != nil {
		return nil, errInvalidOutput
	}
	if event.Code != 0 && event.Code != 20000000 || presentJSON(event.Error) || event.Type == "error" || strings.HasSuffix(event.Type, ".failed") {
		return nil, errUpstreamReported
	}
	a.terminal = event.Code == 20000000 || event.Type == "speech.audio.done" || event.Type == "audio.done"
	encoded := a.carry + strings.Join(strings.Fields(cmp.Or(event.Data, event.Audio, event.Delta)), "")
	end := len(encoded) / 4 * 4
	a.carry = strings.Clone(encoded[end:])
	if end == 0 {
		return nil, nil
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded[:end])
	if err != nil || len(data) > maxJSONResponseBytes-a.decoded {
		return nil, errInvalidOutput
	}
	a.decoded += len(data)
	return data, nil
}

func (a *audioEvents) complete() error {
	if !a.terminal {
		return errMissingTerminal
	}
	if a.decoded == 0 || a.carry != "" {
		return errInvalidOutput
	}
	return nil
}

func consumeAudioSSE(ctx context.Context, src io.Reader, native bool, emit func([]byte) error) error {
	var events audioEvents
	err := pumpProtocol(ctx, src, nil, func(event *protocolEvent) error {
		if bytes.Equal(event.name, []byte("error")) {
			return errUpstreamReported
		}
		audio, err := events.decode(event.data)
		if err != nil {
			return err
		}
		if len(audio) > 0 {
			event.kind = eventDelta
		}
		if events.terminal {
			if err := events.complete(); err != nil {
				return err
			}
		}
		if native {
			audio = event.raw
		}
		if len(audio) > 0 {
			if err := emit(audio); err != nil {
				return err
			}
		}
		if events.terminal {
			return errTerminalRead
		}
		return nil
	})
	if err != nil {
		return err
	}
	return events.complete()
}

func (r *Relay) speechRuntime(ch *Channel, start time.Time, cancel context.CancelFunc) streamRuntimeCfg {
	elapsed := r.Now().Sub(start)
	first := ch.EffectiveFirstByteTimeout(cmp.Or(r.upstreamFirstByteTimeout, UpstreamFirstByteTimeout))
	total := ch.EffectiveStreamMaxDuration(cmp.Or(r.streamMaxDuration, StreamMaxDuration))
	return streamRuntimeCfg{
		firstProgress:  max(time.Nanosecond, first-elapsed),
		maxDuration:    max(time.Nanosecond, total-elapsed),
		chunkIdle:      ch.EffectiveStreamChunkIdleTimeout(cmp.Or(r.streamChunkIdleTimeout, StreamChunkTimeout)),
		cancelUpstream: cancel,
	}
}

// No synthetic heartbeat, JSON suffix or end marker is legal inside an
// audio byte stream. A declared HTTP trailer reports a late error instead.
const speechTrailer = "X-LAIAI-Audio-Status"

type speechOutput struct {
	c                   *gin.Context
	wire                *wireWriter
	stream              bool
	contentType, format string
	bytes, emitted      int
	pending             []byte
}

func (s *speechOutput) buffered() bool {
	return !s.stream || s.format == "wav" || s.format == "flac" || s.format == "ogg_opus" || s.format == "opus"
}

func (s *speechOutput) push(p []byte) error {
	if len(p) > maxJSONResponseBytes-s.bytes {
		return errEventTooLarge
	}
	s.bytes += len(p)
	if s.buffered() {
		s.pending = append(s.pending, p...)
		return nil
	}
	if s.format == "sse" {
		return s.emit(p)
	}
	// Buffers only a split MP3/AAC frame or a single PCM sample.
	s.pending = append(s.pending, p...)
	if s.format == "pcm" && !s.wire.committed {
		wait, err := checkPCMPrefix(s.pending)
		if wait || err != nil {
			return err
		}
	}
	if s.format == "mp3" && s.wire.committed && len(s.pending) <= 128 && bytes.HasPrefix(s.pending, []byte("TAG")) {
		if len(s.pending) < 128 {
			return nil
		}
		err := s.emit(s.pending)
		s.pending = s.pending[:0]
		return err
	}
	n, err := playableBytes(s.pending, s.format)
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	if err = s.emit(s.pending[:n]); err != nil {
		return err
	}
	s.pending = s.pending[:copy(s.pending, s.pending[n:])]
	return nil
}

func (s *speechOutput) emit(p []byte) error {
	if s.c.Request.Context().Err() != nil {
		return context.Canceled
	}
	if !s.wire.committed {
		s.c.Header("Content-Type", s.contentType)
		if s.stream {
			s.c.Writer.Header().Add("Trailer", speechTrailer)
		}
	}
	if _, err := s.c.Writer.Write(p); err != nil {
		return errors.Join(errClientDelivery, err)
	}
	s.emitted += len(p)
	if s.stream {
		s.c.Writer.Flush()
	}
	if s.wire.writeErr != nil {
		return errors.Join(errClientDelivery, s.wire.writeErr)
	}
	return nil
}

func (s *speechOutput) finish() error {
	if s.bytes == 0 {
		return errInvalidOutput
	}
	if len(s.pending) > 0 {
		if s.wire.committed || !validAudioBytes(s.pending, s.format) {
			return errInvalidOutput
		}
		return s.emit(s.pending)
	}
	if !s.wire.committed {
		return errInvalidOutput
	}
	return nil
}

func (s *speechOutput) readBinary(src io.Reader, cfg streamRuntimeCfg) error {
	start, last := time.Now(), time.Now()
	first := true
	watch := time.AfterFunc(min(progressWindow(cfg, true), cfg.maxDuration), cfg.cancelUpstream)
	defer watch.Stop()
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if s.c.Request.Context().Err() != nil {
			return context.Canceled
		}
		if time.Since(start) >= cfg.maxDuration {
			return errStreamMaxDuration
		}
		if time.Since(last) >= progressWindow(cfg, first) {
			if first {
				return errFirstProgress
			}
			return errStreamStalled
		}
		if n > 0 {
			previous := s.emitted
			if e := s.push(buf[:n]); e != nil {
				return e
			}
			// A partial header or a single byte of an incomplete frame
			// cannot keep the first-progress watchdog alive indefinitely.
			if s.emitted > previous || s.buffered() {
				first, last = false, time.Now()
				watch.Reset(min(cfg.chunkIdle, max(time.Nanosecond, cfg.maxDuration-time.Since(start))))
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errStreamReadFail
		}
	}
}

func audioContentType(ct, format string) (string, bool) {
	expected := audioMIMEType(format)
	if ct == "" {
		return expected, true
	}
	typ, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return "", false
	}
	if typ == "application/octet-stream" {
		return expected, true
	}
	ok := typ == expected || format == "mp3" && typ == "audio/mp3" || format == "wav" && typ == "audio/x-wav" || format == "pcm" && typ == "audio/l16" ||
		(format == "opus" || format == "ogg_opus") && (typ == "audio/opus" || typ == "application/ogg")
	return ct, ok
}

// Raw PCM has no signature. A mislabeled JSON response can even have a
// valid sample length. Look only at a possible envelope before committing.
func checkPCMPrefix(p []byte) (wait bool, err error) {
	prefix := bytes.TrimSpace(p)
	if len(prefix) == 0 || (prefix[0] != '{' && prefix[0] != '[') {
		return false, nil
	}
	var raw json.RawMessage
	err = json.NewDecoder(bytes.NewReader(prefix)).Decode(&raw)
	switch {
	case err == nil:
		return false, errInvalidOutput
	case errors.Is(err, io.ErrUnexpectedEOF):
		if len(p) > 64<<10 {
			return false, errInvalidOutput
		}
		return true, nil
	default:
		return false, nil
	}
}

func validAudioBytes(p []byte, format string) bool {
	switch format {
	case "pcm":
		wait, err := checkPCMPrefix(p)
		return !wait && err == nil && len(p) > 0 && len(p)%2 == 0
	case "sse":
		return len(p) > 0
	case "wav":
		return len(p) > 44 && bytes.HasPrefix(p, []byte("RIFF")) && string(p[8:12]) == "WAVE" && int(binary.LittleEndian.Uint32(p[4:8]))+8 == len(p)
	case "flac":
		return len(p) > 42 && bytes.HasPrefix(p, []byte("fLaC"))
	case "ogg_opus", "opus":
		return len(p) > 32 && bytes.HasPrefix(p, []byte("OggS")) && bytes.Contains(p, []byte("OpusHead"))
	}
	n, err := playableBytes(p, format)
	return err == nil && n > 0 && n == len(p)
}

// Locate complete media frames, including an optional initial ID3v2 tag.
// Split network reads must not cause a partial frame to be committed.
func playableBytes(p []byte, format string) (int, error) {
	if format == "pcm" {
		return len(p) / 2 * 2, nil
	}
	offset, complete := 0, 0
	if format == "mp3" && bytes.HasPrefix(p, []byte("ID3")) {
		if len(p) < 10 {
			return 0, nil
		}
		for _, b := range p[6:10] {
			if b >= 128 {
				return 0, errInvalidOutput
			}
			offset = offset<<7 + int(b)
		}
		offset += 10
		if p[5]&0x10 != 0 {
			offset += 10
		}
		if offset > sseMaxEventBytes {
			return 0, errEventTooLarge
		}
	}
	for len(p)-offset >= 4 {
		header := p[offset:]
		var size int
		switch format {
		case "mp3":
			if len(header) <= 128 && bytes.HasPrefix(header, []byte("TAG")) && complete > 0 {
				if len(header) < 128 {
					return complete, nil
				}
				return len(p), nil
			}
			size = mp3FrameSize(header)
		case "aac":
			if len(header) < 7 {
				return complete, nil
			}
			if header[0] != 255 || header[1]&0xf6 != 0xf0 {
				return 0, errInvalidOutput
			}
			size = int(header[3]&3)<<11 | int(header[4])<<3 | int(header[5])>>5
		default:
			return 0, errInvalidOutput
		}
		if size < 7 {
			return 0, errInvalidOutput
		}
		if size > len(header) {
			break
		}
		offset += size
		complete = offset
	}
	return complete, nil
}

func mp3FrameSize(h []byte) int {
	if h[0] != 0xff || h[1]&0xe6 != 0xe2 {
		return 0
	}
	version, index, rate := h[1]>>3&3, h[2]>>4, h[2]>>2&3
	if version == 1 || rate == 3 || index == 0 || index == 15 {
		return 0
	}
	hz := [...]int{44100, 48000, 32000}[rate]
	kbps := [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[index]
	factor := 144000
	if version != 3 {
		kbps = [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[index]
		factor = 72000
		hz /= 2
		if version == 0 {
			hz /= 2
		}
	}
	return factor*kbps/hz + int(h[2]>>1&1)
}
