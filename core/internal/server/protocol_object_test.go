package server

import (
	"reflect"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestP03NestedObjectAuthorization(t *testing.T) {
	s, db := setupRelayServer(t)
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, s, up.URL)
	key, org := seedUserWithCredit(t, s, "nested-protocol@example.com", "10")
	var kid uint64
	if err := db.Table("api_keys").Select("id").Scan(&kid).Error; err != nil {
		t.Fatal(err)
	}
	grant := func(kind, id string) relay.ProtocolObjectGrant {
		return relay.ProtocolObjectGrant{OrgID: uint64(org), KeyID: kid, Type: kind, Digest: relay.ProtocolObjectDigest(kind, id)}
	}
	p := responsesProfile("responses", "file", "image", "prompt", "tools", "tools.custom", "tool_output_parts", "tools.namespace", "tools.code_interpreter", "tools.image_generation", "tools.file_search", "tools.mcp")
	file := wireMap{"type": "input_file", "file_id": "file_private"}
	image := wireMap{"type": "input_image", "file_id": "file_private"}
	output := func(kind string) wireMap {
		return wireMap{"input": []any{wireMap{"type": kind, "call_id": "c1", "output": []any{wireMap{"type": "input_text", "text": "hi"}, file}}}}
	}
	auto := wireMap{"type": "code_interpreter", "container": wireMap{"type": "auto", "file_ids": []any{"file_private"}}}
	tool := func(m wireMap) wireMap { return wireMap{"input": "go", "tools": []any{m}} }
	cases := []struct {
		path string
		body wireMap
	}{
		{"input[0].content[0].file_id", wireMap{"input": []any{wireMap{"role": "user", "content": []any{file}}}}},
		{"input[0].output[1].file_id", output("function_call_output")},
		{"input[0].output[1].file_id", output("custom_tool_call_output")},
		{"prompt.variables.doc.file_id", wireMap{"input": "go", "prompt": wireMap{"id": "p_ok", "variables": wireMap{"doc": image, "title": "Hello"}}}},
		{"tools[0].container.file_ids[0]", tool(auto)},
		{"tools[0].container", tool(wireMap{"type": "code_interpreter", "container": "cntr_private"})},
		{"tools[0].tools[0].container.file_ids[0]", tool(wireMap{"type": "namespace", "name": "ns", "tools": []any{auto}})},
		{"tools[0].input_image_mask.file_id", tool(wireMap{"type": "image_generation", "input_image_mask": wireMap{"file_id": "file_private"}})},
		{"tools[0].vector_store_ids[0]", tool(wireMap{"type": "file_search", "vector_store_ids": []any{"vs_private"}})},
		{"tools[0].connector_id", tool(wireMap{"type": "mcp", "connector_id": "connector_private", "server_label": "local"})},
	}
	grants := []relay.ProtocolObjectGrant{grant("prompt", "p_ok"), grant("file", "file_private"), grant("container", "cntr_private"), grant("vector_store", "vs_private"), grant("mcp", "connector_private")}
	for _, allowed := range []bool{false, true} {
		for i := 1; i < len(grants); i++ {
			grants[i].KeyID = kid
			if !allowed {
				grants[i].KeyID++
			}
		}
		p["object_grants"] = grants
		testProfile(t, s, up.URL, p)
		for _, tc := range cases {
			last.Store(wireMap{})
			tc.body["model"] = "test-model"
			w, got := s.do(t, "POST", "/v1/responses", key, tc.body)
			sent := last.Load().(wireMap)
			if allowed {
				delete(sent, "store")
				if w.Code != 200 || !reflect.DeepEqual(sent, tc.body) {
					t.Errorf("%s granted status=%d sent=%v", tc.path, w.Code, sent)
				}
				continue
			}
			e, _ := got["error"].(wireMap)
			if w.Code != 400 || len(sent) != 0 || e["param"] != tc.path {
				t.Errorf("%s denied status=%d sent=%v err=%v", tc.path, w.Code, sent, e)
			}
		}
	}
	// Arbitrary schema property names and argument text are never resource references.
	opaque := tool(wireMap{"type": "function", "name": "lookup", "parameters": wireMap{"type": "object", "properties": wireMap{"file_id": wireMap{"type": "string", "default": "not_a_resource"}}}})
	opaque["model"] = "test-model"
	w, _ := s.do(t, "POST", "/v1/responses", key, opaque)
	if w.Code != 200 {
		t.Fatalf("opaque schema incorrectly treated as an object reference: %d", w.Code)
	}
}

func TestP03OverridesPreserveAdmission(t *testing.T) {
	s, db := setupRelayServer(t)
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, s, up.URL)
	key, _ := seedUserWithCredit(t, s, "attempt-guard@example.com", "10")
	override := `{"input":[{"role":"user","content":[{"type":"input_file","file_id":"file_x"}]}],"instructions":null,"store":true,"tools":[{"type":"web_search_preview"}],"temperature":0.5,"metadata":{"key":"extra"},"provider":{"only":["untrusted"]},"models":["private"],"_private":"extra","unexpected":"bad"}`
	if err := relay.ValidateParamOverride(override); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE channels SET param_override=?", override).Error; err != nil {
		t.Fatal(err)
	}
	testProfile(t, s, up.URL, responsesProfile("responses", "metadata", "tools"))
	req := wireMap{"model": "test-model", "input": "go", "instructions": "keep", "metadata": wireMap{"ok": "true"}, "tools": []any{wireMap{"type": "function", "name": "f", "strict": false}}}
	w, out := s.do(t, "POST", "/v1/responses", key, req)
	req["temperature"] = 0.5
	req["store"] = false
	if w.Code != 200 || !reflect.DeepEqual(req, last.Load()) {
		t.Fatalf("post-admission override changed caller fields or dropped safe temperature: %d %v sent=%v", w.Code, out, last.Load())
	}
}
