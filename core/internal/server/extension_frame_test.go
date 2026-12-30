package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestE02MixedFrameChecks(t *testing.T) {
	frame := func(index int, label, stop string) string {
		return fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"%s-%d\"},\"finish_reason\":%q}]}\n\n", label, index, stop)
	}
	a, b, end := frame(1, "own", ""), frame(2, "own", "stop"), "data: [DONE]\n\n"
	for i, sample := range []struct {
		data, verdict string
		prefix        int
	}{
		{a + b + end, "ok", 2},
		{a + a + end, "mixed", 1},
		{a + frame(2, "other", "stop") + end, "mixed", 1},
		{a + frame(2, "other", "stop"), "mixed", 1},
		{a + b, "incomplete", 2},
		{a + b + end + end, "termination", 2},
		{a + frame(2, "own", "") + end, "termination", 1},
		{frame(1, "own", "stop") + b + end, "termination", 0},
		{a + `data: {"error":{"code":"failed"}}` + "\n\n" + end, "invalid", 1},
		{a + b + strings.TrimSpace(end), "incomplete", 2},
		{strings.Replace(a, `"index":0`, `"index":1`, 1) + b + end, "mixed", 0},
		{strings.Replace(a, `"delta"`, `"extra"`, 1) + b + end, "mixed", 0},
		{a + strings.Replace(b, `"finish_reason"`, `"reason"`, 1) + end, "termination", 1},
		{a + b + end + "data: trailing", "termination", 2},
	} {
		verdict, prefix := checkMixedStream([]byte(sample.data), "own", 2)
		if verdict != sample.verdict || prefix != sample.prefix {
			t.Fatalf("sample %d, verdict=%s valid prefix=%d", i, verdict, prefix)
		}
	}
}

func checkMixedStream(raw []byte, label string, n int) (string, int) {
	lines := bytes.Split(raw, []byte("\n\n"))
	// Only events terminated by a blank line are delivered. Check even the
	// available prefix of a failed stream for cross-tenant contamination.
	for i, s := range lines[:len(lines)-1] {
		if i == n {
			if string(s) == "data: [DONE]" && len(lines) == n+2 && len(lines[n+1]) == 0 {
				return "ok", i
			}
			return "termination", i
		}
		var frame struct {
			Choices []struct {
				Index  *int
				Delta  struct{ Content string }
				Finish string `json:"finish_reason"`
			}
			Error json.RawMessage
		}
		data, found := bytes.CutPrefix(s, []byte("data: "))
		if !found || json.Unmarshal(data, &frame) != nil || frame.Error != nil || len(frame.Choices) != 1 {
			return "invalid", i
		}
		ch := frame.Choices[0]
		if ch.Index == nil || *ch.Index != 0 || ch.Delta.Content != fmt.Sprintf("%s-%d", label, i+1) {
			return "mixed", i
		}
		if (i < n-1 && ch.Finish != "") || (i == n-1 && ch.Finish != "stop") {
			return "termination", i
		}
	}
	return "incomplete", len(lines) - 1
}

const mixedFrames = 500
