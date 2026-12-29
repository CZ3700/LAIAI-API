package relay

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func (op *nativeOperation) validateJSON(raw []byte) (usage, int64, error) {
	obj, ok := strictObject(raw)
	if !ok || obj["error"] != nil || obj["errors"] != nil || obj["success"] == false {
		return usage{}, 0, errInvalidOutput
	}
	switch obj["status"] {
	case "failed", "error", "cancelled", "canceled", "processing", "pending":
		return usage{}, 0, errUpstreamReported
	}
	p := chatProgress{expected: op.choices, textOnly: true}
	switch op.name {
	case "completion", "edit":
		if _, err := p.parse(raw, false); err != nil || !p.complete() {
			return usage{}, 0, errInvalidOutput
		}
		p.u.completed = true
		return p.u, p.textBytes, nil
	case "moderation":
		results, ok := obj["results"].([]any)
		if !ok || len(results) != op.inputs {
			return usage{}, 0, errInvalidOutput
		}
		for _, result := range results {
			x, _ := result.(map[string]any)
			_, flag := x["flagged"].(bool)
			cats, _ := x["categories"].(map[string]any)
			scores, _ := x["category_scores"].(map[string]any)
			if x["error"] != nil || !flag || len(cats) == 0 || len(scores) == 0 {
				return usage{}, 0, errInvalidOutput
			}
			for key, value := range cats {
				if _, ok := value.(bool); !ok {
					return usage{}, 0, errInvalidOutput
				}
				n, ok := scores[key].(json.Number)
				v, err := n.Float64()
				if !ok || err != nil || v < 0 || v > 1 {
					return usage{}, 0, errInvalidOutput
				}
			}
		}
	case "alpha_search", "search":
		results, ok := obj["results"].([]any)
		if !ok {
			return usage{}, 0, errInvalidOutput
		}
		for _, result := range results {
			entry, _ := result.(map[string]any)
			url, _ := entry["url"].(string)
			if !validMediaURL(url) || entry["error"] != nil {
				return usage{}, 0, errInvalidOutput
			}
		}
	case "fetch":
		if _, ok := obj["title"].(string); !ok || !nonblank(obj["content"]) {
			return usage{}, 0, errInvalidOutput
		}
	default:
		return usage{}, 0, errInvalidOutput
	}
	if report, ok := obj["usage"]; ok {
		b, _ := json.Marshal(report)
		if err := p.readUsage(b); err != nil {
			return usage{}, 0, err
		}
	}
	p.u.completed = true
	return p.u, 0, nil
}

func (r *Relay) nativeReply(c *gin.Context, ch *Channel, op *nativeOperation, resp *http.Response, started time.Time) (usage, int64, []byte, error) {
	body := wrapCompressedBody(resp)
	defer body.Close()
	ct := strings.TrimSpace(strings.ToLower(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	if !op.stream {
		if !strings.HasSuffix(ct, "+json") && ct != "application/json" {
			return usage{}, 0, nil, errInvalidOutput
		}
		raw, err := readResponseBody(body, maxJSONResponseBytes)
		if err != nil {
			return usage{}, 0, nil, err
		}
		u, n, err := op.validateJSON(raw)
		if err != nil {
			return usage{}, 0, nil, err
		}
		raw, _ = rewriteResponseModel(c, raw)
		return u, n, raw, nil
	}
	if ct != "text/event-stream" {
		return usage{}, 0, nil, errInvalidOutput
	}
	p := chatProgress{textOnly: true, expected: op.choices}
	sseHeaders(c)
	wire := trackWire(c)
	elapsed := time.Since(started)
	ctx := withStreamRuntime(c.Request.Context(), streamRuntimeCfg{
		firstProgress: max(time.Nanosecond, ch.EffectiveFirstByteTimeout(cmp.Or(r.upstreamFirstByteTimeout, UpstreamFirstByteTimeout))-elapsed),
		maxDuration:   max(time.Nanosecond, ch.EffectiveStreamMaxDuration(cmp.Or(r.streamMaxDuration, StreamMaxDuration))-elapsed),
		chunkIdle:     ch.EffectiveStreamChunkIdleTimeout(cmp.Or(r.streamChunkIdleTimeout, StreamChunkTimeout)),
		wire:          wire, origClientCtx: c.Request.Context(),
	})
	err := pumpProtocol(ctx, body, c.Writer, func(e *protocolEvent) error {
		if len(e.data) > 0 && !bytes.Equal(bytes.TrimSpace(e.data), sseDoneMarkerBytes) {
			if _, ok := strictObject(e.data); !ok {
				return errInvalidOutput
			}
		}
		return p.consume(c, e)
	})
	if err == nil && !p.finished {
		err = errMissingTerminal
	}
	if err != nil {
		_ = endStream(c, err)
	}
	return p.u, p.textBytes, nil, err
}
