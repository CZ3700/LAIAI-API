package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
)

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

func (r *Relay) pinChat(ctx context.Context, snap *routeSnapshot, ch *Channel, key *identity.APIKey, model, session string, stream bool) (*ExtensionCall, error) {
	if !usesExtension(ch) {
		if !r.Extensions.acceptsBuiltinSession(ctx, key.OrgID, key.ID, session) {
			return nil, ErrAdapterUnavailable
		}
		return nil, nil
	}
	snapshot, err := r.extensionSnapshot(ctx, snap)
	if err != nil {
		return nil, ErrAdapterUnavailable
	}
	return r.Extensions.Pin(ctx, snapshot, ch, key.OrgID, key.ID, model, "chat.text", session, stream, false)
}

func (e *ExtensionCall) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	if e.adapter.manifest.Operation != "chat.text" || stream && !e.adapter.manifest.Features.Stream {
		return nil, ErrAdapterUnavailable
	}
	if e.adapter.input.Accepts("stream") {
		req["stream"] = stream
	}
	body, err := e.encode(ctx, req)
	if err != nil {
		return nil, err
	}
	return e.adapter.endpoint.Request(ctx, ch.BaseURL, forward.AuthBearer, credential, forward.AdapterSubmit, "", body)
}

func adapterUsage(decoded map[string]any) usage {
	var u usage
	if n, ok := decoded["prompt_tokens"].(json.Number); ok {
		u.PromptTokens, _ = n.Int64()
	}
	if n, ok := decoded["completion_tokens"].(json.Number); ok {
		u.CompletionTokens, _ = n.Int64()
	}
	u.FinishReason, _ = decoded["finish_reason"].(string)
	return u
}

func (e *ExtensionCall) chatResponse(ctx context.Context, raw []byte, model, id string, stream bool) ([]byte, usage, int, error) {
	method := "decode"
	if stream {
		method = "decodeEvent"
	}
	decoded, err := e.decode(ctx, method, raw)
	if err != nil {
		return nil, usage{}, 0, err
	}
	u := adapterUsage(decoded)
	text, ok := decoded["text"].(string)
	if !ok {
		return nil, usage{}, 0, ErrAdapterOutput
	}
	choice := gin.H{"index": 0, "finish_reason": u.FinishReason}
	object := "chat.completion"
	if stream {
		object = "chat.completion.chunk"
		choice["delta"] = gin.H{"content": text}
		if u.FinishReason == "" {
			choice["finish_reason"] = nil
		}
	} else {
		choice["message"] = gin.H{"role": "assistant", "content": text}
	}
	result := gin.H{"id": id, "object": object, "model": model, "choices": []gin.H{choice}}
	if u.PromptTokens != 0 || u.CompletionTokens != 0 {
		result["usage"] = gin.H{"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens, "total_tokens": u.PromptTokens + u.CompletionTokens}
	}
	out, err := json.Marshal(result)
	return out, u, len(text), err
}

func (e *ExtensionCall) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := io.ReadAll(io.LimitReader(body, forward.MaxAdapterMetadata+1))
	if err != nil {
		return usage{}, 0, ErrAdapterOutput
	}
	out, u, n, err := e.chatResponse(c.Request.Context(), raw, c.GetString(respModelKey), newRequestID(), false)
	if err != nil {
		return usage{}, 0, err
	}
	c.Data(http.StatusOK, "application/json", out)
	return u, n, nil
}

func (e *ExtensionCall) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	id := newRequestID()
	model := c.GetString(respModelKey)
	var total usage
	var outBytes int
	var invalid error
	var terminal bool
	var event bytes.Buffer
	flush := func() error {
		if event.Len() == 0 {
			return nil
		}
		data := event.Bytes()
		defer event.Reset()
		if bytes.Equal(data, sseDoneMarkerBytes) {
			if total.FinishReason == "" {
				return ErrAdapterOutput
			}
			terminal = true
			return io.EOF
		}
		if total.FinishReason != "" {
			return ErrAdapterOutput
		}
		out, u, n, err := e.chatResponse(c.Request.Context(), data, model, id, true)
		if err != nil {
			return err
		}
		if u.PromptTokens > 0 {
			total.PromptTokens = u.PromptTokens
		}
		if u.CompletionTokens > 0 {
			total.CompletionTokens = u.CompletionTokens
		}
		total.FinishReason = u.FinishReason
		if _, err = c.Writer.Write(append(append([]byte("data: "), out...), '\n', '\n')); err != nil {
			return err
		}
		outBytes += n
		c.Writer.Flush()
		return nil
	}
	err := pumpLineBytes(c.Request.Context(), body, c.Writer, func(line []byte) error {
		switch {
		case len(line) == 0:
			invalid = flush()
		case bytes.HasPrefix(line, []byte(":")):
			return nil
		case bytes.HasPrefix(line, []byte("data:")):
			if event.Len() != 0 {
				event.WriteByte('\n')
			}
			event.Write(bytes.TrimPrefix(line[5:], []byte(" ")))
			if event.Len() > forward.MaxAdapterMetadata {
				invalid = ErrAdapterOutput
			}
		case bytes.HasPrefix(line, []byte("event:")):
			switch string(bytes.TrimSpace(line[6:])) {
			case "", "message", "delta", "completion":
			case "error", "response.failed", "failed":
				invalid = errUpstreamReported
			default:
				invalid = ErrAdapterOutput
			}
		}
		return invalid
	})
	if err == nil && !terminal && event.Len() > 0 && invalid == nil {
		invalid = flush()
	}
	if errors.Is(invalid, io.EOF) && terminal {
		invalid = nil
	}
	if err == nil {
		err = invalid
	}
	if err == nil && total.FinishReason == "" {
		err = ErrAdapterOutput
	}
	if err != nil {
		emitStreamError(c.Writer, "adapter stream ended abnormally")
		return total, outBytes, err
	}
	_, err = c.Writer.WriteString("data: [DONE]\n\n")
	c.Writer.Flush()
	return total, outBytes, err
}

// The host owns the dialer. No redirect or retry is permitted for an
// extension: a transport error does not prove that the upstream rejected it.
func (r *Relay) sendChatRequest(ch *Channel, ext *ExtensionCall, orgID, credID uint64, model, enc string, req *http.Request) (*http.Response, error) {
	if err := ValidateDispatchCredential(req.Context(), r.DB, ch, orgID, credID, model, enc); err != nil {
		return nil, err
	}
	if ext == nil {
		return r.clientFor(ch).Do(req)
	}
	if err := ext.Check(req.Context(), ch, credID); err != nil {
		return nil, err
	}
	client := *r.guardedClient(ch.OwnerOrgID == 0 && r.advancedAllowPrivate())
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}
