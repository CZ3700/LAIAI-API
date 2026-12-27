package relay

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestP10CacheUsageReconciliation(t *testing.T) {
	for _, c := range []struct {
		report                                               string
		total, short, long, unknown, chargeShort, chargeLong int64
	}{
		{`"cache_creation_input_tokens":8`, 8, 0, 0, 8, 8, 0},
		{`"cache_creation_input_tokens":9,"cache_creation":{"ephemeral_5m_input_tokens":1,"ephemeral_1h_input_tokens":3}`, 9, 1, 3, 5, 1, 3},
		{`"cache_creation_input_tokens":4,"cache_creation":{"ephemeral_5m_input_tokens":9,"ephemeral_1h_input_tokens":1}`, 4, 0, 0, 4, 4, 0},
		{`"cache_creation":{"ephemeral_5m_input_tokens":7,"ephemeral_1h_input_tokens":3}`, 10, 7, 3, 0, 7, 3},
	} {
		report, ok := strictObject([]byte(`{"input_tokens":20,"cache_read_input_tokens":80,` + c.report + "}"))
		if !ok {
			t.Fatal("invalid test report")
		}
		var u usage
		if err := mergeMessagesUsage(&u, report); err != nil {
			t.Fatal(err)
		}
		if err := mergeMessagesUsage(&u, map[string]any{"output_tokens": json.Number("3")}); err != nil {
			t.Fatal(err)
		}
		var v struct {
			Usage struct {
				Total   int64            `json:"cache_creation_input_tokens"`
				Details map[string]int64 `json:"cache_creation"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(buildUsageOnlyJSON(u)), &v); err != nil {
			t.Fatal(err)
		}
		s, l := u.CacheWrites()
		d := v.Usage.Details
		if u.PromptTokens != c.total+100 || v.Usage.Total != c.total || d["ephemeral_5m_input_tokens"] != c.short || d["ephemeral_1h_input_tokens"] != c.long || d["unknown_input_tokens"] != c.unknown || s != c.chargeShort || l != c.chargeLong {
			t.Errorf("report %s => %s billing %d/%d", c.report, buildUsageOnlyJSON(u), s, l)
		}
	}
}

func TestP10OverridesDoNotInjectCache(t *testing.T) {
	ch := Channel{Provider: "openai", ParamOverride: `{"prompt_cache_key":"wrong","prompt_cache_retention":"24h","cache_control":{"type":"ephemeral"}}`}
	for _, op := range []RelayMode{ModeChat, ModeResponses, ModeResponsesWS} {
		e := protocolEnvelope{operation: op, orgID: 7, publicModel: "short"}
		first, changed := e.prepareAttempt(map[string]any{"prompt_cache_key": "caller"}, &ch, "up", 0)
		second, _ := e.prepareAttempt(map[string]any{}, &ch, "up", 0)
		if !changed || len(stringValue(first["prompt_cache_key"])) != 64 || first["prompt_cache_retention"] != nil || first["cache_control"] != nil || second["prompt_cache_key"] != nil || second["cache_control"] != nil || second["prompt_cache_retention"] != nil {
			t.Errorf("%s uncontrolled cache override", op)
		}
		other, _ := e.prepareAttempt(map[string]any{"prompt_cache_key": "caller"}, &ch, "other", 0)
		if other["prompt_cache_key"] == first["prompt_cache_key"] {
			t.Errorf("%s mapped model missing", op)
		}
		if issue := e.inspect(map[string]any{"prompt_cache_key": strings.Repeat("a", 1025)}, nil); issue == nil || issue.param != "prompt_cache_key" {
			t.Errorf("%s no bounded keys", op)
		}
	}
}

func TestP10StreamingCacheUsage(t *testing.T) {
	c, rec := newSSECtx()
	stream := `data: {"type":"message_start","message":{"usage":{"input_tokens":20,"cache_read_input_tokens":80,"cache_creation_input_tokens":2000,"cache_creation":{"ephemeral_5m_input_tokens":1000,"ephemeral_1h_input_tokens":1000}}}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}

data: {"type":"message_stop"}

`
	u, _, err := anthropicAdapter{}.pipeSSE(c, strings.NewReader(stream))
	if err != nil || !u.completed || u.PromptTokens != 2100 || u.Cached() != 80 || !strings.Contains(rec.Body.String(), `"ephemeral_5m_input_tokens":1000`) || !strings.Contains(rec.Body.String(), `"ephemeral_1h_input_tokens":1000`) {
		t.Fatalf("cache SSE %v %s %s", err, buildUsageOnlyJSON(u), rec.Body)
	}
}
