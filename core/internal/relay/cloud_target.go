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

func (e *protocolEnvelope) cloudMissing(ch *Channel, model string, ad adapter) string {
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
		if e.limits.signedGoogleCall != "" && vertexPublisher(model) != "google" {
			return e.limits.signedGoogleCall
		}
		if vertexPublisher(model) == "" {
			return "model"
		}
	case bedrockAdapter:
		if !bedrockModelName.MatchString(model) {
			return "model"
		}
		if e.operation == ModeChat && e.demand.body != nil {
			if !e.limits.bedrockChecked {
				e.limits.bedrockIncompatible = bedrockIncompatible(e.demand.body)
				e.limits.bedrockChecked = true
			}
			if field := e.limits.bedrockIncompatible; field != "" {
				return field
			}
		}
	}
	enabled, constrained := cfg.Capabilities[model]
	if constrained {
		for _, feature := range e.required {
			if feature.feature != "text" && !slices.Contains(enabled, feature.feature) {
				return feature.param
			}
		}
	}
	return ""
}
