package forward

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestTypedAdapterMapping(t *testing.T) {
	rules := json.RawMessage(`{
 "model":"model_id",
 "messages":{"path":"payload.turns","type":"array"},
 "max_tokens":{"path":"payload.limit","type":"integer"},
 "stream":{"path":"realtime","type":"bool"},
 "temperature":{"path":"t","type":"number","nullable":true},
 "user":{"path":"nickname","type":"string"},
 "seed":{"path":"s","type":"integer","optional":true},
 "style":{"path":"format","type":"string","enum":{"short":"S","long":"L"}},
 "fixed":{"path":"params.mode","const":0,"type":"integer"}
 }`)
	m, err := CompileMapping(rules, false)
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"model": "m", "messages": []any{map[string]any{"content": "text"}}, "stream": false, "max_tokens": json.Number("0"), "temperature": nil, "user": "", "style": "short"}
	out, err := m.Apply(input)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	const want = `{"format":"S","model_id":"m","nickname":"","params":{"mode":0},"payload":{"limit":0,"turns":[{"content":"text"}]},"realtime":false,"t":null}`
	if string(got) != want {
		t.Fatalf("mapped output = %s", got)
	}
	out["payload"].(map[string]any)["turns"].([]any)[0].(map[string]any)["content"] = "changed"
	if input["messages"].([]any)[0].(map[string]any)["content"] != "text" {
		t.Fatal("mapping mutated its input")
	}
	for _, bad := range []map[string]any{{"max_tokens": 0.4}, {"style": "unknown"}, {"user": nil}, {"stream": 0}} {
		for k, v := range bad {
			before := input[k]
			input[k] = v
			if result, e := m.Apply(input); !errors.Is(e, ErrMapping) || result != nil {
				t.Fatalf("bad %s accepted", k)
			}
			input[k] = before
		}
	}
	delete(input, "max_tokens")
	if _, err := m.Apply(input); !errors.Is(err, ErrMapping) {
		t.Fatal("missing required value accepted")
	}
	for _, raw := range []string{
		`{"a":"same","b":"same"}`, `{"a":"b.c","c":"b"}`, `{"a":"org_id"}`,
		`{"model":{"path":"m","const":"different"}}`, `{"model":"a","model":"b"}`,
		`{"a":{"path":"nested.authorization"}}`, `{"a":{"path":"x","type":"jsonscript"}}`,
	} {
		if _, err := CompileMapping([]byte(raw), false); err == nil {
			t.Errorf("unsafe mapping accepted: %s", raw)
		}
	}
	if _, err := CompileMapping([]byte(`{"text":"result","finish_reason":"result.stop"}`), true); err == nil {
		t.Fatal("ambiguous source paths accepted")
	}
	decode, err := CompileMapping([]byte(`{"text":"body.result","finish_reason":{"path":"stop","enum":{"END":"stop"}}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	response, err := decode.Apply(map[string]any{"body": map[string]any{"result": ""}, "stop": "END"})
	if err != nil || response["text"] != "" || response["finish_reason"] != "stop" {
		t.Fatal("response mapping failed")
	}
}

func TestAdapterHostBuild(t *testing.T) {
	k := AdapterKey{Provider: "fixture", Version: "1.0.0", Operation: "video.task"}
	endpoint := AdapterEndpoint{Key: k, Path: "/v2/work", PollPath: "/v2/work/{task_id}", DownloadPath: "/v2/work/{task_id}/content"}
	submit, err := endpoint.Request(t.Context(), "https://example.invalid/v2", AuthBearer, "secret", AdapterSubmit, "", []byte("{}"))
	if err != nil || submit.Method != "POST" || submit.GetBody != nil {
		t.Fatal("submission must not be replayable by the transport")
	}
	req, err := endpoint.Request(t.Context(), "https://example.invalid/v2", AuthBearer, "secret", AdapterDownload, "job-17", nil)
	if err != nil || req.Method != "GET" || req.URL.Path != "/v2/work/job-17/content" || req.Header.Get("Authorization") != "Bearer secret" {
		t.Fatal("invalid host request")
	}
	for _, id := range []string{"..", "x?key=a", "b/c", "%2f", ""} {
		if _, err := endpoint.Request(t.Context(), "https://example.invalid", AuthBearer, "secret", AdapterPoll, id, nil); err == nil {
			t.Errorf("unsafe task reference %q accepted", id)
		}
	}
	for _, host := range []string{"javascript:123", "https://user@host", "https://host/?a=b", "https://host/#frag"} {
		if _, err := endpoint.Request(t.Context(), host, AuthBearer, "secret", AdapterPoll, "id", nil); err == nil {
			t.Errorf("unsafe host accepted")
		}
	}
}

func TestAdapterEnumFixture(t *testing.T) {
	mapping, err := CompileMapping([]byte(`{"finish_reason":{"path":"reason","type":"string","enum":{"A":"stop","B":"A"}}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		vendor, err := mapping.Fixture(map[string]any{"finish_reason": "stop"})
		if err != nil || vendor["reason"] != "A" {
			t.Fatal("fixture inversion depended on map iteration order")
		}
	}
	mapping, err = CompileMapping([]byte(`{"finish_reason":{"path":"reason","enum":{"A":"stop","B":"stop"}}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mapping.Fixture(map[string]any{"finish_reason": "stop"}); err == nil {
		t.Fatal("ambiguous fixture accepted")
	}
}

func TestStableAdapterRollout(t *testing.T) {
	binding := AdapterSelection{Key: AdapterKey{Provider: "fixture", Version: "2.0.0", Operation: "chat.text"}, Digest: strings.Repeat("a", 64), PreviousVersion: "1.0.0", PreviousDigest: strings.Repeat("b", 64), RolloutBPS: 2500}
	resolver := new(Resolver)
	count := 0
	for org := uint64(1); org <= 1000; org++ {
		k, digest, err := resolver.ResolveAdapter(org, binding)
		if err != nil {
			t.Fatal(err)
		}
		if digest == binding.Digest {
			count++
		}
		binding.Key.Operation = "video.task"
		k2, digest2, err := new(Resolver).ResolveAdapter(org, binding)
		binding.Key.Operation = "chat.text"
		if err != nil || k2.Version != k.Version || digest2 != digest {
			t.Fatal("cohort changed across operations or gateways")
		}
		if digest == binding.PreviousDigest {
			initial := binding
			initial.PreviousDigest = ""
			initial.PreviousVersion = ""
			if _, _, err := resolver.ResolveAdapter(org, initial); err == nil {
				t.Fatal("new rollout admitted an out-of-cohort organization")
			}
		}
	}
	if count < 190 || count > 310 {
		t.Fatalf("unexpected deterministic cohort size %d", count)
	}
}
