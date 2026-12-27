package relay

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/forward"
)

const gcpExpressHost = "https://aiplatform.googleapis.com"
const runtimeBearerHost = "https://bedrock-runtime.eu-west-1.amazonaws.com"

func TestP11CloudStaticKeys(t *testing.T) {
	const credential = "fixture-key-0001"
	for _, p := range []struct{ provider, root, model, path, streamPath, auth, prefix string }{
		{"vertex_express", gcpExpressHost, "gemini-2.5-flash", "/v1/publishers/google/models/gemini-2.5-flash:generateContent", "/v1/publishers/google/models/gemini-2.5-flash:streamGenerateContent?alt=sse", "X-Goog-Api-Key", ""},
		{"bedrock_bearer", runtimeBearerHost, "amazon.nova-lite-v1:0", "/model/amazon.nova-lite-v1:0/converse", "/model/amazon.nova-lite-v1:0/converse-stream", "Authorization", "Bearer "},
	} {
		t.Run(p.provider, func(t *testing.T) {
			ch := &Channel{Provider: p.provider, BaseURL: p.root + "/"}
			if _, ok := ProfileFor(p.provider); !ok || SupportsModelProbe(p.provider) || usesExtension(ch) {
				t.Error("missing dedicated profile or unsafe discovery")
			}
			req := map[string]any{"model": p.model, "messages": []any{map[string]any{"role": "user", "content": "hello"}}, "max_tokens": float64(128)}
			ad := adapterForChannel(ch)
			for _, stream := range []bool{false, true} {
				endpoint := p.path
				if stream {
					endpoint = p.streamPath
				}
				r, err := ad.buildRequest(t.Context(), ch, credential, req, stream)
				if err != nil {
					t.Errorf("build: %v", err)
					continue
				}
				raw, err := io.ReadAll(r.Body)
				r.Body.Close()
				if err != nil || !json.Valid(raw) || !strings.Contains(string(raw), "hello") || strings.Contains(string(raw), credential) || r.URL.String() != p.root+endpoint || r.Method != "POST" || r.Header.Get(p.auth) != p.prefix+credential {
					t.Errorf("unexpected %s projection", endpoint)
				}
				for _, h := range []string{"X-Goog-Api-Key", "X-Amz-Security-Token", "X-Amz-Date", "Authorization", "api-key"} {
					if h != p.auth && r.Header.Get(h) != "" {
						t.Errorf("additional identity header %s", h)
					}
				}
			}
			for _, bad := range []string{"", " ", "a|b|us-east-1", "region|{}", "a\nb", " key", "a b", `{"type":"service_account"}`} {
				if r, err := ad.buildRequest(t.Context(), ch, bad, req, false); err == nil || r != nil {
					t.Error("unexpected credential shape")
				}
			}
			for _, edit := range []func(*Channel){
				func(c *Channel) { c.BaseURL = "" }, func(c *Channel) { c.Converter = ConverterToAnthropic },
				func(c *Channel) { c.BaseURL = "http" + p.root[5:] }, func(c *Channel) { c.BaseURL = p.root + "?query" },
				func(c *Channel) { c.BaseURL = p.root + ".invalid" }, func(c *Channel) { c.BaseURL = p.root + "/other" },
				func(c *Channel) { c.BaseURL = p.root + "#name" }, func(c *Channel) { c.BaseURL = p.root + ":443" },
				func(c *Channel) { c.OwnerOrgID = 33 }, func(c *Channel) { c.Converter = ConverterNone },
				func(c *Channel) { c.HeaderOverride = `{"Authorization":"x"}` }, func(c *Channel) { c.UpstreamPath = "/alternate" },
				func(c *Channel) { c.DefaultForwardRuleID = 1 },
			} {
				other := *ch
				edit(&other)
				if r, err := adapterForChannel(&other).buildRequest(t.Context(), &other, credential, req, false); err == nil || r != nil {
					t.Error("conflicting channel accepted")
				}
			}
			if r, _, err := buildForwardAwareRequestWithRaw(t.Context(), ch, &forward.ResolvedForward{TargetType: "openai"}, credential, req, nil, false); err == nil || r != nil {
				t.Error("forward rule changed cloud wire")
			}
			for _, op := range []RelayMode{ModeEmbeddings, ModeResponses, ModeRerank} {
				if _, err := modeUpstreamSpec(ch, op, p.model); err == nil {
					t.Errorf("unverified operation %s", op)
				}
			}
		})
	}
}

func TestP11CloudNoImplicitKeyMode(t *testing.T) {
	for _, tc := range []struct{ provider, model string }{{"vertex", "gemini-2.5-pro"}, {"bedrock", "amazon.nova-lite-v1:0"}} {
		ch := &Channel{Provider: tc.provider}
		if r, err := adapterForChannel(ch).buildRequest(t.Context(), ch, "fixture-static", map[string]any{"model": tc.model}, false); err == nil || r != nil {
			t.Errorf("legacy %s accepted a static key", tc.provider)
		}
	}
}
