package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestE08IngressWithoutRecorder(t *testing.T) {
	const chat = `{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"ok","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 30)
	setupChannelAndPrice(t, rig.app, up.URL)
	for _, mode := range []string{"missing", "closed"} {
		t.Run(mode, func(t *testing.T) {
			app := rig.app
			if mode == "closed" {
				app = rig.other
				app.srv.relay.Entrance = admission.NewEntrance(1, admission.Policy{})
			}
			rl := app.srv.relay
			rl.Rec.Close()
			if mode == "missing" {
				rl.Rec = nil
			}
			for _, tc := range []struct {
				method, path, key, body string
				status                  int
			}{
				{"POST", "/v1/chat/completions", rig.key, chat, 200},
				{"POST", "/v1/chat/completions", rig.key, "{", 400},
				{"POST", "/v1/embeddings", rig.key, "{", 400},
				{"POST", "/v1/chat/completions", "", chat, 401},
				{"GET", "/v1/models", rig.key, "", 200},
			} {
				w, _ := mediaReq(app, tc.method, tc.path, tc.key, tc.body, nil)
				if w.Code != tc.status {
					t.Fatalf("%s got status %d, want %d", tc.path, w.Code, tc.status)
				}
			}
			m := rl.Metrics()
			counts, _ := m["ingress"].(map[string]int64)
			if counts["requests"] != 4 || counts["client_errors"] != 3 || counts["server_errors"] != 0 ||
				m["log_drops"] != int64(3) || m["attempt_drops"] != int64(1) {
				t.Fatalf("ingress=%v lost aggregates=%v attempts=%v", counts, m["log_drops"], m["attempt_drops"])
			}
			var n int64
			if err := rig.peer.Table("logs").Count(&n).Error; err != nil || n != 0 {
				t.Fatalf("unexpected aggregate rows=%d err=%v", n, err)
			}
		})
	}
}

func TestE08IngressBeforeAdmission(t *testing.T) {
	rl := &relay.Relay{Entrance: admission.NewEntrance(1, admission.Policy{})}
	r := gin.New()
	r.Use(maxInflightMiddleware(rl))
	r.POST("/v1/responses", func(c *gin.Context) { c.Status(http.StatusServiceUnavailable) })
	r.GET("/v1/tasks/:id", func(c *gin.Context) { c.Status(http.StatusNotFound) })
	r.POST("/v1/responses/:id/cancel", func(c *gin.Context) { c.Status(http.StatusBadRequest) })
	request := func(method, path string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != status {
			t.Fatalf("status %d, want %d", w.Code, status)
		}
	}
	release, ok := rl.Entrance.Take(t.Context(), 0, "interactive")
	if !ok {
		t.Fatal("failed to occupy capacity")
	}
	request("POST", "/v1/responses", 429)
	release()
	request("POST", "/v1/responses", 503)
	request("GET", "/v1/tasks/id", 404)
	request("POST", "/v1/responses/id/cancel", 400)
	m := rl.Metrics()
	counts, _ := m["ingress"].(map[string]int64)
	rejected, _ := m["rejected"].(map[string]int64)
	if counts["requests"] != 2 || counts["client_errors"] != 1 || counts["server_errors"] != 1 ||
		rejected["capacity_or_rate"] != 1 || rejected["unavailable"] != 1 || m["log_drops"] != int64(0) {
		t.Fatalf("unexpected denominator %v rejections %v", counts, rejected)
	}
}
