package invocation

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSanitizeLogContentAndAggregateSSE(t *testing.T) {
	b64Payload := strings.Repeat("AbCdEf0123456789+/", 12)
	raw := `{"img":"data:image/png;base64,` + b64Payload + `","raw":"` + strings.Repeat("Z", 220) + `","text":"你好世界"}`
	sanitized := SanitizeLogContent(raw, 1024)
	if strings.Contains(sanitized, b64Payload[:40]) || strings.Contains(sanitized, strings.Repeat("Z", 40)) {
		t.Fatalf("expected base64 blobs masked, got %s", sanitized)
	}
	if strings.Count(sanitized, "base64数据") != 2 {
		t.Fatalf("expected 2 masked base64 placeholders, got %s", sanitized)
	}

	// UTF-8 safe truncation on multi-byte characters.
	multi := strings.Repeat("中文测", 20)
	trunc := SanitizeLogContent(multi, 32)
	if !strings.HasSuffix(trunc, truncatedLogSuffix) {
		t.Fatalf("expected truncated suffix, got %q", trunc)
	}
	if len(trunc) > 32 {
		t.Fatalf("truncated length %d exceeds cap 32", len(trunc))
	}

	// Aggregate OpenAI SSE stream with reasoning_content, content, finish_reason, and usage.
	sse := strings.Join([]string{
		`data: {"id":"chatcmpl-1","model":"kimi-k3","choices":[{"index":0,"delta":{"reasoning_content":"先思考"}}]}`,
		`data: {"id":"chatcmpl-1","model":"kimi-k3","choices":[{"index":0,"delta":{"content":"你好"}}]}`,
		`data: {"id":"chatcmpl-1","model":"kimi-k3","choices":[{"index":0,"delta":{"content":"！"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		`data: [DONE]`,
	}, "\n\n")
	aggRaw := AggregateSSEResponse(sse, DefaultMaxLogContentBytes)
	var agg map[string]any
	if err := json.Unmarshal([]byte(aggRaw), &agg); err != nil {
		t.Fatalf("unmarshal aggregated SSE: %v raw=%s", err, aggRaw)
	}
	if agg["stream"] != true || agg["model"] != "kimi-k3" || agg["content"] != "你好！" || agg["reasoning_content"] != "先思考" || agg["finish_reason"] != "stop" {
		t.Fatalf("unexpected aggregated SSE summary: %+v", agg)
	}
	if int(agg["chunk_count"].(float64)) != 3 {
		t.Fatalf("chunk_count = %v, want 3", agg["chunk_count"])
	}
}

func TestRecorderPersistsPendingContentAndCleanup(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	schema := `
CREATE TABLE invocations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    org_id INTEGER NOT NULL, user_id INTEGER, api_key_id INTEGER NOT NULL DEFAULT 0,
    request_id TEXT NOT NULL UNIQUE, model TEXT NOT NULL,
    modality TEXT NOT NULL DEFAULT '',
    channel_id INTEGER NOT NULL DEFAULT 0, provider TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL, status_code INTEGER NOT NULL DEFAULT 0,
    is_stream INTEGER NOT NULL DEFAULT 0, attempts INTEGER NOT NULL DEFAULT 0,
    prompt_tokens INTEGER NOT NULL DEFAULT 0, completion_tokens INTEGER NOT NULL DEFAULT 0,
    cost_usd NUMERIC NOT NULL DEFAULT 0, usage_source TEXT NOT NULL DEFAULT '',
    frt_ms INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0,
    upstream_request_id TEXT NOT NULL DEFAULT '', error_brief TEXT NOT NULL DEFAULT '',
    payload_object_key TEXT NOT NULL DEFAULT '',
    finish_reason TEXT NOT NULL DEFAULT '', protocol TEXT NOT NULL DEFAULT '',
    cached_tokens INTEGER NOT NULL DEFAULT 0, reasoning_tokens INTEGER NOT NULL DEFAULT 0,
    upstream_error_code TEXT NOT NULL DEFAULT '',
    client_ip TEXT NOT NULL DEFAULT '', user_agent TEXT NOT NULL DEFAULT '', referer TEXT NOT NULL DEFAULT '',
    forward_rule_eid TEXT NOT NULL DEFAULT '', billing_rule_pid TEXT NOT NULL DEFAULT '',
    upstream_cost_ratio NUMERIC NOT NULL DEFAULT 1,
    group_name TEXT NOT NULL DEFAULT '', channel_config_id INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE invocation_contents (
    invocation_id INTEGER PRIMARY KEY,
    request_id TEXT NOT NULL DEFAULT '',
    request_content TEXT NOT NULL DEFAULT '',
    response_content TEXT NOT NULL DEFAULT '',
    upstream_req_content TEXT NOT NULL DEFAULT '',
    billing_detail TEXT NOT NULL DEFAULT '',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
`
	if err := db.Exec(schema).Error; err != nil {
		t.Fatalf("exec schema: %v", err)
	}

	rec := NewRecorder(db, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	oldTime := time.Now().UTC().AddDate(0, 0, -40)
	freshTime := time.Now().UTC()

	rec.Record(&Invocation{
		OrgID: 1, RequestID: "old-req-1", Model: "kimi-k3", Status: StatusSuccess, StatusCode: 200,
		CostUSD: decimal.Zero, CreatedAt: oldTime,
		PendingContent: &InvocationContent{
			RequestContent:     `{"q":"old"}`,
			ResponseContent:    `{"a":"old"}`,
			UpstreamReqContent: `{"u":"old"}`,
			BillingDetail:      "old-bill",
			CreatedAt:          oldTime,
		},
	})
	rec.Record(&Invocation{
		OrgID: 1, RequestID: "new-req-1", Model: "kimi-k3", Status: StatusSuccess, StatusCode: 200,
		CostUSD: decimal.Zero, CreatedAt: freshTime,
		PendingContent: &InvocationContent{
			RequestContent:     `{"q":"new"}`,
			ResponseContent:    `{"a":"new"}`,
			UpstreamReqContent: `{"u":"new"}`,
			BillingDetail:      "new-bill",
			CreatedAt:          freshTime,
		},
	})
	rec.Close()

	var oldInv, newInv Invocation
	if err := db.Where("request_id = ?", "old-req-1").First(&oldInv).Error; err != nil {
		t.Fatalf("load oldInv: %v", err)
	}
	if err := db.Where("request_id = ?", "new-req-1").First(&newInv).Error; err != nil {
		t.Fatalf("load newInv: %v", err)
	}
	loaded, err := LoadInvocationContent(context.Background(), db, newInv.ID)
	if err != nil || loaded == nil || loaded.RequestContent != `{"q":"new"}` || loaded.BillingDetail != "new-bill" {
		t.Fatalf("LoadInvocationContent(new) = (%+v, %v)", loaded, err)
	}

	if _, err := CleanupInvocationContent(context.Background(), db, time.Now().UTC().AddDate(0, 0, -30), 10); err != nil {
		t.Fatalf("CleanupInvocationContent: %v", err)
	}
	oldContent, err := LoadInvocationContent(context.Background(), db, oldInv.ID)
	if err != nil || oldContent != nil {
		t.Fatalf("expected old content cleaned up, got (%+v, %v)", oldContent, err)
	}
	newContent, err := LoadInvocationContent(context.Background(), db, newInv.ID)
	if err != nil || newContent == nil {
		t.Fatalf("expected fresh content preserved, got (%+v, %v)", newContent, err)
	}
}
