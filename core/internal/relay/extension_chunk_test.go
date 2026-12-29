package relay

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func chunkAdapter(t *testing.T) *compiledAdapter {
	t.Helper()
	m := adapterManifest{Driver: "mapping", Transport: "sse", Protocol: "openai.chat", Output: json.RawMessage(`{"format":"chat.completion.chunk"}`)}
	m.Operation = "chat.text"
	m.Features.Stream = true
	output, on, err := compileAdapterOutput(m)
	if err != nil || !on {
		t.Fatal("missing streaming declaration")
	}
	for _, edit := range []func(*adapterManifest){
		func(m *adapterManifest) { m.Features.Stream = false },
		func(m *adapterManifest) { m.Transport = "json" },
		func(m *adapterManifest) { m.Driver = "js" },
		func(m *adapterManifest) { m.Protocol = "openai.video" },
		func(m *adapterManifest) { m.Operation = "video.task" },
		func(m *adapterManifest) {
			m.Output = json.RawMessage(`{"format":"chat.completion.chunk","text":"other"}`)
		},
	} {
		bad := m
		edit(&bad)
		if _, _, err := compileAdapterOutput(bad); err == nil {
			t.Fatal("wrong manifest accepted")
		}
	}
	return &compiledAdapter{manifest: m, output: output, singleChoice: true}
}

func TestE02ChunkContract(t *testing.T) {
	ad := chunkAdapter(t)
	const prefix = `{"object":"chat.completion.chunk","id":"req","model":"m","choices":`
	const part = `{"index":0,"delta":{"content":"one"},"finish_reason":null}`
	const start = prefix + `[{"index":0,"delta":{"role":"assistant"}}]}`
	const body = prefix + `[` + part + `]}`
	const end = prefix + `[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	const counts = `"usage":{"completion_tokens":0,"prompt_tokens":3,"total_tokens":3}`
	const usage = prefix + `[],` + counts + `}`
	withCounts := func(s string) string { return strings.TrimSuffix(s, "}") + "," + counts + "}" }
	for name, frames := range map[string][]string{
		"switch ID":          {body, strings.Replace(end, `"req"`, `"other"`, 1)},
		"switch model":       {start, strings.Replace(body, `"m"`, `"other"`, 1)},
		"long identity":      {strings.Replace(start, `"req"`, `"`+strings.Repeat("x", 257)+`"`, 1)},
		"bad role":           {strings.Replace(start, "assistant", "user", 1)},
		"late role":          {body, start},
		"repeat role":        {start, start},
		"empty array":        {prefix + `[]}`},
		"missing delta":      {strings.Replace(body, `"delta"`, `"message"`, 1)},
		"wrong index":        {strings.Replace(body, `"index":0`, `"index":1`, 1)},
		"multi":              {prefix + "[" + part + "," + part + "]}"},
		"tool sidecar":       {strings.Replace(body, `"one"`, `"one","tool_calls":[]`, 1)},
		"mixed content":      {strings.Replace(body, `"one"`, `[{"text":"two"}]`, 1)},
		"outer failure":      {strings.Replace(body, `"id":`, `"success":false,"id":`, 1)},
		"error":              {body, `{"error":{"message":"no"}}`},
		"bad finish":         {body, strings.Replace(end, `"stop"`, `"tool_calls"`, 1)},
		"bad counters":       {body, end, strings.Replace(usage, `"total_tokens":3`, `"total_tokens":4`, 1)},
		"early usage":        {withCounts(body)},
		"usage without end":  {body, usage},
		"usage after inline": {body, withCounts(end), usage},
		"usage repeated":     {body, end, usage, usage},
		"empty counters":     {body, end, prefix + `[],"usage":{}}`},
		"data after end":     {body, end, body},
		"extra end":          {body, end, end},
	} {
		t.Run(name, func(t *testing.T) {
			call := ExtensionCall{adapter: ad}
			for i, raw := range frames {
				_, _, err := call.chatResponse(t.Context(), []byte(raw), "public", "client", true)
				if (err != nil) != (i == len(frames)-1) {
					t.Fatalf("frame %d: %v", i, err)
				}
			}
		})
	}
	for _, finish := range []string{"stop", "length", "content_filter"} {
		call := ExtensionCall{adapter: ad}
		for _, frame := range []string{start, body, strings.Replace(withCounts(end), "stop", finish, 1)} {
			out, _, err := call.chatResponse(t.Context(), []byte(frame), "public", "client", true)
			if err != nil || !json.Valid(out) || strings.Contains(string(out), `"req"`) {
				t.Fatalf("frame projection %v", err)
			}
			if strings.Contains(frame, "usage") && !strings.Contains(string(out), `"completion_tokens":0`) {
				t.Fatal("zero count lost")
			}
		}
	}
}

func TestE02ChunkIsolation(t *testing.T) {
	ad := chunkAdapter(t)
	for _, id := range []string{"stream-a", "stream-b"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			c := ExtensionCall{adapter: ad}
			for i := range 500 {
				text := fmt.Sprintf("%s-%d", id, i)
				in := fmt.Sprintf(`{"id":"private-%s","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":%q}}]}`, id, text)
				out, n, err := c.chatResponse(t.Context(), []byte(in), "public", id, true)
				if err != nil || n != len(text) || !strings.Contains(string(out), `"content":"`+text+`"`) || strings.Contains(string(out), "private") || c.worker != nil {
					t.Fatalf("bad event %d: %v", i, err)
				}
			}
		})
	}
}
