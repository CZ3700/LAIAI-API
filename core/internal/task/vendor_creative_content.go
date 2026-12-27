package task

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// Enforce the same ceiling for a product fetched through its native URL or
// a task artifact URL. HEAD and byte ranges must describe an admissible
// whole object. Check before sending a successful status or any bytes.
func boundedCreativeContent(c *gin.Context, t *Task, kind string, resp *http.Response) bool {
	switch t.Provider {
	case "midjourney":
	case "suno":
		if parseTaskRequestMeta(t.RequestMetaJSON).AdapterVersion != "sunoapi-v1" {
			return true
		}
	default:
		return true
	}
	limit := int64(16 << 20)
	switch kind {
	case "audio":
		limit = 64 << 20
	case "video":
		limit = 256 << 20
	}
	size := resp.ContentLength
	switch resp.StatusCode {
	case 304, 412, 416:
		return true // No body is relayed.
	case 206:
		_, full, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
		total, err := strconv.ParseInt(full, 10, 64)
		if !ok || err != nil || total < 1 || total > limit {
			taskErr(c, 502, "invalid content size")
			return false
		}
	case 200:
	default:
		taskErr(c, 502, "content unavailable")
		return false
	}
	if size > limit {
		taskErr(c, 502, "content too large")
		return false
	}
	if size >= 0 {
		return true
	}
	// Large media must declare their size. Small chunked images can be
	// checked in a bounded buffer before any part of them is returned.
	if kind == "video" || kind == "audio" || c.Request.Method == http.MethodHead {
		taskErr(c, 502, "missing content size")
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		taskErr(c, 502, "invalid content size")
		return false
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return true
}
