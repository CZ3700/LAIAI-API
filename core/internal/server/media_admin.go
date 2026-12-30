package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

// adminTaskAccessImpact is a read-only rollout preview. Legacy task reads
// were not attributed to individual keys. Count possible dependencies, not
// purported historical reads, and never return another customer's task IDs.
func (s *Server) adminTaskAccessImpact(c *gin.Context) {
	orgID, err := strconv.ParseUint(c.Query("org_id"), 10, 63)
	if err != nil || orgID == 0 {
		fail(c, 400, "org_id is required")
		return
	}
	var counts struct {
		ActiveKeys             int64 `json:"active_keys"`
		UnattributedTasks      int64 `json:"unattributed_tasks"`
		PotentiallySharedTasks int64 `json:"potentially_shared_tasks"`
	}
	err = s.db.WithContext(c.Request.Context()).Raw(`WITH active_keys AS (
		SELECT id FROM api_keys WHERE org_id=? AND status=1 AND (expires_at IS NULL OR expires_at>CURRENT_TIMESTAMP)
	) SELECT (SELECT count(*) FROM active_keys) AS active_keys,
		count(*) FILTER (WHERE k.id IS NULL) AS unattributed_tasks,
		count(*) FILTER (WHERE k.id IS NOT NULL AND (SELECT count(*) FROM active_keys)>1) AS potentially_shared_tasks
		FROM tasks t LEFT JOIN active_keys k ON k.id=t.api_key_id WHERE t.org_id=?`, orgID, orgID).Scan(&counts).Error
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "task scope preview unavailable")
		return
	}
	s.writeAudit(c, "task_access_impact", strconv.FormatUint(orgID, 10), "read task sharing counts")
	c.JSON(200, counts)
}

func (s *Server) adminReplayTaskDelivery(c *gin.Context) {
	var body struct {
		OrgID uint64 `json:"org_id"`
	}
	id := c.Param("id")
	if c.ShouldBindJSON(&body) != nil || body.OrgID == 0 || id == "" {
		fail(c, 400, "org_id and event id are required")
		return
	}
	actor := c.GetString("actor_label")
	if actor == "" {
		actor = "admin"
	}
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := task.ReplayDeliveryTx(tx, body.OrgID, id); err != nil {
			return err
		}
		return tx.Create(&AuditLog{
			Actor: actor, Action: "task_delivery_replay", Target: id,
			Detail: "requeued customer delivery for org " + strconv.FormatUint(body.OrgID, 10),
			IP:     c.ClientIP(), CreatedAt: s.now().UnixMilli(),
		}).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "delivery not found")
		return
	}
	if err != nil {
		fail(c, 503, "delivery replay unavailable")
		return
	}
	c.JSON(200, gin.H{"event_id": id, "status": "pending"})
}

// Preview a single stored rule without running preset migration, changing
// capacity or guessing what an ambiguous legacy res_limit meant.
func (s *Server) adminCascadePreview(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 63)
	if err != nil || id == 0 {
		fail(c, 400, "invalid rule id")
		return
	}
	var rule forward.ForwardRule
	err = s.db.WithContext(c.Request.Context()).Where("id=?", id).Take(&rule).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "rule not found")
		return
	}
	if err != nil {
		fail(c, 503, "rule unavailable")
		return
	}
	// A migration preview has no inbound request. Do not invent a path and reject a valid provider-specific rule.
	resolved, err := forward.ParseForwardConfig(rule.ConfigJSON, rule.Category, "", rule.EID, rule.ID, rule.Name, "")
	if err != nil || !resolved.IsCascade {
		fail(c, 422, "invalid cascade rule")
		return
	}
	s.writeAudit(c, "task_cascade_preview", strconv.FormatUint(id, 10), "read cascade rule preview")
	c.JSON(200, resolved.CascadePreview())
}
