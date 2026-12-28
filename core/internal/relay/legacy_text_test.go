package relay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

const legacyUsage = `"usage":{"prompt_tokens":7,"completion_tokens":4,"total_tokens":11}`
const wenxinFirst = "data: " + `{"sentence_id":0,"id":"p","result":"海","is_end":false}` + "\n\n"
const wenxinFinal = "data: " + `{"sentence_id":1,"id":"p","result":"风","is_end":true,` + legacyUsage + "}\n\n"
const zhipuFirst = "event:add\ndata: 海\n\nevent: add\ndata: 风\n\n"
const zhipuFinal = "event: finish\nmeta: " + `{"task_id":"p","task_status":"SUCCESS",` + legacyUsage + "}\n\n"

func TestE05LegacyTextFrameContract(t *testing.T) {
	for _, v := range []struct{ converter, input string }{
		{ConverterToWenxin, wenxinFirst + wenxinFinal}, {ConverterToZhipuV3, zhipuFirst + zhipuFinal},
	} {
		for _, suppress := range []bool{true, false} {
			ad := legacyTextAdapter{converter: v.converter, suppress: suppress}
			c, w := newSSECtx()
			c.Set(respModelKey, "alias")
			raw := strings.ReplaceAll(v.input, "\n", "\r\n")
			u, n, err := ad.pipeSSE(c, io.NopCloser(iotest.OneByteReader(strings.NewReader(raw))))
			wire := w.Body.String()
			if err != nil || !u.completed || !u.Present || u.PromptTokens != 7 || u.CompletionTokens != 4 || n != len("海风") ||
				strings.Count(wire, "data: [DONE]") != 1 || strings.Contains(wire, "total_tokens") == suppress ||
				!strings.Contains(wire, `"content":"海"`) || !strings.Contains(wire, `"content":"风"`) {
				t.Errorf("%s hidden=%t bytes=%d usage=%+v err=%v", v.converter, suppress, n, u, err)
			}
		}
	}
	for i, v := range []struct{ converter, input string }{
		{ConverterToWenxin, wenxinFirst}, {ConverterToWenxin, wenxinFinal},
		{ConverterToWenxin, wenxinFirst + wenxinFirst + wenxinFinal},
		{ConverterToWenxin, wenxinFirst + strings.Replace(wenxinFinal, `"p"`, `"q"`, 1)},
		{ConverterToWenxin, wenxinFirst + strings.Replace(wenxinFinal, "true", `true,"error_code":7`, 1)},
		{ConverterToWenxin, wenxinFirst + strings.Replace(wenxinFinal, "true", `true,"is_truncated":true`, 1)},
		{ConverterToWenxin, wenxinFirst + strings.Replace(wenxinFinal, "true", `true,"is_end":false`, 1)},
		{ConverterToWenxin, wenxinFirst + strings.Replace(wenxinFinal, "11", "10", 1)},
		{ConverterToWenxin, wenxinFirst + "data: [DONE]\n\n"},
		{ConverterToZhipuV3, zhipuFirst}, {ConverterToZhipuV3, zhipuFinal},
		{ConverterToZhipuV3, zhipuFirst + strings.Replace(zhipuFinal, "SUCCESS", "FAILED", 1)},
		{ConverterToZhipuV3, zhipuFirst + strings.Replace(zhipuFinal, "11", "12", 1)},
		{ConverterToZhipuV3, zhipuFirst + strings.Replace(zhipuFinal, "meta:", "meta: {}\nmeta:", 1)},
		{ConverterToZhipuV3, zhipuFirst + strings.Replace(zhipuFinal, "meta:", "data:", 1)},
		{ConverterToZhipuV3, zhipuFirst + "event: error\ndata: private-detail\n\n" + zhipuFinal},
		{ConverterToZhipuV3, zhipuFirst + "event: finish\nmeta: {\"task_id\":"},
		{ConverterToPalm, `{"candidates":[{"author":"0","content":"user"}]}`},
		{ConverterToPalm, `{"candidates":[{"author":"1","content":"partial"}]}{}`},
	} {
		ad := legacyTextAdapter{converter: v.converter}
		c, w := newSSECtx()
		u, _, err := ad.pipeSSE(c, io.NopCloser(strings.NewReader(v.input)))
		if err == nil || u.completed || strings.Contains(w.Body.String(), "[DONE]") || strings.Contains(w.Body.String(), "private-detail") {
			t.Errorf("invalid stream %d accepted", i)
		}
	}
}

func TestE05LegacyTextExplicitBinding(t *testing.T) {
	for _, provider := range []string{"baidu", "zhipu", "gemini", "openai", "advanced_custom"} {
		if _, ok := adapterForChannel(&Channel{Provider: provider}).(*legacyTextAdapter); ok {
			t.Fatal("default changed")
		}
	}
	for _, converter := range []string{ConverterToWenxin, ConverterToPalm, ConverterToZhipuV3} {
		ch := Channel{Converter: converter, Provider: ProviderAdvancedCustom, BaseURL: "https://example.invalid"}
		if !ch.fixedChatTarget() || !ch.admitsFixedChat("x") || !ValidConverter(converter) {
			t.Fatal("missing converter")
		}
		for _, url := range []string{"https://a:b@example.invalid", "https://example.invalid/v1", "https://example.invalid?x", "http://example.invalid", "https://example.invalid#x", "https://example.invalid/%2F"} {
			copy := ch
			copy.BaseURL = url
			if ValidLegacyTextTarget(&copy) {
				t.Fatal("wrong root admitted")
			}
		}
		for _, alter := range []func(*Channel){
			func(c *Channel) { c.Provider = "baidu" }, func(c *Channel) { c.OwnerOrgID = 1 }, func(c *Channel) { c.SelectedConfigID = 1 },
			func(c *Channel) { c.Proxy = "http://x" }, func(c *Channel) { c.DefaultForwardRuleID = 2 }, func(c *Channel) { c.ModelSyncEnabled = 1 },
			func(c *Channel) { c.HeaderOverride = `{"Foo":"bar"}` }, func(c *Channel) { c.ParamOverride = `{"foo":true}` }, func(c *Channel) { c.UpstreamPath = "/other" },
		} {
			copy := ch
			alter(&copy)
			if copy.admitsFixedChat("x") {
				t.Fatal("modified route admitted")
			}
		}
		if _, err := modeUpstreamSpec(&ch, ModeEmbeddings, "x"); err == nil {
			t.Fatal("generic modes admitted")
		}
		if historicalChatPath(converter, "../../x", false) != "" {
			t.Fatal("model escaped exact mapping")
		}
	}
	for _, v := range []struct{ c, k string }{
		{ConverterToWenxin, "credential"}, {ConverterToWenxin, "a|b|c"}, {ConverterToWenxin, "ticket:"},
		{ConverterToZhipuV3, "a.b.c"}, {ConverterToZhipuV3, ".s"}, {ConverterToPalm, "a\nb"},
	} {
		if ValidLegacyTextCredential(v.c, v.k) {
			t.Error("wrong key format admitted")
		}
	}
}

func TestE05LegacyTextV3Envelope(t *testing.T) {
	now := time.UnixMilli(1750000000000)
	parts := strings.Split(zhipuV3Authorization("unit.mock", now), ".")
	if len(parts) != 3 {
		t.Fatal("envelope")
	}
	decode := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal("invalid encoding")
		}
		return b
	}
	var h map[string]string
	if json.Unmarshal(decode(parts[0]), &h) != nil || h["alg"] != "HS256" || h["sign_type"] != "SIGN" || len(h) != 3 {
		t.Fatal("envelope header")
	}
	claims, ok := strictObject(decode(parts[1]))
	if !ok || len(claims) != 3 || claims["timestamp"] != json.Number("1750000000000") || claims["exp"] != json.Number("1750000300000") || claims["api_key"] != "unit" {
		t.Fatal("envelope claims")
	}
	mac := hmac.New(sha256.New, []byte("mock"))
	io.WriteString(mac, strings.Join(parts[:2], "."))
	if !hmac.Equal(mac.Sum(nil), decode(parts[2])) {
		t.Fatal("invalid envelope signature")
	}
}

func TestE05LegacyTextExchangeIsolation(t *testing.T) {
	var redirected, grants, calls atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer trap.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/2.0/token" {
			grants.Add(1)
		} else {
			calls.Add(1)
		}
		w.Header().Set("Location", trap.URL)
		w.WriteHeader(307)
		io.WriteString(w, "private-upstream-error")
	}))
	defer source.Close()
	a := legacyTextAdapter{converter: ConverterToWenxin}
	for i, key := range []string{"local|demo", "ticket:test-only"} {
		req, _ := http.NewRequestWithContext(context.Background(), "POST", source.URL+"/model", strings.NewReader("{}"))
		resp, sent, err := a.exchange(source.Client(), req, key, nil)
		if i == 0 {
			if !errors.Is(err, errLegacyExchange) || sent || resp != nil {
				t.Fatal("grant redirect followed")
			}
		} else {
			if err != nil || !sent || resp.StatusCode != 307 || resp.Body != http.NoBody || resp.Header.Get("Location") != "" || resp.Request != req {
				t.Fatal("unsafe redirect")
			}
		}
		if req.URL.RawQuery != "" || req.Header.Get("Authorization") != "" {
			t.Fatal("credential on metering request")
		}
	}
	if grants.Load() != 1 || calls.Load() != 1 || redirected.Load() != 0 {
		t.Fatal("cross-target dispatch")
	}
}
