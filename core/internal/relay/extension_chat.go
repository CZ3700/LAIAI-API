package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/adapterhost"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
)

// Only for errors returned while decoding an extension response. Keep
// script text and arbitrary upstream messages out of the diagnostic fields.
func extensionResponseCode(err error) string {
	switch {
	case errors.Is(err, adapterhost.ErrTimeout):
		return "adapter_transform_timeout"
	case errors.Is(err, adapterhost.ErrTransform):
		return "adapter_transform_failed"
	case errors.Is(err, adapterhost.ErrIsolation), errors.Is(err, adapterhost.ErrUnavailable), errors.Is(err, ErrAdapterUnavailable):
		return "adapter_worker_unavailable"
	case errors.Is(err, adapterhost.ErrInvalid), errors.Is(err, adapterhost.ErrSequence), errors.Is(err, ErrAdapterOutput):
		return "adapter_output_invalid"
	}
	return ""
}

func usesExtension(ch *Channel) bool {
	if ch == nil {
		return false
	}
	if ch.Converter != "" {
		return !ValidConverter(ch.Converter)
	}
	_, known := ProfileFor(ch.Provider)
	return !known
}

func (r *Relay) acceptsChatCandidate(snap *routeSnapshot, key *identity.APIKey, model string, e *protocolEnvelope, ch *Channel) bool {
	if !usesExtension(ch) {
		return e.sessionRef == nil
	}
	if e.operation != ModeChat || e.vendor != nil || !validExtensionConfig(ch) {
		return false
	}
	// An existing reference may outlive the default release. Its exact
	// digest and credential are checked again by Pin and at dispatch.
	if ref := e.sessionRef; ref != nil {
		return ref.ChannelID == ch.ID && ref.ConfigID == ch.SelectedConfigID && ref.Model == model && ref.ScopeHash == extensionScopeHash(ch, model)
	}
	target := extensionTarget{ExtensionScope: ExtensionScope{OrgID: key.OrgID, ChannelID: ch.ID, ConfigID: ch.SelectedConfigID, Model: model}, Operation: "chat.text"}
	route, ok := snap.extensions.route(r.Extensions, target, ch.Provider)
	if !ok {
		return false
	}
	for _, req := range e.required {
		if req.feature != "text" && !(req.feature == "stream" && route.stream) {
			return false
		}
	}
	if e.chatInput != nil && !e.directory {
		upstream := r.ResolveUpstreamModel(ch, model)
		input := cloneProtocolValue(e.chatInput).(map[string]any)
		input["model"] = upstream
		input, _ = e.prepareAttempt(input, ch, upstream, 0)
		stream, _ := e.chatInput["stream"].(bool)
		if s, _ := input["stream"].(bool); s != stream || input["model"] != upstream {
			return false
		}
		if route.input.Accepts("stream") {
			input["stream"] = stream
		}
		if _, err := projectExtensionInput(route.input, "chat.text", input); err != nil {
			return false
		}
	}
	return true
}

func (r *Relay) pinChat(ctx context.Context, snap *routeSnapshot, ch *Channel, key *identity.APIKey, model, session string, stream bool, prior *extensionReference) (*ExtensionCall, error) {
	if !usesExtension(ch) {
		observed, err := r.Extensions.activeReference(ctx, key.OrgID, key.ID, "session", session)
		if prior != nil || err != nil || observed != nil {
			return nil, ErrAdapterUnavailable
		}
		return nil, nil
	}
	snapshot, err := r.extensionSnapshot(ctx, snap)
	if err != nil {
		return nil, ErrAdapterUnavailable
	}
	call, err := r.Extensions.Pin(ctx, snapshot, ch, key.OrgID, key.ID, model, "chat.text", session, stream, prior != nil)
	if err == nil && prior != nil && (call.ref.Digest != prior.Digest || call.ref.CredentialID != prior.CredentialID || call.ref.AccountHash != prior.AccountHash) {
		return nil, ErrAdapterUnavailable
	}
	return call, err
}

func (e *ExtensionCall) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	if e.adapter.manifest.Operation != "chat.text" || stream && !e.adapter.manifest.Features.Stream {
		return nil, ErrAdapterUnavailable
	}
	if e.adapter.input.Accepts("stream") {
		req["stream"] = stream
	}
	body, err := e.encode(ctx, req)
	if errors.Is(err, forward.ErrMapping) {
		return nil, &protocolProblem{http.StatusBadRequest, "invalid_request_error", "", "input not supported by selected adapter"}
	}
	if errors.Is(err, adapterhost.ErrIsolation) || errors.Is(err, adapterhost.ErrUnavailable) {
		return nil, &protocolProblem{http.StatusServiceUnavailable, "service_unavailable", "", "adapter unavailable"}
	}
	if err != nil {
		return nil, err
	}
	return e.adapter.endpoint.Request(ctx, ch.BaseURL, forward.AuthBearer, credential, forward.AdapterSubmit, "", body)
}

// Project only checked fields. Missing counters stay absent. In particular,
// a reported zero must never trigger the gateway's token estimator.
func (e *ExtensionCall) chatResponse(ctx context.Context, raw []byte, model, id string, stream bool) ([]byte, int, error) {
	method := "decode"
	if stream {
		method = "decodeEvent"
	}
	decoded, err := e.decode(ctx, method, raw)
	if err != nil {
		return nil, 0, err
	}
	text, ok := decoded["text"].(string)
	if !ok {
		return nil, 0, ErrAdapterOutput
	}
	choice := gin.H{"index": 0, "finish_reason": decoded["finish_reason"]}
	object := "chat.completion"
	if stream {
		object = "chat.completion.chunk"
		delta := gin.H{"content": text}
		if e.chunks != nil && e.chunks.firstRole {
			delta["role"] = "assistant"
		}
		choice["delta"] = delta
		if decoded["finish_reason"] == "" {
			choice["finish_reason"] = nil
		}
	} else {
		choice["message"] = gin.H{"role": "assistant", "content": text}
	}
	result := gin.H{"id": id, "object": object, "model": model, "choices": []gin.H{choice}}
	if stream && e.chunks != nil && e.chunks.usageOnly {
		result["choices"] = []gin.H{}
	}
	counters := gin.H{}
	var total int64
	for _, field := range []string{"prompt_tokens", "completion_tokens"} {
		if value, ok := decoded[field].(json.Number); ok {
			n, _ := value.Int64() // decode already checked type and range.
			counters[field] = n
			total += n
		}
	}
	if len(counters) == 2 {
		counters["total_tokens"] = total
	}
	if len(counters) > 0 {
		result["usage"] = counters
	}
	out, err := json.Marshal(result)
	return out, len(text), err
}

func (e *ExtensionCall) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, forward.MaxAdapterMetadata)
	if err != nil {
		return usage{}, 0, err
	}
	out, textBytes, err := e.chatResponse(c.Request.Context(), raw, publicModel(c, c.GetString(respModelKey)), newRequestID(), false)
	if err != nil {
		return usage{}, 0, err
	}
	u, _, err := (openaiAdapter{}).pipeJSON(c, bytes.NewReader(out))
	return u, textBytes, err
}

func (e *ExtensionCall) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	id, model := newRequestID(), publicModel(c, c.GetString(respModelKey))
	p := chatProgress{expected: c.GetInt(chatChoiceCountKey)}
	ctx := c.Request.Context()
	var textBytes int
	err := pumpProtocol(ctx, body, c.Writer, func(ev *protocolEvent) error {
		switch string(bytes.TrimSpace(ev.name)) {
		case "", "message", "delta", "completion":
		case "error", "response.failed", "failed":
			ev.kind = eventFailed
			return errUpstreamReported
		default:
			return ErrAdapterOutput
		}
		if len(ev.data) == 0 {
			return nil
		}
		if len(ev.data) > forward.MaxAdapterMetadata {
			return errEventTooLarge
		}
		data := sseDoneMarkerBytes
		if bytes.Equal(bytes.TrimSpace(ev.data), sseDoneMarkerBytes) {
			if e.adapter.singleChoice && (e.chunks == nil || !e.chunks.finished) {
				return errMissingTerminal
			}
		} else {
			var err error
			var n int
			data, n, err = e.chatResponse(ctx, ev.data, model, id, true)
			textBytes += n
			if err != nil {
				return err
			}
		}
		// Do not forward vendor fields or raw bytes through the native path.
		ev.name, ev.data, ev.multiline, ev.raw = nil, data, false, nil
		ev.raw = append(ev.canonical(), '\n', '\n')
		return p.consume(c, ev)
	})
	if err == nil && !p.finished {
		err = errMissingTerminal
	}
	p.u.metadataOnly = !p.modelOutput && !p.u.completed
	return p.u, textBytes, endStream(c, err)
}

// The host owns the dialer. No redirect or retry is permitted for an
// extension: a transport error does not prove that the upstream rejected it.
func (r *Relay) sendChatRequest(ch *Channel, ext *ExtensionCall, credID uint64, enc string, req *http.Request) (*http.Response, bool, error) {
	if ext == nil {
		return sendOnce(r.clientFor(ch), req)
	}
	if err := ext.check(req.Context(), ch, credID, enc); err != nil {
		return nil, false, err
	}
	client := *r.guardedClient(ch.OwnerOrgID == 0 && r.advancedAllowPrivate())
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return sendOnce(&client, req)
}
