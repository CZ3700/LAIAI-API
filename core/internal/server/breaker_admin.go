package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// Only the platform's own targets may be inspected or reset. No credentials
// are loaded by this API. Detached children aren't valid administrative IDs.
func (s *Server) platformTargets(ctx context.Context, id uint64) ([]relay.Channel, error) {
	q := s.db.WithContext(ctx).Select("id,preset_id,raw_provider_type").Where("owner_org_id=0")
	if id != 0 {
		q = q.Where("id=?", id)
	}
	var parents []relay.Channel
	if err := q.Order("id").Find(&parents).Error; err != nil {
		return nil, err
	}
	if len(parents) == 0 && id != 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var children []ChannelSubTargetRow
	q = s.db.WithContext(ctx).Select("channel_id,config_id").Where("status<>?", relationDetached)
	if id != 0 {
		q = q.Where("channel_id=?", id)
	}
	if err := q.Order("channel_id,config_id").Find(&children).Error; err != nil {
		return nil, err
	}
	byID := map[uint64][]uint64{}
	for _, child := range children {
		byID[child.ChannelID] = append(byID[child.ChannelID], child.ConfigID)
	}
	all := make([]relay.Channel, 0, len(parents)+len(children))
	for _, parent := range parents {
		all = append(all, parent)
		for _, child := range byID[parent.ID] {
			all = append(all, relay.Channel{ID: parent.ID, SelectedConfigID: child})
		}
	}
	return all, nil
}

type channelCircuits struct {
	ID         uint64                `json:"channel_id"`
	Parent     relay.CircuitStatus   `json:"channel_meltdown"`
	Subs       []relay.CircuitStatus `json:"sub_channels"`
	Melted     bool                  `json:"melted"`
	Remaining  int                   `json:"cooldown_remaining_sec"`
	Failures   int                   `json:"consecutive_failures"`
	Source     string                `json:"source"`
	ObservedAt time.Time             `json:"observed_at"`
	Revision   uint64                `json:"revision"`
}

func (s *Server) v1ChannelMeltdownStatus(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if ok {
		s.channelCircuitStatus(c, id)
	}
}
func (s *Server) v1ChannelMeltdowns(c *gin.Context) { s.channelCircuitStatus(c, 0) }

func unknownCircuits(c *gin.Context) {
	c.JSON(http.StatusServiceUnavailable, gin.H{"source": "unknown", "observed_at": time.Now().UTC(), "error": "circuit state unavailable"})
}

func (s *Server) channelCircuitStatus(c *gin.Context, id uint64) {
	ctx := c.Request.Context()
	targets, err := s.platformTargets(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "channel not found")
		return
	}
	if err != nil || s.relay == nil {
		unknownCircuits(c)
		return
	}
	states, err := s.relay.ReadCircuits(ctx, targets)
	if err != nil {
		unknownCircuits(c)
		return
	}
	rows := []channelCircuits{}
	for i, target := range targets {
		state := states[i]
		if target.SelectedConfigID == 0 {
			rows = append(rows, channelCircuits{ID: target.ID, Parent: state, Subs: []relay.CircuitStatus{}, Melted: state.Melted, Remaining: state.Remaining, Failures: state.Failures, Source: state.Source, ObservedAt: state.ObservedAt, Revision: state.Revision})
		} else {
			last := &rows[len(rows)-1]
			last.Subs = append(last.Subs, state)
		}
	}
	if id != 0 {
		c.JSON(200, rows[0])
		return
	}
	c.JSON(200, gin.H{"data": rows})
}

func (s *Server) v1ChannelMeltdownReset(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Expected *uint64 `json:"expected_revision"`
		ConfigID uint64  `json:"config_id"`
	}
	if c.Request.ContentLength != 0 && c.ShouldBindJSON(&req) != nil {
		fail(c, 400, "invalid request body")
		return
	}
	if req.Expected == nil {
		fail(c, http.StatusPreconditionRequired, "expected_revision required")
		return
	}
	ctx := c.Request.Context()
	targets, err := s.platformTargets(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "channel not found")
		return
	}
	if err != nil || s.relay == nil {
		unknownCircuits(c)
		return
	}
	for _, tgt := range targets {
		if tgt.SelectedConfigID != req.ConfigID {
			continue
		}
		state, count, err := s.relay.ResetCircuit(ctx, &tgt, *req.Expected)
		if errors.Is(err, relay.ErrCircuitConflict) {
			c.JSON(409, gin.H{"error": "circuit revision changed", "revision": state.Revision})
			return
		}
		if err != nil {
			unknownCircuits(c)
			return
		}
		s.writeAudit(c, "circuit_reset", strconv.FormatUint(id, 10), "config="+strconv.FormatUint(req.ConfigID, 10)+" revision="+strconv.FormatUint(state.Revision, 10))
		c.JSON(200, gin.H{"reset": true, "melted": state.Melted, "cleared_count": count, "revision": state.Revision, "status": state})
		return
	}
	fail(c, 404, "channel target not found")
}

func (s *Server) v1ChannelQuotaReset(c *gin.Context) {
	fail(c, http.StatusNotImplemented, "quota reset unavailable")
}
