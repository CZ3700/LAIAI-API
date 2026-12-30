package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestP07ChatRawMessageBoundary(t *testing.T) {
	message := `{"role":"user", "content":"line\n中 \u2603 \"\\", "meta": {"id":9007199254740993}}`
	part := `{"type":"text","text":"line\n\u2603", "ref":9007199254740993}`
	call := `{"id":"call_one","type":"function","function":{"name":"read", "arguments":"{\"n\":9007199254740993}"}}`
	for _, tc := range []struct {
		msg       string
		fragments []string
	}{
		{message, []string{message}},
		{`{"role":"user","content":[ ` + part + ` ]}`, []string{part}},
		{`{"role":"assistant","content":null,"tool_calls":[ ` + call + ` ]}`, []string{call}},
	} {
		raw := []byte(" { \"messages\" : [ \n\t" + tc.msg + " ] } ")
		var body map[string]any
		var e protocolEnvelope
		if err := parseProtocolRequest(raw, &body, &e); err != nil {
			t.Fatal(err)
		}
		if p := e.inspectChat(body, raw); p != nil {
			t.Fatalf("unexpected rejection %+v", p)
		}
		for i := range raw {
			raw[i] = 'x'
		} // The ingress buffer is pooled.
		for _, want := range tc.fragments {
			seen := false
			for _, b := range e.blocks {
				if bytes.Equal(b.Raw, []byte(want)) {
					seen = true
				}
			}
			if !seen {
				t.Fatalf("raw fragment missing, blocks=%d", len(e.blocks))
			}
		}
	}
}

func TestP07LargeHistoryExactProjection(t *testing.T) {
	padding := strings.Repeat("跨窗\\n{\\\"a\\\":42}", 2048)
	first := `{"role":"user",  "content":"` + padding + `","hint":9007199254740993}`
	second := `{"content":"bye","role":"assistant"}`
	for _, tc := range []struct {
		raw  string
		fast bool
	}{
		{`{ "messages" : [ ` + first + ` , ` + second + ` ] }`, true},
		{`{"meta":{"messages":[42]},"messages":[` + first + `],"n":1}`, true},
		{`{"messages":[` + first + `],"messages":[` + second + `]}`, false},
		{`{"messages":[` + first + `],"MESSAGES":[` + second + `]}`, false},
		{`{"messages":[` + first + `],"m\u0065ssages":[` + second + `]}`, false},
		{`{"messages":[` + first + `], "outer":{"tool":"a ] } string"}}`, true},
	} {
		raw := []byte(tc.raw)
		var reference struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal(raw, &reference); err != nil {
			t.Fatal(err)
		}
		count := len(reference.Messages)
		if (largeChatFragments(raw, count) != nil) != tc.fast {
			t.Fatalf("unexpected choice of decoder, fast=%v", tc.fast)
		}
		got := chatMessageFragments(raw, count)
		for i := range raw {
			raw[i] = 'x'
		}
		if len(got) != count {
			t.Fatalf("got %d messages, want %d", len(got), count)
		}
		for i, v := range got {
			if !bytes.Equal(v, reference.Messages[i]) {
				t.Fatalf("changed message %d", i)
			}
		}
	}
}

func TestP07LargeHistoryMalformed(t *testing.T) {
	long := strings.Repeat("x", hybridTokenFastThreshold+1)
	prefix := `{"messages":[{"role":"user","content":"` + long
	for _, tail := range []string{
		`"}]`, `"}]}{}`, `"}],"z":1,}`, `\q"}]}`, `"}], "messages":1}`, `"}],"a":01}`,
	} {
		raw := []byte(prefix + tail)
		var request map[string]any
		if parseProtocolRequest(raw, &request, nil) == nil && chatMessageFragments(raw, 1) != nil {
			t.Errorf("accepted invalid request ending %s", tail)
		}
	}
}

func BenchmarkProtocolChatHistory(b *testing.B) {
	for _, size := range []int{1024, 128 << 10} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			raw, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": strings.Repeat("多轮 abc 123\n", size/14)}}})
			var parsed map[string]any
			if err := parseProtocolRequest(raw, &parsed, nil); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var e protocolEnvelope
				if p := e.inspectChat(parsed, raw); p != nil || len(e.blocks) != 1 {
					b.Fatal("history rejected")
				}
			}
		})
	}
}
