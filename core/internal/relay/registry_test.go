package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
)

const fixtureManifest = `{"schema":1,"provider":"fixture","adapterVersion":"1.0.0","operation":"chat.text","protocol":"openai.chat","transport":"json","driver":"mapping","path":"/v2/generate","input":{"model":"model_id","messages":"turns"},"output":{"text":"result.text","finish_reason":"result.stop"},"features":{"stream":false,"tools":false},"fixtures":["basic","empty","rejected"]}`

func TestE01Registry(t *testing.T) {
	for _, ch := range []*Channel{{Provider: "fixture"}, {Provider: "openai", Converter: "mystery"}} {
		ch.BaseURL = "https://example.invalid"
		if _, err := adapterForChannel(ch).buildRequest(context.Background(), ch, "synthetic", map[string]any{"model": "m"}, false); err == nil {
			t.Errorf("undeclared adapter dispatched: provider=%s converter=%q", ch.Provider, ch.Converter)
		}
	}
	// Old family selection is the migration oracle, including all explicit
	// OpenAI-compatible profiles, task-only profiles and advanced converters.
	old := map[string]adapter{"anthropic": anthropicAdapter{}, "azure": azureAdapter{}, "gemini": geminiAdapter{}, "vertex": vertexAdapter{}, "bedrock": bedrockAdapter{}, "volcengine": volcengineChatAdapter{}, "openai-responses": openaiResponsesAdapter{}}
	for _, p := range ListProviders() {
		want := old[p.Adapter]
		if p.Name == "spark" && (p.Adapter != "openai" || p.DefaultBaseURL != "https://spark-api-open.xf-yun.com/v1") {
			t.Errorf("legacy Spark HTTP profile changed: %+v", p)
		}
		if p.Name == ProviderSparkWS {
			if p.Adapter != "spark_ws" || p.DefaultBaseURL != "https://spark-api.xf-yun.com" {
				t.Errorf("unexpected native Spark profile: %+v", p)
			}
			want = &sparkAdapter{}
		}
		if p.Name == ProviderCozeChat {
			if p.Adapter != "coze" {
				t.Errorf("Coze registration has family %q", p.Adapter)
			}
			want = &cozeChatAdapter{}
		}
		if p.Name == ProviderDifyChat {
			if p.Adapter != "dify" {
				t.Errorf("Dify registration has family %q", p.Adapter)
			}
			want = &difyChatAdapter{}
		}
		if want == nil {
			want = openaiAdapter{}
		}
		if got := adapterForChannel(&Channel{Provider: p.Name}); reflect.TypeOf(got) != reflect.TypeOf(want) {
			t.Errorf("migration changed %s from %T to %T", p.Name, want, got)
		}
	}
	for _, alias := range []string{"openai_compat", "openai_compatible", "openai-compatible", "兼容"} {
		if _, ok := adapterForChannel(&Channel{Provider: alias}).(openaiAdapter); !ok || DefaultBaseURLFor(alias) != "" {
			t.Errorf("explicit compatibility alias lost: %s", alias)
		}
	}
	if _, ok := adapterForChannel(&Channel{Provider: "selfhost", Converter: ConverterNone}).(openaiAdapter); !ok {
		t.Fatal("explicit compatibility lost")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]ed25519.PublicKey{"fixture-key": pub}
	now := time.Unix(1_900_000_000, 0)
	sign := func(raw string) SignedAdapter {
		pkg := SignedAdapter{KeyID: "fixture-key", ExpiresAt: now.Add(time.Hour).Unix(), Manifest: json.RawMessage(raw)}
		msg, err := pkg.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		pkg.Signature = ed25519.Sign(priv, msg)
		return pkg
	}
	good := sign(fixtureManifest)
	registry, err := NewProviderRegistry(keys, []SignedAdapter{good}, now)
	if err != nil {
		t.Fatal(err)
	}
	k := forward.AdapterKey{Provider: "fixture", Version: "1.0.0", Operation: "chat.text"}
	if _, err := registry.Lookup(k, false, false, now); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Lookup(k, true, false, now); err == nil {
		t.Fatal("stream inferred")
	}
	if _, err := registry.Lookup(k, false, true, now); err == nil {
		t.Fatal("tools inferred")
	}
	if _, err := registry.Lookup(k, false, false, now.Add(time.Hour)); err == nil {
		t.Fatal("expired signature dispatched")
	}
	k.Operation = "image.generate"
	if _, err := registry.Lookup(k, false, false, now); err == nil {
		t.Fatal("image operation inferred")
	}
	for _, pair := range [][2]string{
		{"/v2/generate", "//host.invalid/x"}, {"/v2/generate", "/a/%2e%2e/b"}, {"/v2/generate", "/api/admin/a"},
		{"/v2/generate", "/v2/{model}"}, {"openai.chat", "unknown"},
		{`"messages":"turns"`, `"messages":{"path":"turns","type":"object"}`},
		{`"messages":"turns"`, `"messages":"turns","raw_credentials":"access"`},
		{`"messages":"turns"`, `"messages":"turns","extra":{"path":"alternate.model_id","const":"other"}`},
		{`"messages":"turns"`, `"messages":"turns","stream":"stream"`},
		{`"text":"result.text"`, `"text":{"path":"result.text","type":"array"}`}, {"\"fixture\"", "\"openai\""},
		{`"schema":1`, `"method":"DELETE","schema":1`}, {`"schema":1`, `"route":"/api/admin","schema":1`},
		{`"schema":1`, `"errors":{"500":"anything"},"schema":1`}, {`"model":"model_id",`, ""},
		{`"tools":false`, `"tools":true`}, {`"model":"model_id"`, `"model":"turns"`},
	} {
		bad := sign(strings.Replace(fixtureManifest, pair[0], pair[1], 1))
		if r, e := NewProviderRegistry(keys, []SignedAdapter{bad}, now); e == nil || r != nil {
			t.Fatalf("invalid declaration accepted: %s", pair[1])
		}
	}
	conflict := sign(strings.Replace(fixtureManifest, "/v2/generate", "/v3/generate", 1))
	altered := good
	altered.ExpiresAt++
	for _, pkgs := range [][]SignedAdapter{{good, good}, {good, conflict}, {altered}} {
		if r, e := NewProviderRegistry(keys, pkgs, now); e == nil || r != nil {
			t.Fatal("partial or duplicate registry accepted")
		}
	}
	if _, e := NewProviderRegistry(keys, []SignedAdapter{good}, now.Add(time.Hour)); e == nil {
		t.Fatal("expired package installed")
	}
}
