package relay

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// The native video ingress shares the Gemini error envelope, including
// rejections from the common key, entitlement and quota checks.
func GoogleVideoError(c *gin.Context, status int, message string) {
	geminiErr(c, status, geminiGRPCStatusFor(status), message)
}

// A Veo target is ephemeral. Neither the caller's project nor any request
// header participates in selecting its resource, base URL or credential.
type VeoTarget struct {
	BaseURL, Resource string
	project, token    string
}

func (t VeoTarget) Authorize(req *http.Request) {
	if t.project != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
		req.Header.Set("X-Goog-User-Project", t.project)
	} else {
		req.Header.Set("X-Goog-Api-Key", t.token)
	}
}

func validVeoTarget(ch *Channel, model string) bool {
	if ch == nil || !validGoogleModel(model) || !strings.HasPrefix(model, "veo-") || len(model) <= 4 || len(model) > 255 {
		return false
	}
	if ch.Provider == "vertex" {
		if !vertexUsesNativeAuth(ch) {
			return false
		}
	} else if ch.Provider != "veo" || ch.Converter != "" || ch.UpstreamPath != "" {
		return false
	}
	for _, override := range []string{ch.HeaderOverride, ch.ParamOverride} {
		switch strings.TrimSpace(override) {
		case "", "{}":
		default:
			return false
		}
	}
	if ch.BaseURL == "" {
		return ch.Provider == "vertex"
	}
	u, err := url.Parse(ch.BaseURL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil &&
		u.RawQuery == "" && !u.ForceQuery && u.RawPath == "" && u.Fragment == "" && !IsMetadataURL(ch.BaseURL)
}

// Use the resolved deployment, not the public alias or the text/chat adapter.
// A configured cloud capability list may narrow the provider's default.
func (ch *Channel) AllowsVeo(model string) bool {
	if !validVeoTarget(ch, model) {
		return false
	}
	cfg := ch.cloudTarget()
	allowed, limited := cfg.Capabilities[model]
	return !cfg.invalid && (!limited || slices.Contains(allowed, "video"))
}

// AuthorizeVeo returns the context carrying the actual token version for the
// same live credential re-checks as Vertex chat. It is per HTTP attempt.
func (m *CredentialManager) AuthorizeVeo(ctx context.Context, ch *Channel, id uint64, credential, model string) (context.Context, VeoTarget, error) {
	var target VeoTarget
	if !validVeoTarget(ch, model) || !ch.AllowsCredentialValue(id, credential) {
		return ctx, target, ErrCredentialUnavailable
	}
	base := strings.TrimRight(ch.BaseURL, "/")
	if ch.Provider == "veo" {
		base = strings.TrimSuffix(base, "/v1beta")
		target = VeoTarget{BaseURL: base + "/v1beta", Resource: "models/" + model, token: credential}
		return ctx, target, nil
	}
	region, sa, err := parseVertexCred(credential)
	if err != nil || !cloudLocation.MatchString(region) || !cloudProject.MatchString(sa.ProjectID) || m == nil {
		return ctx, target, ErrCredentialUnavailable
	}
	if base == "" {
		base = "https://" + region + "-aiplatform.googleapis.com"
		if region == "global" {
			base = "https://aiplatform.googleapis.com"
		}
	}
	base = strings.TrimSuffix(base, "/v1")
	ctx = context.WithValue(ctx, vertexGrantKey{}, &vertexGrant{manager: m, target: credentialTarget(ch, id)})
	token, err := gcpAccessToken(ctx, sa, time.Now())
	if err != nil {
		return ctx, target, ErrCredentialUnavailable
	}
	target = VeoTarget{
		BaseURL: base + "/v1", Resource: "projects/" + sa.ProjectID + "/locations/" + region + "/publishers/google/models/" + model,
		project: sa.ProjectID, token: token,
	}
	return ctx, target, nil
}
