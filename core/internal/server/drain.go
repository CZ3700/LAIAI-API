package server

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// BeginDrain is a one-way local barrier, not an administrative HTTP endpoint.
// Remove this instance from service discovery before signaling the process.
func (s *Server) BeginDrain() {
	if s == nil {
		return
	}
	s.draining.Store(true)
	if s.relay != nil {
		s.relay.BeginDrain()
	}
	if s.taskService != nil {
		s.taskService.BeginDrain()
	}
}

func (s *Server) rejectDuringDrain(c *gin.Context) {
	if !s.draining.Load() {
		return
	}
	if c.Request.Method == http.MethodGet && (c.Request.URL.Path == "/healthz" || c.Request.URL.Path == "/readyz") {
		return
	}
	c.Header("Retry-After", "1")
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "draining", "message": "instance draining"}})
}

func (s *Server) readyz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 750*time.Millisecond)
	defer cancel()
	if reason := s.notReady(ctx); reason != "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "reason": reason})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ready", "role": s.role})
}

func (s *Server) notReady(ctx context.Context) string {
	if s.draining.Load() {
		return "draining"
	}
	sqlDB, err := s.db.DB()
	if err != nil || sqlDB.PingContext(ctx) != nil {
		return "database"
	}
	if s.coordinationRequired && (s.redisClient == nil || s.redisClient.Ping(ctx).Err() != nil) {
		return "coordinator"
	}
	if s.role != "admin" && (s.keyring == nil || s.relay == nil) {
		return "routing_dependencies"
	}
	if s.db.Dialector.Name() == "postgres" {
		if s.role == "all" || s.role == "gateway" {
			if s.relay == nil || !s.relay.RouteReady(ctx) {
				return "snapshot"
			}
		}
		if s.role == "all" || s.role == "worker" {
			if !s.taskService.WorkerReady() || s.taskService.WakeChan() == nil {
				return "task_dependencies"
			}
		}
	}
	if s.draining.Load() {
		return "draining"
	}
	return ""
}

func (s *Server) healthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
