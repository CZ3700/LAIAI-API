package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func (s *Server) adminProbeProtocol(c *gin.Context) {
	if s.relay == nil {
		fail(c, 503, "relay not configured")
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	var body relay.ProtocolProbe
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10))
	dec.DisallowUnknownFields()
	if err != nil || id == 0 || dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body.Model == "" {
		fail(c, 400, "invalid protocol declaration")
		return
	}
	evidence, err := s.relay.ProbeChannelProtocol(c.Request.Context(), id, body)
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, relay.ErrProbeDisabled):
			status = 403
		case errors.Is(err, relay.ErrProbeTarget):
			status = 400
		case errors.Is(err, relay.ErrProbeChanged):
			status = 409
		}
		s.writeAudit(c, "protocol_probe", c.Param("id"), "verification failed")
		fail(c, status, err.Error())
		return
	}
	s.writeAudit(c, "protocol_probe", c.Param("id"), "verified "+evidence.Version)
	c.JSON(http.StatusOK, gin.H{"verified": true, "evidence_date": evidence.Date, "version": evidence.Version})
}
