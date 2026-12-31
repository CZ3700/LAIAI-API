package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/playground"
)

type pg2026ImageRef struct {
	AssetID uint64 `json:"asset_id"`
	URL     string `json:"url"`
	key     string
}

// Resolve owned images in one read per batch, including older messages which
// only recorded a signed URL. Never sign an object key supplied by the caller.
func (s *Server) v1PG2026ResolveImages(c *gin.Context) {
	var req struct {
		Images []pg2026ImageRef `json:"images"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Images) == 0 || len(req.Images) > 100 {
		fail(c, http.StatusBadRequest, "invalid image references")
		return
	}
	store, _ := s.loadSystemObjectStore()
	var ids []uint64
	var keys, urls []string
	for i := range req.Images {
		ref := &req.Images[i]
		if ref.AssetID > 0 {
			ids = append(ids, ref.AssetID)
			continue
		}
		if len(ref.URL) > 8192 || !strings.HasPrefix(ref.URL, "https://") {
			fail(c, http.StatusBadRequest, "invalid image link")
			return
		}
		if store != nil {
			base, _, _ := strings.Cut(ref.URL, "?")
			ref.key, _ = store.ExtractObjectKey(base)
		}
		if ref.key != "" {
			keys = append(keys, ref.key)
		} else {
			urls = append(urls, ref.URL)
		}
	}
	claims := mustClaims(c)
	var rows []playground.Asset
	err := s.db.WithContext(c.Request.Context()).Select("id", "object_key", "file_url").
		Where("org_id=? AND user_id=? AND is_deleted=0 AND status='done' AND media_type='image'", claims.OrgID, claims.UserID).
		Where("(id IN ? OR object_key IN ? OR file_url IN ?)", ids, keys, urls).
		Find(&rows).Error
	if err != nil {
		fail(c, http.StatusInternalServerError, "failed to load image references")
		return
	}
	byID := make(map[uint64]string, len(rows))
	byKey := make(map[string]string, len(keys))
	byURL := make(map[string]string, len(urls))
	for _, row := range rows {
		link := row.FileURL
		if row.ObjectKey != "" {
			if store == nil {
				continue
			}
			link, err = store.PresignGetURL(row.ObjectKey, time.Hour)
			if err != nil {
				fail(c, http.StatusBadGateway, "failed to sign image")
				return
			}
			byKey[row.ObjectKey] = link
		}
		byID[row.ID] = link
		byURL[row.FileURL] = link
	}
	out := make([]string, len(req.Images))
	for i, ref := range req.Images {
		switch {
		case ref.AssetID > 0:
			out[i] = byID[ref.AssetID]
		case ref.key != "":
			out[i] = byKey[ref.key]
		default:
			out[i] = byURL[ref.URL]
		}
		if !strings.HasPrefix(out[i], "https://") {
			fail(c, http.StatusNotFound, "image unavailable")
			return
		}
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, gin.H{"data": out})
}
