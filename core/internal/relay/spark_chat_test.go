package relay

import (
	"context"
	"io"
	"strings"
	"testing"
)

const sparkFixtureCred = "sampleapp|testsecret|samplekey"

func TestE05SparkWSDiscovery(t *testing.T) {
	for _, provider := range []string{ProviderSparkWS, ProviderDifyChat, ProviderCozeChat, ProviderVertexExpress, ProviderBedrockBearer} {
		if SupportsModelProbe(provider) {
			t.Errorf("no model discovery contract for %s", provider)
		}
	}
	if !SupportsModelProbe("spark") {
		t.Fatal("original Spark HTTP profile changed")
	}
}

func TestE05SparkWSFrames(t *testing.T) {
	const terminal = `{"header":{"code":0,"status":2,"sid":"reference"},"payload":{"choices":{"seq":0,"status":2,"text":[{"role":"assistant","content":"内容","index":0}]},"usage":{"text":{"prompt_tokens":10,"completion_tokens":7,"total_tokens":17}}}}`
	var s sparkState
	part, err := s.accept([]byte(terminal))
	if err != nil || !s.done || part.Text != "内容" || part.Usage == nil {
		t.Fatal("complete one-frame reply lost")
	}
	if _, err := s.accept([]byte(terminal)); err == nil {
		t.Fatal("second final frame")
	}
	for k, v := range map[string]string{
		`"sid":"reference"`:     `"sid":""`,
		`"code":0`:              `"code":0,"code":0`,
		`"status":2`:            `"status":0`,
		`"seq":0`:               `"seq":1`,
		`"role":"assistant"`:    `"role":"user"`,
		`"index":0`:             `"index":0,"function_call":{}`,
		`"total_tokens":17`:     `"total_tokens":11`,
		`"prompt_tokens":10`:    `"prompt_tokens":10.25`,
		`"completion_tokens":7`: `"completion_tokens":-1`,
		`"usage"`:               `"unknown"`,
	} {
		var test sparkState
		if _, err := test.accept([]byte(strings.Replace(terminal, k, v, 1))); err == nil || test.done || test.seq != 0 {
			t.Errorf("invalid observation accepted %s", k)
		}
	}
	for _, raw := range []string{terminal + "{}", `{"header":{"code":101,"message":"not client data"}}`, strings.Repeat("0", 1<<20+1)} {
		if _, err := new(sparkState).accept([]byte(raw)); err == nil {
			t.Fatal("ignored invalid event")
		}
	}
	for _, state := range []sparkState{{sid: "other", seq: 1}, {sid: "reference", seq: 2}, {sid: "reference", seq: 1, wireBytes: 32 << 20}} {
		if _, err := state.accept([]byte(strings.Replace(terminal, `"seq":0`, `"seq":1`, 1))); err == nil {
			t.Fatal("mismatched stream")
		}
	}
}

func sparkFixture() (*Channel, map[string]any) {
	ch := &Channel{ID: 1, Provider: "spark_ws", BaseURL: "https://spark-api.xf-yun.com", Models: "SparkDesk-v3.5"}
	ch.compile()
	req := map[string]any{"model": ch.Models, "messages": []any{map[string]any{"role": "user", "content": "hi"}}, "max_tokens": 12, "stream": true}
	return ch, req
}

func TestE05SparkWSAdmission(t *testing.T) {
	if _, ok := adapterForChannel(&Channel{Provider: "spark"}).(openaiAdapter); !ok {
		t.Fatal("existing compatible channels must keep HTTP Chat")
	}
	ch, req := sparkFixture()
	if !ch.fixedChatTarget() || !ch.admitsFixedChat(ch.Models) {
		t.Fatal("missing explicit Spark WebSocket target")
	}
	up, err := adapterForChannel(ch).buildRequest(context.Background(), ch, sparkFixtureCred, req, true)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Body.Close()
	raw, err := io.ReadAll(up.Body)
	if err != nil || up.URL.String() != "https://spark-api.xf-yun.com/v3.5/chat" || !strings.Contains(string(raw), `"domain":"generalv3.5"`) {
		t.Fatal("bad protocol plan")
	}
	for _, v := range strings.Split(sparkFixtureCred, "|") {
		if strings.Contains(string(raw), v) || strings.Contains(up.URL.String(), v) || strings.Contains(up.Header.Get("Authorization"), v) {
			t.Fatal("sensitive metadata in observable request")
		}
	}
	for _, alter := range []func(*Channel){
		func(c *Channel) { c.OwnerOrgID = 42 },
		func(c *Channel) { c.BaseURL += "/v1" },
		func(c *Channel) { c.BaseURL += ".invalid" },
		func(c *Channel) { c.UpstreamPath = "/alt" },
		func(c *Channel) { c.HeaderOverride = `{"X-Extra":"value"}` },
		func(c *Channel) { c.Proxy = "http://proxy.invalid" },
		func(c *Channel) { c.Converter = "none" },
		func(c *Channel) { c.DefaultForwardRuleID = 77 },
		func(c *Channel) { c.ParamOverride = `{"top_p":0.5}` },
	} {
		other, input := sparkFixture()
		alter(other)
		if other.admitsFixedChat(ch.Models) {
			t.Error("unsafe target admitted")
		}
		if _, err := adapterForChannel(other).buildRequest(context.Background(), other, sparkFixtureCred, input, true); err == nil {
			t.Error("unexpected route")
		}
	}
	for _, bad := range []string{"", "a", "a|b", "a|b|", "a|b|c|d", "a|b|c d", "bad\\n|b|c", "a|b|c\""} {
		if _, err := adapterForChannel(ch).buildRequest(context.Background(), ch, bad, req, true); err == nil {
			t.Fatal("accepted incomplete or ambiguous credential")
		}
	}
	for key, v := range map[string]any{"max_tokens": 8193, "n": 2, "tools": []any{map[string]any{}}, "stream": false, "temperature": 0, "top_k": 7, "model": "SparkDesk-v2.1", "messages": []any{map[string]any{"role": "assistant", "content": "hello"}}} {
		_, input := sparkFixture()
		input[key] = v
		if _, err := adapterForChannel(ch).buildRequest(context.Background(), ch, sparkFixtureCred, input, true); err == nil {
			t.Errorf("lossy parameter %s", key)
		}
	}
}

func TestE05SparkWSBound(t *testing.T) {
	ch, req := sparkFixture()
	for _, tc := range []struct {
		model, wantDomain string
		max               int
	}{
		{"SparkDesk", "lite", 4096},
		{"SparkDesk-v1.1", "lite", 4096},
		{"SparkDesk-v3.1", "generalv3", 8192},
		{"SparkDesk-v3.5", "generalv3.5", 8192},
		{"SparkDesk-v4.0", "4.0Ultra", 32768},
		{"SparkDesk-max-32k", "max-32k", 32768},
		{"SparkDesk-pro-128k", "pro-128k", 131072},
	} {
		t.Run(tc.model, func(t *testing.T) {
			req["model"] = tc.model
			req["max_tokens"] = tc.max
			a := adapterForChannel(ch)
			r, err := a.buildRequest(t.Context(), ch, sparkFixtureCred, req, true)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			if n, ok := boundedTokens(ch, r); !ok || n < r.ContentLength+int64(tc.max) {
				t.Errorf("missing token bound on %s", tc.model)
			}
			raw, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(raw), `"domain":"`+tc.wantDomain+`"`) {
				t.Fatal("wrong target")
			}
			req["max_tokens"] = tc.max + 1
			if _, err := a.buildRequest(t.Context(), ch, sparkFixtureCred, req, true); err == nil {
				t.Fatal("ignored output limit")
			}
			delete(req, "max_tokens")
			r, err = a.buildRequest(t.Context(), ch, sparkFixtureCred, req, true)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			if _, ok := boundedTokens(ch, r); ok {
				t.Fatal("unsupported bound without an explicit cap")
			}
		})
	}
}
