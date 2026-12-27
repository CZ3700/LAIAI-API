package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

func TestP12ContentDisabled(t *testing.T) {
	f, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, f, "capture@example.org", "10")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"nonpublic-reply"},"finish_reason":"stop"}],"usage":{"completion_tokens":5,"prompt_tokens":3,"total_tokens":8,"data":"nonpublic-data","prompt_tokens_details":{"cached_tokens":1,"signature":"nonpublic-signature"}}}`)
	}))
	defer up.Close()
	setupChannelAndPrice(t, f, up.URL)
	w, _ := f.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "messages": []map[string]any{{"role": "user", "content": "nonpublic-prompt"}}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "nonpublic-reply") {
		t.Fatalf("delivery: %d", w.Code)
	}
	f.srv.relay.Rec.Close()
	var row invocation.Invocation
	if err := db.Where("request_id = ?", w.Header().Get("X-Request-Id")).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if row.RequestContent != "" || row.UpstreamReqContent != "" || strings.Contains(row.ResponseContent, "nonpublic-") || json.Unmarshal([]byte(row.ResponseContent), &value) != nil || len(value) != 1 || value["usage"] == nil || !strings.Contains(row.ResponseContent, `"cached_tokens":1`) || !strings.Contains(row.ResponseContent, `"total_tokens":8`) {
		t.Fatal("database payload does not satisfy usage-only contract")
	}
}
