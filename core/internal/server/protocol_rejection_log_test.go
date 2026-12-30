package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
)

func TestP02AuthenticatedRejectionLog(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, protocolChatOK)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 60)
	setupChannelAndPrice(t, r.app, up.URL)
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=.04,tts_usd_per_1k_chars=.015 WHERE model='test-model'`)
	key := issueControlledKey(t, r.app, r.token, map[string]any{"model_limits": []string{"allowed-model"}})
	const img = `{"model":"test-model","prompt":"ok","image":"https://fixture.invalid/ref"}`
	const speech = `{"model":"test-model","input":"hello"}`
	const rerank = `{"model":"test-model","query":"q","documents":["doc"]}`
	const resp = `{"model":"test-model","input":"go"}`
	paths := []struct{ method, path, body string }{
		{"GET", "/v1/capabilities?model=test-model&operation=responses&requires=image", ""},
		{"POST", "/v1/messages/count_tokens", `{"model":"test-model","messages":[{"role":"user","content":"SECRET-CONTENT"}]}`},
		{"POST", "/v1beta/models/test-model:countTokens", gemPlain},
		{"POST", "/v1/completions", `{"model":"test-model","prompt":"SECRET-CONTENT"}`},
		{"POST", "/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"ok"}]}`},
		{"POST", "/v1/responses", resp},
		{"POST", "/api/v3/responses", resp},
		{"POST", "/v1/responses/compact", resp},
		{"POST", "/v1/images/generations", img},
		{"POST", "/v1/images/edits", img},
		{"POST", "/api/v3/images/generations", img},
		{"POST", "/v1/audio/speech", speech},
		{"POST", "/api/v3/tts/unidirectional/sse", speech},
		{"POST", "/v1/embeddings", speech},
		{"POST", "/v1/engines/test-model/embeddings", `{"input":"go"}`},
		{"POST", "/compatible-mode/v1/embeddings", speech},
		{"POST", "/api/v3/embeddings/multimodal", `{"model":"test-model","input":[{"type":"text","text":"go"}]}`},
		{"POST", "/v1/rerank", rerank},
		{"POST", "/compatible-api/v1/reranks", rerank},
		{"POST", "/api/v1/services/rerank/text-rerank/text-rerank", rerank},
		{"GET", "/v1/realtime?model=test-model", ""},
	}
	var ids []string
	for _, tc := range paths {
		w, _ := mediaReq(r.app, tc.method, tc.path, key, tc.body, nil)
		ids = append(ids, w.Header().Get("X-Request-Id"))
		if w.Code != 403 || hits.Load() != 0 {
			t.Errorf("path=%s status=%d hits=%d body=%.160q", tc.path, w.Code, hits.Load(), w.Body.String())
		}
	}
	// Failed authentication never creates a tenant row.
	unauth, _ := mediaReq(r.app, "POST", "/v1/audio/speech", "sk-laiai-fake", speech, nil)
	if unauth.Code != 401 {
		t.Fatalf("unauthenticated=%d", unauth.Code)
	}
	r.app.srv.relay.Rec.Close()
	var unauthCount int64
	if e := r.peer.Table("logs").Where("request_id=?", unauth.Header().Get("X-Request-Id")).Count(&unauthCount).Error; e != nil || unauthCount != 0 {
		t.Errorf("invalid auth logs=%d %v", unauthCount, e)
	}
	seen := map[string]bool{}
	for i, id := range ids {
		var count int64
		if e := r.peer.Table("logs").Where("request_id=?", id).Count(&count).Error; e != nil {
			t.Fatal(e)
		}
		if count != 1 || id == "" || seen[id] {
			t.Errorf("path=%s id=%q rejected logs=%d", paths[i].path, id, count)
			continue
		}
		seen[id] = true
		var row invocation.Invocation
		if e := r.peer.Table("logs").Where("request_id=?", id).Take(&row).Error; e != nil || row.StatusCode != 403 || row.Status == "success" || row.Attempts != 0 || row.APIKeyID == 0 || row.OrgID == 0 || !row.CostUSD.IsZero() || strings.Contains(row.ErrorBrief, "SECRET-") {
			t.Errorf("path=%s code=%d attempts=%d err=%v", paths[i].path, row.StatusCode, row.Attempts, e)
		}
	}
	var count int64
	if e := r.peer.Model(&ledger.Hold{}).Count(&count).Error; e != nil || count != 0 {
		t.Errorf("holds=%d err=%v", count, e)
	}
	t.Logf("denied_paths=%d hits=%d holds=%d", len(paths), hits.Load(), count)
}

func TestP02CounterAdmissionRecordedOnce(t *testing.T) {
	f := newControlRig(t, "anthropic", `{"input_tokens":34}`, 0)
	p := vendorProfile("anthropic", "checks", "messages.count_tokens", "2023-06-01")
	const valid = `{"model":"checks","messages":[{"role":"user","content":"hi"}]}`
	const path = "/api/compatible/v1/messages/count_tokens"
	var ids []string
	codes := []int{400, 200, 503}
	for i, code := range codes {
		p["suspended"] = code == 503
		testProfile(t, f.s, f.base, p)
		body := valid
		if i == 0 {
			body = strings.Replace(body, `"hi"`, `[]`, 1)
		}
		w := vendorRequest(t, f.s, path, f.key, body, nil)
		ids = append(ids, w.Header().Get("X-Request-Id"))
		if w.Code != code {
			t.Fatalf("got %d want %d", w.Code, code)
		}
	}
	if f.hits.Load() != 1 {
		t.Errorf("dispatches=%d", f.hits.Load())
	}
	f.s.srv.relay.Rec.Close()
	for i, id := range ids {
		var rows []invocation.Invocation
		if err := f.s.srv.db.Where("request_id=?", id).Find(&rows).Error; err != nil || len(rows) != 1 {
			t.Fatalf("id=%s rows=%d %v", id, len(rows), err)
		}
		row := rows[0]
		if row.StatusCode != codes[i] || row.Modality != "count_tokens" || row.Attempts != map[int]int{200: 1}[codes[i]] || !row.CostUSD.IsZero() {
			t.Errorf("status=%d attempts=%d cost=%v", row.StatusCode, row.Attempts, row.CostUSD)
		}
	}
}
