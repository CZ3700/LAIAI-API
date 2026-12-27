//go:build unix && g4restart

package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
)

const soakPeriod = 5 * time.Second
const soakTurns = 120 // reconnect after ten minutes, well inside the relay's session limit

type soakRound struct {
	issues                                                             *g4OriginIssues
	published                                                          atomic.Bool
	tag                                                                string
	slots                                                              chan struct{}
	peak, waited, requests, streams, turns, creates, polls, files, bad atomic.Int32
}

// Sequencing the increment before the flag check ensures a concurrent
// event is in the cycle snapshot or the independent end-of-run audit.
func (r *soakRound) hit(n *atomic.Int32) {
	n.Add(1)
	if r.published.Load() {
		r.issues.add(nil, "late_action")
	}
}

func (r *soakRound) evidence(seq int) map[string]any {
	r.published.Store(true)
	return map[string]any{"seq": seq, "limit": cap(r.slots), "peak": r.peak.Load(), "waited": r.waited.Load(),
		"json": r.requests.Load(), "sse": r.streams.Load(), "ws": r.turns.Load(), "creates": r.creates.Load(),
		"polls": r.polls.Load(), "downloads": r.files.Load(), "unexpected": r.bad.Load()}
}

type soakVendor struct {
	current atomic.Pointer[soakRound]
	issues  g4OriginIssues
	sockets atomic.Int32
	base    string
}

func (v *soakVendor) realtime(w http.ResponseWriter, r *http.Request) {
	v.sockets.Add(1)
	defer v.sockets.Add(-1)
	conn, err := (&ws.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		v.issues.add(r, "upgrade")
		return
	}
	defer conn.Close()
	conn.SetReadLimit(4096)
	for {
		var ev struct {
			Type string
			ID   string `json:"event_id"`
		}
		if conn.ReadJSON(&ev) != nil {
			return
		}
		round := v.current.Load()
		if ev.Type != "response.create" || ev.ID != round.tag {
			round.bad.Add(1)
			v.issues.add(r, "realtime_event")
			return
		}
		round.hit(&round.turns)
		body := fmt.Sprintf(`{"type":"response.done","response":{"id":%q,"status":"completed","usage":{"input_token_details":{"text_tokens":8},"output_token_details":{"text_tokens":4}}}}`, ev.ID)
		if conn.WriteMessage(ws.TextMessage, []byte(body)) != nil {
			return
		}
	}
}

func (r *soakRound) chat(w http.ResponseWriter, stream bool) {
	select {
	case r.slots <- struct{}{}:
	default:
		r.waited.Add(1)
		r.slots <- struct{}{}
	}
	defer func() { <-r.slots }()
	// Retain an actual slot while both requests overlap.
	n := int32(len(r.slots))
	for p := r.peak.Load(); n > p && !r.peak.CompareAndSwap(p, n); p = r.peak.Load() {
	}
	time.Sleep(150 * time.Millisecond)
	const usage = `"usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12}`
	if !stream {
		r.hit(&r.requests)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"chat-%s","model":"test-model","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"json-%s"},"finish_reason":"stop"}],%s}`, r.tag, r.tag, usage)
		return
	}
	r.hit(&r.streams)
	w.Header().Set("Content-Type", "text/event-stream")
	for i := 0; i < 3; i++ {
		fmt.Fprintf(w, `data: {"id":"stream-%s","object":"chat.completion.chunk","model":"test-model","choices":[{"index":0,"delta":{"content":"%s/%d"},"finish_reason":null}]}`+"\n\n", r.tag, r.tag, i)
		w.(http.Flusher).Flush()
		time.Sleep(25 * time.Millisecond)
	}
	fmt.Fprintf(w, `data: {"id":"stream-%s","object":"chat.completion.chunk","model":"test-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],%s}`+"\n\ndata: [DONE]\n\n", r.tag, usage)
}

func (v *soakVendor) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r := v.current.Load()
	if r == nil {
		v.issues.add(req, "before_first_cycle")
		w.WriteHeader(404)
		return
	}
	path := req.URL.Path
	const media = "/contents/generations/tasks"
	auth := req.Header.Get("Authorization")
	switch {
	case path == "/realtime" && auth == "Bearer sk-upstream":
		v.realtime(w, req)
		return
	case req.Method == "POST" && path == "/v1/chat/completions" && auth == "Bearer sk-upstream-secret":
		var body struct {
			Model    string
			Stream   bool
			Messages []struct{ Content string }
		}
		if json.NewDecoder(io.LimitReader(req.Body, 8192)).Decode(&body) == nil && body.Model == "test-model" && len(body.Messages) == 1 && body.Messages[0].Content == r.tag {
			r.chat(w, body.Stream)
			return
		}
	case req.Method == "POST" && strings.HasSuffix(path, media) && auth == "Bearer sk-upstream-secret":
		var body struct{ Content []struct{ Text string } }
		if json.NewDecoder(io.LimitReader(req.Body, 8192)).Decode(&body) == nil && len(body.Content) == 1 && body.Content[0].Text == r.tag {
			r.hit(&r.creates)
			fmt.Fprintf(w, `{"id":"remote-%s"}`, r.tag)
			return
		}
	case req.Method == "GET" && strings.HasSuffix(path, media+"/remote-"+r.tag) && auth == "Bearer sk-upstream-secret":
		r.hit(&r.polls)
		time.Sleep(350 * time.Millisecond)
		fmt.Fprintf(w, `{"id":"remote-%s","status":"succeeded","content":{"video_url":"%s/file/%s"},"usage":{"completion_tokens":1000}}`, r.tag, v.base, r.tag)
		return
	case req.Method == "GET" && path == "/file/"+r.tag && auth == "":
		r.hit(&r.files)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, strings.Repeat("synthetic/"+r.tag+"\n", 32))
		return
	}
	r.bad.Add(1)
	v.issues.add(req, "invalid")
	w.WriteHeader(400)
}

type soakClient struct {
	soakConfig
	http    *http.Client
	socket  *ws.Conn
	session string
}

func (c *soakClient) request(ctx context.Context, org int, path, body, idem string, expect int) ([]byte, string, error) {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, strings.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.Keys[org])
	req.Header.Set("Content-Type", "application/json")
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
		req.GetBody = nil // never replay a media submission on a reused connection
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != expect {
		return nil, "", fmt.Errorf("%s: HTTP %d, expected %d", path, resp.StatusCode, expect)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if len(raw) > 65536 {
		return nil, "", errors.New("oversize response")
	}
	return raw, resp.Header.Get("X-Request-Id"), err
}

type soakMessage struct {
	ID      string
	Choices []struct {
		Index          *int
		Delta, Message struct{ Content string }
		Finish         string `json:"finish_reason"`
	}
}

func soakCheckStream(raw []byte, tag string) bool {
	lines := bufio.NewScanner(bytes.NewReader(raw))
	frames := 0
	for lines.Scan() {
		line := lines.Text()
		if line == "" {
			continue
		}
		// Every fixture event has one data line. SSE dispatches it only at
		// a blank line, including the final [DONE] event.
		if !lines.Scan() || lines.Text() != "" {
			return false
		}
		if frames == 4 && line == "data: [DONE]" {
			frames++
			continue
		}
		payload, found := strings.CutPrefix(line, "data: ")
		var frame soakMessage
		if !found || frames >= 4 || json.Unmarshal([]byte(payload), &frame) != nil || frame.ID != "stream-"+tag || len(frame.Choices) != 1 {
			return false
		}
		choice := frame.Choices[0]
		if choice.Index == nil || *choice.Index != 0 {
			return false
		}
		if frames == 3 {
			if choice.Finish != "stop" || choice.Delta.Content != "" {
				return false
			}
		} else if choice.Finish != "" || choice.Delta.Content != fmt.Sprintf("%s/%d", tag, frames) {
			return false
		}
		frames++
	}
	return lines.Err() == nil && frames == 5
}

func (c *soakClient) chat(ctx context.Context, org int, tag string, stream bool) (string, error) {
	body := fmt.Sprintf(`{"model":"test-model","max_tokens":64,"stream":%t,"messages":[{"role":"user","content":%q}]}`, stream, tag)
	raw, id, err := c.request(ctx, org, "/v1/chat/completions", body, "", 200)
	if err != nil {
		return "", err
	}
	if stream {
		if !soakCheckStream(raw, tag) {
			return "", errors.New("wrong or truncated stream")
		}
	} else {
		var msg soakMessage
		if json.Unmarshal(raw, &msg) != nil || msg.ID != "chat-"+tag || len(msg.Choices) != 1 {
			return "", errors.New("wrong JSON identity")
		}
		choice := msg.Choices[0]
		if choice.Index == nil || *choice.Index != 0 || choice.Message.Content != "json-"+tag || choice.Finish != "stop" {
			return "", errors.New("wrong JSON delivery")
		}
	}
	return id, nil
}

func (c *soakClient) closeWS() {
	if c.socket == nil {
		return
	}
	_ = c.socket.WriteControl(ws.CloseMessage, ws.FormatCloseMessage(ws.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = c.socket.Close()
	c.socket = nil
}

func (c *soakClient) turn(ctx context.Context, seq int, tag string) error {
	if seq%soakTurns == 0 {
		c.closeWS()
		h := http.Header{"Authorization": {"Bearer " + c.Keys[seq/soakTurns%2]}}
		conn, resp, err := (&ws.Dialer{}).DialContext(ctx, wsURL(c.URL, "/v1/realtime?model=gpt-realtime"), h)
		if err != nil {
			return err
		}
		conn.SetReadLimit(8192)
		c.socket, c.session = conn, resp.Header.Get("X-Request-Id")
	}
	deadline, _ := ctx.Deadline()
	_ = c.socket.SetWriteDeadline(deadline)
	_ = c.socket.SetReadDeadline(deadline)
	if err := c.socket.WriteJSON(map[string]string{"type": "response.create", "event_id": tag}); err != nil {
		return err
	}
	var reply struct {
		Type     string
		Response struct{ ID, Status string }
	}
	if err := c.socket.ReadJSON(&reply); err != nil {
		return err
	}
	if reply.Type != "response.done" || reply.Response.ID != tag || reply.Response.Status != "completed" {
		return errors.New("wrong realtime turn")
	}
	return nil
}

func (c *soakClient) media(ctx context.Context, owner int, tag string, row map[string]any) error {
	body := fmt.Sprintf(`{"model":"seedance-test","content":[{"type":"text","text":%q}]}`, tag)
	raw, requestID, err := c.request(ctx, owner, mediaPath, body, tag, 202)
	if err != nil {
		return err
	}
	var created struct{ ID string }
	if json.Unmarshal(raw, &created) != nil || !strings.HasPrefix(created.ID, "tsk_") || strings.ContainsAny(created.ID, "/?#") {
		return errors.New("invalid task ID")
	}
	id := created.ID
	if requestID == "" || requestID == id {
		return errors.New("missing or conflated task request ID")
	}
	row["task_request_id"] = requestID
	path := "/v1/tasks/" + id + "/artifacts/1/content"
	for polls := 1; ; polls++ {
		raw, _, err = c.request(ctx, owner, mediaPath+"/"+id, "", "", 200)
		if err != nil {
			return err
		}
		var view struct {
			ID, Status, Phase string
			URL               string `json:"result_url"`
		}
		if json.Unmarshal(raw, &view) != nil || view.ID != id {
			return errors.New("task poll identity")
		}
		if view.Phase == "terminal" {
			// Keep the exact pass criterion while distinguishing a mixed
			// status/phase from a bad link. Never log the URL or raw status.
			switch {
			case view.Status == "queued" || view.Status == "running":
				return errors.New("media terminal with nonterminal status")
			case view.Status != "succeeded":
				return errors.New("media terminal without success")
			case view.URL == "":
				return errors.New("media terminal missing artifact link")
			case view.URL != path:
				return errors.New("media terminal unexpected artifact link")
			}
			row["reads"] = polls
			break
		}
		if view.URL != "" {
			return errors.New("premature artifact")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	if _, _, err = c.request(ctx, 1-owner, path, "", "", 404); err != nil {
		return err
	}
	raw, _, err = c.request(ctx, owner, path, "", "", 200)
	if err != nil {
		return err
	}
	row["task"], row["digest"], row["foreign"] = id, fmt.Sprintf("%x", sha256.Sum256(raw)), 404
	return nil
}

func (c *soakClient) cycle(ctx context.Context, seq int, tag string, row map[string]any) error {
	type result struct {
		name, id string
		err      error
	}
	replies := make(chan result, 2)
	for org := 0; org < 2; org++ {
		go func() {
			id, err := c.chat(ctx, org, tag, org == 1)
			replies <- result{[]string{"json", "sse"}[org], id, err}
		}()
	}
	if err := c.turn(ctx, seq, tag); err != nil {
		return err
	}
	row["ws"] = c.session
	if seq%2 == 0 {
		if err := c.media(ctx, seq/2%2, tag, row); err != nil {
			return err
		}
	}
	for range 2 {
		reply := <-replies
		if reply.err != nil {
			return reply.err
		}
		row[reply.name] = reply.id
	}
	return nil
}

func soakDrive(t *testing.T) {
	vendor := &soakVendor{}
	up := httptest.NewServer(vendor)
	defer up.Close()
	vendor.base = up.URL
	hotRequire(t, json.NewEncoder(os.Stdout).Encode(up.URL))
	var cfg soakConfig
	hotRequire(t, json.NewDecoder(os.Stdin).Decode(&cfg))
	if !soakLoopback(cfg.URL) || !filepath.IsAbs(cfg.Out) {
		t.Fatal("invalid loopback driver config")
	}
	defer func() {
		up.Close()
		// Upgraded sockets are no longer owned by the HTTP server.
		for end := time.Now().Add(5 * time.Second); vendor.sockets.Load() > 0 && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		if vendor.sockets.Load() > 0 {
			vendor.issues.add(nil, "socket_not_drained")
		}
		if n := vendor.issues.save(t, cfg.Out); n > 0 {
			t.Errorf("G4_UNEXPECTED_%d", n)
		}
	}()
	client := soakClient{soakConfig: cfg, http: &http.Client{
		Transport:     &http.Transport{MaxConnsPerHost: 6},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	defer client.http.CloseIdleConnections()
	defer client.closeWS()
	observed, wire := soakFile(t, cfg.Out, "client"), soakFile(t, cfg.Out, "upstream")
	start := time.Now()
	cycles := int(cfg.Duration / soakPeriod)
	for seq := 0; seq < cycles; seq++ {
		due := start.Add(time.Duration(seq) * soakPeriod)
		time.Sleep(time.Until(due))
		pct := seq * 100 / cycles
		limit := 2
		if (pct >= 20 && pct < 30) || (pct >= 45 && pct < 55) || (pct >= 70 && pct < 80) {
			limit = 1
		}
		round := &soakRound{tag: fmt.Sprintf("g4-%06d", seq), slots: make(chan struct{}, limit), issues: &vendor.issues}
		vendor.current.Store(round)
		row := map[string]any{"seq": seq, "at_ms": time.Since(start).Milliseconds()}
		ctx, cancel := context.WithDeadline(t.Context(), due.Add(4500*time.Millisecond))
		err := client.cycle(ctx, seq, round.tag, row)
		cancel()
		row["end_ms"] = time.Since(start).Milliseconds()
		hotRequire(t, wire.Encode(round.evidence(seq)))
		hotRequire(t, observed.Encode(row))
		if err != nil {
			t.Fatalf("cycle %d: %v", seq, err)
		}
	}
	time.Sleep(time.Until(start.Add(cfg.Duration)))
	stop := time.Now()
	hotSave(t, cfg.Out, "load", map[string]any{"elapsed_ms": stop.Sub(start).Milliseconds(), "cycles": cycles,
		"pid": os.Getpid(), "start_ms": start.UnixMilli(), "stop_ms": stop.UnixMilli()})
}
