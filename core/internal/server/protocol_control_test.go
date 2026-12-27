package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

type controlRig struct {
	s         *gin999
	base, key string
	hits      atomic.Int32
}

func newControlRig(t *testing.T, provider, response string, limit int) *controlRig {
	t.Helper()
	s, db := setupRelayServer(t)
	f := &controlRig{s: s}
	f.key, _ = seedUserWithCredit(t, s, "protocol-controls@example.com", "10")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		var raw wireMap
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Errorf("bad wire body: %v", err)
		}
		if c, ok := raw["generationConfig"].(map[string]any); ok && c["maxOutputTokens"] != nil {
			if requested := c["maxOutputTokens"].(float64); limit > 0 && requested > float64(limit) {
				t.Error("upstream output exceeds model window")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, response)
	}))
	t.Cleanup(up.Close)
	f.base = up.URL + "/v1beta"
	vendorChannel(t, s, provider, "checks", f.base)
	if limit > 0 {
		if err := db.Exec("INSERT INTO model_meta(model,context_length) VALUES (?,?)", "checks", limit).Error; err != nil {
			t.Fatal(err)
		}
		s.srv.relay.InvalidateCache(relay.KindAll, "")
	}
	return f
}

func (f *controlRig) check(t *testing.T, path string, req any, code int) {
	t.Helper()
	before := f.hits.Load()
	w := vendorRequest(t, f.s, path, f.key, req, nil)
	hits := f.hits.Load() - before
	if w.Code != code || hits != 0 && code >= 400 || hits != 1 && code == 200 {
		t.Errorf("%s got %d want %d; dispatched %d: %.150s", path, w.Code, code, hits, w.Body.String())
	}
}

func TestP10AdapterOutputWindow(t *testing.T) {
	f := newControlRig(t, "anthropic", cacheAnswer, 1500)
	chat := func(parameters string) string {
		return `{"model":"checks","messages":[{"role":"user","content":"hi"}],` + parameters + `}`
	}
	for _, params := range []string{
		`"max_tokens":500,"thinking":{"type":"enabled","budget_tokens":1024}`,
		`"temperature":0.2`,
		`"max_completion_tokens":1901`,
	} {
		f.check(t, "/v1/chat/completions", chat(params), 400)
	}
	f.check(t, "/v1/chat/completions", strings.Replace(chat(`"max_tokens":500`), `"checks"`, `"checks-high"`, 1), 400)
	var n int64
	if err := f.s.srv.db.Table("ledger_holds").Count(&n).Error; err != nil || n != 0 {
		t.Errorf("rejected request holds=%d %v", n, err)
	}
	f.check(t, "/v1/chat/completions", chat(`"max_tokens":500`), 200)
	f.check(t, "/v1/chat/completions", chat(`"max_tokens":1300,"thinking":{"type":"enabled","budget_tokens":1024}`), 200)
}

func TestP09GenerationAliasesAndControls(t *testing.T) {
	f := newControlRig(t, "gemini", gemOne, 64)
	const path = "/v1beta/models/checks:generateContent"
	with := func(extra string) string { return strings.TrimSuffix(gemPlain, "}") + "," + extra + "}" }
	for _, extra := range []string{
		`"generation_config":{"max_output_tokens":100}`,
		`"generationConfig":{"maxOutputTokens":20,"max_output_tokens":100}`,
		`"generation_config":{"max_output_tokens":100},"generationConfig":{"maxOutputTokens":20}`,
		`"generationConfig":{"candidateCount":1,"candidate_count":2}`,
		`"generationConfig":{"thinkingConfig":{"thinkingBudget":1,"thinking_budget":2000}}`,
		`"generationConfig":{"responseMimeType":"application/json","response_mime_type":"text/plain"}`,
		`"systemInstruction":{"parts":[{"text":"one"}]},"system_instruction":{"parts":[{"text":"two"}]}`,
		`"provider":{}`, `"models":["other"]`, `"_routing":"internal"`,
		`"cache_control":{"type":"ephemeral"}`,
		`"prompt_cache_retention":"24h"`,
	} {
		t.Run(extra, func(t *testing.T) { f.check(t, path, with(extra), 400) })
	}
	f.check(t, path, with(`"generation_config":{"max_output_tokens":40}`), 200)
	f.check(t, path, with(`"generationConfig":{"maxOutputTokens":40}`), 200)
	f.check(t, path, with(`"generationConfig":{"responseMimeType":"application/json","responseSchema":{"type":"OBJECT","properties":{"cache_control":{"type":"STRING"},"provider":{"type":"STRING"}}}}`), 200)
}

func TestP10DeclaredFeatureEnforcement(t *testing.T) {
	for _, tc := range []struct{ provider, op, version, reply, path, request, feature string }{
		{"openai", "chat", "v1", aliasAnswer, "/v1/chat/completions", `{"model":"checks","messages":[{"role":"user","content":"test"}],"prompt_cache_key":"k"}`, "prompt_cache_key"},
		{"openai", "chat", "v1", aliasAnswer, "/v1/chat/completions", `{"model":"checks","messages":[{"role":"user","content":"test"}],"prompt_cache_retention":"24h"}`, "prompt_cache_retention"},
		{"gemini", "gemini.generate_content", "v1beta", gemOne, "/v1beta/models/checks:streamGenerateContent?alt=sse", gemPlain, "stream"},
		{"anthropic", "messages.count_tokens", "2023-06-01", `{"input_tokens":4}`, "/v1/messages/count_tokens", `{"model":"checks","messages":[{"role":"user","content":"hi"}],"prompt_cache_key":"k"}`, "prompt_cache_key"},
	} {
		t.Run(tc.op+"/"+tc.feature, func(t *testing.T) {
			f := newControlRig(t, tc.provider, tc.reply, 0)
			testProfile(t, f.s, f.base, vendorProfile(tc.provider, "checks", tc.op, tc.version))
			f.check(t, tc.path, tc.request, 400)
		})
	}
}

func TestP10ResponseCacheControlLocation(t *testing.T) {
	f := newControlRig(t, "openai-responses", protocolResponseOK, 0)
	testProfile(t, f.s, f.base, vendorProfile("openai-responses", "checks", "responses", "v1"))
	for _, level := range []string{"message", "part"} {
		part := wireMap{"type": "input_text", "text": "hello"}
		msg := wireMap{"role": "user", "content": []any{part}}
		dst := msg
		if level == "part" {
			dst = part
		}
		dst["cache_control"] = wireMap{"type": "ephemeral"}
		f.check(t, "/v1/responses", wireMap{"model": "checks", "input": []any{msg}}, 400)
	}
	f.check(t, "/v1/responses", wireMap{"model": "checks", "input": "cache_control"}, 200)
}

func TestP10NoImplicitIncrease(t *testing.T) {
	f := newControlRig(t, "anthropic", cacheAnswer, 32000)
	f.check(t, "/v1/chat/completions", `{"model":"checks","messages":[{"role":"user","content":"hi"}],"max_tokens":500,"thinking":{"type":"enabled","budget_tokens":1024}}`, 400)
	f.check(t, "/v1/chat/completions", `{"model":"checks","messages":[{"role":"user","content":"hi"}],"thinking":{"type":"enabled","budget_tokens":1024}}`, 200)
}
