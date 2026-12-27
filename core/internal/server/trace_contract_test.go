package server

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
)

func TestE08CaptureOff(t *testing.T) {
	f, db, _, session, key := setupStage2Server(t)
	var events bytes.Buffer
	f.srv.relay.Log = slog.New(slog.NewJSONHandler(&events, nil))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"code":"bad_request","message":"capture-canary-error","param":"https://example.invalid/file?sig=capture-canary-url"},"usage":{"opaque":"capture-canary-usage"}}`)
	}))
	defer upstream.Close()
	setupChannelAndPrice(t, f, upstream.URL)
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"test-model","messages":[{"role":"user","content":"capture-canary-prompt"},{"role":"assistant","tool_calls":[{"id":"t1","type":"function","function":{"name":"x","arguments":"{\"x\":\"capture-canary-arg\"}"}}]}]}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Referer", "https://app.invalid/path?token=capture-canary-ref#capture-canary-fragment")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	f.srv.relay.Rec.Close()
	check := func(part, text string) {
		t.Helper()
		if strings.Contains(text, "capture-canary") {
			t.Errorf("unexpected cleartext in %s", part)
		}
	}
	var hot invocation.Invocation
	if err := db.Where("request_id = ?", w.Header().Get("X-Request-Id")).First(&hot).Error; err != nil {
		t.Fatal(err)
	}
	if hot.UpstreamErrorCode != "bad_request" {
		t.Errorf("missing error class %q", hot.UpstreamErrorCode)
	}
	check("logs", fmt.Sprintf("%+v", hot))
	check("logger", events.String())
	if c := buildProbeInvocationContent(false, nil, nil, []byte(`{"error":{"message":"capture-canary-probe"}}`), pricing.UsageTokens{}, false, ""); c != nil {
		check("probe", fmt.Sprint(c))
	}
	csv, _ := f.do(t, "GET", "/api/v1/logs/export", session, nil)
	if csv.Code != 200 || !strings.Contains(csv.Body.String(), hot.RequestID) {
		t.Fatalf("export %d %s", csv.Code, csv.Body)
	}
	check("export", csv.Body.String())
	now := time.Now().UTC()
	if err := db.Model(&invocation.Invocation{}).Where("id = ?", hot.ID).Update("created_at", now.AddDate(0, 0, -90)).Error; err != nil {
		t.Fatal(err)
	}
	if n, err := invocation.ArchiveOldInvocations(t.Context(), db, time.UTC, now, 30, 10); err != nil || n != 1 {
		t.Fatalf("archive %d, %v", n, err)
	}
	var cold invocation.InvocationArchive
	if err := db.First(&cold, hot.ID).Error; err != nil {
		t.Fatal(err)
	}
	check("archive", fmt.Sprintf("%+v", cold))
}
