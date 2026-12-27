package relay

import (
	"context"
	"net/http"
	"net/url"
	"path"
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

// IsVertexOmni names deployments with a supported background video contract.
// Do not infer this capability from a prefix or from text Interactions support.
func IsVertexOmni(model string) bool {
	switch model {
	case "gemini-omni-1.2-flash", "gemini-omni-1.1-flash-preview", "gemini-omni-flash-preview":
		return true
	}
	return false
}

func veoBase(ch *Channel, model string) (string, bool) {
	if ch == nil || ch.OwnerOrgID != 0 || !validGoogleModel(model) || len(model) <= 4 || len(model) > 255 {
		return "", false
	}
	if !strings.HasPrefix(model, "veo-") && !(ch.Provider == "vertex" && IsVertexOmni(model)) {
		return "", false
	}
	if ch.Provider == "vertex" {
		if !vertexUsesNativeAuth(ch) {
			return "", false
		}
	} else if ch.Provider != "veo" || ch.Converter != "" || ch.UpstreamPath != "" {
		return "", false
	}
	for _, override := range []string{ch.HeaderOverride, ch.ParamOverride} {
		switch strings.TrimSpace(override) {
		case "", "{}":
		default:
			return "", false
		}
	}
	if ch.BaseURL == "" {
		return "", ch.Provider == "vertex"
	}
	u, err := url.Parse(ch.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.EscapedPath() != u.Path || IsMetadataURL(ch.BaseURL) {
		return "", false
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" && (path.Clean(u.Path) != u.Path || u.Path == "/") {
		return "", false
	}
	// Operators may configure an origin or a versioned reverse proxy. Pin
	// the outbound protocol version without stripping the proxy prefix.
	switch path.Base(u.Path) {
	case "v1", "v1beta", "v1beta1":
		u.Path = strings.TrimSuffix(u.Path, "/"+path.Base(u.Path))
	}
	return u.String(), true
}

// Use the resolved deployment, not the public alias or the text/chat adapter.
// A configured cloud capability list may narrow the provider's default.
func (ch *Channel) AllowsVeo(model string) bool {
	return strings.HasPrefix(model, "veo-") && ch.allowsGoogleVideo(model)
}

func (ch *Channel) AllowsVertexOmni(model string) bool {
	return IsVertexOmni(model) && ch.allowsGoogleVideo(model)
}

func (ch *Channel) allowsGoogleVideo(model string) bool {
	if _, ok := veoBase(ch, model); !ok {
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
	base, ok := veoBase(ch, model)
	if !ok || !ch.AllowsCredentialValue(id, credential) {
		return ctx, target, ErrCredentialUnavailable
	}
	if ch.Provider == "veo" {
		target = VeoTarget{BaseURL: base + "/v1beta", Resource: "models/" + model, token: credential}
		return ctx, target, nil
	}
	region, sa, err := parseVertexCred(credential)
	omni := IsVertexOmni(model)
	if err != nil || !cloudLocation.MatchString(region) || omni && region != "global" || !cloudProject.MatchString(sa.ProjectID) || m == nil {
		return ctx, target, ErrCredentialUnavailable
	}
	if base == "" {
		base = "https://" + region + "-aiplatform.googleapis.com"
		if region == "global" {
			base = "https://aiplatform.googleapis.com"
		}
	}
	ctx = context.WithValue(ctx, vertexGrantKey{}, &vertexGrant{manager: m, target: credentialTarget(ch, id)})
	token, err := gcpAccessToken(ctx, sa, time.Now())
	if err != nil {
		return ctx, target, ErrCredentialUnavailable
	}
	target = VeoTarget{
		BaseURL: base + "/v1", Resource: "projects/" + sa.ProjectID + "/locations/" + region + "/publishers/google/models/" + model,
		project: sa.ProjectID, token: token,
	}
	if omni {
		target.BaseURL = base + "/v1beta1"
		target.Resource = "projects/" + sa.ProjectID + "/locations/global/interactions"
	}
	return ctx, target, nil
}
