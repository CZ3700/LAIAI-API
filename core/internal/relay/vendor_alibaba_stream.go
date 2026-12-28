package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

func dashScopeSSE(c *gin.Context) bool {
	values := c.Request.Header.Values("X-DashScope-Sse")
	return len(values) == 1 && strings.EqualFold(strings.TrimSpace(values[0]), "enable")
}

// Use the gateway's bounded decoder, progress timer and single network
// writer. Never forward a raw frame or infer a terminal from EOF. Wan may
// report finished=true on intermediate chunks with finish_reason="null".
func (r *Relay) deliverDashScopeStream(c *gin.Context, ctx context.Context, src io.Reader, inv *invocation.Invocation, want int, allowPrivate bool) imageDelivery {
	attempt := c.MustGet(forwardKey).(*forwardAttempt)
	cfg := streamRuntimeFrom(ctx)
	cfg.wire, cfg.origClientCtx = attempt.wire, c.Request.Context()
	ctx = context.WithValue(ctx, streamRuntimeKey{}, cfg)
	sseHeaders(c)
	client := r.guardedMediaClient(allowPrivate)
	result := imageDelivery{state: "partial"}
	id := 0
	send := func(kind string, body gin.H) error {
		payload, err := json.Marshal(body)
		if err != nil || len(payload) > maxJSONResponseBytes {
			return errInvalidOutput
		}
		id++
		if _, err = fmt.Fprintf(c.Writer, "id:%d\nevent:%s\ndata:%s\n\n", id, kind, payload); err != nil {
			return errClientDelivery
		}
		c.Writer.Flush()
		if attempt.wire.writeErr != nil {
			return errClientDelivery
		}
		return nil
	}
	stopped := false
	err := pumpProtocol(ctx, src, c.Writer, func(ev *protocolEvent) error {
		if ev.implicitEnd {
			return errMissingTerminal
		}
		switch string(ev.name) {
		case "error":
			return errUpstreamReported
		case "", "result":
		default:
			return errInvalidOutput
		}
		if len(ev.data) == 0 {
			return nil
		}
		layout, err := parseDashScopeImages(ev.data, true)
		if err != nil || len(layout.Choices) == 0 {
			return errInvalidOutput
		}
		n, err := dashScopeSyncImages(ctx, client, layout, want-result.count)
		if err != nil {
			return errInvalidOutput
		}
		done := true
		for _, choice := range layout.Choices {
			done = done && choice.FinishReason == "stop"
		}
		total := result.count + n
		if done && (total == 0 || layout.Finished != nil && !*layout.Finished) {
			return errInvalidOutput
		}
		ev.kind = eventDelta
		if err := send("result", gin.H{"request_id": inv.RequestID, "output": layout.PublicOutput(), "usage": layout.Usage(int64(total))}); err != nil {
			return err
		}
		result.count = total
		result.refs = total
		if done {
			stopped = true
			return errTerminalRead
		}
		return nil
	})
	switch {
	case err != nil || !stopped:
		if !errors.Is(err, errClientDelivery) && c.Request.Context().Err() == nil {
			_ = send("error", gin.H{"request_id": inv.RequestID, "code": "ImageStreamError", "message": "image stream interrupted"})
		}
		inv.UpstreamErrorCode = "image_stream_interrupted"
	case result.count == want:
		result.state = "complete"
	}
	if result.count == 0 {
		attempt.delivery = "none"
	} else {
		attempt.delivery = result.state
		inv.UsageSource = invocation.UsageSourceUpstream
	}
	return result
}
