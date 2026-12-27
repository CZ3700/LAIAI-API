package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
)

func TestE05SparkCancellation(t *testing.T) {
	f := newMappedCloudRig(t, "spark_ws", "https://"+sparkTestHost, "fixtureApp|fixtureSecret|fixtureKey", wireMap{"public-chat": "SparkDesk-v3.5"})
	started, closed := make(chan struct{}, 1), make(chan error, 1)
	var writes atomic.Int32
	f.s.srv.relay.Client = sparkTestServer(t, func(c *websocket.Conn) {
		if writes.Add(1) != 1 {
			return
		}
		started <- struct{}{}
		_, _, err := c.ReadMessage()
		closed <- err
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := `{"model":"public-chat","max_tokens":64,"stream":true,"messages":[{"role":"system","content":"翻译"},{"role":"user","content":"起始"},{"role":"assistant","content":"开头"},{"role":"user","content":"继续"}]}`
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	r.Header.Set("Authorization", "Bearer "+f.key)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.s.engine.ServeHTTP(w, r) }()
	select {
	case <-started:
	case <-done:
		t.Fatalf("request finished before the first write %d", w.Code)
	case <-time.After(4 * time.Second):
		t.Fatal("no upstream request")
	}
	cancel()
	select {
	case err := <-closed:
		var timeout net.Error
		if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
			t.Fatal("peer did not observe closure")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("upstream WebSocket remained active")
	}
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("handler did not release the canceled request")
	}
	if writes.Load() != 1 || strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal("canceled request replayed or reported complete")
	}
	var active int64
	if err := f.s.srv.db.Model(&ledger.Hold{}).Where("status=?", ledger.HoldActive).Count(&active).Error; err != nil || active != 0 {
		t.Fatalf("canceled request left active holds %d err=%v", active, err)
	}
}

func TestE05SparkChannelChanges(t *testing.T) {
	f := newMappedCloudRig(t, "spark_ws", "https://"+sparkTestHost, "fixtureApp|fixtureSecret|fixtureKey", wireMap{"public-chat": "SparkDesk-v3.5"})
	path := fmt.Sprintf("/api/admin/channels/%d", f.id)
	for _, change := range []wireMap{
		{"api_key": "plain-bearer"}, {"model_sync_enabled": true}, {"base_url": "https://other.invalid"},
		{"converter": "none"}, {"upstream_path": "/alt"}, {"proxy": "http://proxy.invalid"},
		{"header_override": `{"X-Other":"abc"}`}, {"param_override": `{"top_p":0.5}`},
	} {
		if w, _ := f.s.doAdmin(t, http.MethodPut, path, change); w.Code != 400 {
			t.Errorf("unexpected channel change status %d", w.Code)
		}
	}
	if w, _ := f.s.doAdmin(t, http.MethodPost, path+"/credentials", wireMap{"api_key": "plain"}); w.Code != 400 {
		t.Errorf("wrong credential accepted %d", w.Code)
	}
	if w, _ := f.s.doAdmin(t, http.MethodPost, path+"/credentials", wireMap{"api_key": "second|fixture|key"}); w.Code != 201 {
		t.Errorf("valid credential rejected %d", w.Code)
	}
}

const sparkTestHost = "spark-api.xf-yun.com"

// Check the vendor wire contract with a TLS server whose listener is the
// only possible destination. No test credential can leave this process.
func sparkTestAuth(r *http.Request) bool {
	q := r.URL.Query()
	date := q.Get("date")
	when, err := http.ParseTime(date)
	if err != nil || time.Since(when).Abs() > time.Minute || r.Host != sparkTestHost || r.URL.Path != "/v3.5/chat" || q.Get("host") != r.Host || len(q) != 3 || r.Method != "GET" || r.Header.Get("Authorization") != "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte("fixtureSecret"))
	fmt.Fprintf(mac, "host: %s\ndate: %s\nGET %s HTTP/1.1", r.Host, date, r.URL.Path)
	expect := fmt.Sprintf(`api_key="fixtureKey", algorithm="hmac-sha256", headers="host date request-line", signature="%s"`, base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	got, err := base64.StdEncoding.DecodeString(q.Get("authorization"))
	return err == nil && hmac.Equal(got, []byte(expect))
}

func sparkTestServer(t *testing.T, response func(*websocket.Conn)) *http.Client {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sparkTestAuth(r) {
			t.Error("invalid signed Spark request")
			w.WriteHeader(401)
			return
		}
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error("upgrade failed")
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var req struct {
			Header    map[string]string
			Parameter struct {
				Chat struct {
					Domain string
					Max    int `json:"max_tokens"`
					Tools  []struct {
						Type   string
						Search struct{ Enable *bool } `json:"web_search"`
					}
				}
			}
			Payload struct {
				Message struct{ Text []map[string]string }
			}
		}
		if c.ReadJSON(&req) != nil {
			t.Error("bad request payload")
			return
		}
		chat := req.Parameter.Chat
		if req.Header["app_id"] != "fixtureApp" || chat.Domain != "generalv3.5" || chat.Max != 64 || len(chat.Tools) != 1 || chat.Tools[0].Type != "web_search" || chat.Tools[0].Search.Enable == nil || *chat.Tools[0].Search.Enable {
			t.Error("invalid request settings")
			return
		}
		messages := req.Payload.Message.Text
		if len(messages) != 4 || messages[0]["role"] != "system" || messages[2]["role"] != "assistant" || messages[3]["content"] != "继续" {
			t.Error("lost conversation context")
			return
		}
		response(c)
	}))
	t.Cleanup(srv.Close)
	client := *srv.Client()
	tr := client.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.ServerName = "example.com"
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != sparkTestHost+":443" {
			return nil, errors.New("unexpected Spark test destination")
		}
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	client.Transport = tr
	return &client
}

func sparkTestFrame(status, seq int, content string) wireMap {
	payload := wireMap{"choices": wireMap{"status": status, "seq": seq, "text": []wireMap{{"role": "assistant", "index": 0, "content": content}}}}
	if status == 2 {
		payload["usage"] = wireMap{"text": wireMap{"prompt_tokens": 11, "completion_tokens": 7, "total_tokens": 18, "question_tokens": 2}}
	}
	return wireMap{"header": wireMap{"sid": "vendor-hidden-id", "status": status, "code": 0}, "payload": payload}
}

func TestE05SparkGateway(t *testing.T) {
	const url = "/v1/chat/completions"
	f := newMappedCloudRig(t, "spark_ws", "https://"+sparkTestHost, "fixtureApp|fixtureSecret|fixtureKey", wireMap{"public-chat": "SparkDesk-v3.5"})
	var writes atomic.Int32
	var fail atomic.Bool
	f.s.srv.relay.Client = sparkTestServer(t, func(c *websocket.Conn) {
		writes.Add(1)
		if err := c.WriteJSON(sparkTestFrame(0, 0, "前")); err != nil {
			t.Error("write initial response")
			return
		}
		if fail.Load() {
			return
		}
		_ = c.WriteJSON(sparkTestFrame(1, 1, "中"))
		_ = c.WriteJSON(sparkTestFrame(2, 2, "后"))
	})
	send := func(stream, hide, tool bool) *httptest.ResponseRecorder {
		req := wireMap{"model": "public-chat", "max_tokens": 64, "stream": stream, "messages": []wireMap{
			{"role": "system", "content": "翻译"}, {"role": "user", "content": "起始"}, {"role": "assistant", "content": "开头"}, {"role": "user", "content": "继续"},
		}}
		if stream {
			req["stream_options"] = wireMap{"include_usage": !hide}
		}
		if tool {
			req["tools"] = []wireMap{{"type": "function", "function": wireMap{"name": "read", "parameters": wireMap{"type": "object"}}}}
		}
		return vendorRequest(t, f.s, url, f.key, req, nil)
	}
	if w := send(false, false, true); w.Code != 400 || writes.Load() != 0 {
		t.Errorf("unsupported tool dispatched or not rejected, status=%d writes=%d", w.Code, writes.Load())
	}
	for i := 0; i < 3; i++ {
		stream, hide := i > 0, i == 2
		w := send(stream, hide, false)
		body := w.Body.String()
		if stream && (w.Result().Header.Get("Content-Type") != "text/event-stream" || w.Result().Header.Get("Cache-Control") != "no-cache") {
			t.Errorf("missing event stream headers %q", w.Result().Header.Get("Content-Type"))
		}
		if w.Code != 200 || !strings.Contains(body, `"model":"public-chat"`) || !strings.Contains(body, "前") || !strings.Contains(body, "中") || !strings.Contains(body, "后") ||
			strings.Count(body, "[DONE]") != min(i, 1) || strings.Contains(body, `"prompt_tokens":11`) == hide || !strings.Contains(body, `"finish_reason":"stop"`) ||
			strings.Contains(body, "vendor-hidden-id") || strings.Contains(body, "fixture") || writes.Load() != int32(i+1) {
			t.Fatalf("incomplete Spark delivery variant=%d status=%d writes=%d n=%d", i, w.Code, writes.Load(), len(body))
		}
	}
	db := f.s.srv.db
	var captures []ledger.JournalEntry
	if err := db.Where("kind=?", ledger.KindCapture).Find(&captures).Error; err != nil || len(captures) != 3 {
		t.Fatalf("captures=%d err=%v", len(captures), err)
	}
	for _, entry := range captures {
		// 11 input tokens at 2 per million, 7 output tokens at 6.
		if !entry.Delta.Equal(decimal.New(-64, -6)) {
			t.Errorf("unexpected capture %s", entry.Delta)
		}
	}
	fail.Store(true)
	w := send(true, false, false)
	if s := w.Body.String(); writes.Load() != 4 || !strings.Contains(s, "前") || strings.Contains(s, `"finish_reason":"stop"`) || strings.Contains(s, "[DONE]") {
		t.Errorf("partial output must stop without replay or success, status=%d writes=%d", w.Code, writes.Load())
	}
	w = send(false, false, false)
	if w.Code != 502 || writes.Load() != 5 || strings.Contains(w.Body.String(), "前") {
		t.Errorf("truncated JSON response status=%d writes=%d", w.Code, writes.Load())
	}
	if drift, err := ledger.CheckDrift(db); err != nil || len(drift) > 0 {
		t.Fatal("Spark ledger drift")
	}
	var open int64
	if err := db.Model(&ledger.Hold{}).Where("status=?", ledger.HoldActive).Count(&open).Error; err != nil || open != 0 {
		t.Errorf("left active holds %d err=%v", open, err)
	}
}
