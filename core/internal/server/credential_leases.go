package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

func (s *Server) registerCredentialLeases(group *gin.RouterGroup, byok bool) {
	path := "/channels/:id/credential-leases"
	if byok {
		path = "/org/byok-channels/:id/credential-leases"
	}
	g := group.Group(path)
	if !byok {
		g.Use(s.requireSuperadmin())
	}
	handler := s.credentialLeaseHandler(byok)
	g.GET("", handler)
	g.POST("", handler)
	g.POST("/:lease_action", handler)
}

type leaseAction struct {
	CredentialID   uint64 `json:"credential_id"`
	ConfigID       uint64 `json:"config_id"`
	Kind           string `json:"kind"`
	Project        string `json:"project"`
	Account        string `json:"account"`
	Version        uint64 `json:"version"`
	ExpiresAt      int64  `json:"expires_at"`
	APIKey         string `json:"api_key"`
	OverlapSeconds int64  `json:"overlap_seconds"`
}

func (s *Server) credentialLeaseHandler(byok bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var owner uint64
		if byok {
			var ok bool
			owner, ok = s.byokRequireManager(c)
			if !ok {
				return
			}
		}
		chID, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil || chID == 0 {
			fail(c, http.StatusBadRequest, "invalid channel")
			return
		}
		if s.keyring == nil {
			fail(c, http.StatusServiceUnavailable, "credential service unavailable")
			return
		}
		ctx := c.Request.Context()
		var count int64
		if s.db.WithContext(ctx).Model(&relay.Channel{}).Where("id = ? AND owner_org_id = ?", chID, owner).Count(&count).Error != nil || count != 1 {
			fail(c, http.StatusNotFound, "channel not found")
			return
		}
		manager := s.credentialLeases
		if c.Request.Method == http.MethodGet {
			states, err := manager.List(ctx, chID, owner)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "credential state unavailable")
				return
			}
			c.JSON(http.StatusOK, gin.H{"credentials": states})
			return
		}
		var req leaseAction
		if !readAdapterRequest(c, &req) {
			return
		}
		target := relay.CredentialTarget{ChannelID: chID, ConfigID: req.ConfigID, CredentialID: req.CredentialID, OwnerOrgID: owner}
		status := http.StatusOK
		action := c.Param("lease_action")
		if byok && (target.ConfigID != 0 || target.CredentialID != 0 || action == "refresh" || req.Kind != "" && req.Kind != relay.CredentialAPIKey) {
			fail(c, http.StatusForbidden, "unsupported credential scope")
			return
		}
		switch action {
		case "":
			err = manager.Enroll(ctx, target, req.Kind, req.Project, req.Account, req.ExpiresAt)
			status = http.StatusCreated
			action = "enroll"
		case "rotate":
			if !usableChannelKey(req.APIKey) {
				fail(c, http.StatusBadRequest, "invalid api_key")
				return
			}
			err = manager.Rotate(ctx, target, req.Version, req.APIKey, req.ExpiresAt, req.OverlapSeconds)
		case "rollback":
			err = manager.Rollback(ctx, target, req.Version)
		case "pause":
			err = manager.ChangeState(ctx, target, req.Version, "paused")
		case "resume":
			err = manager.ChangeState(ctx, target, req.Version, "active")
		case "revoke":
			err = manager.ChangeState(ctx, target, req.Version, "revoked")
		case "test":
			err = manager.Test(ctx, target)
		case "refresh":
			err = manager.Refresh(ctx, target, req.Version)
		default:
			fail(c, http.StatusNotFound, "unknown credential action")
			return
		}
		if err != nil {
			if errors.Is(err, relay.ErrCredentialConflict) {
				fail(c, http.StatusConflict, "credential version conflict")
				return
			}
			fail(c, http.StatusBadRequest, "credential action unavailable")
			return
		}
		if action != "test" {
			s.invalidateCache(relay.KindChannel, "")
		}
		s.writeAudit(c, "credential_"+action, strconv.FormatUint(chID, 10), fmt.Sprintf("config=%d credential=%d", req.ConfigID, req.CredentialID))
		state, err := manager.State(ctx, target)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "credential state unavailable")
			return
		}
		c.JSON(status, state)
	}
}

// Legacy preset writes can copy raw envelopes. Check every source inside
// the caller's transaction before allowing a channel to inherit any of them.
func unmanagedChannelTargets(tx *gorm.DB, primary *v1ChannelConfig, subs []v1ChannelConfig) bool {
	m := relay.NewCredentialManager(tx, nil)
	ctx := tx.Statement.Context
	if primary != nil && !m.AllowsUnmanagedAccess(ctx, 0, primary.ID) {
		return false
	}
	for _, sub := range subs {
		if (primary == nil || primary.ID != sub.ID) && !m.AllowsUnmanagedAccess(ctx, 0, sub.ID) {
			return false
		}
	}
	return true
}

// An independent management token can still load account groups. Never
// fall back to the managed inference credential for that operation.
func (s *Server) groupAPIKey(ctx context.Context, row channelConfigRow, accessToken string) (string, bool) {
	if row.APIKeyEnc != "" && !s.credentialLeases.AllowsUnmanagedAccess(ctx, 0, row.ID) {
		return "", accessToken != ""
	}
	return s.decryptConfigSecret(row.APIKeyEnc), true
}
