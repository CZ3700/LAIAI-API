package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type hostSocket struct {
	action, ref, path, upstream, auth, event string
}

func (tc hostSocket) matches(event wireMap) bool {
	if event["type"] != tc.event {
		return false
	}
	if tc.action == "realtime" {
		want, ok := hostObject([]byte(rtDoneFixture))
		return ok && reflect.DeepEqual(event, want)
	}
	requestID, _ := event["request_id"].(string)
	want, ok := hostObject([]byte(strings.Replace(protocolResponseOK, "private-model", "test-model", 1)))
	return ok && strings.HasPrefix(requestID, "log_") && reflect.DeepEqual(event, wireMap{
		"type": "response.completed", "request_id": requestID, "response": want,
	})
}

func (tc hostSocket) dial(t *testing.T, target, key, scenario string) (int, string) {
	t.Helper()
	header := http.Header{"Cookie": {"test=private"}}
	if key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	dial := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	c, h, err := dial.DialContext(t.Context(), wsURL(target, tc.path), header)
	if h == nil {
		t.Fatalf("missing handshake %v", err)
	}
	defer h.Body.Close()
	if err != nil {
		raw, e := io.ReadAll(h.Body)
		if e != nil || !hostError(raw) || bytes.Contains(raw, []byte("synthetic-private")) {
			t.Fatalf("bad handshake error %d", h.StatusCode)
		}
		return h.StatusCode, "handshake_error"
	}
	defer c.Close()
	if h.StatusCode != 101 || scenario == "unauthorized" {
		t.Fatalf("unexpected upgrade %d", h.StatusCode)
	}
	_ = c.SetWriteDeadline(time.Now().Add(4 * time.Second))
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	if tc.action == "realtime" {
		if err := c.WriteJSON(wireMap{"type": "response.create"}); err != nil {
			t.Fatal(err)
		}
	} else {
		wsCreate(t, c, "", "hello", "")
	}
	kind, payload, err := c.ReadMessage()
	event, ok := hostObject(payload)
	if err != nil || kind != websocket.TextMessage || !ok {
		t.Fatalf("missing response event %s %v", scenario, err)
	}
	if scenario == "success" {
		if !tc.matches(event) {
			t.Fatal("missing valid final event")
		}
		return h.StatusCode, "event"
	}
	if event["type"] != "error" || !hostError(payload) || bytes.Contains(payload, []byte("synthetic-private")) {
		t.Fatal("missing sanitized error event")
	}
	return h.StatusCode, fmt.Sprintf("error_%v", event["status"])
}

func TestE05HostSocket(t *testing.T) {
	hostProofOptIn(t)
	for _, tc := range []hostSocket{
		{"responses.ws", "/v1/responses", "/v1/responses", "/responses", "Bearer sk-upstream-secret", "response.completed"},
		{"realtime", "/v1/realtime", "/v1/realtime?model=gpt-realtime", "/realtime?model=gpt-realtime", "Bearer sk-upstream", "response.done"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			var calls atomic.Int32
			var state atomic.Pointer[string]
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				scenario := state.Swap(nil)
				if scenario == nil || req.URL.RequestURI() != tc.upstream || req.Header.Get("Authorization") != tc.auth || req.Header.Get("Cookie") != "" || !websocket.IsWebSocketUpgrade(req) {
					t.Errorf("wrong upstream handshake %s", req.URL.RequestURI())
					w.WriteHeader(400)
					return
				}
				if *scenario == "upstream_failure" {
					http.Error(w, "synthetic-private", 502)
					return
				}
				upgrader := websocket.Upgrader{}
				c, err := upgrader.Upgrade(w, req, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				var event wireMap
				if c.ReadJSON(&event) != nil || event["type"] != "response.create" || (tc.action == "responses.ws" && event["input"] != "hello") {
					t.Error("missing create")
					return
				}
				reply := rtDoneFixture
				if tc.action == "responses.ws" {
					reply = `{"type":"response.completed","response":` + protocolResponseOK + "}"
				}
				if err := c.WriteMessage(websocket.TextMessage, []byte(reply)); err != nil {
					t.Error(err)
				}
				_, _, _ = c.ReadMessage()
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL+"/video", 300)
			if tc.action == "realtime" {
				setupRealtimeChannel(t, r.app, up.URL, "gpt-realtime")
			} else {
				setupResponsesChannel(t, r.app, up.URL)
				testProfile(t, r.app, up.URL, responsesProfile("responses.ws", "prewarm", "previous_response_id"))
			}
			for _, enabled := range []bool{true, false} {
				if !enabled {
					mediaSQL(t, r.db, "UPDATE channels SET status=0")
				}
				app := mediaServer(t, r.peer, "gateway")
				exerciseVendorIngress(t, app, func(t *testing.T, target string) {
					transport := hostPlane(t)
					scenarios := []string{"success", "unauthorized", "upstream_failure"}
					if !enabled {
						scenarios = []string{"unsupported"}
					}
					for _, scenario := range scenarios {
						t.Run(scenario, func(t *testing.T) {
							before, total := calls.Load(), hostLedger(t, r)
							key := r.key
							if scenario == "unauthorized" {
								key = ""
							}
							if scenario == "success" || scenario == "upstream_failure" {
								state.Store(&scenario)
							}
							code, result := tc.dial(t, target, key, scenario)
							wantCode, wantResult, transmissions, captures, releases := 401, "handshake_error", 0, 0, 0
							switch scenario {
							case "success":
								wantCode, wantResult, transmissions, captures = 101, "event", 1, 1
							case "unsupported":
								wantCode = 503
								if tc.action == "responses.ws" {
									wantCode, wantResult = 101, "error_400"
								}
							case "upstream_failure":
								wantCode, transmissions = 502, 1
								if tc.action == "responses.ws" {
									wantCode, wantResult, releases = 101, "error_502", 1
								}
							}
							after := waitForHostLedger(t, r, total.Captures+captures, total.Releases+releases, 3*time.Second)
							row := hostProof{transport, "GET", tc.ref, tc.action, scenario, code, result, int(calls.Load() - before), after.Captures - total.Captures, after.Releases - total.Releases}
							if state.Swap(nil) != nil || row.Calls != transmissions || captures != row.Captures || releases != row.Releases || wantCode != code || wantResult != result {
								t.Fatalf("wrong socket outcome %+v", row)
							}
							row.emit(t)
						})
					}
				})
			}
		})
	}
}
