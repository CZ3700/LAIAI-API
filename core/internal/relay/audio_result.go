package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
)

// Per-attempt timers are tied to the same absolute request deadline as
// forwardWithFailover. No reader or watchdog owns the downstream writer.
type speechAttempt struct {
	target, format         string
	native, events, stream bool
	cancel                 context.CancelCauseFunc
	headers                *time.Timer
}

func (a *speechAttempt) stop() {
	if a.headers != nil {
		a.headers.Stop()
	}
	if a.cancel != nil {
		a.cancel(context.Canceled)
	}
}

func (a *speechAttempt) bind(req *http.Request, first time.Duration) *http.Request {
	ctx, cancel := context.WithCancelCause(req.Context())
	a.cancel = cancel
	if a.stream {
		a.headers = time.AfterFunc(first, func() { cancel(errFirstProgress) })
	}
	return req.WithContext(ctx)
}

func (r *Relay) deliverSpeech(c *gin.Context, resp *http.Response, ch *Channel, a *speechAttempt, inv *invocation.Invocation, feat *pricing.ExtractedFeatures, start time.Time) (s *speechOutput, err error) {
	wire := trackWire(c)
	s = &speechOutput{c: c, wire: wire, format: a.format, stream: a.stream}
	defer func() {
		if s.stream && wire.committed {
			status := "complete"
			if err != nil {
				status = "incomplete"
			}
			c.Header(speechTrailer, status)
		}
	}()
	body := wrapCompressedBody(resp)
	defer body.Close()
	ctx := resp.Request.Context()
	ct := resp.Header.Get("Content-Type")
	cfg := r.speechRuntime(ch, start, func() { a.cancel(errStreamStalled) })
	mediaType, _, _ := mime.ParseMediaType(ct)
	switch {
	case a.events && mediaType != "text/event-stream":
		// The caller needs framed events. No JSON or raw audio fallback
		// may commit a successful response for that contract.
		return s, errInvalidOutput
	case mediaType == "text/event-stream":
		nativeFormat := ""
		if a.native || a.events {
			nativeFormat = a.format
			s.format, s.contentType = "sse", ct
		} else {
			s.contentType = audioMIMEType(a.format)
		}
		// Do not inject the chat protocol's heartbeat into an audio stream.
		// The synchronous SSE pump still enforces event size, time and cancellation.
		streamCtx := withStreamRuntime(c.Request.Context(), cfg)
		err = consumeAudioSSE(streamCtx, body, nativeFormat, s.push)
	case a.target == "volcengine_ark_audio" || a.target == "volcengine_audio_gen":
		raw, readErr := readResponseBody(body, maxJSONResponseBytes)
		if readErr != nil {
			return s, errStreamReadFail
		}
		id, ref, multi, duration, upErr := ParseVolcArkAudio15Response(raw)
		if upErr != "" || !validGeneratedMedia(raw) {
			return s, errInvalidOutput
		}
		if mediaTaskID.MatchString(id) {
			inv.UpstreamRequestID = id
		}
		if duration != nil {
			feat.DurationSeconds = duration
			inv.UsageSource = invocation.UsageSourceUpstream
		}
		if a.native || multi || strings.Contains(strings.ToLower(c.GetHeader("Accept")), "application/json") {
			s.stream = false
			s.contentType = "application/json; charset=utf-8"
			s.bytes = len(raw)
			s.pending = raw
			return s, s.emit(raw, true)
		}
		audio, downloadType, downloadErr := r.downloadGeneratedAudio(ctx, ref)
		if downloadErr != nil {
			return s, errInvalidOutput
		}
		var valid bool
		s.contentType, valid = audioContentType(downloadType, a.format)
		if !valid {
			return s, errInvalidOutput
		}
		err = s.push(audio, true)
	case a.target == "volcengine_tts" && (strings.Contains(strings.ToLower(ct), "json") || strings.HasPrefix(strings.ToLower(ct), "text/plain") || ct == ""):
		raw, e := readResponseBody(body, maxJSONResponseBytes)
		if e != nil {
			return s, errStreamReadFail
		}
		if ct == "" && validAudioBytes(raw, s.format) {
			s.contentType = audioMIMEType(s.format)
			s.pending, s.bytes = raw, len(raw)
			return s, s.finish()
		}
		decoded, e := decodeVolcengineTTSSSE(raw)
		if e != nil {
			return s, e
		}
		if a.native && json.Valid(raw) {
			if !validAudioBytes(decoded, a.format) {
				return s, errInvalidOutput
			}
			s.stream = false
			s.contentType = cmp.Or(ct, "application/json")
			s.bytes = len(raw)
			s.pending = raw
			return s, s.emit(raw, true)
		}
		s.contentType = audioMIMEType(s.format)
		err = s.push(decoded, true)
	default:
		var valid bool
		s.contentType, valid = audioContentType(ct, a.format)
		if !valid {
			return s, errInvalidOutput
		}
		if s.stream {
			err = s.readBinary(body, cfg)
		} else {
			s.pending, err = readResponseBody(body, maxJSONResponseBytes)
			s.bytes = len(s.pending)
		}
	}
	if err != nil {
		return s, err
	}
	return s, s.finish()
}

func generationUnfinished(obj map[string]json.RawMessage) bool {
	switch strings.ToLower(strings.TrimSpace(rawString(obj, "status"))) {
	case "accepted", "submitted", "pending", "queued", "processing", "starting", "running", "in_progress":
		return true
	}
	return mediaBusinessError(obj)
}

func validGeneratedMedia(raw []byte) bool {
	var envelope, content map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || generationUnfinished(envelope) {
		return false
	}
	if presentJSON(envelope["content"]) && (json.Unmarshal(envelope["content"], &content) != nil || generationUnfinished(content)) {
		return false
	}
	var audios []map[string]json.RawMessage
	if presentJSON(content["audios"]) && json.Unmarshal(content["audios"], &audios) != nil {
		return false
	}
	for _, item := range audios {
		if generationUnfinished(item) || !validMediaURL(rawString(item, "url")) {
			return false
		}
	}
	video := rawString(content, "video_url")
	if video != "" && !validMediaURL(video) {
		return false
	}
	return len(audios) > 0 || video != "" || validMediaURL(rawString(envelope, "url"))
}

// Buffered legacy JSON and SSE use the same decoder as the live stream.
func decodeSpeechPayload(raw []byte) ([]byte, error) {
	if len(raw) > maxJSONResponseBytes {
		return nil, errEventTooLarge
	}
	if first := bytes.TrimSpace(raw); len(first) > 0 && first[0] == '{' {
		var event audioEvents
		payload, err := event.decode(first)
		if err != nil {
			return nil, err
		}
		event.terminal = true
		return payload, event.complete()
	}
	var out bytes.Buffer
	err := consumeAudioSSE(context.Background(), bytes.NewReader(raw), "", func(b []byte, _ bool) error { _, err := out.Write(b); return err })
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func speechError(c *gin.Context, err error) (int, string) {
	if c.Request.Context().Err() != nil || errors.Is(err, errClientDelivery) {
		return 499, "client disconnected"
	}
	code := upstreamFailureStatus(err)
	if !c.Writer.Written() {
		relayErr(c, code, "audio synthesis failed at upstream")
	}
	return code, "upstream audio incomplete"
}
