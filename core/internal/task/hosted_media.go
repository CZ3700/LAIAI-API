package task

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// MediaHosts reserves exact (model, API) pairs at startup. A binding grants
// no channel, credential, feature or quota. The empty value keeps all routes
// on their existing paths.
type MediaHosts struct {
	targets map[hostModel]string
}
type hostModel struct{ model, operation string }

var hostModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@/-]{0,254}$`)
var mediaProviders = map[string][]string{
	"alibaba":   {"dashscope", "wan"},
	"doubao":    {"volcengine", "modelark", "atp_video"},
	"google":    {"veo"},
	"vertex-ai": {"vertex"},
	"hailuo":    {"hailuo", "minimax_video"},
	"jimeng":    {"jimeng_gateway", "jimeng_video"},
	"kling":     {"kling", "kling_video"},
	"sora":      {"sora"},
	"sunoapi":   {"suno"},
	"vidu":      {"vidu"},
	"xai":       {xaiProvider},
}

func ParseMediaHosts(raw string) (MediaHosts, error) {
	var m MediaHosts
	if strings.TrimSpace(raw) == "" {
		return m, nil
	}
	bad := errors.New("invalid LAIAI_MEDIA_HOSTS entry or conflicting model operation")
	var rows []json.RawMessage
	if json.Unmarshal([]byte(raw), &rows) != nil || rows == nil {
		return m, bad
	}
	m.targets = make(map[hostModel]string)
	for _, row := range rows {
		config, err := decodeTaskMap(row, true)
		model, _ := config["model"].(string)
		vendor, _ := config["vendor"].(string)
		operations, _ := config["operations"].([]any)
		if err != nil || len(config) != 3 || !hostModelName.MatchString(model) || len(mediaProviders[vendor]) == 0 || len(operations) == 0 {
			return MediaHosts{}, bad
		}
		if relay.IsVertexOmni(model) && vendor != "vertex-ai" {
			return MediaHosts{}, bad
		}
		for _, item := range operations {
			op, _ := item.(string)
			pair := hostModel{model, op}
			if m.targets[pair] != "" {
				return MediaHosts{}, bad
			}
			switch op {
			case "responses":
			case "video":
				if vendor == "sunoapi" {
					return MediaHosts{}, bad
				}
			case "image_generate", "image_edit":
				if vendor != "doubao" && vendor != "alibaba" {
					return MediaHosts{}, bad
				}
			default:
				return MediaHosts{}, bad
			}
			m.targets[pair] = vendor
		}
	}
	return m, nil
}

func (m MediaHosts) vendor(model, op string) string { return m.targets[hostModel{model, op}] }

// Only the projection and the family are persisted, never the supplied
// prompt, private task ID, raw metadata or a provider's artifact address.
type hostProjection struct {
	Vendor     string `json:"vendor"`
	Operation  string `json:"operation"`
	Background bool   `json:"background,omitempty"`
	Stream     bool   `json:"stream,omitempty"`
}

func (s *Service) HostsResponse(model string) bool {
	return s.MediaHosts.vendor(model, "responses") != ""
}

// HostedImageVendor only selects the dialect. The image relay still owns
// channel eligibility, dispatch and synchronous settlement.
func (s *Service) HostedImageVendor(model, operation string) string {
	if operation != "image_generate" && operation != "image_edit" {
		return ""
	}
	return s.MediaHosts.vendor(model, operation)
}

func (s *Service) submitHost(c *gin.Context, key *identity.APIKey, in SubmitInput, host hostProjection) (*Task, error) {
	if !s.gateVideoCreate(c, key, in.Model) {
		return nil, nil
	}
	in.host = &host
	in.requireWorkflow = true
	ctx := relay.WithVendorIngress(c.Request.Context(), host.Vendor, mediaProviders[host.Vendor]...)
	orig := c.Request
	c.Request = orig.WithContext(ctx)
	defer func() { c.Request = orig }()
	return s.submitHTTP(c, key, in)
}
