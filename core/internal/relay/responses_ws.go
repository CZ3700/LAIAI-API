package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

const (
	responseWSMaxStreams   = 8
	responseWSMaxFrame     = 2 << 20
	responseWSQueuedBytes  = 12 << 20
	responseWSQueuedTurns  = 8
	responseWSQueuedFrames = 32
	responseWSQueueWait    = 30 * time.Second
	responseWSWriteWait    = 5 * time.Second
	responseWSIdle         = 2 * time.Minute
	responseWSDuration     = 60 * time.Minute
)

type responseSocket struct {
	ctx                  context.Context
	cancel               context.CancelFunc
	relay                *Relay
	base                 *gin.Context
	client, upstream     *websocket.Conn
	toClient, toUpstream chan socketPacket
	wg                   sync.WaitGroup

	mu         sync.Mutex
	binding    *responseBinding
	lanes      map[string]*responseLane
	active     map[string]*responseTurn
	blocked    map[string]bool
	parents    map[string]bool
	history    []string
	maxStreams int
	gate       <-chan struct{}
}
type socketPacket struct {
	payload []byte
	result  chan error
}
type responseLane struct {
	stream         string
	queue          chan *responseTurn
	pending, bytes int
	last           *responseTurn
	admitted       bool
}
type responseTurn struct {
	session          *responseSocket
	lane             *responseLane
	raw              []byte
	take             func() bool
	prior            <-chan struct{}
	started          chan struct{}
	startOnce        sync.Once
	frames           chan []byte
	bytes            atomic.Int64
	abort            chan struct{}
	failed           atomic.Bool
	receivedTerminal bool // protected by session.mu
}

func (t *responseTurn) signal() { t.startOnce.Do(func() { close(t.started) }) }
func (t *responseTurn) fail() {
	if t.failed.CompareAndSwap(false, true) {
		close(t.abort)
	}
}

func (r *Relay) acquireResponseConnection(keyID uint64) (func(), bool) {
	p := &r.protocol
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.connections == nil {
		p.connections = map[uint64]int{}
	}
	if p.connections[keyID] >= 8 {
		return nil, false
	}
	p.connections[keyID]++
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.connections[keyID]--
		if p.connections[keyID] == 0 {
			delete(p.connections, keyID)
		}
	}, true
}

func (r *Relay) HandleResponsesWS(c *gin.Context) {
	c.Set(ingressProtocolKey, "responses")
	id := protocolRequestID(c)
	key, err := identity.VerifyKey(r.DB.WithContext(c.Request.Context()), ExtractAPIKey(c), r.Now())
	if err != nil {
		relayErr(c, 401, "invalid api key")
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		relayErr(c, 403, "this api key is not allowed from your ip address")
		return
	}
	if key.QuotaExhaustedAt(r.Now(), nil) {
		relayErr(c, 402, "this api key has reached its quota limit")
		return
	}
	if r.protocolPolicy().DisableWebSocket {
		relayErr(c, 503, "WebSocket temporarily unavailable")
		return
	}
	release, ok := r.acquireResponseConnection(key.ID)
	if !ok {
		relayErr(c, 429, "too many WebSocket connections")
		return
	}
	defer release()
	capacity := r.responseCapacity()
	releaseSocket, ok := capacity.Connection.acquire(c, key.OrgID, key.ID, id)
	if !ok {
		return
	}
	defer releaseSocket()
	lease, code := r.AcquireDispatchLease(c.Request.Context(), nil, key.OrgID, id, 1, "ws_socket")
	if code != 0 {
		if code == 429 {
			c.Header("Retry-After", "1")
		}
		relayErr(c, code, "WebSocket capacity unavailable")
		return
	}
	defer lease.Close()
	upgrader := websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096}
	client, err := upgrader.Upgrade(c.Writer, c.Request, http.Header{"X-Request-Id": {id}})
	if err != nil {
		return
	}

	if capacity.ReleaseHandshake != nil {
		capacity.ReleaseHandshake(c)
	}
	ctx, cancel := context.WithTimeout(lease.Context, responseWSDuration)
	s := &responseSocket{ctx: ctx, cancel: cancel, base: c.Copy(), relay: r, client: client,
		lanes: map[string]*responseLane{}, active: map[string]*responseTurn{}, blocked: map[string]bool{}, parents: map[string]bool{},
		maxStreams: responseWSMaxStreams, toClient: make(chan socketPacket, responseWSMaxStreams+1), toUpstream: make(chan socketPacket, responseWSMaxStreams+1)}
	s.startWriter(s.client, s.toClient)
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	s.readClient()
	cancel()
	stop()
	_ = client.Close()
	s.mu.Lock()
	if s.upstream != nil {
		_ = s.upstream.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *responseSocket) startWriter(conn *websocket.Conn, queue <-chan socketPacket) {
	s.wg.Go(func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(responseWSWriteWait)); err != nil {
					s.cancel()
					return
				}
			case packet := <-queue:
				_ = conn.SetWriteDeadline(time.Now().Add(responseWSWriteWait))
				err := conn.WriteMessage(websocket.TextMessage, packet.payload)
				packet.result <- err
				if err != nil {
					s.cancel()
					return
				}
			}
		}
	})
}

// Only this connection's writer touches the wire. A physical write timeout
// cannot be isolated by stream_id, so it drains every active turn.
func (s *responseSocket) send(q chan<- socketPacket, data []byte) error {
	p := socketPacket{payload: data, result: make(chan error, 1)}
	timeout := time.NewTimer(responseWSWriteWait)
	defer timeout.Stop()
	select {
	case q <- p:
	case <-s.ctx.Done():
		return s.ctx.Err()
	case <-timeout.C:
		s.cancel()
		return context.DeadlineExceeded
	}
	select {
	case err := <-p.result:
		return err
	case <-s.ctx.Done():
		return s.ctx.Err()
	case <-timeout.C:
		s.cancel()
		return context.DeadlineExceeded
	}
}
func (s *responseSocket) reject(stream string, status int, code string) {
	msg := gin.H{"type": "error", "status": status, "request_id": newRequestID(), "error": gin.H{"type": responsesErrTypeFor(status), "message": http.StatusText(status), "code": code}}
	if stream != "" {
		msg["stream_id"] = stream
	}
	b, _ := json.Marshal(msg)
	_ = s.send(s.toClient, b)
}

func configureSocketRead(conn *websocket.Conn, size int64) {
	conn.SetReadLimit(size)
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(responseWSIdle)) })
}

func (s *responseSocket) readClient() {
	configureSocketRead(s.client, maxRequestBodySize)
	for {
		_ = s.client.SetReadDeadline(time.Now().Add(responseWSIdle))
		kind, raw, err := s.client.ReadMessage()
		if err != nil {
			return
		}
		var header struct {
			Type   string `json:"type"`
			Stream string `json:"stream_id"`
		}
		if kind != websocket.TextMessage || !utf8.Valid(raw) || json.Unmarshal(raw, &header) != nil || header.Type != "response.create" || len(header.Stream) > 128 {
			s.reject("", 400, "invalid_request")
			continue
		}
		if !s.enqueue(header.Stream, raw) {
			s.reject(header.Stream, 429, "stream_queue_full")
		}
	}
}

// A lane can be waiting for the first successful handshake, actively
// processing, or draining rejected upstream events. Count a draining
// stream until its own terminal marker has arrived, even if its worker
// already exited. Caller holds s.mu.
func (s *responseSocket) namedStreams(queued bool) int {
	n := 0
	for stream, lane := range s.lanes {
		if stream != "" && (queued || lane.admitted) {
			n++
		}
	}
	for stream := range s.blocked {
		if stream != "" && s.lanes[stream] == nil {
			n++
		}
	}
	return n
}

func (s *responseSocket) enqueue(stream string, raw []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blocked[stream] || len(raw) > responseWSQueuedBytes {
		return false
	}
	lane := s.lanes[stream]
	if lane == nil {
		if stream != "" && s.namedStreams(true) >= responseWSMaxStreams {
			return false
		}
		lane = &responseLane{stream: stream, queue: make(chan *responseTurn, responseWSQueuedTurns)}
		s.lanes[stream] = lane
		s.wg.Go(func() { s.runLane(lane) })
	}
	if lane.pending >= responseWSQueuedTurns || lane.bytes+len(raw) > responseWSQueuedBytes {
		return false
	}
	turn := &responseTurn{session: s, lane: lane, raw: raw, started: make(chan struct{}), frames: make(chan []byte, responseWSQueuedFrames), abort: make(chan struct{})}
	// The idle timer on an upstream generation can exceed the allowed
	// queue wait. Expire a turn even when the lane or initial gate is busy.
	wait, cancel := context.WithTimeout(s.ctx, responseWSQueueWait)
	stop := context.AfterFunc(wait, func() {
		if wait.Err() == context.DeadlineExceeded {
			s.reject(stream, 429, "stream_queue_expired")
		}
	})
	turn.take = func() bool {
		live := stop()
		cancel()
		return live
	}
	// Preserve ingress order of *initial sends*, never completion order across
	// streams. A second request on A must not delay the first request on B.
	if lane.pending == 0 || lane.last.receivedTerminal {
		turn.prior = s.gate
		s.gate = turn.started
	}
	lane.last = turn
	lane.pending++
	lane.bytes += len(raw)
	lane.queue <- turn
	return true
}

func (s *responseSocket) runLane(lane *responseLane) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case turn := <-lane.queue:
			if turn.prior != nil {
				select {
				case <-turn.prior:
				case <-s.ctx.Done():
					return
				}
			}
			s.mu.Lock()
			blocked := s.blocked[lane.stream]
			s.mu.Unlock()
			size := len(turn.raw)
			if turn.take() {
				if blocked {
					s.reject(lane.stream, 429, "stream_queue_expired")
				} else {
					turn.handle()
				}
			}
			turn.signal()
			s.mu.Lock()
			lane.bytes -= size
			lane.pending--
			if s.active[lane.stream] == turn {
				if !turn.receivedTerminal {
					s.blocked[lane.stream] = true
				}
				delete(s.active, lane.stream)
			}
			if lane.pending == 0 {
				delete(s.lanes, lane.stream)
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
		}
	}
}

func (t *responseTurn) handle() {
	s := t.session
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	c := s.base.Copy()
	ctx, _ = invocation.WithFreshRequestID(ctx, false)
	ctx = context.WithValue(ctx, phaseKey{}, &requestPhases{start: time.Now()})
	c.Request = s.base.Request.Clone(ctx)
	c.Request.Body = io.NopCloser(bytes.NewReader(t.raw))
	c.Request.ContentLength = int64(len(t.raw))
	c.Set("relay.request.id", "")
	w := &responseSocketWriter{turn: t, header: make(http.Header), status: 200}
	c.Writer = w
	s.relay.handleResponsesOperation(c, &protocolEnvelope{operation: ModeResponsesWS, ws: t})
}

func (t *responseTurn) validate(e *protocolEnvelope) *protocolProblem {
	s := t.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.previousID != "" && !s.parents[e.previousID] {
		return bindingNotFound()
	}
	if s.binding != nil {
		if e.publicModel != s.binding.Model {
			return invalidField("model")
		}
		pin := *s.binding
		e.parent = &pin
	}
	return nil
}

// Admission happens after the previous handshake and the new per-turn
// authorization check. The same account can lower its advertised limit while
// a client stays connected. Running turns drain, new work obeys the new cap.
func (t *responseTurn) admit(profile ProtocolProfile) *protocolProblem {
	if t.lane.stream == "" {
		return nil
	}
	s := t.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.binding != nil {
		s.maxStreams = min(responseWSMaxStreams, profile.MaxStreams)
	}
	inUse := s.namedStreams(false)
	if t.lane.admitted {
		inUse--
	}
	if inUse >= s.maxStreams {
		return &protocolProblem{429, "stream_queue_full", "stream_id", "too many named streams"}
	}
	t.lane.admitted = true
	return nil
}

func (s *responseSocket) remember(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.parents[id] {
		return errBindingConflict
	}
	if len(s.history) >= 1024 {
		delete(s.parents, s.history[0])
		s.history = s.history[1:]
	}
	s.history = append(s.history, id)
	s.parents[id] = true
	return nil
}

// Each client has a private upstream connection. Even sibling accounts at the
// same URL may not replace it once a successful handshake has pinned its scope.
func (s *responseSocket) connect(ctx context.Context, e *protocolEnvelope, ch *Channel, req *http.Request) error {
	s.mu.Lock()
	if s.binding != nil {
		match := s.binding.Model == e.target.Model && s.binding.Scope == e.target.Scope
		s.mu.Unlock()
		if !match {
			return ErrNoChannel
		}
		return nil
	}
	s.mu.Unlock()
	u := *req.URL
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return ErrNoChannel
	}
	dialer := websocket.Dialer{HandshakeTimeout: RealtimeDialTimeout}
	if ch.OwnerOrgID != 0 || ch.isAdvancedCustom() {
		// Match HTTP's post-resolution address policy for tenant endpoints.
		// A proxy must not bypass the guarded dialer.
		transport, ok := s.relay.clientFor(ch).Transport.(*http.Transport)
		if !ok || transport.DialContext == nil {
			return ErrNoChannel
		}
		dialer.NetDialContext = transport.DialContext
	} else if ch.Proxy != "" {
		dialer.Proxy = wsProxyFor(ch)
	}
	headers := req.Header.Clone()
	headers.Del("Accept")
	headers.Del("Content-Type")
	if beta := s.base.GetHeader("OpenAI-Beta"); beta == "responses_websockets=2026-02-06" {
		headers.Set("OpenAI-Beta", beta)
	}
	dialCtx, cancel := context.WithTimeout(s.ctx, RealtimeDialTimeout)
	stop := context.AfterFunc(ctx, cancel)
	defer cancel()
	defer stop()
	upstream, resp, err := dialer.DialContext(dialCtx, u.String(), headers)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return errors.New("relay: upstream WebSocket handshake failed")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.binding != nil || s.ctx.Err() != nil {
		_ = upstream.Close()
		return ErrNoChannel
	}
	pin := e.target
	s.binding = &pin
	s.upstream = upstream
	s.maxStreams = min(responseWSMaxStreams, e.targetProfile.MaxStreams)
	s.startWriter(upstream, s.toUpstream)
	s.wg.Go(s.readUpstream)
	return nil
}

func (t *responseTurn) exchange(e *protocolEnvelope, ch *Channel, req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	s := t.session
	data, err := readResponseBody(req.Body, maxRequestBodySize)
	if err != nil {
		return nil, err
	}
	if err := s.connect(req.Context(), e, ch, req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.active[t.lane.stream] != nil || s.blocked[t.lane.stream] {
		s.mu.Unlock()
		return nil, ErrNoChannel
	}
	s.active[t.lane.stream] = t
	s.mu.Unlock()
	if err := s.send(s.toUpstream, data); err != nil {
		return nil, err
	}
	t.signal()
	// Preserve the common first-event timer, cancellation and settlement hooks.
	select {
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	case <-req.Context().Done():
		s.cancel()
		return nil, req.Context().Err()
	case <-t.abort:
		return nil, errStreamReadFail
	case first := <-t.frames:
		t.bytes.Add(-int64(len(first)))
		reader := &socketEventReader{ctx: req.Context(), turn: t, closed: make(chan struct{})}
		reader.load(first)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}, nil
	}
}

func (s *responseSocket) readUpstream() {
	defer s.cancel()
	configureSocketRead(s.upstream, responseWSMaxFrame)
	for {
		_ = s.upstream.SetReadDeadline(time.Now().Add(responseWSIdle))
		kind, raw, err := s.upstream.ReadMessage()
		if err != nil {
			return
		}
		var h struct {
			Type   string `json:"type"`
			Stream string `json:"stream_id"`
		}
		if kind != websocket.TextMessage || !utf8.Valid(raw) || json.Unmarshal(raw, &h) != nil || h.Type == "" {
			return
		}
		s.mu.Lock()
		turn := s.active[h.Stream]
		if s.blocked[h.Stream] {
			if responseSocketTerminal(h.Type) {
				if turn != nil {
					turn.receivedTerminal = true
				}
				delete(s.blocked, h.Stream)
			}
			s.mu.Unlock()
			continue
		}
		if turn == nil || turn.receivedTerminal {
			s.mu.Unlock()
			return
		}
		turn.receivedTerminal = responseSocketTerminal(h.Type)
		size := turn.bytes.Add(int64(len(raw)))
		forwarded := false
		if size <= responseWSQueuedBytes {
			select {
			case turn.frames <- raw:
				forwarded = true
			default:
			}
		}
		if !forwarded {
			// No response chunks from an overloaded lane can reach its next
			// turn. Discard to the upstream terminal before accepting it again.
			if !turn.receivedTerminal {
				s.blocked[h.Stream] = true
			}
			turn.fail()
		}
		s.mu.Unlock()
	}
}

func responseSocketTerminal(kind string) bool {
	switch kind {
	case "response.completed", "response.incomplete", "response.failed", "response.cancelled", "response.canceled", "error":
		return true
	}
	return false
}

// A bounded reader exposes WS JSON messages as complete events to the same
// native verifier as HTTP. No extra network connection or generation occurs.
type socketEventReader struct {
	turn     *responseTurn
	ctx      context.Context
	data     bytes.Buffer
	terminal bool
	once     sync.Once
	closed   chan struct{}
}

func (r *socketEventReader) load(raw []byte) {
	var h struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &h)
	r.terminal = responseSocketTerminal(h.Type)
	r.data.WriteString("data: ")
	_ = json.Compact(&r.data, raw)
	r.data.WriteString("\n\n")
}
func (r *socketEventReader) Read(p []byte) (int, error) {
	if r.data.Len() > 0 {
		return r.data.Read(p)
	}
	if r.terminal {
		return 0, io.EOF
	}
	if r.turn.failed.Load() {
		return 0, errStreamReadFail
	}
	select {
	case <-r.closed:
		return 0, io.ErrClosedPipe
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	case <-r.turn.session.ctx.Done():
		return 0, context.Canceled
	case <-r.turn.abort:
		return 0, errStreamReadFail
	case msg := <-r.turn.frames:
		r.turn.bytes.Add(-int64(len(msg)))
		r.load(msg)
		return r.data.Read(p)
	}
}
func (r *socketEventReader) Close() error { r.once.Do(func() { close(r.closed) }); return nil }

// Turn-local commitment. Upgrading a connection does not mark all subsequent
// response.create operations as delivered.
type responseSocketWriter struct {
	gin.ResponseWriter
	turn         *responseTurn
	header       http.Header
	status, size int
	written      bool
}

func (w *responseSocketWriter) Header() http.Header { return w.header }
func (w *responseSocketWriter) WriteHeader(code int) {
	if !w.written {
		w.status = code
	}
}
func (w *responseSocketWriter) WriteHeaderNow()                      {}
func (w *responseSocketWriter) Flush()                               {}
func (w *responseSocketWriter) Status() int                          { return w.status }
func (w *responseSocketWriter) Written() bool                        { return w.written }
func (w *responseSocketWriter) Size() int                            { return w.size }
func (w *responseSocketWriter) WriteString(data string) (int, error) { return w.Write([]byte(data)) }
func (w *responseSocketWriter) Write(raw []byte) (int, error) {
	if bytes.HasPrefix(raw, []byte(":")) {
		return len(raw), nil
	}
	data := raw
	if _, line, found := bytes.Cut(data, []byte("\ndata: ")); found {
		data = bytes.TrimSpace(line)
	}
	var event map[string]json.RawMessage
	if json.Unmarshal(data, &event) != nil || event == nil {
		return 0, errStreamReadFail
	}
	if w.status >= 400 {
		event["status"], _ = json.Marshal(w.status)
		event["type"] = json.RawMessage(`"error"`)
	}
	var kind string
	_ = json.Unmarshal(event["type"], &kind)
	if kind == "response.completed" {
		var resp struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(event["response"], &resp) != nil || !validResponseID(resp.ID) {
			return 0, errStreamReadFail
		}
		if err := w.turn.session.remember(resp.ID); err != nil {
			return 0, err
		}
	}
	if stream := w.turn.lane.stream; stream != "" {
		event["stream_id"], _ = json.Marshal(stream)
	}
	event["request_id"], _ = json.Marshal(w.header.Get("X-Request-Id"))
	msg, err := json.Marshal(event)
	if err != nil {
		return 0, err
	}
	w.written = true
	if err := w.turn.session.send(w.turn.session.toClient, msg); err != nil {
		return 0, err
	}
	w.size += len(msg)
	return len(raw), nil
}
