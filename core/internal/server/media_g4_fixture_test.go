//go:build unix && g4restart

package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const g4HookSecret = "synthetic-g4-hook"

type g4Fixture struct {
	name, point, base string
	hookSecret        string
	blocked, drained  chan struct{}

	mu                               sync.Mutex
	posts, polls, cancels, downloads int
	path, sid                        string
	hooks                            []g4Receipt
	bad                              bool
}

type g4Receipt struct {
	event, id, status, result string
}

func (f *g4Fixture) media() []byte {
	return bytes.Repeat([]byte("g4-fixture-v1\x00"+f.name), 64)
}

func (f *g4Fixture) result(status, event string) string {
	body := map[string]any{"id": "remote-" + f.name, "status": status}
	if event != "" {
		body["event_id"] = event
		body["safety_identifier"] = f.sid
	}
	if status == "succeeded" {
		body["content"] = map[string]string{"video_url": f.base + "/file/" + f.name}
		body["usage"] = map[string]int{"completion_tokens": 1000}
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

func (f *g4Fixture) webhook(req *http.Request, raw []byte) {
	var payload struct {
		ID, Status string
		Result     string `json:"result_url"`
	}
	stamp := req.Header.Get("X-LAIAI-Timestamp")
	key := f.hookSecret
	if key == "" {
		key = g4HookSecret
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(stamp + "."))
	mac.Write(raw)
	expected := "t=" + stamp + ",v1=" + hex.EncodeToString(mac.Sum(nil))
	event := req.Header.Get("X-Event-ID")
	if json.Unmarshal(raw, &payload) != nil || stamp == "" || req.Header.Get("X-LAIAI-Signature") != expected ||
		event == "" || req.Header.Get("X-Task-ID") != payload.ID ||
		req.Header.Get("X-Event") != map[string]string{"failed": "task.failed", "succeeded": "task.completed"}[payload.Status] {
		f.bad = true
	}
	f.hooks = append(f.hooks, g4Receipt{event, payload.ID, payload.Status, payload.Result})
}

// Record the actual provider POST before releasing any response. The same
// fixture runs as customer webhook and file host on distinct guarded paths.
func (f *g4Fixture) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	f.mu.Lock()
	defer f.mu.Unlock()
	hold := func() {
		close(f.blocked)
		defer close(f.drained)
		select {
		case <-r.Context().Done():
		case <-time.After(6 * time.Second):
			f.bad = true
		}
	}
	if err != nil || r.Header.Get("X-G4-Session") != "" {
		f.bad = true
	}
	const path = "/contents/generations/tasks"
	switch {
	case r.Method == "POST" && r.URL.Path == "/hook/"+f.name:
		f.webhook(r, raw)
		if f.point == "delivering" && len(f.hooks) == 1 {
			hold()
			return
		}
		w.WriteHeader(204)
	case r.Method == "GET" && r.URL.Path == "/file/"+f.name:
		f.downloads++
		if r.Header.Get("Authorization") != "" {
			f.bad = true
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(f.media())
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, path):
		f.posts++
		var body struct {
			Callback string `json:"callback_url"`
			SID      string `json:"safety_identifier"`
			Content  []struct{ Text string }
		}
		if json.Unmarshal(raw, &body) != nil || len(body.Content) != 1 || body.Content[0].Text != f.name ||
			f.posts != 1 || body.SID == "" {
			f.bad = true
		}
		u, err := url.Parse(body.Callback)
		if err != nil || u.Query().Get("dispatch") == "" || u.Query().Get("sig") == "" {
			f.bad = true
		} else {
			f.path, f.sid = u.RequestURI(), body.SID
		}
		switch f.point {
		case "dispatching":
			if f.posts == 1 {
				hold()
			}
		case "timeout":
			w.WriteHeader(202)
			w.(http.Flusher).Flush()
			if f.posts == 1 {
				hold()
			}
		case "unknown":
			w.WriteHeader(503)
		default:
			fmt.Fprintf(w, `{"id":"remote-%s"}`, f.name)
		}
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, path+"/remote-"+f.name):
		f.polls++
		if f.point == "running" && f.polls == 1 {
			hold()
		} else if f.point == "materializing" && f.polls == 1 {
			fmt.Fprintf(w, `{"id":"remote-%s","status":"succeeded"}`, f.name)
		} else {
			io.WriteString(w, f.result("succeeded", ""))
		}
	case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, path+"/remote-"+f.name):
		f.cancels++
		w.WriteHeader(202)
	default:
		f.bad = true
		w.WriteHeader(404)
	}
}

// Replay the signed URL actually seen on the wire. Only the loopback
// origin changes when the gateway process restarts.
func (f *g4Fixture) callback(t *testing.T, child *g4Child, status, event string) {
	t.Helper()
	f.mu.Lock()
	path, raw := f.path, f.result(status, event)
	f.mu.Unlock()
	if !strings.HasPrefix(path, "/api/v1/relay/vendor-callback/") {
		t.Fatal("G4_ERROR missing signed callback path")
	}
	child.request("POST", path, "", "", raw).check(t, 200)
}

func (f *g4Fixture) checkDelivery(t *testing.T, id, event, status, result string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bad || (f.point == "cancel_pending" && f.cancels != 1) || (f.point != "cancel_pending" && f.cancels != 0) {
		t.Fatal("G4_ERROR unexpected upstream request, leaked header or invalid hook")
	}
	for _, receipt := range f.hooks {
		if receipt != (g4Receipt{event, id, status, result}) {
			t.Fatal("G4_ERROR customer event mismatch")
		}
	}
}
