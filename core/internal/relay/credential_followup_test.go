package relay

import (
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestE04FollowupCredential(t *testing.T) {
	old := replicatePollInterval
	replicatePollInterval = time.Millisecond
	defer func() { replicatePollInterval = old }()
	for _, image := range []bool{false, true} {
		provider, model, cfg := "openai", "retrieval-v1", retrievalGrant(`"allow_split":true,"batch_size":1,"model_version":"retrieval-v1"`)
		if image {
			provider, model, cfg = "replicate", "mock/image", "{}"
		}
		t.Run(provider, func(t *testing.T) {
			ready := make(chan struct{})
			var calls atomic.Int32
			var g *mediaGateway
			g = newMediaGateway(t, provider, model, cfg, func(w http.ResponseWriter, r *http.Request) {
				<-ready
				w.Header().Set("Content-Type", "application/json")
				if calls.Add(1) == 1 {
					if err := g.DB.Exec("UPDATE channels SET credential_enc='rotated'").Error; err != nil {
						t.Error(err)
					}
				}
				if image && r.Method == "POST" {
					io.WriteString(w, `{"id":"pred-1","status":"processing"}`)
					return
				}
				if image {
					io.WriteString(w, `{"id":"pred-1","status":"succeeded","output":"https://fixture.invalid/1"}`)
					return
				}
				io.WriteString(w, `{"model":"retrieval-v1","data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":3}}`)
			})
			close(ready)
			path, body, want := "/v1/embeddings", `{"model":"alias","input":["a","b"],"dimensions":2}`, 503
			if image {
				path, body, want = "/v1/images/generations", `{"model":"alias","prompt":"hello"}`, 202
			}
			resp := g.post(t, t.Context(), path, "application/json", []byte(body))
			_, _ = io.Copy(io.Discard, resp.Body)
			if resp.StatusCode != want || calls.Load() != 1 {
				t.Fatalf("calls=%d status=%d want %d", calls.Load(), resp.StatusCode, want)
			}
			g.checkCost(t, "0")
		})
	}
}
