package relay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

var errSparkTransport = errors.New("relay: Spark WebSocket transport failed")

// The signed URL only exists at the dial boundary. Do not propagate a
// handshake error, request, cookie, redirect or provider message to a log.
func sparkSignedURL(path string, k sparkKey, now time.Time) string {
	host := strings.TrimPrefix(sparkRoot, "https://")
	date := now.UTC().Format(http.TimeFormat)
	mac := hmac.New(sha256.New, []byte(k.secret))
	_, _ = io.WriteString(mac, "host: "+host+"\ndate: "+date+"\nGET "+path+" HTTP/1.1")
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	auth := `api_key="` + k.key + `", algorithm="hmac-sha256", headers="host date request-line", signature="` + sig + `"`
	q := url.Values{"host": {host}, "date": {date}, "authorization": {base64.StdEncoding.EncodeToString([]byte(auth))}}
	return "wss://" + host + path + "?" + q.Encode()
}

func (a *sparkAdapter) exchange(client *http.Client, req *http.Request, credential string) (*http.Response, bool, error) {
	defer req.Body.Close()
	k, ok := sparkCredential(credential)
	if !ok || req.URL.String() != sparkRoot+a.model.path || client == nil {
		return nil, false, errSparkTransport
	}
	tr, ok := client.Transport.(*http.Transport)
	if !ok || tr == nil || tr.Proxy != nil || tr.DialContext == nil {
		return nil, false, errSparkTransport
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, NetDialContext: tr.DialContext}
	if tr.TLSClientConfig != nil {
		dialer.TLSClientConfig = tr.TLSClientConfig.Clone()
		dialer.TLSClientConfig.NextProtos = []string{"http/1.1"}
	}
	ctx := req.Context()
	conn, reply, err := dialer.DialContext(ctx, sparkSignedURL(a.model.path, k, time.Now()), nil)
	if err != nil {
		if reply != nil {
			if reply.Body != nil {
				_ = reply.Body.Close()
			}
			switch reply.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
				return &http.Response{StatusCode: reply.StatusCode, Header: make(http.Header), Body: http.NoBody}, false, nil
			}
		}
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, errSparkTransport
	}
	conn.SetReadLimit(1 << 20)
	b := &sparkBody{conn: conn}
	b.stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	// The connection carries exactly one user request. From the first write
	// attempt, loss of a receipt no longer means the request can be replayed.
	msg := a.body
	msg.Header = map[string]string{"app_id": k.app}
	data, err := json.Marshal(msg)
	a.body = sparkMessage{}
	if err != nil || ctx.Err() != nil {
		b.Close()
		return nil, false, errSparkTransport
	}
	if err = conn.WriteMessage(websocket.TextMessage, data); err != nil {
		b.Close()
		return nil, true, errSparkTransport
	}
	// A 2xx response here represents an open transport. The common Chat path
	// only accepts the delivery after the protocol reader proves completion.
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/x-ndjson"}}, Body: b}, true, nil
}

// Read one bounded frame at a time. No reader goroutine, queue, or scanner
// runs ahead of the normal downstream backpressure and cancellation logic.
type sparkBody struct {
	conn    *websocket.Conn
	stop    func() bool
	state   sparkState
	pending []byte
}

func (b *sparkBody) Close() error {
	b.stop()
	return b.conn.Close()
}

func (b *sparkBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(b.pending) == 0 {
		if b.state.done {
			return 0, io.EOF
		}
		mt, raw, err := b.conn.ReadMessage()
		if err != nil {
			return 0, errMissingTerminal
		}
		if mt != websocket.TextMessage {
			return 0, errInvalidOutput
		}
		item, err := b.state.accept(raw)
		if err != nil {
			return 0, err
		}
		b.pending, err = json.Marshal(item)
		if err != nil {
			return 0, errInvalidOutput
		}
		b.pending = append(b.pending, '\n')
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}
