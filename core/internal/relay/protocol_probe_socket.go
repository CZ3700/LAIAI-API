package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type probeLane struct {
	vector probeVector
	state  nativeStream
}

func (t *probeTarget) checkSocket(ctx context.Context, credential string, v probeVector) error {
	transport, ok := t.client.Transport.(*http.Transport)
	if !ok || transport.DialContext == nil {
		return ErrProbeTarget
	}
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second, NetDialContext: transport.DialContext}
	addr := "ws" + strings.TrimPrefix(t.spec.URL, "http")
	start := v
	if v.windowSource != "" {
		start = probeVector{feature: v.windowSource, challenge: "probe_" + newRequestID()}
	}
	req, err := t.build(ctx, credential, start.request(t.profile))
	if err != nil {
		return err
	}
	req.Body.Close()
	req.Header.Del("Content-Type")
	conn, res, err := dialer.DialContext(ctx, addr, req.Header)
	if err != nil {
		if res != nil && res.Body != nil {
			res.Body.Close()
		}
		return ErrProbeFailed
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetReadLimit(2 << 20)
	deadline := time.Now().Add(12 * time.Second)
	_ = conn.SetReadDeadline(deadline)
	_ = conn.SetWriteDeadline(deadline)
	lanes := map[string]*probeLane{}
	send := func(v probeVector, parent string) error {
		body := v.request(t.profile)
		if parent != "" {
			body["input"] = "Repeat the challenge from the previous user message."
			body["previous_response_id"] = parent
		}
		env := protocolEnvelope{operation: ModeResponsesWS}
		body, _ = env.prepareAttempt(body, t.ch, t.profile.Model, 0)
		lanes[v.stream] = &probeLane{vector: v}
		return conn.WriteJSON(body)
	}
	if v.feature == "multiplex" {
		for i := range t.profile.MaxStreams {
			vector := probeVector{feature: v.feature, challenge: "probe_" + newRequestID(), stream: fmt.Sprintf("stream_%d", i)}
			if err := send(vector, ""); err != nil {
				return err
			}
		}
	} else if err := send(start, ""); err != nil {
		return err
	}
	parent := ""
	received := 0
	ids := map[string]bool{}
	for len(lanes) > 0 {
		kind, raw, err := conn.ReadMessage()
		received += len(raw)
		var ev struct {
			Stream   string          `json:"stream_id"`
			Response json.RawMessage `json:"response"`
		}
		if err != nil || kind != websocket.TextMessage || received > 4<<20 || json.Unmarshal(raw, &ev) != nil {
			return ErrProbeFailed
		}
		lane := lanes[ev.Stream]
		if lane == nil {
			return ErrProbeFailed
		}
		env := protocolEnvelope{operation: t.profile.Operation, publicModel: t.profile.Model, prewarm: v.feature == "prewarm"}
		ad := nativeResponsesAdapter{env: &env, profile: t.profile}
		event, _, err := ad.event(ctx, &lane.state, "", raw)
		if err != nil {
			return err
		}
		if !lane.state.terminal {
			continue
		}
		id := lane.state.id
		if event != "response.completed" || ids[id] || lane.vector.verifyResponse(ev.Response, t.profile.Operation) != nil {
			return ErrProbeFailed
		}
		ids[id] = true
		delete(lanes, ev.Stream)
		if v.windowSource != "" && lane.vector.feature == v.windowSource {
			// A trigger-only deployment need not expose /responses/compact.
			// Obtain and replay its window on this same authenticated socket.
			window, err := extractProbeWindow(ev.Response)
			if err != nil {
				return err
			}
			v.window = window
			if err := send(v, ""); err != nil {
				return err
			}
		}
		if v.feature == "previous_response_id" && parent == "" {
			parent = id
			if err := send(v, parent); err != nil {
				return err
			}
		}
	}
	return nil
}
