package relay

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestE05OperationScope(t *testing.T) {
	prompt := `{"model":"public","prompt":["a","b"],"n":2,"max_tokens":8,"best_of":3}`
	op, ok := parseNativeOperation("/v1/completions", []byte(prompt))
	if !ok || op.output != 48 || op.inputs != 2 || op.choices != 4 {
		t.Fatalf("fanout %+v", op)
	}
	const grant = `{"org_id":7,"provider":"openai","config_id":4,"model":"deployment","operation":"completion","version":"v1","enabled":true}`
	ch := &Channel{ID: 1, SelectedConfigID: 4, Provider: "openai", ConfigJSON: fmt.Sprintf(`{"relay_operations":[%s]}`, grant)}
	if !op.allowed(ch, 7, "deployment") || op.allowed(ch, 8, "deployment") || op.allowed(ch, 7, "public") {
		t.Fatal("grant scope")
	}
	req, err := http.NewRequest("POST", "http://example.invalid/v1/completions", strings.NewReader(prompt))
	if err != nil {
		t.Fatal(err)
	}
	if n, bounded := boundedTokens(ch, req); !bounded || n != int64(len(prompt)+64+48) {
		t.Fatalf("reserved %d known=%v", n, bounded)
	}
	op.stream = true
	if op.allowed(ch, 7, "deployment") {
		t.Fatal("stream permission implied")
	}
	op.stream = false
	ch.SelectedConfigID = 5
	if op.allowed(ch, 7, "deployment") {
		t.Fatal("grant shared across accounts")
	}
	ch.SelectedConfigID = 4
	ch.ConfigJSON = fmt.Sprintf(`{"relay_operations":[%s,%s]}`, grant, grant)
	if op.allowed(ch, 7, "deployment") {
		t.Fatal("conflicting grants")
	}
	for _, bad := range []string{
		`{"model":"a","prompt":["text",[3,5]]}`, `{"model":"a","prompt":[],"n":2}`,
		`{"model":"a","prompt":[1,-1,3]}`, `{"model":"a","prompt":"x","stream":true,"best_of":2}`, `{"model":"a","model":"b","prompt":"x"}`,
	} {
		if _, ok := parseNativeOperation("/v1/completions", []byte(bad)); ok {
			t.Errorf("ambiguous prompt %s", bad)
		}
	}
}
func TestE05ZeroAndTypedInputs(t *testing.T) {
	op, ok := parseNativeOperation("/v1/moderations", []byte(`{"input":[{"type":"text","text":"test"},{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"}}]}`))
	if !ok || op.inputs != 1 || op.model != "omni-moderation-latest" {
		t.Fatal("typed parts must form one item")
	}
	if _, _, err := op.validateJSON([]byte(`{"results":[{"flagged":false,"categories":{"hate":false},"category_scores":{"hate":1.2}}]}`)); err == nil {
		t.Error("invalid score")
	}
	op, ok = parseNativeOperation("/v1/completions", []byte(`{"model":"test","prompt":"hi"}`))
	if !ok {
		t.Fatal("prompt")
	}
	u, _, err := op.validateJSON([]byte(`{"choices":[{"text":"done","finish_reason":"stop","index":0}],"usage":{"completion_tokens":0,"prompt_tokens":0}}`))
	if err != nil || !u.Present || u.missingInput || u.missingOutput || u.PromptTokens != 0 || u.CompletionTokens != 0 {
		t.Fatalf("lost explicit zero %v %+v", err, u)
	}
}
