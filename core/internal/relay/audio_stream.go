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
		Type    string          `json:"type"`
		Code    int             `json:"code"`
		Data    string          `json:"data"`
		Delta   string          `json:"delta"`
		Audio   string          `json:"audio"`
		Error   json.RawMessage `json:"error"`
		Errors  json.RawMessage `json:"errors"`
		Status  string          `json:"status"`
		Success *bool           `json:"success"`
	}
	if payload[0] != '{' || json.Unmarshal(payload, &event) != nil {
		return nil, errInvalidOutput
	}
	if event.Code != 0 && event.Code != 20000000 || presentJSON(event.Error) ||
		presentJSON(event.Errors) && string(event.Errors) != "[]" ||
		event.Success != nil && !*event.Success || mediaFailureStatus(event.Status) ||
		event.Type == "error" || strings.HasSuffix(event.Type, ".failed") {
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

func consumeAudioSSE(ctx context.Context, src io.Reader, nativeFormat string, emit func([]byte, bool) error) error {
	var events audioEvents
	var native nativeAudioFrames
	err := pumpProtocol(ctx, src, nil, func(event *protocolEvent) error {
		if event.implicitEnd {
			return errMissingTerminal
		}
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
		content := len(audio) > 0
		if nativeFormat != "" {
			content = content || len(native.pending) > 0
			audio, err = native.accept(nativeFormat, event.raw, audio, events.terminal)
			if err != nil {
				return err
			}
		}
		if len(audio) > 0 {
			if err := emit(audio, content); err != nil {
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

// A native SSE client needs the original bytes, including any Base64 carry
// and multi-line data fields. Withhold the first event until a complete frame
// is available and never forward a terminal marker over a broken final frame.
type nativeAudioFrames struct {
	raw, pending []byte
	played       bool
}

func (n *nativeAudioFrames) accept(format string, raw, audio []byte, terminal bool) ([]byte, error) {
	if len(raw) > maxJSONResponseBytes-len(n.raw) {
		return nil, errEventTooLarge
	}
	n.raw = append(n.raw, raw...)
	n.pending = append(n.pending, audio...)
	if wholeAudioFormat(format) {
		if !terminal {
			return nil, nil
		}
		if !validAudioBytes(n.pending, format) {
			return nil, errInvalidOutput
		}
		return n.raw, nil
	}
	count, err := nextSpeechBytes(n.pending, format, n.played)
	if err != nil {
		return nil, err
	}
	n.played = n.played || count > 0
	if terminal && (!n.played || count != len(n.pending)) {
		return nil, errInvalidOutput
	}
	if count == 0 && !terminal {
		return nil, nil
	}
	n.pending = n.pending[:copy(n.pending, n.pending[count:])]
	out := n.raw
	n.raw = nil
	return out, nil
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
	return !s.stream || wholeAudioFormat(s.format)
}

func wholeAudioFormat(format string) bool {
	return format == "wav" || format == "flac" || format == "ogg_opus" || format == "opus"
}

func nextSpeechBytes(p []byte, format string, started bool) (int, error) {
	if format == "pcm" && !started {
		if wait, err := checkPCMPrefix(p); wait || err != nil {
			return 0, err
		}
	}
	if format == "mp3" && started && len(p) <= 128 && bytes.HasPrefix(p, []byte("TAG")) {
		if len(p) < 128 {
			return 0, nil
		}
		return len(p), nil
	}
	return playableBytes(p, format)
}

func (s *speechOutput) push(p []byte, content bool) error {
	if len(p) > maxJSONResponseBytes-s.bytes {
		return errEventTooLarge
	}
	s.bytes += len(p)
	if s.buffered() {
		s.pending = append(s.pending, p...)
		return nil
	}
	if s.format == "sse" {
		return s.emit(p, content)
	}
	// Buffers only a split MP3/AAC frame or a single PCM sample.
	s.pending = append(s.pending, p...)
	n, err := nextSpeechBytes(s.pending, s.format, s.wire.committed)
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	if err = s.emit(s.pending[:n], true); err != nil {
		return err
	}
	s.pending = s.pending[:copy(s.pending, s.pending[n:])]
	return nil
}

func (s *speechOutput) emit(p []byte, content bool) error {
	if s.stream && content {
		trace, before := s.wire.trace, s.wire.bytes
		arrival := trace.elapsed()
		defer func() {
			trace.frame(eventDelta, arrival, s.wire.writeErr == nil && s.wire.bytes > before)
		}()
	}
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
		return s.emit(s.pending, true)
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
			if e := s.push(buf[:n], true); e != nil {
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
		return validWAV(p)
	case "flac":
		return len(p) > 42 && bytes.HasPrefix(p, []byte("fLaC"))
	case "ogg_opus", "opus":
		return len(p) > 32 && bytes.HasPrefix(p, []byte("OggS")) && bytes.Contains(p, []byte("OpusHead"))
	}
	n, err := playableBytes(p, format)
	return err == nil && n > 0 && n == len(p)
}

// RIFF chunk sizes exclude the optional pad byte. Skip auxiliary chunks
// while ensuring that both format and complete audio samples are present.
func validWAV(p []byte) bool {
	le := binary.LittleEndian
	if len(p) < 12 || string(p[:4]) != "RIFF" || string(p[8:12]) != "WAVE" || le.Uint32(p[4:8]) != uint32(len(p)-8) {
		return false
	}
	var align uint16
	hasData := false
	for p = p[12:]; len(p) > 0; {
		if len(p) < 8 {
			return false
		}
		size := int(le.Uint32(p[4:8]))
		next := size + size%2
		if size < 0 || next < size || next > len(p)-8 {
			return false
		}
		chunk := p[8 : 8+size]
		switch string(p[:4]) {
		case "fmt ":
			if align != 0 || size < 16 || le.Uint16(chunk) == 0 || le.Uint16(chunk[2:]) == 0 || le.Uint32(chunk[4:]) == 0 || le.Uint32(chunk[8:]) == 0 {
				return false
			}
			align = le.Uint16(chunk[12:])
			if align == 0 {
				return false
			}
		case "data":
			if align == 0 || size == 0 || size%int(align) != 0 {
				return false
			}
			hasData = true
		}
		p = p[8+next:]
	}
	return hasData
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
