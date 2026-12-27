package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/adapterhost"
	"github.com/laiai/laiai-next/core/internal/identity"
)

var e10Modes = []string{"proxy", "convert", "observe", "plugin"}

func TestE10ProfileContracts(t *testing.T) {
	for _, mode := range e10Modes {
		t.Run(mode, func(t *testing.T) {
			f := newE10Profile(t, mode)
			if !f.cacheHit() {
				t.Fatal("route rejected")
			}
			raw := e10Input(32 << 10)
			r, err := f.request(t.Context(), raw, e10Decode(t, raw))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Body.Close() != nil || !bytes.Contains(body, []byte("测试")) {
				t.Fatal("invalid request")
			}
			path, field := "/v1/chat/completions", "stream_options"
			switch mode {
			case "convert":
				path, field = "/v1/responses", "input"
			case "plugin":
				path, field = "/v1/v2/generate", "turns"
			}
			if r.URL.Path != path || e10Decode(t, body)[field] == nil {
				t.Fatalf("unexpected endpoint or missing %s: %s", field, r.URL.Path)
			}
			if (httptrace.ContextClientTrace(r.Context()) != nil) != (mode == "observe") {
				t.Fatal("unexpected request tracing state")
			}
			out, err := f.stream(e10Stream(mode))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Count(out, []byte(`"content":"好"`)) != 200 || bytes.Count(out, []byte("data: [DONE]")) != 1 {
				t.Fatal("wrong delivered content or terminal count")
			}
			if mode == "observe" {
				if f.relay.metrics.requests.Load() != 1 || f.relay.metrics.active.Load() != 0 || len(f.relay.metrics.view()) == 0 {
					t.Fatal("missing metrics or leaked trace")
				}
			}
			if mode == "plugin" {
				f.relay.Extensions.worker.SHA256 = ""
				if f.cacheHit() {
					t.Fatal("cache accepted a mismatched worker")
				}
			}
		})
	}
}

type e10Profile struct {
	mode   string
	relay  *Relay
	ch     *Channel
	cache  *snapCache[*routeSnapshot]
	plugin *compiledAdapter
	key    identity.APIKey
	env    protocolEnvelope
}

func newE10Profile(tb testing.TB, mode string) *e10Profile {
	tb.Helper()
	ch := &Channel{ID: 1, Provider: "openai", BaseURL: "https://example.invalid/v1"}
	f := &e10Profile{mode: mode, relay: &Relay{}, ch: ch, cache: newSnapCache[*routeSnapshot](time.Hour, time.Now)}
	// These are caller-owned inputs. Constructing the required feature slice
	// on each cache hit would count a 64-byte fixture allocation as relay work.
	f.key = identity.APIKey{OrgID: 1}
	f.env = protocolEnvelope{operation: ModeChat, directory: true, required: []protocolRequirement{{feature: "text"}, {feature: "stream"}}}
	snap := &routeSnapshot{}
	switch mode {
	case "proxy", "observe":
	case "convert":
		ch.Provider = "openai-responses"
	case "plugin":
		ch.Provider = "fixture"
		snap.extensions = f.loadPlugin(tb)
	default:
		tb.Fatal("invalid profile")
	}
	snap.channels = []Channel{*ch}
	if _, err := f.cache.getOrLoad(func() (*routeSnapshot, error) { return snap, nil }); err != nil {
		tb.Fatal(err)
	}
	return f
}

func (f *e10Profile) cacheHit() bool {
	snap, err := f.cache.getOrLoad(func() (*routeSnapshot, error) { return nil, fmt.Errorf("unexpected reload") })
	if err != nil || len(snap.channels) != 1 {
		return false
	}
	ch := &snap.channels[0]
	if f.mode == "observe" {
		f.relay.BeginIngress()
		defer f.relay.EndIngress(http.StatusOK)
	}
	if !f.relay.acceptsChatCandidate(snap, &f.key, "fixture", &f.env, ch) {
		return false
	}
	if f.plugin != nil {
		return true
	}
	switch adapterForChannel(ch).(type) {
	case openaiAdapter:
		return f.mode != "convert"
	case openaiResponsesAdapter:
		return f.mode == "convert"
	}
	return false
}

func (f *e10Profile) request(ctx context.Context, raw []byte, req map[string]any) (*http.Request, error) {
	if f.plugin != nil {
		call := &ExtensionCall{adapter: f.plugin, store: f.relay.Extensions}
		defer call.Close()
		return call.buildRequest(ctx, f.ch, "fixture", req, true)
	}
	r, _, err := buildForwardAwareRequestWithRaw(ctx, f.ch, nil, "fixture", req, raw, true)
	if err == nil && f.mode == "observe" {
		budget := &retryBudget{calls: 1, spec: attemptSpec{protocol: "openai", operation: "chat", stream: true}}
		f.relay.startAttempt(ctx, r, 1, f.ch, budget, nil, newRequestID())
		budget.finishTrace()
	}
	return r, err
}

func e10Stream(mode string) []byte {
	var data strings.Builder
	switch mode {
	case "convert":
		data.WriteString(`data: {"type":"response.created","response":{"id":"r","status":"in_progress"}}` + "\n\n")
		for range 200 {
			data.WriteString(`data: {"type":"response.output_text.delta","item_id":"m","output_index":0,"content_index":0,"delta":"好"}` + "\n\n")
		}
		data.WriteString(`data: {"type":"response.completed","response":{"id":"r","object":"response","status":"completed","output":[{"id":"m","type":"message","role":"assistant","content":[{"type":"output_text","text":"` + strings.Repeat("好", 200) + `"}]}],"usage":{"input_tokens":128,"output_tokens":200}}}` + "\n\n")
		return []byte(data.String())
	case "plugin":
		for range 199 {
			data.WriteString(`data: {"value":"x","stop":"","in":0,"out":0}` + "\n\n")
		}
		data.WriteString(`data: {"value":"x","stop":"stop","in":128,"out":200}` + "\n\ndata: [DONE]\n\n")
		return []byte(data.String())
	}
	for range 199 {
		data.WriteString(`data: {"id":"fixture","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"好"}}]}` + "\n\n")
	}
	data.WriteString(`data: {"id":"fixture","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"好"},"finish_reason":"stop"}],"usage":{"prompt_tokens":128,"completion_tokens":200}}` + "\n\ndata: [DONE]\n\n")
	return []byte(data.String())
}

func (f *e10Profile) stream(payload []byte) ([]byte, error) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	w := newWireWriter(c.Writer, 0)
	c.Writer = w
	c.Request = c.Request.WithContext(withStreamRuntime(c.Request.Context(), streamRuntimeCfg{wire: w}))
	var ad adapter
	if f.plugin != nil {
		call := &ExtensionCall{adapter: f.plugin, store: f.relay.Extensions}
		defer call.Close()
		ad = call
	} else {
		ad = adapterForChannel(f.ch)
	}
	var trace *attemptTrace
	if f.mode == "observe" {
		trace = f.relay.newAttemptTrace(c.Request.Context(), 1, f.ch, attemptSpec{protocol: "openai", operation: "chat", stream: true}, 1, w, newRequestID())
		trace.httpTrace().GotFirstResponseByte()
	}
	u, _, err := ad.pipeSSE(c, bytes.NewReader(payload))
	if trace != nil {
		trace.complete(resolveAttempt(u, err, w, nil), http.StatusOK, int64(u.CompletionTokens), u.Present)
		trace.release()
		if trace.row.Frames != 200 || trace.row.FirstContentUs == 0 || trace.row.FirstWriteUs == 0 {
			return nil, fmt.Errorf("missing delivery metrics: frames=%d", trace.row.Frames)
		}
	}
	if err != nil {
		return nil, err
	}
	if !u.Present || u.PromptTokens != 128 || u.CompletionTokens != 200 || !w.committed {
		return nil, fmt.Errorf("invalid stream usage or delivery")
	}
	return rec.Body.Bytes(), nil
}

// The fixture goes through the normal signed JS manifest, mapping checks,
// process isolation and event sequencing. No endpoint is ever contacted.
func (f *e10Profile) loadPlugin(tb testing.TB) *ExtensionSnapshot {
	tb.Helper()
	worker := filepath.Join(tb.TempDir(), "adapter-worker")
	if out, err := exec.Command("go", "build", "-o", worker, "../../cmd/adapter-worker").CombinedOutput(); err != nil {
		tb.Fatalf("worker build: %v, %s", err, out)
	}
	binary, err := os.Open(worker)
	if err != nil {
		tb.Fatal(err)
	}
	defer binary.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, binary); err != nil {
		tb.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatal(err)
	}
	store := &ExtensionStore{keys: map[string]ed25519.PublicKey{"test": pub}, worker: adapterhost.Config{Worker: worker, SHA256: fmt.Sprintf("%x", sum.Sum(nil))}, now: time.Now}
	now := time.Now()
	pkg := SignedAdapter{KeyID: "test", ExpiresAt: now.Add(time.Hour).Unix(), Manifest: json.RawMessage(`{
        "schema":1,"provider":"fixture","adapterVersion":"1.0.0","operation":"chat.text",
        "protocol":"openai.chat","transport":"sse","driver":"js","path":"/v2/generate",
        "input":{"model":"model_id","messages":"turns","stream":"stream"},
        "output":{"text":"value","finish_reason":"stop","prompt_tokens":"in","completion_tokens":"out"},
        "features":{"stream":true,"tools":false},"fixtures":["basic","empty","rejected"]
    }`), Script: `({
        describe(){return {schema:1,operation:"chat.text"}},
        encode(x){if(!x.stream||x.turns.length!==1)throw Error("invalid");return x},
        decode(x){return x},
        decodeEvent(x,s){
            const n=(s.n||0)+1;
            if(x.text!=="x" || (x.finish_reason==="stop")!==(n===200))throw Error("invalid");
            x.text="好";
            return {output:x,state:{n}};
        }
    })`}
	msg, err := pkg.SigningBytes()
	if err != nil {
		tb.Fatal(err)
	}
	pkg.Signature = ed25519.Sign(priv, msg)
	ad, err := compileAdapter(store.keys, pkg, now)
	if err != nil || !store.worker.HasTrustedExecutable() {
		tb.Fatalf("plugin fixture unavailable: %v", err)
	}
	f.relay.Extensions, f.plugin = store, ad
	target := extensionTarget{ExtensionScope: ExtensionScope{OrgID: 1, ChannelID: f.ch.ID, Model: "fixture"}, Operation: "chat.text"}
	route := extensionRoute{key: ad.manifest.AdapterKey, input: ad.input, digest: ad.digest, signer: pkg.KeyID, publicKey: string(pub), workerDigest: store.worker.SHA256, approvedUntil: pkg.ExpiresAt, stream: true, needsWorker: true}
	return &ExtensionSnapshot{routes: map[extensionTarget]extensionRoute{target: route}}
}

func BenchmarkE10Profile(b *testing.B) {
	for _, mode := range e10Modes {
		b.Run(mode, func(b *testing.B) {
			f := newE10Profile(b, mode)
			b.Run("SSE", func(b *testing.B) {
				payload := e10Stream(mode)
				b.ReportAllocs()
				for b.Loop() {
					if _, err := f.stream(payload); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Cache", func(b *testing.B) {
				b.ReportAllocs()
				b.ResetTimer()
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						if !f.cacheHit() {
							b.Error("route cache miss")
							return
						}
					}
				})
			})
			b.Run("Request32K", func(b *testing.B) {
				raw := e10Input(32 << 10)
				req := e10Decode(b, raw)
				ctx := b.Context()
				b.ReportAllocs()
				for b.Loop() {
					r, err := f.request(ctx, raw, req)
					if err != nil || r.ContentLength <= 0 || r.Body.Close() != nil {
						b.Fatalf("request failed: %v", err)
					}
				}
			})
		})
	}
}
