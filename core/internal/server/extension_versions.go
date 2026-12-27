package server

import (
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/adapterhost"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// These endpoints live only under adminRequired. A grant is an additional
// restriction, never an alternative authentication mechanism. An operator
// can split upload/trial/approve/activate/rollback/deactivate across separate identities
// using the read-only LAIAI_ADAPTER_GRANTS map keyed by numeric user ID.
func (s *Server) registerExtensions(admin *gin.RouterGroup) {
	group := admin.Group("/extensions")
	group.GET("", s.extensionList)
	group.GET("/compatibility", s.extensionCompatibility)
	group.GET("/binding", s.extensionBinding)
	group.GET("/:id/history", s.extensionHistory)
	group.POST("", extensionGrant("upload"), s.extensionUpload)
	group.POST("/:id/trial", extensionGrant("trial"), s.extensionTrial)
	group.POST("/:id/approve", extensionGrant("approve"), s.extensionApprove)
	for _, action := range []string{"activate", "rollback", "deactivate"} {
		group.POST("/:id/"+action, extensionGrant(action), s.extensionSwitch(action))
	}
}

func extensionGrant(action string) gin.HandlerFunc {
	raw := os.Getenv("LAIAI_ADAPTER_GRANTS")
	var grants map[string][]string
	configured := raw != ""
	if configured && forward.DecodeAdapterJSON([]byte(raw), &grants) != nil {
		grants = nil
	}
	return func(c *gin.Context) {
		role := c.GetString("actor_role")
		allowed := role == identity.PlatRoleSuperadmin
		if configured {
			actor := strconv.FormatUint(c.GetUint64("actor_id"), 10)
			if c.GetString("actor_label") == "root-token" {
				actor = "root-token"
			}
			allowed = slices.Contains(grants[actor], action)
		}
		if !allowed {
			fail(c, http.StatusForbidden, "extension grant required")
			return
		}
		c.Next()
	}
}

func readAdapterRequest(c *gin.Context, dst any) bool {
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, forward.MaxAdapterMetadata+1))
	if err != nil || forward.DecodeAdapterJSON(data, dst) != nil {
		fail(c, http.StatusBadRequest, "invalid extension request")
		return false
	}
	return true
}

func extensionFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, relay.ErrAdapterConflict):
		fail(c, http.StatusConflict, "extension revision or approval conflict")
	case errors.Is(err, adapterhost.ErrIsolation), errors.Is(err, adapterhost.ErrUnavailable):
		fail(c, http.StatusServiceUnavailable, "isolated adapter worker unavailable")
	case errors.Is(err, adapterhost.ErrTimeout):
		fail(c, http.StatusGatewayTimeout, "adapter transform timed out")
	default:
		fail(c, http.StatusBadRequest, "invalid or unavailable extension")
	}
}

func (s *Server) extensionList(c *gin.Context) {
	versions, err := s.extensions.Versions(c.Request.Context())
	if err != nil {
		extensionFailure(c, err)
		return
	}
	c.JSON(200, gin.H{"versions": versions})
}

func (s *Server) extensionBinding(c *gin.Context) {
	var q struct {
		OrgID     uint64 `form:"org_id"`
		ChannelID uint64 `form:"channel_id"`
		ConfigID  uint64 `form:"config_id"`
		Model     string `form:"model"`
		Operation string `form:"operation"`
	}
	if c.ShouldBindQuery(&q) != nil {
		fail(c, http.StatusBadRequest, "invalid extension scope")
		return
	}
	scope := relay.ExtensionScope{OrgID: q.OrgID, ChannelID: q.ChannelID, ConfigID: q.ConfigID, Model: q.Model}
	binding, err := s.extensions.Binding(c.Request.Context(), scope, q.Operation)
	if err != nil {
		extensionFailure(c, err)
		return
	}
	c.JSON(http.StatusOK, binding)
}

func (s *Server) extensionHistory(c *gin.Context) {
	events, err := s.extensions.History(c.Request.Context(), c.Param("id"))
	if err != nil {
		extensionFailure(c, err)
		return
	}
	c.JSON(200, gin.H{"events": events})
}
func (s *Server) extensionUpload(c *gin.Context) {
	var pkg relay.SignedAdapter
	if !readAdapterRequest(c, &pkg) {
		return
	}
	version, err := s.extensions.Upload(c.Request.Context(), pkg, c.GetString("actor_label"))
	if err != nil {
		extensionFailure(c, err)
		return
	}
	c.JSON(http.StatusCreated, version)
}
func (s *Server) extensionTrial(c *gin.Context) {
	// No fixture payload, URL, token or callback can be supplied by the caller.
	var req struct {
		Against string `json:"against"`
	}
	if !readAdapterRequest(c, &req) {
		return
	}
	proof, err := s.extensions.Trial(c.Request.Context(), c.Param("id"), req.Against, c.GetString("actor_label"))
	if err != nil {
		extensionFailure(c, err)
		return
	}
	c.JSON(http.StatusOK, proof)
}
func (s *Server) extensionApprove(c *gin.Context) {
	var req struct {
		Until int64 `json:"until"`
	}
	if !readAdapterRequest(c, &req) {
		return
	}
	if err := s.extensions.Approve(c.Request.Context(), c.Param("id"), req.Until, c.GetString("actor_label")); err != nil {
		extensionFailure(c, err)
		return
	}
	// A renewal may make an already bound version eligible again, with
	// no binding revision change to evict a cached negative decision.
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"approved_until": req.Until})
}
func (s *Server) extensionSwitch(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			relay.ExtensionScope
			ExpectedRevision *uint64 `json:"expected_revision"`
			RolloutBPS       int     `json:"rollout_bps"`
		}
		if !readAdapterRequest(c, &req) {
			return
		}
		if req.ExpectedRevision == nil {
			fail(c, http.StatusBadRequest, "expected revision required")
			return
		}
		var b relay.ExtensionBinding
		var err error
		ctx, digest, actor := c.Request.Context(), c.Param("id"), c.GetString("actor_label")
		if action == "deactivate" {
			b, err = s.extensions.Deactivate(ctx, digest, req.ExtensionScope, *req.ExpectedRevision, actor)
		} else {
			b, err = s.extensions.Switch(ctx, digest, req.ExtensionScope, *req.ExpectedRevision, req.RolloutBPS, action == "rollback", actor)
		}
		if err != nil {
			extensionFailure(c, err)
			return
		}
		// Binding changes advance both route and access generations. Refresh
		// cached key verification with the route or the next pinned request
		// will be rejected by the live dispatch check.
		s.invalidateCache(relay.KindAll, "")
		c.JSON(http.StatusOK, b)
	}
}

// extensionCompatibility is a migration inventory, not a dry run. Read only
// the protocol declarations of platform channels and never return host URLs,
// account names, credentials, customer-owned channels or request samples.
func (s *Server) extensionCompatibility(c *gin.Context) {
	after, err := strconv.ParseUint(c.DefaultQuery("after", "0"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel cursor")
		return
	}
	type item struct {
		ID         uint64 `json:"id"`
		Provider   string `json:"provider"`
		Converter  string `json:"converter"`
		Resolution string `json:"resolution"`
	}
	var rows []item
	const limit = 200
	if err = s.db.WithContext(c.Request.Context()).Table("channels").Select("id, provider, converter").
		Where("owner_org_id = 0 AND id > ?", after).Order("id").Limit(limit + 1).Find(&rows).Error; err != nil {
		fail(c, http.StatusServiceUnavailable, "channel inventory unavailable")
		return
	}
	var next uint64
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].ID
	}
	for i := range rows {
		row := &rows[i]
		_, builtIn := relay.ProfileFor(row.Provider)
		switch {
		case !relay.ValidConverter(row.Converter):
			row.Resolution = "unsupported_converter"
		case row.Converter == relay.ConverterNone:
			row.Resolution = "explicit_compatibility"
		case row.Converter != "":
			row.Resolution = "explicit_converter"
		case builtIn:
			row.Resolution = "builtin"
		default:
			row.Resolution = "signed_or_explicit_protocol"
		}
	}
	c.JSON(http.StatusOK, gin.H{"channels": rows, "next_after": next})
}
