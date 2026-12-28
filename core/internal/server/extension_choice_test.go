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

// This is an explicit signed JSON output format. The request field plan is
// unchanged, and the existing route, credential and rollout checks must run.
func (f *extensionFixture) singleChoicePackage(t *testing.T, stream bool, edit func(map[string]any)) relay.SignedAdapter {
	t.Helper()
	p := f.pkg(t, "1.0.0", "mapping", "", stream)
	var manifest map[string]any
	if err := json.Unmarshal(p.Manifest, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["output"] = map[string]any{"format": "chat.completion"}
	if edit != nil {
		edit(manifest)
	}
	var err error
	p.Manifest, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return f.sign(t, p)
}

func TestE02DeclarativeChatChoice(t *testing.T) {
	var calls atomic.Int32
	const object = `{"id":"hidden-upstream-id","object":"chat.completion","model":"private-name","choices":[{"index":0,"message":{"role":"assistant","content":"HELLO"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":0,"total_tokens":3}}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in struct {
			Model string `json:"model_id"`
			Turns []struct{ Content string }
			T     *float64
		}
		if r.URL.Path != "/v1/generate" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer upstream-key-1" || json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Turns) != 1 || in.Model != "fx-model" || in.T == nil || *in.T != 0 {
			t.Error("incorrect routing or input projection")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		raw := object
		if in.Turns[0].Content == "ambiguous" {
			raw = strings.Replace(raw, `"choices":[`, `"choices":[{"index":1,"message":{"role":"assistant","content":"HIDDEN"},"finish_reason":"stop"},`, 1)
		}
		fmt.Fprint(w, raw)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	id := f.publish(t, f.singleChoicePackage(t, false, nil), "")
	f.switchVersion(t, id, "activate", 0, 200)
	if calls.Load() != 0 {
		t.Fatal("trial reached upstream")
	}
	r := f.chat(t, "", textInput())
	if r.Code != 200 || calls.Load() != 1 {
		t.Fatalf("delivery %d, attempts %d", r.Code, calls.Load())
	}
	if !json.Valid(r.Body.Bytes()) {
		t.Fatal("invalid response")
	}
	for _, want := range []string{`"model":"fx-model"`, `"content":"HELLO"`, `"finish_reason":"stop"`, `"prompt_tokens":3`, `"completion_tokens":0`, `"total_tokens":3`} {
		if !strings.Contains(r.Body.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(r.Body.String(), "hidden-upstream-id") || strings.Contains(r.Body.String(), "private-name") {
		t.Fatal("upstream identity escaped")
	}
	v := textInput()
	v["messages"] = []any{map[string]string{"role": "user", "content": "ambiguous"}}
	r = f.chat(t, "", v)
	if r.Code < 400 || calls.Load() != 2 || strings.Contains(r.Body.String(), "HELLO") || strings.Contains(r.Body.String(), "HIDDEN") {
		t.Fatalf("incorrect multiple-choice behavior %d/%d", r.Code, calls.Load())
	}
}

func TestE02ChoiceContractRestrictions(t *testing.T) {
	f := startExtensionFixture(t, "http://127.0.0.1:1", false)
	f.post(t, "", "", f.singleChoicePackage(t, true, nil), 400)
	for _, modify := range []func(map[string]any){
		func(m map[string]any) { m["output"].(map[string]any)["format"] = "anything" },
		func(m map[string]any) { m["output"].(map[string]any)["text"] = "value" },
		func(m map[string]any) { m["output"].(map[string]any)["format"] = nil },
	} {
		f.post(t, "", "", f.singleChoicePackage(t, false, modify), 400)
	}
	f.post(t, "", "", f.mappedTaskPackage(t, func(o map[string]any) { clear(o); o["format"] = "chat.completion" }), 400)
}
