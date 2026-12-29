package relay

import "testing"

func TestP10GeminiUniqueControls(t *testing.T) {
	for _, body := range []string{
		`{"generationConfig":{"thinkingConfig":{"thinkingBudget":2,"thinking_budget":2100}}}`,
		`{"generationConfig":{"thinkingConfig":{"includeThoughts":true,"include_thoughts":false}}}`,
		`{"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW","thinking_level":"HIGH"}}}`,
		`{"generationConfig":{"responseSchema":{},"response_schema":null}}`,
		`{"generationConfig":{"responseMimeType":"application/json","response_mime_type":"text/plain"}}`,
		`{"generationConfig":{"topK":3,"top_k":10}}`,
		`{"generationConfig":{"responseModalities":["TEXT"],"response_modalities":["IMAGE"]}}`,
		`{"systemInstruction":{},"system_instruction":{}}`,
		`{"toolConfig":{},"tool_config":{}}`,
	} {
		in, ok := strictObject([]byte(body))
		if !ok || normalizeGenerate(in) {
			t.Errorf("ambiguous control %s", body)
		}
	}
	in, ok := strictObject([]byte(`{"generation_config":{"thinking_config":{"thinking_budget":12,"include_thoughts":true},"responseSchema":{"properties":{"maxOutputTokens":{},"max_output_tokens":{}}}}}`))
	if !ok || !normalizeGenerate(in) {
		t.Fatal("rejected unambiguous configuration")
	}
	gen := in["generationConfig"].(map[string]any)
	think := gen["thinkingConfig"].(map[string]any)
	if n, valid := vendorInteger(think, "thinkingBudget", 0, 100); !valid || n != 12 || think["includeThoughts"] != true {
		t.Fatal("nested control not normalized")
	}
	if props := gen["responseSchema"].(map[string]any)["properties"].(map[string]any); len(props) != 2 {
		t.Fatal("changed opaque schema")
	}
}

func TestP10InteractionControlScope(t *testing.T) {
	valid := func(extra string) bool {
		body, ok := strictObject([]byte(`{"model":"checks","input":"hi",` + extra + `}`))
		if !ok {
			t.Fatal("invalid fixture")
		}
		v := vendorIngress{input: body, model: "checks", interactions: true}
		return v.inspectInteraction()
	}
	for _, bad := range []string{
		`"generationConfig":{},"generation_config":{}`,
		`"generation_config":{"max_output_tokens":100,"maxOutputTokens":20}`,
		`"generation_config":{"max_output_tokens":100},"maxOutputTokens":20`,
		`"maxOutputTokens":50,"max_output_tokens":20`,
		`"system_instruction":"one","systemInstruction":"two"`,
		`"generation_config":{"max_output_tokens":1.5}`,
		`"generation_config":{"max_output_tokens":"20"}`,
		`"generation_config":{"max_output_tokens":0}`,
	} {
		if valid(bad) {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, good := range []string{`"generation_config":{"max_output_tokens":20}`, `"maxOutputTokens":20`, `"generation_config":{"temperature":0.5},"max_output_tokens":20`} {
		if !valid(good) {
			t.Errorf("rejected %s", good)
		}
	}
}
