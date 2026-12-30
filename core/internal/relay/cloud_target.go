package relay

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// These declarations can restrict a known adapter. They never turn an
// unknown adapter into a verified OpenAI-compatible channel.
type cloudTargetConfig struct {
	Version      string              `json:"azure_api_version"`
	Deployments  map[string]string   `json:"azure_deployments"`
	Capabilities map[string][]string `json:"cloud_capabilities"`
	invalid      bool
}

var (
	azureDeploymentName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	cloudLocation       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	cloudProject        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,62}$`)
	bedrockModelName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)
)

func parseCloudTarget(raw string, fields map[string]any) cloudTargetConfig {
	var c cloudTargetConfig
	if !strings.Contains(raw, "azure_") && !strings.Contains(raw, "cloud_capabilities") {
		return c
	}
	if json.Unmarshal([]byte(raw), &c) != nil {
		c.invalid = true
		return c
	}
	if _, ok := fields["azure_api_version"]; ok {
		date := strings.TrimSuffix(c.Version, "-preview")
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			c.invalid = true
		}
	}
	if _, ok := fields["azure_deployments"]; ok && c.Deployments == nil {
		c.invalid = true
	}
	if _, ok := fields["cloud_capabilities"]; ok && c.Capabilities == nil {
		c.invalid = true
	}
	return c
}

func (ch *Channel) cloudTarget() cloudTargetConfig {
	if ch.compiled != nil {
		return ch.compiled.cloud
	}
	if ch.ConfigJSON == "" || ch.ConfigJSON == "{}" {
		return cloudTargetConfig{}
	}
	var fields map[string]any
	if json.Unmarshal([]byte(ch.ConfigJSON), &fields) != nil {
		return cloudTargetConfig{invalid: true}
	}
	return parseCloudTarget(ch.ConfigJSON, fields)
}

func (cfg cloudTargetConfig) azureEndpoint(base, model, seg string) (string, error) {
	deploy, explicit := cfg.Deployments[model]
	if !explicit {
		deploy = model
	}
	u, err := url.Parse(base)
	if cfg.invalid || !azureDeploymentName.MatchString(deploy) || err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return "", unavailableFeature("deployment")
	}
	version := cfg.Version
	if version == "" {
		version = AzureAPIVersion
	}
	return fmt.Sprintf("%s/openai/deployments/%s/%s?api-version=%s", base, deploy, seg, version), nil
}

func vertexPublisher(model string) string {
	if !validGoogleModel(model) {
		return ""
	}
	switch {
	case strings.HasPrefix(model, "claude-"):
		return "anthropic"
	case strings.HasPrefix(model, "gemini-"):
		return "google"
	}
	return ""
}

// Some legacy Chat controls have no separate protocol capability entry.
// An explicit cloud allowlist must still apply to their equivalent semantics.
func missingCloudControl(req map[string]any, enabled []string) string {
	if req == nil {
		return ""
	}
	for _, pair := range [][2]string{
		{"functions", "tools"}, {"function_call", "tools"}, {"tool_choice", "tools"},
		{"reasoning_effort", "reasoning_effort"}, {"thinking", "reasoning"}, {"thinkingConfig", "reasoning"},
		{"web_search_options", "web_search_options"}, {"logprobs", "logprobs"}, {"top_logprobs", "logprobs"},
		{"audio", "audio"}, {"modalities", "modalities"}, {"prediction", "prediction"},
	} {
		if v := req[pair[0]]; v != nil && v != false && !slices.Contains(enabled, pair[1]) {
			return pair[0]
		}
	}
	if n, ok := toInt(req["n"]); ok && n != 1 && !slices.Contains(enabled, "n") {
		return "n"
	}
	if !slices.Contains(enabled, "json_object") {
		if format, _ := req["response_format"].(map[string]any); format["type"] == "json_object" {
			return "response_format"
		}
		if text, _ := req["text"].(map[string]any); text != nil {
			if format, _ := text["format"].(map[string]any); format["type"] == "json_object" {
				return "text.format"
			}
		}
	}
	if !slices.Contains(enabled, "tools") {
		messages, _ := req["messages"].([]any)
		for _, value := range messages {
			msg, _ := value.(map[string]any)
			if msg["function_call"] != nil || msg["role"] == "function" || msg["role"] == "tool" {
				return "messages"
			}
		}
	}
	return ""
}

func (e *protocolEnvelope) converseMissing(body map[string]any) string {
	if body == nil || e.directory {
		return ""
	}
	if e.limits.bedrockChecked {
		return e.limits.bedrockIncompatible
	}
	req := body
	if e.operation == ModeResponses || e.operation == ModeArkResponses {
		raw, err := json.Marshal(body)
		if err != nil {
			return "input"
		}
		req, err = bridgeChatRequest(raw)
		if err != nil {
			return "input"
		}
	} else if e.operation != ModeChat {
		return ""
	}
	e.limits.bedrockIncompatible = bedrockIncompatible(req)
	e.limits.bedrockChecked = true
	return e.limits.bedrockIncompatible
}

func (e *protocolEnvelope) cloudMissing(ch *Channel, model string, ad adapter, body map[string]any) string {
	if field := e.attachmentMissing(ad, model); field != "" {
		return field
	}
	switch ad.(type) {
	case azureAdapter, volcengineChatAdapter, vertexAdapter, bedrockAdapter:
	default:
		return ""
	}
	cfg := ch.cloudTarget()
	if cfg.invalid {
		return "deployment"
	}
	switch ad.(type) {
	case azureAdapter:
		if _, err := cfg.azureEndpoint(strings.TrimRight(ch.BaseURL, "/"), model, azureModePaths[ModeChat]); err != nil {
			return "deployment"
		}
	case vertexAdapter:
		if ch.Provider == ProviderVertexExpress && vertexPublisher(model) != "google" {
			return "model"
		}
		if e.limits.signedGoogleCall != "" && vertexPublisher(model) != "google" {
			return e.limits.signedGoogleCall
		}
		if vertexPublisher(model) == "" {
			return "model"
		}
		if vertexIsClaude(model) {
			if n, ok := toInt(body["n"]); ok && n != 1 {
				return "n"
			}
		}
		if body["reasoning_effort"] != nil {
			return "reasoning_effort"
		}
		if body["reasoning"] != nil {
			return "reasoning"
		}
		if body["web_search_options"] != nil {
			return "web_search_options"
		}
	case bedrockAdapter:
		if !bedrockModelName.MatchString(model) {
			return "model"
		}
		if field := e.converseMissing(body); field != "" {
			return field
		}
	}
	enabled, constrained := cfg.Capabilities[model]
	if constrained {
		if field := missingCloudControl(body, enabled); field != "" {
			return field
		}
		for _, feature := range e.required {
			if feature.feature != "text" && !slices.Contains(enabled, feature.feature) {
				return feature.param
			}
		}
	}
	return ""
}
