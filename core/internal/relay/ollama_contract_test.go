package relay

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestE05OllamaFrameContract(t *testing.T) {
	valid := strings.Replace(ollamaEnd, `"content":""`, `"content":"yes"`, 1)
	for _, before := range []string{"\v", "\u00a0", "\u200a"} {
		ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), true)
		c, w := newSSECtx()
		c.Set(respUpstreamModelKey, "gemma4")
		if u, _, err := ad.pipeSSE(c, strings.NewReader(before+valid+"\n")); err == nil || u.completed || w.Body.Len() != 0 {
			t.Errorf("non-JSON leading whitespace %q accepted", before)
		}
	}
	for _, bad := range []string{
		strings.Replace(valid, `"model":`, `"type":"error","model":`, 1),
		strings.Replace(valid, `"model":`, `"status":"failed","model":`, 1),
		strings.Replace(valid, `"model":`, `"logprobs":[{"token":"x"}],"model":`, 1),
		strings.Replace(valid, `"eval_count":0`, `"eval_count":9223372036854775807`, 1),
	} {
		ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), false)
		c, w := newSSECtx()
		c.Set(respUpstreamModelKey, "gemma4")
		if u, _, err := ad.pipeJSON(c, strings.NewReader(bad)); err == nil || u.completed || w.Body.Len() != 0 {
			t.Errorf("ambiguous reply %.55s", bad)
		}
	}
	for _, tc := range []struct {
		reader io.Reader
		want   error
	}{
		{strings.NewReader(strings.Repeat(" ", 1<<20+1) + "\r\n" + valid), errEventTooLarge},
		{io.MultiReader(strings.NewReader(valid), iotest.ErrReader(io.ErrUnexpectedEOF)), errStreamReadFail},
		{strings.NewReader(strings.Repeat("\t", 8*1024) + "\n"), errMissingTerminal},
	} {
		ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), true)
		c, w := newSSECtx()
		c.Set(respUpstreamModelKey, "gemma4")
		if u, _, err := ad.pipeSSE(c, tc.reader); !errors.Is(err, tc.want) || u.completed || w.Body.Len() != 0 {
			t.Errorf("expected %v; got %v completed=%t", tc.want, err, u.completed)
		}
	}
}

func TestE05OllamaBinding(t *testing.T) {
	r := Relay{}
	ch := &Channel{Provider: "ollama", BaseURL: "https://local.invalid/v1", Converter: nativeOllama}
	env := &protocolEnvelope{operation: ModeChat, chatInput: ollamaRequest(t, ollamaInput)}
	if x := r.protocolDecisionFor(ch, "gemma4", nil, env); x.level != levelConverted || x.missing != "" {
		t.Fatalf("Chat route %+v", x)
	}
	env.directory = true
	if x := r.protocolDecisionFor(ch, "gemma4", nil, env); x.level != levelUnknown {
		t.Fatalf("unverified capability advertised %+v", x)
	}
	env.directory = false
	if _, err := newProbeTarget(ch, ProtocolProfile{Operation: ModeChat}, ""); !errors.Is(err, ErrProbeTarget) {
		t.Fatalf("invalid native probe: %v", err)
	}
	for _, mode := range []RelayMode{ModeResponses, ModeResponsesCompact, ModeResponsesWS, ModeGeminiGenerate, ModeInteractions, ModeMessagesCount} {
		env.operation = mode
		if x := r.protocolDecisionFor(ch, "gemma4", nil, env); x.level != levelUnsupported {
			t.Fatalf("advertised %s", mode)
		}
	}
	env.operation = ModeChat
	ch.DefaultForwardRuleID = 7
	if x := r.protocolDecisionFor(ch, "gemma4", nil, env); x.level != levelUnsupported {
		t.Fatalf("accepted route conflict")
	}
	for _, url := range []string{"", "https://user@api.invalid", "ftp://api.invalid", "https://api.invalid/x/../v1", "https://api.invalid/./v1", "https://api.invalid/v1#x", "https://api.invalid/v1?", "https://api.invalid/x//v1"} {
		if ValidOllamaTarget("ollama", url) {
			t.Errorf("unexpected root %s", url)
		}
	}
}
