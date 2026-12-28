package invocation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"strings"
	"testing"
	"time"
)

func TestUsageEnvelopeDoesNotTrustArbitraryFields(t *testing.T) {
	for _, raw := range []string{
		`{"usage":{"prompt_tokens":0,"completion_tokens":3,"total_tokens":3,"prompt_tokens_details":{"audio_tokens":1,"cached_tokens":"canary","unsafe":1},"signature":"canary","tool_calls":[1]}}`,
		`data: {"usage":{"prompt_tokens":0,"completion_tokens":3,"total_tokens":3,"prompt_tokens_details":{"audio_tokens":1,"cached_tokens":"canary","unsafe":1},"extra":"canary"}}`,
	} {
		got := ExtractUsageJSON(raw, strings.HasPrefix(raw, "data:"))
		if got != `{"usage":{"completion_tokens":3,"prompt_tokens":0,"prompt_tokens_details":{"audio_tokens":1},"total_tokens":3}}` {
			t.Errorf("unexpected usage %s", got)
		}
	}
}
func TestDebugContentRedactsSensitiveFields(t *testing.T) {
	raw := `{"messages":[{"role":"user","content":"allowed"},{"role":"tool","content":"canary-output"},{"type":"tool_use","input":{"id":"canary-id"}}],"response":{"signature":"canary-sign","thinking":"canary-thinking","prompt_cache_key":"canary-cache","arguments":"{\"opaque\":\"canary-tool\"}","input":[{"type":"compaction","encrypted_content":"canary-compact"}]},"file":"https://files.invalid/document?sig=canary-signed","headers":{"X-API-Key":"canary-api","Authorization":"Bearer canary-auth"}}`
	got := SanitizeLogContent(raw, DefaultMaxLogContentBytes)
	if !json.Valid([]byte(got)) || strings.Contains(got, "canary") || !strings.Contains(got, "allowed") {
		t.Errorf("diagnostic redaction failed: %s", got)
	}
}

func TestDiagnosticBindingAndExpiry(t *testing.T) {
	kr, err := crypto.NewKeyring("a:"+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32)), "a")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1800000000, 0)
	blob := SealDiagnostic(kr, 2, "r1", "request", "allowed", now)
	if OpenDiagnostic(kr, 2, "r1", "request", blob, now) != "allowed" {
		t.Fatal("authorized read failed")
	}
	for _, value := range []string{
		OpenDiagnostic(kr, 3, "r1", "request", blob, now),
		OpenDiagnostic(kr, 2, "r2", "request", blob, now),
		OpenDiagnostic(kr, 2, "r1", "response", blob, now),
		OpenDiagnostic(kr, 2, "r1", "request", blob, now.Add(DiagnosticLifetime)),
		OpenDiagnostic(nil, 2, "r1", "request", blob, now),
		SealDiagnostic(nil, 2, "r1", "request", "allowed", now),
	} {
		if value != "" {
			t.Fatal("out-of-scope cleartext returned")
		}
	}
}

func TestArchivedDebugDataExpiresBeforeUsage(t *testing.T) {
	db := setup(t)
	now := time.Now().UTC()
	old := InvocationArchive{OrgID: 9, ID: 41, RequestID: "req-expired", Model: "test", Status: StatusSuccess, CreatedAt: now.Add(-DiagnosticLifetime - time.Hour), PromptTokens: 57, RequestContent: "secret", ResponseContent: "secret", UpstreamReqContent: "secret", ArchivedAt: now}
	if err := db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	n, err := CleanupInvocationContent(t.Context(), db, now.Add(-DiagnosticLifetime), 10)
	if err != nil || n != 1 {
		t.Fatalf("cleared=%d err=%v", n, err)
	}
	var row InvocationArchive
	if err := db.First(&row, 41).Error; err != nil {
		t.Fatal(err)
	}
	if row.PromptTokens != 57 || row.RequestContent != "" || row.ResponseContent != "" || row.UpstreamReqContent != "" {
		t.Fatal("expiry must also apply to cold storage, retaining token counts")
	}
}

func TestE08VendorRequestID(t *testing.T) {
	for _, id := range []string{"up-req-42", "req_01JAWXQF3H4N2", "cgt-20261214-001", "12345678-1234-1234-1234-123456789abc", "01JAWXQF3H4N20GNYR04MXAV0B", "5379981123"} {
		if got := DiagnosticRequestID(id); got != id {
			t.Errorf("lost vendor reference %q", id)
		}
	}
	for _, id := range []string{"arbitrary-text", "https://example.invalid/p?sig=private", "req_a?token=private", "Bearer private", "sk-untrusted-key", "req_" + strings.Repeat("a", 252)} {
		if got := DiagnosticRequestID(id); got != "" {
			t.Error("unexpected vendor metadata retained")
		}
	}
}
