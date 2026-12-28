package relay

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/idgen"
)

// Each output item has a stable index assigned at its first delta. Distinct
// reasoning, refusal and text channels never share bytes or completion events.
type responseBridgePart struct {
	kind  string
	id    string
	index int
	data  strings.Builder
}

func (p *responseBridgePart) eventStem() string {
	if p.kind == "summary_text" {
		return "response.reasoning_summary_text"
	}
	return "response." + p.kind
}
func (p *responseBridgePart) segment() gin.H {
	switch p.kind {
	case "summary_text":
		return gin.H{"type": "summary_text", "text": p.data.String()}
	case "refusal":
		return gin.H{"type": "refusal", "refusal": p.data.String()}
	default:
		return gin.H{"type": "output_text", "text": p.data.String(), "annotations": []any{}}
	}
}
func (p *responseBridgePart) item(complete bool) gin.H {
	status := "in_progress"
	segments := []any{}
	if complete {
		segments = append(segments, p.segment())
		status = "completed"
	}
	if p.kind == "summary_text" {
		return gin.H{"type": "reasoning", "id": p.id, "summary": segments, "status": status}
	}
	return gin.H{"type": "message", "id": p.id, "role": "assistant", "status": status, "content": segments}
}

func (s *responsesSSE) emitPart(w sseFlusher, p *responseBridgePart, kind string, attr string, value any) {
	payload := gin.H{"type": kind, "item_id": p.id, "output_index": p.index, "sequence_number": s.nextSeq(), attr: value}
	if p.kind == "summary_text" {
		payload["summary_index"] = 0
	} else {
		payload["content_index"] = 0
	}
	writeResponsesEvent(w, kind, payload)
}
func (s *responsesSSE) appendPart(w sseFlusher, kind, delta string) {
	if delta == "" {
		return
	}
	if s.parts == nil {
		s.parts = make(map[string]*responseBridgePart)
	}
	p := s.parts[kind]
	if p == nil {
		prefix, added := "msg_", "response.content_part.added"
		if kind == "summary_text" {
			prefix, added = "rs_", "response.reasoning_summary_part.added"
		}
		p = &responseBridgePart{kind: kind, index: s.nextIndex, id: prefix + idgen.NewULID()}
		s.nextIndex++
		s.parts[kind] = p
		s.partOrder = append(s.partOrder, p)
		writeResponsesEvent(w, "response.output_item.added", gin.H{"type": "response.output_item.added", "sequence_number": s.nextSeq(), "output_index": p.index, "item": p.item(false)})
		s.emitPart(w, p, added, "part", p.segment())
	}
	p.data.WriteString(delta)
	s.emitPart(w, p, p.eventStem()+".delta", "delta", delta)
}

func (s *responsesSSE) finishPart(w sseFlusher, p *responseBridgePart) gin.H {
	valueKey, done := "text", "response.content_part.done"
	if p.kind == "summary_text" {
		done = "response.reasoning_summary_part.done"
	}
	if p.kind == "refusal" {
		valueKey = "refusal"
	}
	s.emitPart(w, p, p.eventStem()+".done", valueKey, p.data.String())
	s.emitPart(w, p, done, "part", p.segment())
	item := p.item(true)
	writeResponsesEvent(w, "response.output_item.done", gin.H{"type": "response.output_item.done", "sequence_number": s.nextSeq(), "output_index": p.index, "item": item})
	return item
}
