package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func smokeHTTP(t *testing.T, handler http.Handler, method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch b := body.(type) {
		case []byte:
			reader = bytes.NewReader(b)
		case string:
			reader = strings.NewReader(b)
		default:
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatalf("marshal %s %s body: %v", method, path, err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, path, reader)
	hasCT := false
	for k, v := range headers {
		if strings.EqualFold(k, "Content-Type") {
			hasCT = true
		}
		req.Header.Set(k, v)
	}
	if !hasCT && body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func smokeDecodeMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode json (status=%d): %v body=%s", w.Code, err, w.Body.String())
	}
	return m
}

func seedSmokeSessionAndKey(t *testing.T, engine http.Handler, db *gorm.DB) (adminJWT string, apiKey string, orgID uint64) {
	t.Helper()
	var userCount int64
	if err := db.Table("users").Count(&userCount).Error; err != nil {
		t.Fatalf("count users: %v", err)
	}
	if userCount == 0 {
		wInit := smokeHTTP(t, engine, http.MethodPost, "/api/v1/auth/init-admin", nil, map[string]any{
			"email":     "docs-smoke@laiai.dev",
			"password":  "SmokePass@2026",
			"site_name": "LAIAI Smoke",
		})
		if wInit.Code != http.StatusOK && wInit.Code != http.StatusCreated {
			t.Fatalf("init-admin = %d body=%s", wInit.Code, wInit.Body.String())
		}
		initOut := smokeDecodeMap(t, wInit)
		adminJWT, _ = initOut["token"].(string)
		orgID = 1
		if o, ok := initOut["org_id"].(float64); ok && o > 0 {
			orgID = uint64(o)
		}
	} else {
		_ = smokeHTTP(t, engine, http.MethodPost, "/api/auth/register", nil, map[string]any{
			"email":    "docs-smoke@laiai.dev",
			"password": "SmokePass@2026",
		})
		if err := db.Model(&identity.User{}).Where("email_canonical = ?", "docs-smoke@laiai.dev").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
			t.Fatalf("promote superadmin: %v", err)
		}
		wLogin := smokeHTTP(t, engine, http.MethodPost, "/api/auth/login", nil, map[string]any{
			"email":    "docs-smoke@laiai.dev",
			"password": "SmokePass@2026",
		})
		if wLogin.Code != http.StatusOK {
			t.Fatalf("login = %d body=%s", wLogin.Code, wLogin.Body.String())
		}
		loginOut := smokeDecodeMap(t, wLogin)
		adminJWT, _ = loginOut["token"].(string)
		if o, ok := loginOut["org_id"].(float64); ok && o > 0 {
			orgID = uint64(o)
		}
	}
	if adminJWT == "" || orgID == 0 {
		t.Fatalf("failed to obtain smoke admin session: token=%q org=%d", adminJWT, orgID)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		acc, err := ledger.EnsureAccount(tx, orgID, ledger.AccountUserCredit)
		if err != nil {
			return err
		}
		_, _, err = ledger.Post(tx, ledger.PostInput{
			IdempotencyKey: fmt.Sprintf("docs-smoke-credit-%d", time.Now().UnixNano()),
			AccountID:      acc.ID,
			Kind:           ledger.KindCredit,
			Delta:          decimal.NewFromInt(10000),
			RefType:        "topup",
			RefID:          "docs-smoke",
			Reason:         "docs smoke seed balance",
		})
		return err
	}); err != nil {
		t.Fatalf("seed org credit: %v", err)
	}

	wTok := smokeHTTP(t, engine, http.MethodPost, "/api/v1/tokens",
		map[string]string{"Authorization": "Bearer " + adminJWT},
		map[string]any{"name": "docs-smoke-token", "scopes": "video:write"},
	)
	if wTok.Code != http.StatusCreated && wTok.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tokens = %d body=%s", wTok.Code, wTok.Body.String())
	}
	tokOut := smokeDecodeMap(t, wTok)
	apiKey, _ = tokOut["key"].(string)
	if !strings.HasPrefix(apiKey, "sk-laiai-") {
		t.Fatalf("unexpected minted apiKey %q from %+v", apiKey, tokOut)
	}
	return adminJWT, apiKey, orgID
}

func startDocsSmokeUpstream(t *testing.T, seenPaths *[]string, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	var arkSeq int
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		var bMap map[string]any
		if len(rawBody) > 0 {
			_ = json.Unmarshal(rawBody, &bMap)
		}
		mu.Lock()
		*seenPaths = append(*seenPaths, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()

		switch {
		case r.Method == http.MethodPost && (r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/chat/completions" || r.URL.Path == "/api/v3/chat/completions"):
			if stream, _ := bMap["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"id\":\"cmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"pong\"}}]}\n\ndata: {\"id\":\"cmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":5,\"total_tokens\":17}}\n\ndata: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}}`))

		case r.Method == http.MethodPost && (r.URL.Path == "/responses" || r.URL.Path == "/v1/responses" || r.URL.Path == "/api/v3/responses"):
			if stream, _ := bMap["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"pong\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":12,\"output_tokens\":5}}}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"pong"}]}],"usage":{"input_tokens":12,"output_tokens":5,"total_tokens":17}}`))

		case r.Method == http.MethodPost && (r.URL.Path == "/v1/messages" || r.URL.Path == "/messages" || r.URL.Path == "/anthropic/v1/messages"):
			if stream, _ := bMap["stream"].(bool); stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-4-6\",\"usage\":{\"input_tokens\":12}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":5}}`))

		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "streamGenerateContent"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"pong\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":5}}\n\n")

		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, ":generateContent"):
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.URL.Path, "image") {
				_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"` + fixtureImageBase64 + `"}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1}}`))
				return
			}
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":5}}`))

		case r.Method == http.MethodPost && (r.URL.Path == "/embeddings" || r.URL.Path == "/v1/embeddings" || r.URL.Path == "/compatible-mode/v1/embeddings" || r.URL.Path == "/api/v3/embeddings/multimodal"):
			w.Header().Set("Content-Type", "application/json")
			count := 1
			if inputs, ok := bMap["input"].([]any); ok && len(inputs) > 1 {
				count = len(inputs)
			}
			data := make([]map[string]any, count)
			for i := range data {
				data[i] = map[string]any{"object": "embedding", "index": i, "embedding": []float64{0.1, 0.2}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data, "usage": map[string]int{"prompt_tokens": 1000, "total_tokens": 1000}})

		case r.Method == http.MethodPost && (r.URL.Path == "/rerank" || r.URL.Path == "/v1/rerank" || r.URL.Path == "/compatible-api/v1/reranks" || r.URL.Path == "/api/v1/services/rerank/text-rerank/text-rerank"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.99}],"usage":{"total_tokens":2000}}`))

		case r.Method == http.MethodPost && (r.URL.Path == "/images/generations" || r.URL.Path == "/v1/images/generations" || r.URL.Path == "/api/v3/images/generations" || r.URL.Path == "/v1/images/omni-image" || r.URL.Path == "/images/multi-image2image" || r.URL.Path == "/v1/images/multi-image2image" || r.URL.Path == "/api/v1/tools-sync/enhance-image" || r.URL.Path == "/api/v1/tools-sync/remove-image-background"):
			cnt := 1
			if nVal, ok := bMap["n"].(float64); ok && nVal > 1 {
				cnt = int(nVal)
			} else if seqOpts, ok := bMap["sequential_image_generation_options"].(map[string]any); ok {
				if maxImg, ok := seqOpts["max_images"].(float64); ok && maxImg > 1 {
					cnt = int(maxImg)
				}
			}
			items := make([]map[string]any, cnt)
			for i := range items {
				items[i] = map[string]any{"url": fmt.Sprintf("https://cdn.example.com/img-%d.png", i)}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"created": 1719441600, "data": items})

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/multimodal-generation/generation":
			if params, ok := bMap["parameters"].(map[string]any); ok {
				if sz, _ := params["size"].(string); sz != "" && sz != "1024*1024" {
					http.Error(w, `{"error":"expected dashscope parameters.size=1024*1024"}`, http.StatusBadRequest)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"results":[{"url":"https://cdn.example.com/qwen-img.png"}]}}`))

		case r.Method == http.MethodPost && (r.URL.Path == "/images/edits" || r.URL.Path == "/v1/images/edits"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"created":1719441600,"data":[{"url":"https://cdn.example.com/edited.png"}]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/tts/unidirectional/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"data\":\""+fixtureMP3Base64()+"\"}\n\ndata: [DONE]\n\n")

		case r.Method == http.MethodPost && (r.URL.Path == "/audio/speech" || r.URL.Path == "/v1/audio/speech" || r.URL.Path == "/api/v3/tts/unidirectional"):
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(fixtureMP3())

		case r.Method == http.MethodPost && (r.URL.Path == "/audio/transcriptions" || r.URL.Path == "/v1/audio/transcriptions"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"smoke transcription ok"}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			mu.Lock()
			arkSeq++
			upID := fmt.Sprintf("up-ark-vid-%d", arkSeq)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":%q}`, upID)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v3/contents/generations/tasks/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"succeeded","content":{"video_url":"https://cdn.example.com/ark.mp4"},"usage":{"completion_tokens":50000}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tools/enhance-video":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task_id":"up-mk-1","status":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/up-mk-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task_id":"up-mk-1","status":"success","result":{"video_url":"https://cdn.example.com/mediakit.mp4","duration":5}}`))
		case r.Method == http.MethodPost && (r.URL.Path == "/api/v1/tools/enhance-video-fast" || r.URL.Path == "/api/v1/tools/enhance-video-generative"):
			variant := strings.TrimPrefix(r.URL.Path, "/api/v1/tools/enhance-video-")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"task_id":"up-mk-%s","status":"pending"}`, variant)
		case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/tasks/up-mk-fast" || r.URL.Path == "/api/v1/tasks/up-mk-generative"):
			variant := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/up-mk-")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"task_id":"up-mk-%s","status":"success","result":{"video_url":"https://cdn.example.com/%s-mediakit.mp4","duration":5}}`, variant, variant)

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"task_id":"up-ds-1","task_status":"PENDING"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/up-ds-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"task_id":"up-ds-1","task_status":"SUCCEEDED","video_url":"https://cdn.example.com/wan.mp4"}}`))

		case r.Method == http.MethodPost && (strings.HasPrefix(r.URL.Path, "/text-to-video/") || strings.HasPrefix(r.URL.Path, "/image-to-video/") || strings.HasPrefix(r.URL.Path, "/omni-video/")):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":"up-kl-1"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/tasks":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":[{"id":"up-kl-1","status":"succeeded","outputs":[{"url":"https://cdn.example.com/kling.mp4"}],"final_unit_deduction":"2"}]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/ent/v2/img2video":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task_id":"up-vd-1","state":"created"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/ent/v2/tasks/up-vd-1/creations":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"state":"success","credits":3,"creations":[{"id":"c1","url":"https://cdn.example.com/vidu.mp4"}]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/v2/video_generation":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task_id":"up-mm-1","base_resp":{"status_code":0}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/query/video_generation/up-mm-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task":{"id":"up-mm-1","status":"succeeded","content":{"url":"https://cdn.example.com/mm.mp4"},"usage":{"completion_tokens":30000}},"base_resp":{"status_code":0}}`))

		default:
			http.Error(w, `{"error":"unmocked smoke route: `+r.Method+` `+r.URL.RequestURI()+`"}`, http.StatusNotFound)
		}
	}))
}

func runDocsAPISmokeMatrix(t *testing.T, engine http.Handler, db *gorm.DB, ts *task.Service, kr *crypto.Keyring) {
	t.Helper()
	ctx := context.Background()

	// 1. Verify public docs tree (9 categories / 33 articles) and public marketplace.
	wTree := smokeHTTP(t, engine, http.MethodGet, "/api/v1/plugins/docs-api/public/tree", nil, nil)
	if wTree.Code != http.StatusOK {
		t.Fatalf("GET docs tree = %d body=%s", wTree.Code, wTree.Body.String())
	}
	treeOut := smokeDecodeMap(t, wTree)
	treeCats, _ := treeOut["tree"].([]any)
	if len(treeCats) != 9 {
		t.Fatalf("expected 9 doc categories, got %d", len(treeCats))
	}
	wMkt := smokeHTTP(t, engine, http.MethodGet, "/api/v1/marketplace/public", nil, nil)
	if wMkt.Code != http.StatusOK {
		t.Fatalf("GET marketplace/public = %d body=%s", wMkt.Code, wMkt.Body.String())
	}
	if err := v1compat.EnsurePresetRules(ctx, db); err != nil {
		t.Fatalf("EnsurePresetRules: %v", err)
	}

	adminJWT, apiKey, orgID := seedSmokeSessionAndKey(t, engine, db)

	var mu sync.Mutex
	var upstreamPaths []string
	up := startDocsSmokeUpstream(t, &upstreamPaths, &mu)
	defer up.Close()

	// Load preset rules maps by EID / PID.
	var fwdRules []forward.ForwardRule
	if err := db.Find(&fwdRules).Error; err != nil {
		t.Fatalf("load forward_rules: %v", err)
	}
	frByEID := map[string]uint64{}
	for _, r := range fwdRules {
		frByEID[r.EID] = r.ID
	}
	var billRules []pricing.BillingRule
	if err := db.Find(&billRules).Error; err != nil {
		t.Fatalf("load billing_rules: %v", err)
	}
	brByPID := map[string]uint64{}
	for _, r := range billRules {
		brByPID[r.PID] = r.ID
	}

	createChannel := func(name, provider string, models []string) {
		credEnc, err := kr.Encrypt("sk-smoke-" + name)
		if err != nil {
			t.Fatalf("encrypt channel key: %v", err)
		}
		ch := &relay.Channel{
			Name:               name,
			Provider:           provider,
			BaseURL:            up.URL,
			CredentialEnc:      credEnc,
			Models:             strings.Join(models, ","),
			Weight:             1,
			Priority:           10,
			MaxConcurrentTasks: 10,
			StrictResponse:     1,
			Status:             1,
			UpstreamCostRatio:  decimal.NewFromInt(1),
		}
		if err := db.Create(ch).Error; err != nil {
			t.Fatalf("create channel %s: %v", name, err)
		}
	}

	createBillingRule := func(pid string, rule pricing.BillingRule) uint64 {
		rule.PID = pid
		rule.IsActive = 1
		if err := db.Create(&rule).Error; err != nil {
			t.Fatalf("create billing rule %s: %v", pid, err)
		}
		return rule.ID
	}

	bindModel := func(model string, brID uint64, frIDs []uint64) {
		rawFR, _ := json.Marshal(frIDs)
		b := pricing.ModelRuleBinding{
			Model:          model,
			DisplayName:    model,
			BillingRuleID:  brID,
			ForwardRuleIDs: string(rawFR),
			IsListed:       1,
			IsActive:       1,
		}
		if err := db.Save(&b).Error; err != nil {
			t.Fatalf("bind model %s: %v", model, err)
		}
	}

	// Channels
	createChannel("smoke-openai", "openai", []string{
		"gpt-4o", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst",
		"tts-1", "whisper-1", "text-embedding-3-small", "qwen3-rerank",
		"kling-v3-omni-img", "kling-v3-img", "mediakit-img-enh", "mediakit-img-bg",
	})
	createChannel("smoke-anthropic", "anthropic", []string{"claude-opus-4-6"})
	createChannel("smoke-gemini", "gemini", []string{"gemini-2.5-pro", "gemini-3-pro-image", "gemini-3.1-flash-image-preview"})
	createChannel("smoke-volc", "volcengine", []string{
		"doubao-seedance-2-5", "doubao-seedream-5-0-flash-260915", "doubao-seedream-5-0-260128",
		"volc-tts-resource", "doubao-embedding-vision",
	})
	createChannel("smoke-mediakit", "volcengine_media_enhance", []string{"vve-sd"})
	createChannel("smoke-wan", "wan", []string{"wan3.0-video", "qwen-image-3.0-pro"})
	createChannel("smoke-kling", "kling_video", []string{"kling-v3-omni"})
	createChannel("smoke-vidu", "vidu", []string{"viduq4-preview"})
	createChannel("smoke-mm", "minimax_video", []string{"MiniMax-H3"})

	// Custom billing rules matching /docs (ZERO model_prices rows for all bound non-chat models!)
	brChat := brByPID["75838"]
	brEmbed := brByPID["76487"]
	brRerank := brByPID["71742"]
	brTTS := brByPID["78511"]
	brReq := brByPID["79321"]
	brMediaKit := brByPID["78242"]
	brSeedance := brByPID["77795"]
	brVidTok := brByPID["71749"]

	brPixelImg := createBillingRule("smkPx", pricing.BillingRule{
		Name:         "Smoke GPT Pixel Image",
		BillingType:  pricing.BillingTypeRequests,
		BillingRule:  "image_size_pixel",
		FixedRate:    decimal.RequireFromString("0.04"),
		PricingTiers: `[{"size":"1024x1024","rate":"0.04","quality_pricing":true,"rate_low":"0.01","rate_medium":"0.04","rate_high":"0.08"}]`,
	})
	brResImg := createBillingRule("smkRs", pricing.BillingRule{
		Name:         "Smoke Gemini Res Image",
		BillingType:  pricing.BillingTypeRequests,
		BillingRule:  "image_resolution",
		FixedRate:    decimal.RequireFromString("0.05"),
		PricingTiers: `[{"resolution":"1k","rate":"0.05"},{"resolution":"2k","rate":"0.10"}]`,
	})
	brSeedreamPro := createBillingRule("smkSd", pricing.BillingRule{
		Name:         "Smoke Seedream Pro",
		BillingType:  pricing.BillingTypeRequests,
		BillingRule:  "volc_seedream_pro",
		PromptRate:   decimal.RequireFromString("0.02"),
		FixedRate:    decimal.RequireFromString("0.05"),
		PricingTiers: `[{"max_pixels_wan":"500","rate":"0.05","layer_rate":"0.09"}]`,
	})
	brPerImage := createBillingRule("smkPi", pricing.BillingRule{
		Name:        "Smoke Per Image",
		BillingType: pricing.BillingTypeRequests,
		BillingRule: "per_image",
		FixedRate:   decimal.RequireFromString("0.03"),
	})

	// Model bindings referencing real preset forward rules.
	bindModel("gpt-4o", brChat, []uint64{frByEID["18992"]})
	bindModel("claude-opus-4-6", brChat, []uint64{frByEID["14132"]})
	bindModel("gemini-2.5-pro", brChat, []uint64{frByEID["11574"]})
	bindModel("gemini-3-pro-image", brChat, []uint64{frByEID["11574"]})

	bindModel("text-embedding-3-small", brEmbed, []uint64{})
	bindModel("doubao-embedding-vision", brEmbed, []uint64{frByEID["13204"]})
	bindModel("qwen3-rerank", brRerank, []uint64{frByEID["19582"]})

	bindModel("gpt-image-2.5-flare", brPixelImg, []uint64{frByEID["19823"]})
	bindModel("gemini-3.1-flash-image-preview", brResImg, []uint64{frByEID["15471"]})
	bindModel("doubao-seedream-5-0-flash-260915", brSeedreamPro, []uint64{frByEID["17682"]})
	bindModel("doubao-seedream-5-0-260128", brPerImage, []uint64{frByEID["17682"]})
	bindModel("kling-v3-omni-img", brPerImage, []uint64{frByEID["12793"]})
	bindModel("kling-v3-img", brPerImage, []uint64{frByEID["12983"]})
	bindModel("qwen-image-3.0-pro", brPerImage, []uint64{frByEID["19709"]})
	bindModel("mediakit-img-enh", brByPID["78243"], []uint64{frByEID["13366"]})
	bindModel("mediakit-img-bg", brByPID["78244"], []uint64{frByEID["12070"]})

	bindModel("tts-1", brTTS, []uint64{frByEID["12887"]})
	bindModel("volc-tts-resource", brTTS, []uint64{frByEID["14370"]})
	bindModel("whisper-1", brReq, []uint64{})

	bindModel("doubao-seedance-2-5", brSeedance, []uint64{frByEID["13712"]})
	bindModel("vve-sd", brMediaKit, []uint64{frByEID["17799"]})
	bindModel("wan3.0-video", brVidTok, []uint64{frByEID["12821"]})
	bindModel("kling-v3-omni", brVidTok, []uint64{frByEID["15476"]})
	bindModel("viduq4-preview", brVidTok, []uint64{frByEID["17133"]})
	bindModel("MiniMax-H3", brVidTok, []uint64{frByEID["17885"]})

	bearer := map[string]string{"Authorization": "Bearer " + apiKey}

	// 2. All 5 auth modes from quickstart auth-guide & vendor docs.
	authCases := []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{"Bearer", "/v1/chat/completions", map[string]string{"Authorization": "Bearer " + apiKey}},
		{"Token", "/v1/chat/completions", map[string]string{"Authorization": "Token " + apiKey}},
		{"x-api-key", "/v1/chat/completions", map[string]string{"x-api-key": apiKey}},
		{"x-goog-api-key", "/v1/chat/completions", map[string]string{"x-goog-api-key": apiKey}},
		{"query-key", "/v1/chat/completions?key=" + apiKey, nil},
	}
	for _, tc := range authCases {
		w := smokeHTTP(t, engine, http.MethodPost, tc.path, tc.headers, map[string]any{
			"model":    "gpt-4o",
			"messages": []map[string]any{{"role": "user", "content": "hi"}},
		})
		if w.Code != http.StatusOK {
			t.Fatalf("auth %s POST %s = %d body=%s", tc.name, tc.path, w.Code, w.Body.String())
		}
	}

	// 3. Site API endpoints (/v1/balance, /v1/user/balance, /v1/models, /api/v3/models, /v1beta/models).
	for _, ep := range []struct {
		path    string
		headers map[string]string
		key     string
	}{
		{"/v1/balance", bearer, "success"},
		{"/v1/user/balance", bearer, "success"},
		{"/v1/models", bearer, "data"},
		{"/api/v3/models", bearer, "data"},
		{"/v1beta/models", map[string]string{"x-goog-api-key": apiKey}, "models"},
	} {
		w := smokeHTTP(t, engine, http.MethodGet, ep.path, ep.headers, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d body=%s", ep.path, w.Code, w.Body.String())
		}
		out := smokeDecodeMap(t, w)
		if _, ok := out[ep.key]; !ok {
			t.Fatalf("GET %s missing %q: %+v", ep.path, ep.key, out)
		}
	}

	// 4. OpenAI Chat + Multimodal + Responses + Ark native chat/responses.
	chatReqs := []struct {
		name   string
		path   string
		body   map[string]any
		stream bool
		expect string
	}{
		{"chat json", "/v1/chat/completions", map[string]any{
			"model":    "gpt-4o",
			"messages": []map[string]any{{"role": "user", "content": "hello"}},
		}, false, "pong"},
		{"chat multimodal", "/v1/chat/completions", map[string]any{
			"model": "gpt-4o",
			"messages": []map[string]any{{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": "describe"},
					{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/a.png"}},
					{"type": "input_audio", "input_audio": map[string]any{"data": "AAAA", "format": "wav"}},
					{"type": "video_url", "video_url": map[string]any{"url": "https://example.com/a.mp4"}},
				},
			}},
		}, false, "pong"},
		{"chat stream", "/v1/chat/completions", map[string]any{
			"model": "gpt-4o", "stream": true,
			"messages": []map[string]any{{"role": "user", "content": "hi"}},
		}, true, "[DONE]"},
		{"responses json", "/v1/responses", map[string]any{
			"model": "gpt-4o", "input": []map[string]any{{"role": "user", "content": "hi"}},
		}, false, `"status":"completed"`},
		{"responses stream", "/v1/responses", map[string]any{
			"model": "gpt-4o", "stream": true, "input": "hi",
		}, true, "response.completed"},
		{"ark chat", "/api/v3/chat/completions", map[string]any{
			"model": "gpt-4o", "messages": []map[string]any{{"role": "user", "content": "hi"}},
		}, false, "pong"},
		{"ark responses", "/api/v3/responses", map[string]any{
			"model": "gpt-4o", "input": []map[string]any{{"role": "user", "content": "hi"}},
		}, false, `"status":"completed"`},
	}
	for _, rc := range chatReqs {
		w := smokeHTTP(t, engine, http.MethodPost, rc.path, bearer, rc.body)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), rc.expect) {
			t.Fatalf("%s (%s) = %d body=%s", rc.name, rc.path, w.Code, w.Body.String())
		}
	}

	// 5. Anthropic Claude (/v1/messages & /anthropic/v1/messages, JSON + base64 image + stream).
	antHeaders := map[string]string{"x-api-key": apiKey, "anthropic-version": "2023-06-01"}
	wAnt1 := smokeHTTP(t, engine, http.MethodPost, "/v1/messages", antHeaders, map[string]any{
		"model":      "claude-opus-4-6",
		"max_tokens": 128,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{
				{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": fixtureImageBase64}},
				{"type": "text", "text": "describe"},
			},
		}},
	})
	if wAnt1.Code != http.StatusOK || !strings.Contains(wAnt1.Body.String(), `"type":"message"`) {
		t.Fatalf("POST /v1/messages = %d body=%s", wAnt1.Code, wAnt1.Body.String())
	}
	wAntStream := smokeHTTP(t, engine, http.MethodPost, "/anthropic/v1/messages", antHeaders, map[string]any{
		"model":      "claude-opus-4-6",
		"max_tokens": 128,
		"stream":     true,
		"messages":   []map[string]any{{"role": "user", "content": "hi"}},
	})
	if wAntStream.Code != http.StatusOK || !strings.Contains(wAntStream.Body.String(), "message_stop") {
		t.Fatalf("POST /anthropic/v1/messages stream = %d body=%s", wAntStream.Code, wAntStream.Body.String())
	}

	// 6. Google Gemini Native (/v1/models/*, /v1beta/models/*, /v1/interactions, /v1beta/interactions).
	gemHdrs := map[string]string{"x-goog-api-key": apiKey}
	gemBody := map[string]any{"contents": []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "hi"}}}}}
	for _, gc := range []struct {
		path   string
		body   any
		expect string
	}{
		{"/v1/models/gemini-2.5-pro:generateContent", gemBody, `"candidates"`},
		{"/v1/models/gemini-2.5-pro:streamGenerateContent?alt=sse", gemBody, "candidates"},
		{"/v1beta/models/gemini-2.5-pro:generateContent", gemBody, `"candidates"`},
		{"/v1/models/gemini-3-pro-image:generateContent", map[string]any{
			"contents":         []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "draw a garden"}}}},
			"generationConfig": map[string]any{"imageConfig": map[string]any{"aspectRatio": "16:9", "imageSize": "1K"}, "responseModalities": []string{"IMAGE"}},
		}, `"candidates"`},
		{"/v1/interactions", map[string]any{"model": "gemini-2.5-pro", "input": "hi"}, `"candidates"`},
		{"/v1beta/interactions", map[string]any{"model": "gemini-2.5-pro", "input": []map[string]any{{"role": "user", "content": "hi"}}}, `"candidates"`},
	} {
		w := smokeHTTP(t, engine, http.MethodPost, gc.path, gemHdrs, gc.body)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), gc.expect) {
			t.Fatalf("Gemini POST %s = %d body=%s", gc.path, w.Code, w.Body.String())
		}
	}

	// 7. Embeddings & Rerank (bound ONLY via billing_rules + forward_rules).
	for _, er := range []struct {
		path   string
		body   map[string]any
		expect string
	}{
		{"/v1/embeddings", map[string]any{"model": "text-embedding-3-small", "input": "hello"}, `"embedding"`},
		{"/compatible-mode/v1/embeddings", map[string]any{"model": "text-embedding-3-small", "input": []string{"a", "b"}}, `"embedding"`},
		{"/api/v3/embeddings/multimodal", map[string]any{"model": "doubao-embedding-vision", "input": []map[string]any{{"type": "text", "text": "hello"}}}, `"embedding"`},
		{"/v1/rerank", map[string]any{"model": "qwen3-rerank", "query": "test", "documents": []string{"a", "b"}}, `"results"`},
		{"/compatible-api/v1/reranks", map[string]any{"model": "qwen3-rerank", "query": "test", "documents": []string{"a", "b"}}, `"results"`},
		{"/api/v1/services/rerank/text-rerank/text-rerank", map[string]any{"model": "qwen3-rerank", "input": map[string]any{"query": "test", "documents": []string{"a", "b"}}}, `"results"`},
	} {
		w := smokeHTTP(t, engine, http.MethodPost, er.path, bearer, er.body)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), er.expect) {
			t.Fatalf("POST %s = %d body=%s", er.path, w.Code, w.Body.String())
		}
	}

	// 8. Images, Layer Decomposition, Sync Tools & Edits (JSON + Multipart).
	imgCases := []struct {
		name string
		path string
		body map[string]any
	}{
		{"gpt-image pixel", "/v1/images/generations", map[string]any{"model": "gpt-image-2.5-flare", "prompt": "astronaut cat", "size": "1024x1024", "quality": "high", "n": 1}},
		{"gemini-image res", "/v1/images/generations", map[string]any{"model": "gemini-3.1-flash-image-preview", "prompt": "garden", "ratio": "16:9", "resolution": "1k", "n": 1}},
		{"seedream layer decomp empty prompt", "/v1/images/generations", map[string]any{"model": "doubao-seedream-5-0-flash-260915", "image": "https://example.com/poster.png", "layer_decomposition": true, "size": "2K", "output_format": "png"}},
		{"seedream lite n=12 group", "/v1/images/generations", map[string]any{"model": "doubao-seedream-5-0-260128", "prompt": "12 comic panels", "size": "2K", "n": 12}},
		{"ark native images", "/api/v3/images/generations", map[string]any{"model": "doubao-seedream-5-0-flash-260915", "prompt": "shiba inu", "size": "2K"}},
		{"kling omni image", "/v1/images/omni-image", map[string]any{"model": "kling-v3-omni-img", "prompt": "neon city"}},
		{"dashscope wan image", "/api/v1/services/aigc/multimodal-generation/generation", map[string]any{"model": "qwen-image-3.0-pro", "input": map[string]any{"prompt": "cyberpunk"}, "parameters": map[string]any{"size": "1024*1024"}}},
		{"mediakit sync enhance-image", "/api/v1/tools-sync/enhance-image", map[string]any{"model": "mediakit-img-enh", "image": "https://example.com/a.png"}},
		{"mediakit sync remove-bg", "/api/v1/tools-sync/remove-image-background", map[string]any{"model": "mediakit-img-bg", "image": "https://example.com/a.png"}},
		{"images edits JSON URL+mask", "/v1/images/edits", map[string]any{"model": "gpt-image-2.5-flare", "image": []string{"https://example.com/a.png", "https://example.com/b.png"}, "mask": "https://example.com/m.png", "prompt": "merge"}},
	}
	for _, ic := range imgCases {
		w := smokeHTTP(t, engine, http.MethodPost, ic.path, bearer, ic.body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s (%s) = %d body=%s", ic.name, ic.path, w.Code, w.Body.String())
		}
	}

	// OpenAI DashScope image format normalization (parameters.size="1024*1024", output.results -> data).
	wDsOAI := smokeHTTP(t, engine, http.MethodPost, "/v1/images/generations", bearer, map[string]any{
		"model": "qwen-image-3.0-pro", "prompt": "cyberpunk", "size": "1024x1024",
	})
	if wDsOAI.Code != http.StatusOK {
		t.Fatalf("POST /v1/images/generations (dashscope) = %d body=%s", wDsOAI.Code, wDsOAI.Body.String())
	}
	if dsData, _ := smokeDecodeMap(t, wDsOAI)["data"].([]any); len(dsData) == 0 {
		t.Fatalf("expected non-empty normalized data array for dashscope OpenAI image, body=%s", wDsOAI.Body.String())
	}

	// OpenAI Kling multi-image dynamic routing -> /v1/images/multi-image2image.
	wKlMulti := smokeHTTP(t, engine, http.MethodPost, "/v1/images/generations", bearer, map[string]any{
		"model":      "kling-v3-img",
		"prompt":     "fusion",
		"image_urls": []string{"https://example.com/1.png", "https://example.com/2.png"},
	})
	if wKlMulti.Code != http.StatusOK {
		t.Fatalf("POST /v1/images/generations (kling multi-image) = %d body=%s", wKlMulti.Code, wKlMulti.Body.String())
	}
	mu.Lock()
	hasKlingMulti := slices.Contains(upstreamPaths, "POST /v1/images/multi-image2image")
	mu.Unlock()
	if !hasKlingMulti {
		t.Fatalf("expected upstream path POST /v1/images/multi-image2image, got %v", upstreamPaths)
	}

	// Multipart /v1/images/edits
	{
		var mbuf bytes.Buffer
		mw := multipart.NewWriter(&mbuf)
		_ = mw.WriteField("model", "gpt-image-2.5-flare")
		_ = mw.WriteField("prompt", "add sunglasses")
		fw, _ := mw.CreateFormFile("image", "avatar.png")
		_, _ = fw.Write(fixtureImageBytes(t))
		_ = mw.Close()
		w := smokeHTTP(t, engine, http.MethodPost, "/v1/images/edits", map[string]string{
			"Authorization": "Bearer " + apiKey,
			"Content-Type":  mw.FormDataContentType(),
		}, mbuf.Bytes())
		if w.Code != http.StatusOK {
			t.Fatalf("multipart /v1/images/edits = %d body=%s", w.Code, w.Body.String())
		}
	}

	// 9. Audio TTS & STT (OpenAI + Volcengine native X-Api-Key/X-Api-Resource-Id + multipart).
	wTTS := smokeHTTP(t, engine, http.MethodPost, "/v1/audio/speech", bearer, map[string]any{
		"model": "tts-1", "input": "hello world", "voice": "alloy",
	})
	if wTTS.Code != http.StatusOK || len(wTTS.Body.Bytes()) == 0 {
		t.Fatalf("POST /v1/audio/speech = %d body=%s", wTTS.Code, wTTS.Body.String())
	}
	wVolcOpenAITTS := smokeHTTP(t, engine, http.MethodPost, "/v1/audio/speech", bearer, map[string]any{
		"model": "volc-tts-resource", "input": "你好世界", "voice": "zh_female_vv",
	})
	if wVolcOpenAITTS.Code != http.StatusOK || !strings.Contains(wVolcOpenAITTS.Header().Get("Content-Type"), "audio/mpeg") || len(wVolcOpenAITTS.Body.Bytes()) == 0 || strings.Contains(wVolcOpenAITTS.Body.String(), "data:") {
		t.Fatalf("POST /v1/audio/speech (volcengine_tts) = %d ct=%q len=%d body=%q", wVolcOpenAITTS.Code, wVolcOpenAITTS.Header().Get("Content-Type"), len(wVolcOpenAITTS.Body.Bytes()), wVolcOpenAITTS.Body.String())
	}
	volcTTSHdrs := map[string]string{"X-Api-Key": apiKey, "X-Api-Resource-Id": "volc-tts-resource"}
	for _, ep := range []string{"/api/v3/tts/unidirectional", "/api/v3/tts/unidirectional/sse"} {
		w := smokeHTTP(t, engine, http.MethodPost, ep, volcTTSHdrs, map[string]any{
			"req_params": map[string]any{"text": "volc tts hello"},
		})
		if w.Code != http.StatusOK || len(w.Body.Bytes()) == 0 {
			t.Fatalf("POST %s = %d body=%s", ep, w.Code, w.Body.String())
		}
	}
	{
		var mbuf bytes.Buffer
		mw := multipart.NewWriter(&mbuf)
		_ = mw.WriteField("model", "whisper-1")
		fw, _ := mw.CreateFormFile("file", "clip.mp3")
		_, _ = fw.Write(fixtureMP3())
		_ = mw.Close()
		w := smokeHTTP(t, engine, http.MethodPost, "/v1/audio/transcriptions", map[string]string{
			"Authorization": "Bearer " + apiKey,
			"Content-Type":  mw.FormDataContentType(),
		}, mbuf.Bytes())
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "smoke transcription ok") {
			t.Fatalf("multipart /v1/audio/transcriptions = %d body=%s", w.Code, w.Body.String())
		}
	}

	// 10. Async Video & MediaKit Dual-Track.
	wOaiVid := smokeHTTP(t, engine, http.MethodPost, "/v1/video/generations", bearer, map[string]any{
		"model": "doubao-seedance-2-5", "prompt": "flying castle", "duration": 5, "files": []string{"https://example.com/brief.pdf"}, "links": []string{"https://example.com/p"},
	})
	if wOaiVid.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/video/generations = %d body=%s", wOaiVid.Code, wOaiVid.Body.String())
	}
	oaiVidID := smokeDecodeMap(t, wOaiVid)["task_id"].(string)

	wCancelVid := smokeHTTP(t, engine, http.MethodPost, "/v1/video/generations", bearer, map[string]any{
		"model": "doubao-seedance-2-5", "prompt": "to be cancelled", "duration": 5,
	})
	if wCancelVid.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/video/generations (cancel) = %d body=%s", wCancelVid.Code, wCancelVid.Body.String())
	}
	cancelVidID := smokeDecodeMap(t, wCancelVid)["task_id"].(string)
	wDel := smokeHTTP(t, engine, http.MethodDelete, "/v1/video/generations/"+cancelVidID, bearer, nil)
	if wDel.Code != http.StatusOK || smokeDecodeMap(t, wDel)["status"] != "cancelled" {
		t.Fatalf("DELETE /v1/video/generations/%s = %d body=%s", cancelVidID, wDel.Code, wDel.Body.String())
	}

	wArkVid := smokeHTTP(t, engine, http.MethodPost, "/api/v3/contents/generations/tasks", bearer, map[string]any{
		"model": "doubao-seedance-2-5", "content": []map[string]any{{"type": "text", "text": "rainy street"}}, "duration": 5,
	})
	if wArkVid.Code != http.StatusOK {
		t.Fatalf("POST /api/v3/contents/generations/tasks = %d body=%s", wArkVid.Code, wArkVid.Body.String())
	}
	arkVidID := smokeDecodeMap(t, wArkVid)["id"].(string)

	wMk := smokeHTTP(t, engine, http.MethodPost, "/api/v1/tools/enhance-video", bearer, map[string]any{
		"model": "vve-sd", "video_url": "https://example.com/raw.mp4", "resolution": "1080p", "fps": 60,
	})
	if wMk.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tools/enhance-video = %d body=%s", wMk.Code, wMk.Body.String())
	}
	mkID := smokeDecodeMap(t, wMk)["task_id"].(string)

	wWan := smokeHTTP(t, engine, http.MethodPost, "/api/v1/services/aigc/video-generation/video-synthesis", bearer, map[string]any{
		"model": "wan3.0-video", "prompt": "golden dog",
	})
	if wWan.Code != http.StatusOK {
		t.Fatalf("POST dashscope video = %d body=%s", wWan.Code, wWan.Body.String())
	}
	wanID := smokeDecodeMap(t, wWan)["output"].(map[string]any)["task_id"].(string)

	wKling := smokeHTTP(t, engine, http.MethodPost, "/text-to-video/kling-v3-omni", bearer, map[string]any{
		"prompt": "rain night city",
	})
	if wKling.Code != http.StatusOK {
		t.Fatalf("POST kling video = %d body=%s", wKling.Code, wKling.Body.String())
	}
	klingID := smokeDecodeMap(t, wKling)["task_id"].(string)

	wVidu := smokeHTTP(t, engine, http.MethodPost, "/ent/v2/img2video", map[string]string{"Authorization": "Token " + apiKey}, map[string]any{
		"model": "viduq4-preview", "prompt": "smiling girl", "images": []string{"https://example.com/g.png"},
	})
	if wVidu.Code != http.StatusOK {
		t.Fatalf("POST vidu video = %d body=%s", wVidu.Code, wVidu.Body.String())
	}
	viduID := smokeDecodeMap(t, wVidu)["task_id"].(string)

	wMM := smokeHTTP(t, engine, http.MethodPost, "/v2/video_generation", bearer, map[string]any{
		"model": "MiniMax-H3", "prompt": "space fleet", "duration": 5,
	})
	if wMM.Code != http.StatusOK {
		t.Fatalf("POST minimax video = %d body=%s", wMM.Code, wMM.Body.String())
	}
	mmID := smokeDecodeMap(t, wMM)["task_id"].(string)

	// Poll all active tasks to terminal state.
	ts.PollOnce(ctx)

	// Assert OpenAI GET envelope (/v1/video/generations/:id).
	wGetOAI := smokeHTTP(t, engine, http.MethodGet, "/v1/video/generations/"+oaiVidID, bearer, nil)
	if wGetOAI.Code != http.StatusOK {
		t.Fatalf("GET /v1/video/generations/%s = %d body=%s", oaiVidID, wGetOAI.Code, wGetOAI.Body.String())
	}
	oaiOut := smokeDecodeMap(t, wGetOAI)
	if oaiOut["object"] != "video.generation" || oaiOut["task_id"] != oaiVidID || len(oaiOut["data"].([]any)) != 1 || oaiOut["usage"] == nil {
		t.Fatalf("OpenAI video envelope mismatch: %+v", oaiOut)
	}

	// Assert Kling image poll alias routes (/v1/images/{omni-image,multi-image2image,generations}/:id).
	for _, imgPollPrefix := range []string{"/v1/images/omni-image/", "/v1/images/multi-image2image/", "/v1/images/generations/"} {
		wPoll := smokeHTTP(t, engine, http.MethodGet, imgPollPrefix+oaiVidID, bearer, nil)
		if wPoll.Code != http.StatusOK {
			t.Fatalf("GET %s%s = %d body=%s", imgPollPrefix, oaiVidID, wPoll.Code, wPoll.Body.String())
		}
		if pollOut := smokeDecodeMap(t, wPoll); pollOut["task_id"] != oaiVidID {
			t.Fatalf("GET %s%s task_id mismatch: %+v", imgPollPrefix, oaiVidID, pollOut)
		}
	}

	// Assert Ark list + detail GET (/api/v3/contents/generations/tasks).
	wArkList := smokeHTTP(t, engine, http.MethodGet, "/api/v3/contents/generations/tasks", bearer, nil)
	if wArkList.Code != http.StatusOK || len(smokeDecodeMap(t, wArkList)["items"].([]any)) == 0 {
		t.Fatalf("GET /api/v3/contents/generations/tasks = %d body=%s", wArkList.Code, wArkList.Body.String())
	}
	wArkGet := smokeHTTP(t, engine, http.MethodGet, "/api/v3/contents/generations/tasks/"+arkVidID, bearer, nil)
	if wArkGet.Code != http.StatusOK || !strings.Contains(wArkGet.Body.String(), "https://cdn.example.com/ark.mp4") {
		t.Fatalf("GET ark task = %d body=%s", wArkGet.Code, wArkGet.Body.String())
	}

	// Assert MediaKit response envelope (/api/v1/tasks/:id).
	wMkGet := smokeHTTP(t, engine, http.MethodGet, "/api/v1/tasks/"+mkID, bearer, nil)
	if wMkGet.Code != http.StatusOK {
		t.Fatalf("GET mediakit task = %d body=%s", wMkGet.Code, wMkGet.Body.String())
	}
	mkOut := smokeDecodeMap(t, wMkGet)
	resObj, _ := mkOut["result"].(map[string]any)
	if mkOut["status"] != "success" || resObj["video_url"] != "https://cdn.example.com/mediakit.mp4" {
		t.Fatalf("MediaKit response mismatch: %+v", mkOut)
	}

	// Assert DashScope / Kling / Vidu / MiniMax query envelopes.
	for _, qc := range []struct {
		name    string
		path    string
		headers map[string]string
		expect  string
	}{
		{"dashscope", "/api/v1/tasks/" + wanID, bearer, "SUCCEEDED"},
		{"kling", "/tasks?task_ids=" + klingID, bearer, "https://cdn.example.com/kling.mp4"},
		{"vidu", "/ent/v2/tasks/" + viduID + "/creations", map[string]string{"Authorization": "Token " + apiKey}, `"state":"success"`},
		{"minimax", "/v2/query/video_generation/" + mmID, bearer, "https://cdn.example.com/mm.mp4"},
	} {
		w := smokeHTTP(t, engine, http.MethodGet, qc.path, qc.headers, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), qc.expect) {
			t.Fatalf("query %s (%s) = %d body=%s", qc.name, qc.path, w.Code, w.Body.String())
		}
	}

	// 11. Ledger & console verification (zero lingering holds, positive spending, dashboard & logs 200 OK).
	posted, held, err := ledger.OrgBalances(db, orgID, ledger.AccountUserCredit)
	if err != nil {
		t.Fatalf("OrgBalances: %v", err)
	}
	if !held.IsZero() {
		t.Fatalf("expected held=0 after all smoke tasks settled/cancelled, got %s", held.String())
	}
	if !posted.LessThan(decimal.NewFromInt(10000)) {
		t.Fatalf("expected posted < 10000 after smoke requests, got %s", posted.String())
	}

	_ = waitInvocation(t, db, "org_id = ? AND status = ?", orgID, invocation.StatusSuccess)
	jwtHeaders := map[string]string{"Authorization": "Bearer " + adminJWT}
	for _, path := range []string{"/api/v1/logs", "/api/v1/task_logs", "/api/v1/dashboard/stats?scope=platform"} {
		w := smokeHTTP(t, engine, http.MethodGet, path, jwtHeaders, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d body=%s", path, w.Code, w.Body.String())
		}
	}

	// 12. Gemini /v1/models (x-goog-api-key) & documented Platform API endpoints.
	wGemModels := smokeHTTP(t, engine, http.MethodGet, "/v1/models", map[string]string{"x-goog-api-key": apiKey}, nil)
	if wGemModels.Code != http.StatusOK {
		t.Fatalf("GET /v1/models (x-goog-api-key) = %d body=%s", wGemModels.Code, wGemModels.Body.String())
	}
	if gemModels, _ := smokeDecodeMap(t, wGemModels)["models"].([]any); len(gemModels) == 0 {
		t.Fatalf("expected non-empty Gemini models array for x-goog-api-key, body=%s", wGemModels.Body.String())
	}

	wProf := smokeHTTP(t, engine, http.MethodGet, "/api/v1/user/profile", jwtHeaders, nil)
	if wProf.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/user/profile = %d body=%s", wProf.Code, wProf.Body.String())
	}
	profOut := smokeDecodeMap(t, wProf)
	if _, ok := profOut["mobile"]; !ok {
		t.Fatalf("expected mobile key in profile response: %+v", profOut)
	}
	if ca, _ := profOut["created_at"].(string); ca == "" {
		t.Fatalf("expected non-empty created_at in profile response: %+v", profOut)
	}

	wWallet := smokeHTTP(t, engine, http.MethodGet, "/api/v1/user/wallet", jwtHeaders, nil)
	if wWallet.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/user/wallet = %d body=%s", wWallet.Code, wWallet.Body.String())
	}
	walletOut := smokeDecodeMap(t, wWallet)
	for _, k := range []string{"spent", "affiliate_commission", "user_level", "discount_rate"} {
		if _, ok := walletOut[k]; !ok {
			t.Fatalf("expected %q in wallet response: %+v", k, walletOut)
		}
	}

	wRech := smokeHTTP(t, engine, http.MethodGet, "/api/v1/user/recharge_records", jwtHeaders, nil)
	if wRech.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/user/recharge_records = %d body=%s", wRech.Code, wRech.Body.String())
	}
	rechOut := smokeDecodeMap(t, wRech)
	if _, ok := rechOut["data"]; !ok {
		t.Fatalf("expected data key in recharge_records: %+v", rechOut)
	}
	if _, ok := rechOut["total"]; !ok {
		t.Fatalf("expected total key in recharge_records: %+v", rechOut)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		commAcc, err := ledger.EnsureAccount(tx, orgID, ledger.AccountUserCommission)
		if err != nil {
			return err
		}
		_, _, err = ledger.Post(tx, ledger.PostInput{
			IdempotencyKey: fmt.Sprintf("docs-smoke-comm-%d", time.Now().UnixNano()),
			AccountID:      commAcc.ID,
			Kind:           ledger.KindCredit,
			Delta:          decimal.NewFromInt(25),
			RefType:        "affiliate_reward",
			RefID:          "docs-smoke",
			Reason:         "docs smoke seed commission",
		})
		return err
	}); err != nil {
		t.Fatalf("seed org commission: %v", err)
	}
	wXfer := smokeHTTP(t, engine, http.MethodPost, "/api/v1/user/affiliate/transfer", jwtHeaders, map[string]any{"amount": 10})
	if wXfer.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/user/affiliate/transfer = %d body=%s", wXfer.Code, wXfer.Body.String())
	}
	xferOut := smokeDecodeMap(t, wXfer)
	if !decimal.RequireFromString(fmt.Sprint(xferOut["remaining_commission"])).Equal(decimal.NewFromInt(15)) {
		t.Fatalf("expected remaining_commission=15, got %v (body=%s)", xferOut["remaining_commission"], wXfer.Body.String())
	}
	wXferOver := smokeHTTP(t, engine, http.MethodPost, "/api/v1/user/affiliate/transfer", jwtHeaders, map[string]any{"amount": 100})
	if wXferOver.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on over-balance commission transfer, got %d body=%s", wXferOver.Code, wXferOver.Body.String())
	}

	wPlatTok := smokeHTTP(t, engine, http.MethodPost, "/api/v1/tokens", jwtHeaders, map[string]any{"name": "plat-api-tok"})
	if wPlatTok.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/tokens (plat-api-tok) = %d body=%s", wPlatTok.Code, wPlatTok.Body.String())
	}
	platTokOut := smokeDecodeMap(t, wPlatTok)
	platKey, _ := platTokOut["key"].(string)
	if !strings.HasPrefix(platKey, "sk-laiai-") || platTokOut["token_key"] != platKey {
		t.Fatalf("unexpected created token response: %+v", platTokOut)
	}
	tokID := uint64(platTokOut["id"].(float64))

	wTokList := smokeHTTP(t, engine, http.MethodGet, "/api/v1/tokens", jwtHeaders, nil)
	if wTokList.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tokens = %d body=%s", wTokList.Code, wTokList.Body.String())
	}
	tokListOut := smokeDecodeMap(t, wTokList)
	tokTotal, _ := tokListOut["total"].(float64)
	tokItems, _ := tokListOut["data"].([]any)
	if tokTotal < 2 || len(tokItems) < 2 {
		t.Fatalf("expected >=2 tokens in GET /api/v1/tokens, got %+v", tokListOut)
	}
	firstTok, _ := tokItems[0].(map[string]any)
	if _, ok := firstTok["used_quota"]; !ok {
		t.Fatalf("expected used_quota in listed token: %+v", firstTok)
	}
	if tk, _ := firstTok["token_key"].(string); tk == "" || tk == platKey {
		t.Fatalf("expected masked token_key in listed token, got %q", tk)
	}

	wReset := smokeHTTP(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/tokens/%d/reset-usage", tokID), jwtHeaders, nil)
	if wReset.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/tokens/%d/reset-usage = %d body=%s", tokID, wReset.Code, wReset.Body.String())
	}
	wReveal := smokeHTTP(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/tokens/%d/reveal", tokID), jwtHeaders, nil)
	if wReveal.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on POST /api/v1/tokens/%d/reveal, got %d body=%s", tokID, wReveal.Code, wReveal.Body.String())
	}
}

func TestDocsAPIFullModelSmokeMatrix(t *testing.T) {
	f, db, ts, _, _ := setupStage2Server(t)
	if err := db.Exec(`
		CREATE TABLE IF NOT EXISTS api_docs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			parent_id INTEGER DEFAULT NULL,
			title TEXT NOT NULL,
			slug TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL,
			is_dir INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			is_active INTEGER NOT NULL DEFAULT 1,
			category_id INTEGER DEFAULT NULL,
			is_preset INTEGER NOT NULL DEFAULT 0,
			default_expanded INTEGER NOT NULL DEFAULT 0,
			translations_json TEXT NOT NULL DEFAULT '{}',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS model_meta (
			model TEXT PRIMARY KEY,
			vendor TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			context_length INTEGER NOT NULL DEFAULT 0,
			icon TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0
		);
	`).Error; err != nil {
		t.Fatalf("create docs/meta tables: %v", err)
	}
	_ = slog.New(slog.NewTextHandler(os.Stderr, nil))
	runDocsAPISmokeMatrix(t, f.engine, db, ts, testKeyring(t))
}
