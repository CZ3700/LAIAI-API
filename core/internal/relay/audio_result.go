package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
	switch {
	case strings.Contains(strings.ToLower(ct), "text/event-stream"):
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
		if a.events {
			return s, errInvalidOutput
		}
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

func validGeneratedMedia(raw []byte) bool {
	var env struct {
		URL     string `json:"url"`
		Content struct {
			Video  string `json:"video_url"`
			Audios []struct {
				URL string `json:"url"`
			} `json:"audios"`
		} `json:"content"`
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || mediaBusinessError(envelope) || json.Unmarshal(raw, &env) != nil {
		return false
	}
	for _, a := range env.Content.Audios {
		if !validMediaURL(a.URL) {
			return false
		}
	}
	if env.Content.Video != "" && !validMediaURL(env.Content.Video) {
		return false
	}
	return len(env.Content.Audios) > 0 || env.Content.Video != "" || validMediaURL(env.URL)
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
