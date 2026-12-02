package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRunSmokeMultiProtocolEndToEnd(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && (r.URL.Path == "/v1/balance" || r.URL.Path == "/v1/user/balance"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"remain_balance":99.5,"used_balance":0.5}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o","object":"model"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/models":
			if r.Header.Get("x-goog-api-key") == "" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if stream, _ := body["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"pong\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"pong"}}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/responses":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if stream, _ := body["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"response","status":"completed","usage":{"input_tokens":5,"output_tokens":3}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/messages":
			if r.Header.Get("x-api-key") == "" || r.Header.Get("anthropic-version") == "" {
				http.Error(w, "missing headers", http.StatusBadRequest)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if stream, _ := body["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"type":"message","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":6,"output_tokens":2}}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1") && (strings.Contains(r.URL.Path, ":generateContent") || strings.Contains(r.URL.Path, ":streamGenerateContent") || r.URL.Path == "/v1/interactions"):
			if r.Header.Get("x-goog-api-key") == "" {
				http.Error(w, "missing key", http.StatusUnauthorized)
				return
			}
			if strings.Contains(r.URL.Path, ":streamGenerateContent") {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":6,"candidatesTokenCount":2}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/embeddings":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1]}],"usage":{"prompt_tokens":4}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/rerank":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.9}],"usage":{"total_tokens":8}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/images/generations":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"url":"https://example.com/img.png"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3AUDIO"))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/video/generations":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"task_smoke_1","task_id":"task_smoke_1","status":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/video/generations/task_smoke_1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"task_smoke_1","task_id":"task_smoke_1","status":"queued"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/video/generations/task_smoke_1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"task_smoke_1","task_id":"task_smoke_1","status":"cancelled"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	results, failed := runSmoke(smokeConfig{
		BaseURL:        srv.URL,
		APIKey:         "sk-laiai-smoke",
		Timeout:        5 * time.Second,
		CheckAccount:   true,
		Models:         "gpt-4o",
		ResponsesModel: "gpt-4o",
		AnthropicModel: "claude-opus-4-6",
		GeminiModel:    "gemini-2.5-pro",
		EmbedModel:     "text-embedding-3-small",
		RerankModel:    "qwen3-rerank",
		ImageModel:     "gpt-image-2.5-flare",
		TTSModel:       "tts-1",
		VideoModel:     "doubao-seedance-2-5",
	})
	if failed != 0 || len(results) != 18 {
		t.Fatalf("runSmoke got len=%d failed=%d results=%+v", len(results), failed, results)
	}
	for _, r := range results {
		if !r.OK {
			t.Fatalf("expected smoke check %+v to pass", r)
		}
	}
}
