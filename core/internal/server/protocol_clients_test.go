package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type replaySample struct {
	Version, Path string
	Request       map[string]any
	Expect        struct {
		Path   string
		Fields []string
		Status int
	}
	Events []map[string]any
}

// Keep the actual clients and these short fixtures on one model/feature set.
func clientChannel(t *testing.T, srv *gin999, provider, model, base string) {
	t.Helper()
	w, _ := srv.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "fixture-" + provider, "provider": provider, "base_url": base, "api_key": "synthetic-upstream", "models": []string{model},
	})
	if w.Code != 201 {
		t.Fatalf("create %s channel: %d", provider, w.Code)
	}
	w, _ = srv.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{
		"model": model, "input_usd_per_1m": "2", "output_usd_per_1m": "6",
	})
	if w.Code != 200 {
		t.Fatalf("price for %s: %d", model, w.Code)
	}
	if provider != "openai-responses" {
		return
	}
	var profiles []map[string]any
	for _, op := range []string{"responses", "responses.ws", "responses.compact"} {
		features := []string{"tools", "tools.custom", "tools.web_search", "tools.web_search_preview", "tools.image_generation", "tools.tool_search", "tools.namespace", "parallel_tool_calls", "json_schema", "reasoning", "text.verbosity", "compaction", "include", "metadata", "prompt_cache_key", "prompt_cache_retention", "service_tier", "tool_output_parts", "image", "image_detail", "safety_identifier", "truncation", "ext.client_metadata", "item.compaction_trigger"}
		if op == "responses" {
			features = append(features, "stream", "stream_options")
		}
		if op == "responses.ws" {
			features = append(features, "prewarm", "previous_response_id", "multiplex")
		}
		p := responsesProfile(op, features...)
		p["model"] = model
		if op == "responses.ws" {
			p["max_streams"] = 4
		}
		profiles = append(profiles, p)
	}
	testProfile(t, srv, base, profiles...)
}

func replayProtocol(t *testing.T, name, provider, model, base string) {
	t.Helper()
	data, err := os.ReadFile("testdata/protocol/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture replaySample
	if json.Unmarshal(data, &fixture) != nil || fixture.Version == "" || len(fixture.Events) == 0 {
		t.Fatal("incomplete client fixture")
	}
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != fixture.Expect.Path {
			t.Errorf("upstream path=%s want=%s", r.URL.Path, fixture.Expect.Path)
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		for _, key := range fixture.Expect.Fields {
			if !reflect.DeepEqual(req[key], fixture.Request[key]) {
				t.Errorf("%s changed outgoing field %s", fixture.Version, key)
			}
		}
		if fixture.Request["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, event := range fixture.Events {
				payload, _ := json.Marshal(event)
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], payload)
				w.(http.Flusher).Flush()
			}
		} else {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(fixture.Events[0])
		}
	}))
	defer up.Close()
	srv, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, srv, name+"@example.com", "50")
	clientChannel(t, srv, provider, model, up.URL+base)
	w, _ := srv.do(t, "POST", fixture.Path, "invalid-synthetic-key", fixture.Request)
	if w.Code != 401 || calls.Load() != 0 {
		t.Fatalf("unauthorized dispatch %d status=%d", calls.Load(), w.Code)
	}
	w, out := srv.do(t, "POST", fixture.Path, key, fixture.Request)
	if w.Code != fixture.Expect.Status || calls.Load() != 1 {
		t.Fatalf("%s status=%d calls=%d", fixture.Version, w.Code, calls.Load())
	}
	got := []map[string]any{out}
	if fixture.Request["stream"] == true {
		got = nil
		scanner := bufio.NewScanner(w.Body)
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var event map[string]any
				if err := json.Unmarshal([]byte(data), &event); err != nil {
					t.Fatal(err)
				}
				got = append(got, event)
			}
		}
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(got, fixture.Events) {
		t.Errorf("%s client received changed events", fixture.Version)
	}
}

func TestP13CodexReplay(t *testing.T) {
	replayProtocol(t, "codex", "openai-responses", "gpt-4o-mini", "/v1")
}
func TestP13ClaudeCodeReplay(t *testing.T) {
	replayProtocol(t, "claude-code", "anthropic", "claude-sonnet-4-5-20250929", "/v1")
}
func TestP13SDKReplay(t *testing.T) {
	t.Run("OpenAI", func(t *testing.T) { replayProtocol(t, "sdk", "openai-responses", "gpt-4o-mini", "/v1") })
	t.Run("Google", func(t *testing.T) { replayProtocol(t, "google", "gemini", "gemini-2.5-flash", "/v1beta") })
}
