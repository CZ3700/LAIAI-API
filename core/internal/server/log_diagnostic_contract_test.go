package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func setCaptureBinding(t *testing.T, r *mediaRig, enabled int) {
	t.Helper()
	mediaSQL(t, r.db, `INSERT INTO model_rule_bindings(model,enable_log_content) VALUES ('test-model',?)
	ON CONFLICT(model) DO UPDATE SET enable_log_content=excluded.enable_log_content`, enabled)
}

func TestE08InFlightRevocation(t *testing.T) {
	for _, change := range []string{"disable", "disable_and_restore", "key_revoked"} {
		t.Run(change, func(t *testing.T) {
			r := newMediaRig(t, "http://127.0.0.1:1", 10)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				// Dispatch has happened, but no response has been returned.
				var err error
				switch change {
				case "disable", "disable_and_restore":
					err = r.peer.Exec("UPDATE model_rule_bindings SET enable_log_content=0 WHERE model='test-model'").Error
					if change == "disable_and_restore" && err == nil {
						err = r.peer.Exec("UPDATE model_rule_bindings SET enable_log_content=1 WHERE model='test-model'").Error
					}
				case "key_revoked":
					err = r.peer.Exec("UPDATE api_keys SET status=0 WHERE org_id=?", r.org).Error
				}
				if err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, captureChatReply)
			}))
			defer up.Close()
			setupChannelAndPrice(t, r.app, up.URL)
			setCaptureBinding(t, r, 1)
			w, _ := mediaReq(r.app, "POST", "/v1/chat/completions", r.key, captureChatBody, nil)
			if w.Code != 200 {
				t.Fatalf("delivery HTTP %d", w.Code)
			}
			r.app.srv.relay.Rec.Close()
			inv := waitInvocation(t, r.peer, "request_id=?", w.Header().Get("X-Request-ID"))
			if inv.RequestContent != "" || inv.UpstreamReqContent != "" || strings.HasPrefix(inv.ResponseContent, "enc:") {
				t.Error("revoked authorization still captured content")
			}
			if inv.PromptTokens != 2 || inv.CompletionTokens != 1 || inv.BillingDetail == "" || !strings.Contains(inv.ResponseContent, `"total_tokens":3`) {
				t.Error("metadata, charges or usage missing after revocation")
			}
		})
	}
}

func TestE08LegacyDiagnosticGrantAndClear(t *testing.T) {
	r := newMediaRig(t, "http://127.0.0.1:1", 10)
	setCaptureBinding(t, r, 1)
	var key identity.APIKey
	if err := r.db.Where("org_id=?", r.org).First(&key).Error; err != nil || key.UserID == nil {
		t.Fatal("fixture key", err)
	}
	now := time.Now().UTC()
	row := invocation.Invocation{OrgID: r.org, UserID: key.UserID, APIKeyID: key.ID, RequestID: "log_legacy_diagnostic_test", Model: "test-model", Modality: "chat", Status: "success", StatusCode: 200, PromptTokens: 2, CompletionTokens: 1, CreatedAt: now.AddDate(0, 0, -6)}
	if err := r.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	content := invocation.InvocationContent{InvocationID: row.ID, RequestID: row.RequestID, RequestContent: captureChatBody, ResponseContent: captureChatReply, CreatedAt: row.CreatedAt}
	if err := r.db.Create(&content).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/logs/%d", row.ID)
	detail := func(want bool) {
		t.Helper()
		w, _ := r.other.do(t, "GET", path+"/detail", r.token, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private-request-marker") != want || strings.Contains(w.Body.String(), "private-output-marker") || !strings.Contains(w.Body.String(), "usage_content") {
			t.Errorf("detail HTTP %d, expected approved request=%v and usage only", w.Code, want)
		}
	}
	detail(true)
	stale := r.peer.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if stale.Error != nil {
		t.Fatal(stale.Error)
	}
	defer stale.Rollback()
	var n int64
	if err := stale.Table("invocation_contents").Where("invocation_id=? AND request_content<>''", row.ID).Count(&n).Error; err != nil || n != 1 {
		t.Fatal("stale view", n, err)
	}
	r.other.srv.readDB = stale
	defer func() { r.other.srv.readDB = nil }()
	setCaptureBinding(t, r, 0)
	detail(false)
	if moved, err := invocation.ArchiveOldInvocations(t.Context(), r.db, time.UTC, now, 2, 10); err != nil || moved != 1 {
		t.Fatal("archive", moved, err)
	}
	w, _ := r.app.do(t, "DELETE", path+"/content", r.token, nil)
	if w.Code != 200 {
		t.Fatalf("clear with grant off HTTP %d", w.Code)
	}
	setCaptureBinding(t, r, 1)
	detail(false)
	if err := r.db.Table("audit_logs").Where("target=? AND action IN ('invocation_content_delete','invocation_content_read')", fmt.Sprint(row.ID)).Count(&n).Error; err != nil || n != 2 {
		t.Errorf("read/clear audits %d %v", n, err)
	}
}

// A monitor probe used to expose the logs row before writing its separate
// content row. A completed clear in that window would be silently undone.
func TestE08ProbeAtomicContent(t *testing.T) {
	r := newMediaRig(t, "http://127.0.0.1:1", 10)
	setCaptureBinding(t, r, 1)
	var visibleBeforeContent bool
	if err := r.db.Callback().Create().After("gorm:commit_or_rollback_transaction").Register("test:probe_visibility", func(tx *gorm.DB) {
		row, ok := tx.Statement.Dest.(*invocation.Invocation)
		if !ok || row.Model != "test-model" {
			return
		}
		var n int64
		if err := r.peer.Table("logs").Where("id=? AND request_content=''", row.ID).Count(&n).Error; err != nil {
			t.Error(err)
		}
		visibleBeforeContent = n > 0
	}); err != nil {
		t.Fatal(err)
	}
	probe := func(want bool) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/test", nil)
		c.Request.Header.Set("Authorization", "Bearer "+r.token)
		c.Set("claims", &identity.SessionClaims{OrgID: r.org})
		p := buildProbeInvocationContent(true, []byte(captureChatBody), []byte(captureChatBody), []byte(captureChatReply), pricing.UsageTokens{}, true, "billing")
		id, request := r.app.srv.recordProbeInvocation(c, &relay.Channel{ID: 1}, nil, "test-model", "chat", "sync", "", nil, "", decimal.Zero, pricing.UsageTokens{Prompt: 2, Completion: 1}, "upstream", 200, false, 1, 1, 2, "req_123", "", true, p)
		if id == 0 || request == "" {
			t.Fatal("probe not recorded")
		}
		var row invocation.Invocation
		if err := r.peer.First(&row, id).Error; err != nil {
			t.Fatal(err)
		}
		secondary, err := invocation.LoadInvocationContent(t.Context(), r.peer, id)
		if err != nil {
			t.Fatal(err)
		}
		stored := row.RequestContent
		if secondary != nil {
			stored += secondary.RequestContent
		}
		if strings.HasPrefix(stored, "enc:v1:") != want || strings.Contains(stored, "private-") {
			t.Errorf("probe capture disagrees with grant %v", want)
		}
	}
	probe(true)
	if visibleBeforeContent {
		t.Error("probe metadata published ahead of diagnostics")
	}
	setCaptureBinding(t, r, 0)
	probe(false)
}
