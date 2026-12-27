package relay

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

// Retain the client family and version, never comments, arbitrary SDK
// extensions, user data or URLs embedded in the User-Agent header.
var clientProduct = regexp.MustCompile(`(?i)^(?:curl|wget|go-http-client|mozilla|okhttp|axios|python-requests|python-httpx|openai|openai-python|openai-node|anthropic|anthropic-python|postmanruntime)/[0-9]{1,5}(?:\.[0-9]{1,5}){0,4}$`)

func diagnosticUserAgent(value string) string {
	product, _, _ := strings.Cut(value, " ")
	if !clientProduct.MatchString(product) {
		return ""
	}
	return product
}

func diagnosticReferer(value string) string {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	origin := u.Scheme + "://" + u.Host
	if len(origin) > 256 {
		return ""
	}
	return origin
}

// These fields are metadata even for opt-in captures. Apply the projection
// after the adapter and delivery policy have consumed the original values.
func projectLogMetadata(inv *invocation.Invocation) {
	inv.UpstreamRequestID = invocation.DiagnosticRequestID(inv.UpstreamRequestID)
	switch inv.FinishReason {
	case "stop", "length", "tool_calls", "function_call", "content_filter", "refusal",
		"end_turn", "stop_sequence", "max_tokens", "max_output_tokens", "tool_use", "pause_turn",
		"completed", "incomplete", "failed", "error", "cancelled":
	default:
		inv.FinishReason = ""
	}
}
