package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestE02SignedChatChunks(t *testing.T) {
	var calls atomic.Int32
	const start = `{"object":"chat.completion.chunk","id":"private-up","model":"private-model","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`
	const text = `{"object":"chat.completion.chunk","id":"private-up","model":"private-model","choices":[{"index":0,"delta":{"content":"见🌱"},"finish_reason":null}]}`
	const stop = `{"object":"chat.completion.chunk","id":"private-up","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	const usage = `{"object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":0,"total_tokens":3}}`
	const plain = `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"JSON"},"finish_reason":"stop"}]}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in struct {
			Stream *bool
			Turns  []struct{ Content string }
		}
		if r.Method != "POST" || r.URL.Path != "/v1/generate" || r.Header.Get("Authorization") != "Bearer upstream-key-1" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Stream == nil || len(in.Turns) != 1 {
			t.Error("incorrect upstream input")
			w.WriteHeader(400)
			return
		}
		if !*in.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, plain)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frames := []string{start, text, stop, usage, "[DONE]"}
		switch in.Turns[0].Content {
		case "late":
			frames[2] = strings.Replace(stop, "private-up", "other-up", 1)
		case "mixed":
			frames[1] = strings.Replace(text, `"delta":{`, `"delta":{"tool_calls":[{"id":"hidden-tool"}],`, 1)
		case "tail":
			frames = frames[:4]
		case "implicit":
			frames = []string{start, text, "[DONE]"}
		}
		for _, frame := range frames {
			fmt.Fprintf(w, "data: %s\r\n\r\n", frame)
		}
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	mark := func(m map[string]any) { m["output"] = map[string]any{"format": "chat.completion.chunk"} }
	f.post(t, "", "", f.singleChoicePackage(t, false, mark), 400)
	id := f.publish(t, f.singleChoicePackage(t, true, mark), "")
	f.switchVersion(t, id, "activate", 0, 200)
	if calls.Load() != 0 {
		t.Fatal("trial reached a live destination")
	}
	for i, mode := range []string{"full", "json", "mixed", "late", "tail", "full", "implicit", "full"} {
		in := textInput()
		in["stream"] = mode != "json"
		in["messages"] = []any{map[string]string{"role": "user", "content": mode}}
		r := f.chat(t, "", in)
		out := r.Body.String()
		if calls.Load() != int32(i+1) || strings.Contains(out, "private-") || strings.Contains(out, "other-up") || strings.Contains(out, "hidden-tool") {
			t.Fatalf("%s dispatch or projection, %d calls", mode, calls.Load())
		}
		switch mode {
		case "full":
			for _, part := range []string{`"model":"fx-model"`, `"role":"assistant"`, `"content":"见🌱"`, `"finish_reason":"stop"`, `"choices":[]`, `"completion_tokens":0`, `"total_tokens":3`, `data: [DONE]`} {
				if r.Code != 200 || !strings.Contains(out, part) {
					t.Fatalf("%s response %d lacks %s", mode, r.Code, part)
				}
			}
			if strings.Count(out, `"role":"assistant"`) != 1 || strings.Count(out, "[DONE]") != 1 {
				t.Fatal("repeated role or terminal")
			}
		case "json":
			if r.Code != 200 || !json.Valid(r.Body.Bytes()) || !strings.Contains(out, `"content":"JSON"`) {
				t.Errorf("non-stream %d", r.Code)
			}
		case "mixed":
			if r.Code < 400 || strings.Contains(out, "见🌱") || strings.Contains(out, "[DONE]") {
				t.Errorf("mixed accepted %d", r.Code)
			}
		case "late", "tail", "implicit":
			if !strings.Contains(out, "见🌱") || strings.Contains(out, "[DONE]") {
				t.Errorf("%s reported complete or lost accepted content %d", mode, r.Code)
			}
		}
	}
}
