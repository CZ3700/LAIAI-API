package server

import "testing"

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
