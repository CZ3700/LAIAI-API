package server

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestPluginHostContractControls(t *testing.T) {
	v := pluginHostVector{Plugin: "doubao", Protocol: "openai_video", Model: "doubao-seedance-1-0-pro-250528", Target: mediaArkPath}
	for _, c := range []struct {
		payload string
		ok      bool
	}{
		{`{"model":"doubao-seedance-1-0-pro-250528","content":[{"type":"text","text":"a sunset"}]}`, true},
		{`{"model":"doubao-seedance-1-0-pro-250528","prompt":"a sunset"}`, false},
		{`{"model":"wrong","content":[{"type":"text","text":"a sunset"}]}`, false},
		{`{"model":"doubao-seedance-1-0-pro-250528","content":[{"type":"text","text":"lost"}]}`, false},
		{`{}`, false},
	} {
		if validPluginSubmit(v, []byte(c.payload)) != c.ok {
			t.Error("wrong model/prompt or unconverted OpenAI body accepted")
		}
	}
}

func TestPluginHostStreamControls(t *testing.T) {
	frame := "event: response.created\ndata: {\"sequence_number\":0,\"type\":\"response.created\"}\n\n"
	if _, ok := pluginEvent(frame, 0, "response.created"); !ok {
		t.Fatal("valid SSE event rejected")
	}
	for _, bad := range []string{
		frame + frame, frame[:len(frame)-1],
		strings.Replace(frame, "created", "completed", 1),
		strings.Replace(frame, ":0", ":1", 1),
		strings.Replace(frame, ":0", ":0,\"sequence_number\":0", 1),
	} {
		if _, ok := pluginEvent(bad, 0, "response.created"); ok {
			t.Fatal("bad SSE name, sequence, envelope or duplicate accepted")
		}
	}
}

func TestPluginHostShapeControls(t *testing.T) {
	v := pluginHostVector{Plugin: "doubao", Model: "fixture"}
	doc := wireMap{"prompt": hostPrompt, "model": v.Model, "image": []any{hostFrame}}
	shape, ok := pluginWireShape(v, doc)
	if !ok || !reflect.DeepEqual(shape, wireMap{"prompt": "@text", "model": "@model", "image": []any{"@png"}}) {
		t.Fatal("wire shape lost a fixture field")
	}
	for _, bad := range []wireMap{{"prompt": "other prompt"}, {"token": "private-key"}, {"model": "fake-model"}} {
		if _, ok := pluginWireShape(v, bad); ok {
			t.Fatal("unknown data must not enter observation")
		}
	}
}

func TestPluginHostInlineImageControls(t *testing.T) {
	raw := fixtureImageBytes(t)
	good := wireMap{"b64_json": fixtureImageBase64}
	if got, ok := pluginInlineImage(good, "generate"); !ok || !bytes.Equal(got, raw) {
		t.Fatal("canonical PNG rejected")
	}
	for _, invalid := range []wireMap{
		{}, {"url": "http://127.0.0.1/frame.png"}, {"url": nil, "b64_json": fixtureImageBase64},
		{"url": "http://127.0.0.1/frame.png", "b64_json": fixtureImageBase64},
		{"b64_json": nil}, {"b64_json": hostFrame}, {"b64_json": "not-a-png"},
		{"b64_json": fixtureImageBase64[:4] + "\n" + fixtureImageBase64[4:]},
		{"b64_json": base64.StdEncoding.EncodeToString(append(raw, 0))},
		{"b64_json": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0}, len(raw)))},
	} {
		if _, ok := pluginInlineImage(invalid, "generate"); ok {
			t.Fatal("ambiguous, noncanonical or invalid image accepted")
		}
	}
}

func TestPluginHostImageEditRequiresDistinctOutput(t *testing.T) {
	uploaded := wireMap{"b64_json": fixtureImageBase64}
	edited := wireMap{"b64_json": pluginEditedPNG}
	if _, ok := pluginInlineImage(edited, "edit"); !ok {
		t.Fatal("valid edit rejected")
	}
	if _, ok := pluginInlineImage(uploaded, "edit"); ok {
		t.Fatal("echo of the upload accepted as an edit")
	}
	if _, ok := pluginInlineImage(edited, "generate"); ok {
		t.Fatal("wrong generation result accepted")
	}
}

func TestPluginHostAnonymousFetchControls(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/frame.png", nil)
	req.Header.Set("User-Agent", "Go-http-client/1.1")
	req.Header.Set("Accept-Encoding", "gzip")
	if !anonymousPluginImageFetch(req) {
		t.Fatal("anonymous GET rejected")
	}
	for _, header := range []string{"Authorization", "Proxy-Authorization", "Cookie", "X-API-Key", "X-Goog-Api-Key"} {
		bad := req.Clone(t.Context())
		bad.Header.Add(header, "")
		bad.Header.Add(header, "test-marker")
		if anonymousPluginImageFetch(bad) {
			t.Fatal("credential-bearing download accepted")
		}
	}
	for _, bad := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/frame.png?key=fixture", nil),
		httptest.NewRequest(http.MethodGet, "/other.png", nil),
		httptest.NewRequest(http.MethodHead, "/frame.png", nil),
		httptest.NewRequest(http.MethodGet, "/frame.png", strings.NewReader("data")),
	} {
		if anonymousPluginImageFetch(bad) {
			t.Fatal("wrong image fetch accepted")
		}
	}
}
