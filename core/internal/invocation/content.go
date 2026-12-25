package invocation

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DefaultMaxLogContentBytes caps each stored request/response/upstream text field.
const DefaultMaxLogContentBytes = 64 << 10

const truncatedLogSuffix = "\n...[truncated]"

var (
	reDataURIBase64 = regexp.MustCompile(`(data:[^;\s"']+;base64,)[A-Za-z0-9+/=]{100,}`)
	reQuotedBase64  = regexp.MustCompile(`"[A-Za-z0-9+/]{200,}={0,2}"`)
)

// InvocationContent stores optional sanitized request/response payloads for models
// with enable_log_content=1, kept in a separate table from metadata-only invocations.
type InvocationContent struct {
	InvocationID       uint64    `gorm:"primaryKey;autoIncrement:false;column:invocation_id" json:"invocation_id"`
	RequestID          string    `gorm:"column:request_id" json:"request_id"`
	RequestContent     string    `gorm:"column:request_content" json:"request_content,omitempty"`
	ResponseContent    string    `gorm:"column:response_content" json:"response_content,omitempty"`
	UpstreamReqContent string    `gorm:"column:upstream_req_content" json:"upstream_req_content,omitempty"`
	BillingDetail      string    `gorm:"column:billing_detail" json:"billing_detail,omitempty"`
	CreatedAt          time.Time `gorm:"column:created_at" json:"created_at"`
}

func (InvocationContent) TableName() string { return "invocation_contents" }

// SanitizeLogContent masks embedded base64 blobs (matching tkeapi behavior)
// and enforces a UTF-8-safe byte cap.
func SanitizeLogContent(text string, maxBytes int) string {
	if text == "" {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogContentBytes
	}
	out := reDataURIBase64.ReplaceAllString(text, "base64数据")
	out = reQuotedBase64.ReplaceAllString(out, `"base64数据"`)
	if len(out) <= maxBytes {
		return out
	}
	cut := maxBytes - len(truncatedLogSuffix)
	if cut <= 0 {
		cut = maxBytes
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		return out[:cut]
	}
	for cut > 0 && !utf8.RuneStart(out[cut]) {
		cut--
	}
	return out[:cut] + truncatedLogSuffix
}

func extractUsageFromFrame(frame map[string]any) (any, string) {
	if frame == nil {
		return nil, ""
	}
	if u, ok := frame["usage"]; ok && u != nil {
		return u, "usage"
	}
	if u, ok := frame["tokenhub_usage"]; ok && u != nil {
		return u, "usage"
	}
	for _, nested := range []string{"response", "interaction", "data"} {
		if m, ok := frame[nested].(map[string]any); ok {
			if u, ok := m["usage"]; ok && u != nil {
				return u, "usage"
			}
		}
	}
	if um, ok := frame["usageMetadata"]; ok && um != nil {
		return um, "usageMetadata"
	}
	return nil, ""
}

func mergeUsageValue(prev, next any) any {
	nextMap, nextIsMap := next.(map[string]any)
	prevMap, prevIsMap := prev.(map[string]any)
	if !nextIsMap {
		return next
	}
	var merged map[string]any
	if prevIsMap {
		merged = maps.Clone(prevMap)
	} else {
		merged = make(map[string]any, len(nextMap))
	}
	for k, v := range nextMap {
		if v == nil {
			continue
		}
		if existing, exists := merged[k]; exists {
			if _, emOk := existing.(map[string]any); emOk {
				if _, nmOk := v.(map[string]any); nmOk {
					merged[k] = mergeUsageValue(existing, v)
					continue
				}
			}
		}
		merged[k] = v
	}
	return merged
}

// ExtractUsageJSON extracts only the model usage envelope ({"usage":...} or {"usageMetadata":...})
// from a JSON or SSE response so token stats remain visible when enable_log_content=0.
func ExtractUsageJSON(raw string, isStream bool) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !isStream {
		var obj map[string]any
		if json.Unmarshal([]byte(trimmed), &obj) == nil && obj != nil {
			if u, key := extractUsageFromFrame(obj); u != nil {
				if b, err := json.Marshal(map[string]any{key: u}); err == nil {
					return string(b)
				}
			}
		}
	}
	var (
		usageObj any
		usageKey string
	)
	for line := range strings.SplitSeq(trimmed, "\n") {
		lt := strings.TrimSpace(line)
		data, ok := strings.CutPrefix(lt, "data:")
		if !ok {
			if !strings.HasPrefix(lt, "{") {
				continue
			}
			data = lt
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var frame map[string]any
		if json.Unmarshal([]byte(data), &frame) != nil || frame == nil {
			continue
		}
		if u, key := extractUsageFromFrame(frame); u != nil {
			usageObj = mergeUsageValue(usageObj, u)
			if usageKey == "" {
				usageKey = key
			}
		}
		if evType, _ := frame["type"].(string); evType == "message_start" {
			if msg, ok := frame["message"].(map[string]any); ok {
				if u, ok := msg["usage"]; ok && u != nil {
					usageObj = mergeUsageValue(usageObj, u)
					if usageKey == "" {
						usageKey = "usage"
					}
				}
			}
		}
	}
	if usageObj == nil || usageKey == "" {
		return ""
	}
	b, err := json.Marshal(map[string]any{usageKey: usageObj})
	if err != nil {
		return ""
	}
	return string(b)
}

// EnsureUsageInJSON injects a fallback {"usage": ...} field into a JSON object response
// when neither "usage" nor "usageMetadata" is already present.
func EnsureUsageInJSON(contentJSON, fallbackUsageJSON string) string {
	if strings.TrimSpace(fallbackUsageJSON) == "" || strings.TrimSpace(contentJSON) == "" {
		return contentJSON
	}
	var obj map[string]any
	if json.Unmarshal([]byte(contentJSON), &obj) != nil || obj == nil {
		return contentJSON
	}
	if _, hasUsage := obj["usage"]; hasUsage {
		return contentJSON
	}
	if _, hasMeta := obj["usageMetadata"]; hasMeta {
		return contentJSON
	}
	var fb map[string]any
	if json.Unmarshal([]byte(fallbackUsageJSON), &fb) != nil || fb == nil {
		return contentJSON
	}
	if u, ok := fb["usage"]; ok && u != nil {
		obj["usage"] = u
	} else if um, ok := fb["usageMetadata"]; ok && um != nil {
		obj["usageMetadata"] = um
	} else {
		return contentJSON
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return contentJSON
	}
	return string(b)
}

// AggregateSSEResponse folds OpenAI / Anthropic / Gemini / Responses SSE data frames into a compact JSON summary
// suitable for prettyJson display in the logs UI. Falls back to rawSSE if no JSON frames are parsed.
func AggregateSSEResponse(rawSSE string, maxBytes int) string {
	if rawSSE == "" {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogContentBytes
	}
	var (
		id           string
		model        string
		finishReason string
		contentBuf   strings.Builder
		reasoningBuf strings.Builder
		toolCalls    []any
		usageObj     any
		usageKey     string
		chunkCount   int
	)
	for line := range strings.SplitSeq(rawSSE, "\n") {
		trimmed := strings.TrimSpace(line)
		data, ok := strings.CutPrefix(trimmed, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var frame map[string]any
		if json.Unmarshal([]byte(data), &frame) != nil || frame == nil {
			continue
		}
		chunkCount++
		if id == "" {
			if v, ok := frame["id"].(string); ok && v != "" {
				id = v
			}
		}
		if model == "" {
			if v, ok := frame["model"].(string); ok && v != "" {
				model = v
			}
		}
		if u, key := extractUsageFromFrame(frame); u != nil {
			usageObj = mergeUsageValue(usageObj, u)
			if usageKey == "" {
				usageKey = key
			}
		}
		// OpenAI Chat Completions SSE
		if choices, ok := frame["choices"].([]any); ok {
			for _, chItem := range choices {
				chMap, ok := chItem.(map[string]any)
				if !ok {
					continue
				}
				if fr, ok := chMap["finish_reason"].(string); ok && fr != "" {
					finishReason = fr
				}
				if delta, ok := chMap["delta"].(map[string]any); ok {
					if s, ok := delta["content"].(string); ok {
						contentBuf.WriteString(s)
					}
					if s, ok := delta["reasoning_content"].(string); ok {
						reasoningBuf.WriteString(s)
					}
					if tcs, ok := delta["tool_calls"].([]any); ok {
						toolCalls = append(toolCalls, tcs...)
					}
				}
			}
		}
		// Anthropic Messages SSE
		if evType, _ := frame["type"].(string); evType != "" {
			switch evType {
			case "message_start":
				if msg, ok := frame["message"].(map[string]any); ok {
					if id == "" {
						if v, ok := msg["id"].(string); ok {
							id = v
						}
					}
					if model == "" {
						if v, ok := msg["model"].(string); ok {
							model = v
						}
					}
					if u, ok := msg["usage"]; ok && u != nil {
						usageObj = mergeUsageValue(usageObj, u)
						if usageKey == "" {
							usageKey = "usage"
						}
					}
				}
			case "content_block_delta":
				if delta, ok := frame["delta"].(map[string]any); ok {
					if s, ok := delta["text"].(string); ok {
						contentBuf.WriteString(s)
					}
					if s, ok := delta["thinking"].(string); ok {
						reasoningBuf.WriteString(s)
					}
				}
			case "message_delta":
				if delta, ok := frame["delta"].(map[string]any); ok {
					if sr, ok := delta["stop_reason"].(string); ok && sr != "" {
						finishReason = sr
					}
				}
			}
		}
		// Gemini generateContent SSE
		if cands, ok := frame["candidates"].([]any); ok {
			for _, candItem := range cands {
				candMap, ok := candItem.(map[string]any)
				if !ok {
					continue
				}
				if fr, ok := candMap["finishReason"].(string); ok && fr != "" {
					finishReason = fr
				}
				if content, ok := candMap["content"].(map[string]any); ok {
					if parts, ok := content["parts"].([]any); ok {
						for _, pItem := range parts {
							pm, ok := pItem.(map[string]any)
							if !ok {
								continue
							}
							if s, ok := pm["text"].(string); ok {
								if th, _ := pm["thought"].(bool); th {
									reasoningBuf.WriteString(s)
								} else {
									contentBuf.WriteString(s)
								}
							}
						}
					}
				}
			}
		}
	}
	if chunkCount == 0 {
		return SanitizeLogContent(rawSSE, maxBytes)
	}
	summary := map[string]any{
		"stream":      true,
		"chunk_count": chunkCount,
	}
	if id != "" {
		summary["id"] = id
	}
	if model != "" {
		summary["model"] = model
	}
	if contentBuf.Len() > 0 {
		summary["content"] = contentBuf.String()
	}
	if reasoningBuf.Len() > 0 {
		summary["reasoning_content"] = reasoningBuf.String()
	}
	if len(toolCalls) > 0 {
		summary["tool_calls"] = toolCalls
	}
	if finishReason != "" {
		summary["finish_reason"] = finishReason
	}
	if usageObj != nil {
		if usageKey == "" {
			usageKey = "usage"
		}
		summary[usageKey] = usageObj
	}
	b, err := json.Marshal(summary)
	if err != nil {
		return SanitizeLogContent(rawSSE, maxBytes)
	}
	return SanitizeLogContent(string(b), maxBytes)
}

// SaveInvocationContent upserts a single invocation_contents row.
// Missing table errors are ignored so older/minimal schemas keep working.
func SaveInvocationContent(ctx context.Context, db *gorm.DB, row *InvocationContent) error {
	if db == nil || row == nil || row.InvocationID == 0 {
		return nil
	}
	if row.CreatedAt.IsZero() {
		row.CreatedAt = time.Now().UTC()
	}
	err := db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "invocation_id"}},
			UpdateAll: true,
		}).
		Create(row).Error
	if isMissingContentTableErr(err) {
		return nil
	}
	return err
}

// LoadInvocationContent fetches the optional content record for an invocation ID.
// Returns (nil, nil) if absent or if the table has not been migrated yet.
func LoadInvocationContent(ctx context.Context, db *gorm.DB, invocationID uint64) (*InvocationContent, error) {
	if db == nil || invocationID == 0 {
		return nil, nil
	}
	var row InvocationContent
	err := db.WithContext(ctx).Where("invocation_id = ?", invocationID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || isMissingContentTableErr(err) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

func isMissingContentTableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "doesn't exist") ||
		strings.Contains(msg, "does not exist")
}
