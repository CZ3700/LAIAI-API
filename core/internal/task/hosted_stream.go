package task

import (
	"encoding/json"
	"fmt"
	"maps"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// Stream framing follows the Responses item/part lifecycle. A worker
// completion can emit one or more artifact paths in a single text item.
type hostStream struct {
	c        *gin.Context
	sequence int
}

func (s *hostStream) send(kind string, fields gin.H) bool {
	fields["type"] = kind
	fields["sequence_number"] = s.sequence
	s.sequence++
	data, err := json.Marshal(fields)
	if err != nil {
		return false
	}
	return relay.WriteHostedFrame(s.c, fmt.Appendf(nil, "event: %s\ndata: %s\n\n", kind, data))
}

func (s *hostStream) start(t *Task, h hostProjection) bool {
	s.c.Header("Content-Type", "text/event-stream")
	s.c.Header("X-Accel-Buffering", "no")
	view := baseMediaResponse(t, h)
	return s.send("response.created", gin.H{"response": view}) &&
		s.send("response.in_progress", gin.H{"response": view})
}

func (s *hostStream) stop(t *Task, h hostProjection, message string) {
	// A transport/wait failure doesn't assert a durable vendor failure.
	view := baseMediaResponse(t, h)
	view["status"] = "incomplete"
	view["incomplete_details"] = gin.H{"reason": "media_not_delivered"}
	view["error"] = gin.H{"code": "media_not_delivered", "message": message}
	s.send("response.incomplete", gin.H{"response": view})
}

func (s *hostStream) finish(t *Task, view gin.H) {
	status, _ := view["status"].(string)
	if status == "completed" {
		item := view["output"].([]gin.H)[0]
		part := item["content"].([]gin.H)[0]
		field := func(k string, v any) gin.H {
			info := gin.H{"output_index": 0, "item_id": item["id"], "content_index": 0, k: v}
			if k == "delta" || k == "text" {
				info["logprobs"] = []any{}
			}
			return info
		}
		if !s.send("response.output_item.added", gin.H{"output_index": 0, "item": mediaMessage(t, "in_progress", []gin.H{})}) ||
			!s.send("response.content_part.added", field("part", mediaText(""))) ||
			!s.send("response.output_text.delta", field("delta", part["text"])) ||
			!s.send("response.output_text.done", field("text", part["text"])) ||
			!s.send("response.content_part.done", field("part", part)) ||
			!s.send("response.output_item.done", gin.H{"output_index": 0, "item": item}) {
			return
		}
	}
	if status == "cancelled" {
		// An already interrupted client cannot be sent a successful answer.
		view = maps.Clone(view)
		status = "incomplete"
		view["status"] = status
		view["incomplete_details"] = gin.H{"reason": "media_cancelled"}
	}
	s.send("response."+status, gin.H{"response": view})
}
