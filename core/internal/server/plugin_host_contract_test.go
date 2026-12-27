package server

import (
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
