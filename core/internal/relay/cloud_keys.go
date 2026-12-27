package relay

import (
	"regexp"
	"strings"
)

const (
	ProviderVertexExpress = "vertex_express"
	ProviderBedrockBearer = "bedrock_bearer"
	ProviderDifyChat      = "dify_chat"
	difyChatRoot          = "https://api.dify.ai"
	vertexExpressRoot     = "https://aiplatform.googleapis.com"
)

// A key does not carry a target. Bind the regional service in configuration,
// before selecting credentials. The ordinary signed profiles are unchanged.
var bedrockBearerRoot = regexp.MustCompile(`^https://bedrock-runtime\.([a-z]{2}(?:-[a-z0-9]+)+-[0-9]+)\.amazonaws\.com$`)

func CloudKeyProvider(provider string) bool {
	return provider == ProviderVertexExpress || provider == ProviderBedrockBearer || provider == ProviderDifyChat
}

func ValidCloudAPIKey(key string) bool {
	if key == "" || len(key) > 8192 {
		return false
	}
	for _, b := range []byte(key) {
		if b <= 0x20 || b >= 0x7f || b == '|' || b == '{' || b == '}' || b == '"' {
			return false
		}
	}
	return true
}

// ValidCloudKeyTarget is also used by channel create and update handlers.
// No service-account token, deployment path or query key is accepted.
func ValidCloudKeyTarget(provider, root, converter, upstreamPath, headers string) bool {
	headers = strings.TrimSpace(headers)
	if converter != "" || upstreamPath != "" || (headers != "" && headers != "{}") {
		return false
	}
	root = strings.TrimSuffix(root, "/")
	switch provider {
	case ProviderDifyChat:
		return root == difyChatRoot || root == difyChatRoot+"/v1"
	case ProviderVertexExpress:
		return root == vertexExpressRoot || root == vertexExpressRoot+"/v1"
	case ProviderBedrockBearer:
		return bedrockBearerRoot.MatchString(root)
	}
	return false
}

func (ch *Channel) validCloudKeyRoute() bool {
	if ch.Provider == ProviderDifyChat && !ValidDifyParameters(ch.ParamOverride) {
		return false
	}
	return ch.OwnerOrgID == 0 && ch.DefaultForwardRuleID == 0 &&
		ValidCloudKeyTarget(ch.Provider, ch.BaseURL, ch.Converter, ch.UpstreamPath, ch.HeaderOverride)
}

func (ch *Channel) fixedChatTarget() bool {
	return ch.Converter == ConverterToOllama || CloudKeyProvider(ch.Provider)
}

func (ch *Channel) admitsFixedChat(model string) bool {
	if ch.ModelForwardRuleID(model) != 0 {
		return false
	}
	if CloudKeyProvider(ch.Provider) {
		return ch.validCloudKeyRoute()
	}
	return ollamaRoute(ch)
}
