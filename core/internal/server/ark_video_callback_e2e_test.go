package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type capturedCallback struct {
	Headers http.Header
	Body    map[string]any
}

func waitForCallback(t *testing.T, ch <-chan capturedCallback, label string) capturedCallback {
	t.Helper()
	select {
	case cb := <-ch:
		return cb
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for client callback: %s", label)
		return capturedCallback{}
	}
}

func TestArkVideoFullModesDraftPinningAndCallbackFlow(t *testing.T) {
	t.Setenv("PUBLIC_API_URL", "https://gw.laiai.test")
	f, db, ts, _, apiKey := setupStage2Server(t)

	// Allow test client mock webhook server (127.0.0.1) only via explicit test Client;
	// keep advanced_custom_allow_private unset initially to verify SSRF rejection on create.
	clientCBCh := make(chan capturedCallback, 8)
	clientHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		clientCBCh <- capturedCallback{Headers: r.Header.Clone(), Body: m}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer clientHook.Close()

	var mu sync.Mutex
	var upstreamBodies []map[string]any
	seq := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &m)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			mu.Lock()
			seq++
			id := "cgt-up-" + string(rune('0'+seq))
			upstreamBodies = append(upstreamBodies, m)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v3/contents/generations/tasks/cgt-up-"):
			_, _ = w.Write([]byte(`{"status":"succeeded","content":{"video_url":"https://cdn.example.com/s1.mp4","last_frame_url":"https://cdn.example.com/lf.png"},"usage":{"completion_tokens":100000}}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/tools/enhance-video"):
			_, _ = w.Write([]byte(`{"task_id":"enh-up-1","status":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/enh-up-1":
			_, _ = w.Write([]byte(`{"task_id":"enh-up-1","status":"success","result":{"video_url":"https://cdn.example.com/final_enhanced.mp4","resolution":"1920x1080"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	wCh, outCh := f.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "ark-align-ch", "provider": "volcengine", "base_url": upstream.URL,
		"api_key": "sk-ark-secret", "models": []string{"seedance-align", "seedance-cascade-cb"},
		"max_concurrent_tasks": 20,
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create ark channel: %d %v", wCh.Code, outCh)
	}
	wCh2, outCh2 := f.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "ark-enhance-ch", "provider": "volcengine_media_enhance", "base_url": upstream.URL,
		"api_key": "sk-enh-secret", "models": []string{"vve-sd"},
	})
	if wCh2.Code != http.StatusCreated {
		t.Fatalf("create enhance channel: %d %v", wCh2.Code, outCh2)
	}

	arkRuleCfg := `{
		"target_type": "volcengine",
		"auth_type": "bearer",
		"path_rewrite": {"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
		"path_passthrough": ["/api/v3/contents/generations/tasks"],
		"poll_path": "/api/v3/contents/generations/tasks/${task_id}"
	}`
	createRuleAndBind(t, f, "seedance-align", "Seedance Align FR", "volcengine", arkRuleCfg, "Seedance Align BR", "10")

	cascadeRuleCfg := `{
		"target_type": "volcengine",
		"auth_type": "bearer",
		"is_cascade": true,
		"cascade_engine": "volc",
		"path_rewrite": {"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
		"path_passthrough": ["/api/v3/contents/generations/tasks"],
		"poll_path": "/api/v3/contents/generations/tasks/${task_id}",
		"res_mul": {"480p": 1.0, "1080p": 2.0},
		"res_base": {"480p": "480p", "1080p": "720p"},
		"res_enhance_enabled": {"480p": false, "1080p": true}
	}`
	createRuleAndBind(t, f, "seedance-cascade-cb", "Seedance Cascade CB FR", "volcengine", cascadeRuleCfg, "Seedance Cascade CB BR", "10")

	// 1. Invalid safety_identifier and private/metadata callback_url rejected with 400 (SSRF guard).
	wBadSID := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-align", "prompt": "cat", "safety_identifier": "bad id with space",
	})
	if wBadSID.Code != http.StatusBadRequest {
		t.Fatalf("invalid safety_identifier status = %d, want 400: %s", wBadSID.Code, wBadSID.Body.String())
	}
	wBadCB := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-align", "prompt": "cat", "callback_url": "http://169.254.169.254/latest/meta-data",
	})
	if wBadCB.Code != http.StatusBadRequest {
		t.Fatalf("metadata callback_url status = %d, want 400: %s", wBadCB.Code, wBadCB.Body.String())
	}
	wPrivCB := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-align", "prompt": "cat", "callback_url": clientHook.URL,
	})
	if wPrivCB.Code != http.StatusBadRequest {
		t.Fatalf("private callback_url status = %d, want 400 when allow_private=false: %s", wPrivCB.Code, wPrivCB.Body.String())
	}

	// Nonexistent platform draft_task_id returns 400.
	wMissingDraft := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":   "seedance-align",
		"content": []any{map[string]any{"type": "draft_task", "draft_task": map[string]any{"id": "task_missing_999"}}},
	})
	if wMissingDraft.Code != http.StatusBadRequest {
		t.Fatalf("missing draft task status = %d, want 400: %s", wMissingDraft.Code, wMissingDraft.Body.String())
	}

	// 2. Flat multimodal reference via /v1/video/generations preserves prompt + image + video + audio + omni_reference_task_type + auto safety_identifier.
	wOmni := doAPIKeyReq(t, f, http.MethodPost, "/v1/video/generations", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":                    "seedance-align",
		"prompt":                   "combine references",
		"images":                   []any{map[string]any{"url": "https://img.example.com/char.png", "role": "first_frame"}},
		"videos":                   []any{"https://vid.example.com/motion.mp4"},
		"audios":                   []any{"https://aud.example.com/bgm.mp3"},
		"omni_reference_task_type": "auto",
		"generate_audio":           true,
	})
	if wOmni.Code != http.StatusAccepted {
		t.Fatalf("omni /v1/video/generations = %d %s", wOmni.Code, wOmni.Body.String())
	}
	var omniResp map[string]any
	_ = json.Unmarshal(wOmni.Body.Bytes(), &omniResp)
	autoSID, _ := omniResp["safety_identifier"].(string)
	omniTaskID, _ := omniResp["id"].(string)
	if !strings.HasPrefix(autoSID, "u_") || !strings.HasSuffix(autoSID, ":"+omniTaskID) || len(autoSID) > 64 {
		t.Fatalf("expected auto-derived composite safety_identifier, got %q (task=%q)", autoSID, omniTaskID)
	}
	mu.Lock()
	omniUp := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	omniContent := omniUp["content"].([]any)
	if len(omniContent) != 4 {
		t.Fatalf("flat multimodal lost media parts: got %d (%+v)", len(omniContent), omniContent)
	}
	if omniContent[1].(map[string]any)["role"] != "reference_image" {
		t.Fatalf("expected image role normalized to reference_image, got %+v", omniContent[1])
	}
	if omniUp["safety_identifier"] != autoSID || omniUp["omni_reference_task_type"] != "auto" {
		t.Fatalf("missing safety_identifier or omni_reference_task_type upstream: %+v", omniUp)
	}

	// 3. Edit / Extend / Audio-only / First+Last-frame-with-audio via native & OpenAI endpoints.
	wEdit := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":                    "seedance-align",
		"prompt":                   "turn coat red",
		"images":                   []any{"https://img.example.com/ref.png"},
		"videos":                   []any{"https://vid.example.com/src.mp4"},
		"omni_reference_task_type": "edit",
		"ratio":                    "adaptive",
		"duration":                 -1,
		"output_format":            "mov",
		"return_last_frame":        true,
	})
	if wEdit.Code != http.StatusOK {
		t.Fatalf("edit native create = %d %s", wEdit.Code, wEdit.Body.String())
	}
	wAudioOnly := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":  "seedance-align",
		"prompt": "visualize rhythm",
		"audios": []any{"https://aud.example.com/beat.mp3"},
	})
	if wAudioOnly.Code != http.StatusOK {
		t.Fatalf("audio-only create = %d %s", wAudioOnly.Code, wAudioOnly.Body.String())
	}
	wFLF := doAPIKeyReq(t, f, http.MethodPost, "/v1/video/generations", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":          "seedance-align",
		"prompt":         "smooth morph",
		"images":         []any{"https://img.example.com/start.png", "https://img.example.com/end.png"},
		"generate_audio": true,
	})
	if wFLF.Code != http.StatusAccepted {
		t.Fatalf("first+last frame create = %d %s", wFLF.Code, wFLF.Body.String())
	}
	mu.Lock()
	editUp := upstreamBodies[len(upstreamBodies)-3]
	audioUp := upstreamBodies[len(upstreamBodies)-2]
	flfUp := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	if editUp["output_format"] != "mov" || editUp["return_last_frame"] != true || len(editUp["content"].([]any)) != 3 {
		t.Fatalf("edit payload mismatch: %+v", editUp)
	}
	if len(audioUp["content"].([]any)) != 2 || audioUp["content"].([]any)[1].(map[string]any)["type"] != "audio_url" {
		t.Fatalf("audio-only payload mismatch: %+v", audioUp)
	}
	flfContent := flfUp["content"].([]any)
	if len(flfContent) != 3 || flfContent[1].(map[string]any)["role"] != "first_frame" || flfContent[2].(map[string]any)["role"] != "last_frame" {
		t.Fatalf("first+last frame payload mismatch: %+v", flfContent)
	}

	// 4. Native content[] draft_task pinning rewrites RawBody.content[0].draft_task.id to upstream cgt-up-X.
	wDraft1 := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-align", "prompt": "draft scene", "draft": true,
	})
	if wDraft1.Code != http.StatusOK {
		t.Fatalf("draft stage1 = %d %s", wDraft1.Code, wDraft1.Body.String())
	}
	var draft1Resp map[string]any
	_ = json.Unmarshal(wDraft1.Body.Bytes(), &draft1Resp)
	draft1ID := draft1Resp["id"].(string)

	wDraft2 := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-align",
		"content": []any{
			map[string]any{"type": "draft_task", "draft_task": map[string]any{"id": draft1ID}},
		},
		"resolution": "1080p",
		"duration":   9,
	})
	if wDraft2.Code != http.StatusOK {
		t.Fatalf("draft stage2 = %d %s", wDraft2.Code, wDraft2.Body.String())
	}
	mu.Lock()
	draft2Up := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	d2Content := draft2Up["content"].([]any)
	d2RefID := d2Content[0].(map[string]any)["draft_task"].(map[string]any)["id"].(string)
	if !strings.HasPrefix(d2RefID, "cgt-up-") {
		t.Fatalf("native draft_task.id was not rewritten to upstream id: %q (full=%+v)", d2RefID, draft2Up)
	}
	if _, leaked := draft2Up["duration"]; leaked {
		t.Fatalf("draft stage2 must strip duration, got %+v", draft2Up)
	}

	// 5. Enable allow_private + direct CallbackClient for mock client webhook delivery.
	db.Exec("INSERT INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")
	ts.CallbackClient = &http.Client{Timeout: 5 * time.Second}

	var accBefore ledger.Account
	_ = db.Where("type = ? AND org_id = ?", ledger.AccountUserCredit, uint64(1)).First(&accBefore)

	explicitSID := "tenant1:user99"
	wCB := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":             "seedance-align",
		"prompt":            "callback test",
		"output_format":     "mov",
		"return_last_frame": true,
		"safety_identifier": explicitSID,
		"callback_url":      clientHook.URL,
	})
	if wCB.Code != http.StatusOK {
		t.Fatalf("callback create = %d %s", wCB.Code, wCB.Body.String())
	}
	var cbCreate map[string]any
	_ = json.Unmarshal(wCB.Body.Bytes(), &cbCreate)
	cbTaskID := cbCreate["id"].(string)
	if cbCreate["safety_identifier"] != explicitSID {
		t.Fatalf("create response safety_identifier = %v, want %q", cbCreate["safety_identifier"], explicitSID)
	}

	mu.Lock()
	cbSeq := seq
	cbUp := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	upCBURL, _ := cbUp["callback_url"].(string)
	wantCBPrefix := "https://gw.laiai.test/api/v1/relay/vendor-callback/" + cbTaskID + "?sig="
	if !strings.HasPrefix(upCBURL, wantCBPrefix) {
		t.Fatalf("upstream callback_url = %q, want prefix %q", upCBURL, wantCBPrefix)
	}
	if upCBURL == clientHook.URL {
		t.Fatal("raw client callback_url must never be sent upstream")
	}
	_, sigPart, _ := strings.Cut(upCBURL, "?sig=")
	cbUpstreamID := "cgt-up-" + string(rune('0'+cbSeq))

	postVendorCB := func(pathWithSig string, payload any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(payload)
		req := httptest.NewRequest(http.MethodPost, pathWithSig, &buf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		return w
	}
	cbRoute := "/api/v1/relay/vendor-callback/" + cbTaskID

	// Forged signature -> 403
	if w := postVendorCB(cbRoute+"?sig="+strings.Repeat("0", 32), map[string]any{"id": cbUpstreamID, "status": "succeeded"}); w.Code != http.StatusForbidden {
		t.Fatalf("forged sig status = %d, want 403", w.Code)
	}
	// Tampered safety_identifier -> 403
	if w := postVendorCB(cbRoute+"?sig="+sigPart, map[string]any{"id": cbUpstreamID, "status": "succeeded", "safety_identifier": "evil:user"}); w.Code != http.StatusForbidden {
		t.Fatalf("tampered safety_identifier status = %d, want 403", w.Code)
	}
	// Tampered upstream task id -> 403
	if w := postVendorCB(cbRoute+"?sig="+sigPart, map[string]any{"id": "cgt-wrong", "status": "succeeded", "safety_identifier": explicitSID}); w.Code != http.StatusForbidden {
		t.Fatalf("tampered upstream id status = %d, want 403", w.Code)
	}

	// Legitimate callback settles task immediately and pushes sanitized payload to client webhook.
	wOK := postVendorCB(cbRoute+"?sig="+sigPart, map[string]any{
		"id":                cbUpstreamID,
		"status":            "succeeded",
		"safety_identifier": explicitSID,
		"output_format":     "mov",
		"framespersecond":   24,
		"seed":              77,
		"content": map[string]any{
			"video_url":      "https://cdn.example.com/cb_final.mp4",
			"last_frame_url": "https://cdn.example.com/cb_last.png",
		},
		"usage": map[string]any{"completion_tokens": 100000},
	})
	if wOK.Code != http.StatusOK {
		t.Fatalf("valid vendor callback = %d %s", wOK.Code, wOK.Body.String())
	}

	delivered := waitForCallback(t, clientCBCh, "non-cascade completion")
	if delivered.Headers.Get("X-Task-Id") != cbTaskID || delivered.Headers.Get("X-Safety-Identifier") != explicitSID || delivered.Headers.Get("X-Event") != "task.completed" {
		t.Fatalf("unexpected callback headers: %+v", delivered.Headers)
	}
	if delivered.Body["id"] != cbTaskID || delivered.Body["safety_identifier"] != explicitSID || delivered.Body["output_format"] != "mov" {
		t.Fatalf("unexpected callback payload: %+v", delivered.Body)
	}
	contentObj := delivered.Body["content"].(map[string]any)
	if contentObj["video_url"] != "https://cdn.example.com/cb_final.mp4" || contentObj["last_frame_url"] != "https://cdn.example.com/cb_last.png" {
		t.Fatalf("unexpected callback content: %+v", contentObj)
	}

	// Verify settlement actually ran (balance decreased).
	var accAfter ledger.Account
	_ = db.Where("type = ? AND org_id = ?", ledger.AccountUserCredit, uint64(1)).First(&accAfter)
	if !accAfter.Available().LessThan(accBefore.Available()) {
		t.Fatalf("expected balance deduction after callback settlement: before=%s after=%s", accBefore.Available(), accAfter.Available())
	}

	// 6. Cascade stage-1 vendor callback must ONLY ack + wake (no premature client callback),
	// and final stage-2 completion via poller delivers the enhanced video.
	wCasc := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":        "seedance-cascade-cb",
		"prompt":       "cascade callback",
		"resolution":   "1080p",
		"callback_url": clientHook.URL,
	})
	if wCasc.Code != http.StatusOK {
		t.Fatalf("cascade cb create = %d %s", wCasc.Code, wCasc.Body.String())
	}
	var cascResp map[string]any
	_ = json.Unmarshal(wCasc.Body.Bytes(), &cascResp)
	cascID := cascResp["id"].(string)
	cascSID := cascResp["safety_identifier"].(string)
	mu.Lock()
	cascSeq := seq
	cascUp := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	_, cascSig, _ := strings.Cut(cascUp["callback_url"].(string), "?sig=")
	cascUpID := "cgt-up-" + string(rune('0'+cascSeq))

	wCascCB := postVendorCB("/api/v1/relay/vendor-callback/"+cascID+"?sig="+cascSig, map[string]any{
		"id":                cascUpID,
		"status":            "succeeded",
		"safety_identifier": cascSID,
		"content":           map[string]any{"video_url": "https://cdn.example.com/s1_premature.mp4"},
		"usage":             map[string]any{"completion_tokens": 100000},
	})
	if wCascCB.Code != http.StatusOK {
		t.Fatalf("cascade S1 callback status = %d", wCascCB.Code)
	}
	select {
	case premature := <-clientCBCh:
		t.Fatalf("cascade S1 callback must NOT deliver premature result to client: %+v", premature.Body)
	case <-time.After(150 * time.Millisecond):
	}

	// Poll twice: S1 -> submits S2, then S2 succeeds -> delivers enhanced video to client.
	ts.PollOnce(context.Background())
	ts.PollOnce(context.Background())
	cascDelivered := waitForCallback(t, clientCBCh, "cascade stage-2 completion")
	if cascDelivered.Body["id"] != cascID {
		t.Fatalf("cascade callback id = %v, want %q", cascDelivered.Body["id"], cascID)
	}
	cascContent, ok := cascDelivered.Body["content"].(map[string]any)
	if !ok {
		t.Fatalf("cascade stage-2 callback missing content, status=%v", cascDelivered.Body["status"])
	}
	if cascContent["video_url"] != "https://cdn.example.com/final_enhanced.mp4" {
		t.Fatalf("cascade callback must deliver S2 video, got %+v", cascContent)
	}
}

func TestArkVideoAmbiguousSubmitCallbackBindAndTimeoutSweep(t *testing.T) {
	t.Setenv("PUBLIC_API_URL", "https://gw.laiai.test")
	f, db, ts, _, apiKey := setupStage2Server(t)
	db.Exec("INSERT INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")
	ts.CallbackClient = &http.Client{Timeout: 5 * time.Second}
	ts.Client = &http.Client{Timeout: 150 * time.Millisecond}

	clientCBCh := make(chan capturedCallback, 4)
	clientHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		clientCBCh <- capturedCallback{Headers: r.Header.Clone(), Body: m}
		w.WriteHeader(http.StatusOK)
	}))
	defer clientHook.Close()

	var mode atomic.Int32
	var submits atomic.Int64
	var mu sync.Mutex
	var upstreamBodies []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			submits.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			mu.Lock()
			upstreamBodies = append(upstreamBodies, m)
			mu.Unlock()
			switch mode.Load() {
			case 1: // timeout after request reached upstream
				select {
				case <-time.After(500 * time.Millisecond):
				case <-r.Context().Done():
				}
			case 2: // 200 OK missing task id
				_, _ = w.Write([]byte(`{}`))
			case 3: // 504 gateway timeout
				w.WriteHeader(http.StatusGatewayTimeout)
				_, _ = w.Write([]byte(`{"error":"gateway timeout"}`))
			default:
				_, _ = w.Write([]byte(`{"id":"cgt-unused"}`))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/contents/generations/tasks/cgt-recovered-1":
			_, _ = w.Write([]byte(`{"status":"succeeded","content":{"video_url":"https://cdn.example.com/polled_after_bind.mp4"},"usage":{"completion_tokens":100000}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	// Add 2 tiered channels (primary priority 100, backup priority 10) to verify
	// ambiguous submit does NOT failover/duplicate charge upstream while keeping
	// normal submits deterministically on the same channel for collision checks.
	for _, chSpec := range []struct {
		name     string
		priority int
	}{
		{name: "ark-primary", priority: 100},
		{name: "ark-backup", priority: 10},
	} {
		wCh, outCh := f.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
			"name": chSpec.name, "provider": "volcengine", "base_url": upstream.URL,
			"api_key": "sk-ark-secret", "models": []string{"seedance-bind"},
			"priority": chSpec.priority, "max_concurrent_tasks": 20,
		})
		if wCh.Code != http.StatusCreated {
			t.Fatalf("create channel %s: %d %v", chSpec.name, wCh.Code, outCh)
		}
	}
	arkRuleCfg := `{
		"target_type": "volcengine",
		"auth_type": "bearer",
		"path_rewrite": {"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
		"path_passthrough": ["/api/v3/contents/generations/tasks"],
		"poll_path": "/api/v3/contents/generations/tasks/${task_id}"
	}`
	createRuleAndBind(t, f, "seedance-bind", "Seedance Bind FR", "volcengine", arkRuleCfg, "Seedance Bind BR", "10")

	postCB := func(urlPath string, payload any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(payload)
		req := httptest.NewRequest(http.MethodPost, urlPath, &buf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		return w
	}

	// 1. Submit timeout without client callback_url -> auto callback_url injected, held for callback bind, NO retry.
	mode.Store(1)
	submits.Store(0)
	wTimeout := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-bind", "prompt": "timeout test", "resolution": "720p", "duration": 5,
	})
	if wTimeout.Code != http.StatusOK {
		t.Fatalf("ambiguous timeout submit = %d %s, want 200 queued", wTimeout.Code, wTimeout.Body.String())
	}
	if submits.Load() != 1 {
		t.Fatalf("ambiguous timeout retried upstream %d times, want 1", submits.Load())
	}
	var resp1 map[string]any
	_ = json.Unmarshal(wTimeout.Body.Bytes(), &resp1)
	t1ID := resp1["id"].(string)
	t1SID := resp1["safety_identifier"].(string)
	if !strings.HasSuffix(t1SID, ":"+t1ID) {
		t.Fatalf("expected safety_identifier bound to task id, got %q (task=%q)", t1SID, t1ID)
	}
	mu.Lock()
	upBody1 := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	upCB1, _ := upBody1["callback_url"].(string)
	wantPrefix := "https://gw.laiai.test/api/v1/relay/vendor-callback/" + t1ID + "?sig="
	if !strings.HasPrefix(upCB1, wantPrefix) {
		t.Fatalf("expected auto-injected system callback_url, got %q", upCB1)
	}
	_, sig1, _ := strings.Cut(upCB1, "?sig=")

	var row1 task.Task
	if err := db.Where("task_id = ?", t1ID).First(&row1).Error; err != nil {
		t.Fatalf("load row1: %v", err)
	}
	if row1.UpstreamTaskID != "" || !strings.Contains(row1.RequestMetaJSON, `"awaiting_callback_bind":true`) {
		t.Fatalf("expected unbound task awaiting callback bind, got upstream=%q meta=%s", row1.UpstreamTaskID, row1.RequestMetaJSON)
	}

	// Unbound security guards.
	cbRoute1 := "/api/v1/relay/vendor-callback/" + t1ID
	if w := postCB(cbRoute1+"?sig="+strings.Repeat("0", 32), map[string]any{"id": "cgt-recovered-1", "status": "running", "safety_identifier": t1SID}); w.Code != http.StatusForbidden {
		t.Fatalf("forged sig = %d, want 403", w.Code)
	}
	if w := postCB(cbRoute1+"?sig="+sig1, map[string]any{"status": "running", "safety_identifier": t1SID}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing upstream id = %d, want 400", w.Code)
	}
	if w := postCB(cbRoute1+"?sig="+sig1, map[string]any{"id": "cgt-recovered-1", "status": "running"}); w.Code != http.StatusForbidden {
		t.Fatalf("missing safety_identifier on bind = %d, want 403", w.Code)
	}
	if w := postCB(cbRoute1+"?sig="+sig1, map[string]any{"id": "cgt-recovered-1", "status": "running", "safety_identifier": "u_000000000000:task_wrong"}); w.Code != http.StatusForbidden {
		t.Fatalf("tampered safety_identifier on bind = %d, want 403", w.Code)
	}

	// Running callback binds upstream_task_id, then poller queries & settles task!
	if w := postCB(cbRoute1+"?sig="+sig1, map[string]any{
		"id": "cgt-recovered-1", "status": "running", "safety_identifier": t1SID,
	}); w.Code != http.StatusOK {
		t.Fatalf("valid running bind callback = %d %s", w.Code, w.Body.String())
	}
	_ = db.Where("task_id = ?", t1ID).First(&row1)
	if row1.UpstreamTaskID != "cgt-recovered-1" || row1.Status != task.StatusRunning || strings.Contains(row1.RequestMetaJSON, `"awaiting_callback_bind":true`) {
		t.Fatalf("unexpected task after bind: %+v meta=%s", row1, row1.RequestMetaJSON)
	}
	ts.PollOnce(context.Background())
	_ = db.Where("task_id = ?", t1ID).First(&row1)
	if row1.Status != task.StatusSucceeded || row1.ResultURL != "https://cdn.example.com/polled_after_bind.mp4" {
		t.Fatalf("poller should finish bound task, got status=%s url=%s", row1.Status, row1.ResultURL)
	}

	// 2. HTTP 200 missing task id + path-param-free route /api/v1/relay/vendor-callback?sig=... binds via safety_identifier and settles.
	mode.Store(2)
	submits.Store(0)
	wMissingID := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-bind", "prompt": "missing id test", "resolution": "720p", "duration": 5, "callback_url": clientHook.URL,
	})
	if wMissingID.Code != http.StatusOK || submits.Load() != 1 {
		t.Fatalf("missing-id submit = %d submits=%d body=%s", wMissingID.Code, submits.Load(), wMissingID.Body.String())
	}
	var resp2 map[string]any
	_ = json.Unmarshal(wMissingID.Body.Bytes(), &resp2)
	t2ID := resp2["id"].(string)
	t2SID := resp2["safety_identifier"].(string)
	mu.Lock()
	upBody2 := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	_, sig2, _ := strings.Cut(upBody2["callback_url"].(string), "?sig=")

	// Note: NO /:id path param — resolved purely from body safety_identifier!
	if w := postCB("/api/v1/relay/vendor-callback?sig="+sig2, map[string]any{
		"id":                "cgt-recovered-2",
		"status":            "succeeded",
		"safety_identifier": t2SID,
		"content":           map[string]any{"video_url": "https://cdn.example.com/bound_by_sid.mp4"},
		"usage":             map[string]any{"completion_tokens": 100000},
	}); w.Code != http.StatusOK {
		t.Fatalf("path-param-free bind callback = %d %s", w.Code, w.Body.String())
	}
	delivered := waitForCallback(t, clientCBCh, "missing-id callback bind completion")
	if delivered.Body["id"] != t2ID || delivered.Body["safety_identifier"] != t2SID {
		t.Fatalf("unexpected delivered payload: %+v", delivered.Body)
	}
	var row2 task.Task
	_ = db.Where("task_id = ?", t2ID).First(&row2)
	if row2.UpstreamTaskID != "cgt-recovered-2" || row2.Status != task.StatusSucceeded {
		t.Fatalf("row2 not bound/settled: %+v", row2)
	}

	// Duplicate upstream_task_id collision returns 409.
	wConflictTask := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-bind", "prompt": "conflict test", "resolution": "720p", "duration": 5,
	})
	var respC map[string]any
	_ = json.Unmarshal(wConflictTask.Body.Bytes(), &respC)
	tcID := respC["id"].(string)
	tcSID := respC["safety_identifier"].(string)
	mu.Lock()
	upBodyC := upstreamBodies[len(upstreamBodies)-1]
	mu.Unlock()
	_, sigC, _ := strings.Cut(upBodyC["callback_url"].(string), "?sig=")
	if w := postCB("/api/v1/relay/vendor-callback/"+tcID+"?sig="+sigC, map[string]any{
		"id": "cgt-recovered-2", "status": "running", "safety_identifier": tcSID,
	}); w.Code != http.StatusConflict {
		t.Fatalf("duplicate upstream_task_id bind = %d, want 409: %s", w.Code, w.Body.String())
	}

	// 3. HTTP 504 with no callback ever arriving -> CallbackBindTimeout sweep fails & releases hold.
	mode.Store(3)
	w504 := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-bind", "prompt": "504 sweep test", "resolution": "720p", "duration": 5,
	})
	if w504.Code != http.StatusOK {
		t.Fatalf("504 submit = %d %s", w504.Code, w504.Body.String())
	}
	var resp3 map[string]any
	_ = json.Unmarshal(w504.Body.Bytes(), &resp3)
	t3ID := resp3["id"].(string)

	var accHeldBefore ledger.Account
	_ = db.Where("type = ? AND org_id = ?", ledger.AccountUserCredit, uint64(1)).First(&accHeldBefore)
	if !accHeldBefore.HeldAmount.IsPositive() {
		t.Fatalf("expected positive held amount while awaiting callback bind, got %s", accHeldBefore.HeldAmount)
	}

	ts.CallbackBindTimeout = time.Nanosecond
	time.Sleep(5 * time.Millisecond)
	ts.PollOnce(context.Background())

	var row3 task.Task
	_ = db.Where("task_id = ?", t3ID).First(&row3)
	if row3.Status != task.StatusFailed || !strings.Contains(row3.FailReason, "callback bind timeout") {
		t.Fatalf("expected callback bind timeout failure, got status=%s reason=%q", row3.Status, row3.FailReason)
	}
	var accAfterSweep ledger.Account
	_ = db.Where("type = ? AND org_id = ?", ledger.AccountUserCredit, uint64(1)).First(&accAfterSweep)
	if !accAfterSweep.HeldAmount.IsZero() {
		t.Fatalf("expected held amount released to 0 after sweep, got %s", accAfterSweep.HeldAmount)
	}
}

func TestMultiVendorCallbackParityAndGuards(t *testing.T) {
	t.Setenv("PUBLIC_API_URL", "https://gw.laiai.test")
	f, db, ts, _, apiKey := setupStage2Server(t)

	// 1. /v1/images/generations blocks metadata and private callback_url before hold (SSRF guard).
	for _, badCB := range []string{"http://169.254.169.254/latest/meta-data", "http://127.0.0.1:9999/hook"} {
		wBadImg := doAPIKeyReq(t, f, http.MethodPost, "/v1/images/generations", "Authorization", "Bearer "+apiKey, map[string]any{
			"model": "gpt-image-1", "prompt": "a tree", "callback_url": badCB,
		})
		if wBadImg.Code != http.StatusBadRequest {
			t.Fatalf("images callback_url=%s got %d, want 400: %s", badCB, wBadImg.Code, wBadImg.Body.String())
		}
	}

	// Enable local mock client callback server AFTER SSRF rejection test.
	clientCBCh := make(chan capturedCallback, 12)
	clientHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		clientCBCh <- capturedCallback{Headers: r.Header.Clone(), Body: m}
		w.WriteHeader(http.StatusOK)
	}))
	defer clientHook.Close()

	var mu sync.Mutex
	var lastKlingV3Body, lastMJBody map[string]any
	var fileRetrieves atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &m)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/text-to-video/"):
			mu.Lock()
			lastKlingV3Body = m
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":{"task_id":"kv3-up-1"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos/image2video":
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":{"task_id":"k-old-1"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/video_generation":
			_, _ = w.Write([]byte(`{"task_id":"mm-up-1","base_resp":{"status_code":0,"status_msg":"success"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/files/retrieve":
			fileRetrieves.Add(1)
			_, _ = w.Write([]byte(`{"file":{"download_url":"https://cdn.example.com/mm_fetched.mp4"},"base_resp":{"status_code":0}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/mj/submit/imagine":
			mu.Lock()
			lastMJBody = m
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":1,"description":"ok","result":"mj-up-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer up.Close()

	// Seed channels & models.
	for _, ch := range []map[string]any{
		{"name": "k3-ch", "provider": "kling_video", "base_url": up.URL, "api_key": "kling-v3-key", "models": []string{"kling-v3"}, "max_concurrent_tasks": 10},
		{"name": "k1-ch", "provider": "kling", "base_url": up.URL, "api_key": "ak:sk", "models": []string{"kling-v1"}, "max_concurrent_tasks": 10},
		{"name": "mm-ch", "provider": "minimax_video", "base_url": up.URL, "api_key": "mm-key", "models": []string{"MiniMax-H3"}, "max_concurrent_tasks": 10},
		{"name": "mj-ch", "provider": "midjourney", "base_url": up.URL, "api_key": "mj-secret", "models": []string{"mj_imagine"}, "max_concurrent_tasks": 10},
	} {
		wCh, outCh := f.doAdmin(t, "POST", "/api/admin/channels", ch)
		if wCh.Code != http.StatusCreated {
			t.Fatalf("create channel %v: %d %v", ch["name"], wCh.Code, outCh)
		}
	}
	createRuleAndBind(t, f, "kling-v3", "K3 FR", "kling_video",
		`{"target_type":"kling_video","auth_type":"bearer","path_passthrough":["/text-to-video/${model}"],"poll_path":"/tasks?task_ids=${task_id}"}`,
		"K3 BR", "10")
	for _, p := range []map[string]any{
		{"model": "kling-v1", "input_usd_per_1m": "0", "output_usd_per_1m": "10"},
		{"model": "MiniMax-H3", "input_usd_per_1m": "0", "output_usd_per_1m": "10"},
		{"model": "mj_imagine", "input_usd_per_1m": "0", "output_usd_per_1m": "0", "per_call_usd": "0.5"},
	} {
		wp, outp := f.doAdmin(t, "POST", "/api/admin/model-prices", p)
		if wp.Code != http.StatusOK {
			t.Fatalf("price %v: %d %v", p["model"], wp.Code, outp)
		}
	}

	// MJ rejects private notifyHook BEFORE allow_private is enabled.
	wBadMJ := doAPIKeyReq(t, f, http.MethodPost, "/mj/submit/imagine", "mj-api-secret", apiKey, map[string]any{
		"prompt": "robot", "notifyHook": clientHook.URL,
	})
	if wBadMJ.Code == http.StatusOK && strings.Contains(wBadMJ.Body.String(), `"code":1`) {
		t.Fatalf("MJ private notifyHook must be rejected when allow_private=false: %s", wBadMJ.Body.String())
	}

	db.Exec("INSERT INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")
	ts.CallbackClient = &http.Client{Timeout: 5 * time.Second}

	postCB := func(urlPath string, payload any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(payload)
		req := httptest.NewRequest(http.MethodPost, urlPath, &buf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		return w
	}

	// 2. MiniMax challenge handshake echo (no task_id).
	wChEcho := postCB("/api/v1/relay/vendor-callback", map[string]any{"challenge": "mm_verify_99"})
	if wChEcho.Code != http.StatusOK || !strings.Contains(wChEcho.Body.String(), `"challenge":"mm_verify_99"`) {
		t.Fatalf("challenge echo = %d %s", wChEcho.Code, wChEcho.Body.String())
	}

	// 3. Kling V3 native options.callback_url rewrite + nested data.task_id + task.running -> task.completed native WrapKlingV3Query.
	wK3 := doAPIKeyReq(t, f, http.MethodPost, "/text-to-video/kling-v3", "Authorization", "Bearer "+apiKey, map[string]any{
		"prompt":  "ocean cliff",
		"options": map[string]any{"callback_url": clientHook.URL},
	})
	if wK3.Code != http.StatusOK {
		t.Fatalf("kling v3 create = %d %s", wK3.Code, wK3.Body.String())
	}
	var k3Resp map[string]any
	_ = json.Unmarshal(wK3.Body.Bytes(), &k3Resp)
	k3ID := k3Resp["task_id"].(string)
	mu.Lock()
	k3Opts := lastKlingV3Body["options"].(map[string]any)
	mu.Unlock()
	k3SysCB := k3Opts["callback_url"].(string)
	if !strings.HasPrefix(k3SysCB, "https://gw.laiai.test/api/v1/relay/vendor-callback/"+k3ID+"?sig=") {
		t.Fatalf("kling v3 options.callback_url not rewritten: %q", k3SysCB)
	}
	_, k3Sig, _ := strings.Cut(k3SysCB, "?sig=")
	if w := postCB("/api/v1/relay/vendor-callback/"+k3ID+"?sig="+k3Sig, map[string]any{
		"code": 0, "data": map[string]any{"task_id": "kv3-up-1", "status": "processing"},
	}); w.Code != http.StatusOK {
		t.Fatalf("kling v3 running callback = %d %s", w.Code, w.Body.String())
	}
	k3RunCB := waitForCallback(t, clientCBCh, "kling v3 running")
	if k3RunCB.Headers.Get("X-Event") != "task.running" {
		t.Fatalf("expected X-Event=task.running, got %q", k3RunCB.Headers.Get("X-Event"))
	}
	if w := postCB("/api/v1/relay/vendor-callback/"+k3ID+"?sig="+k3Sig, map[string]any{
		"code": 0, "data": map[string]any{"task_id": "kv3-up-1", "status": "succeeded", "outputs": []any{map[string]any{"url": "https://cdn.example.com/kv3.mp4"}}},
	}); w.Code != http.StatusOK {
		t.Fatalf("kling v3 succeeded callback = %d %s", w.Code, w.Body.String())
	}
	k3DoneCB := waitForCallback(t, clientCBCh, "kling v3 completed")
	if k3DoneCB.Headers.Get("X-Event") != "task.completed" || k3DoneCB.Body["tasks"] == nil {
		t.Fatalf("expected WrapKlingV3Query completed payload, got headers=%v body=%+v", k3DoneCB.Headers, k3DoneCB.Body)
	}

	// 4. Legacy klingTask composite upstream_task_id ("image2video:k-old-1") matches bare data.task_id ("k-old-1").
	wK1 := doAPIKeyReq(t, f, http.MethodPost, "/v1/video/generations", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":        "kling-v1",
		"content":      []any{map[string]any{"type": "text", "text": "cat"}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://img.example.com/a.png"}}},
		"callback_url": clientHook.URL,
	})
	if wK1.Code != http.StatusAccepted {
		t.Fatalf("kling v1 create = %d %s", wK1.Code, wK1.Body.String())
	}
	var k1Resp map[string]any
	_ = json.Unmarshal(wK1.Body.Bytes(), &k1Resp)
	k1ID := k1Resp["id"].(string)
	var k1Row task.Task
	_ = db.Where("task_id = ?", k1ID).First(&k1Row)
	k1Sig := task.SignVendorCallback(k1ID, "", testSecret)
	if w := postCB("/api/v1/relay/vendor-callback/"+k1ID+"?sig="+k1Sig, map[string]any{
		"code": 0, "data": map[string]any{"task_id": "k-old-1", "task_status": "succeed", "task_result": map[string]any{"videos": []any{map[string]any{"url": "https://cdn.example.com/k1.mp4"}}}},
	}); w.Code != http.StatusOK {
		t.Fatalf("legacy kling callback = %d %s", w.Code, w.Body.String())
	}
	k1DoneCB := waitForCallback(t, clientCBCh, "legacy kling completed")
	if k1DoneCB.Body["result_url"] != "https://cdn.example.com/k1.mp4" {
		t.Fatalf("legacy kling callback result = %+v", k1DoneCB.Body)
	}

	// 5. MiniMax V2 file_id callback triggers immediate ResultFetcher inside HandleVendorCallback.
	wMM := doAPIKeyReq(t, f, http.MethodPost, "/v2/video_generation", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "MiniMax-H3", "prompt": "waves", "callback_url": clientHook.URL,
	})
	if wMM.Code != http.StatusOK {
		t.Fatalf("minimax v2 create = %d %s", wMM.Code, wMM.Body.String())
	}
	var mmResp map[string]any
	_ = json.Unmarshal(wMM.Body.Bytes(), &mmResp)
	mmID := mmResp["task_id"].(string)
	mmSig := task.SignVendorCallback(mmID, "", testSecret)
	if w := postCB("/api/v1/relay/vendor-callback/"+mmID+"?sig="+mmSig, map[string]any{
		"status": "Success", "file_id": "fid-mm-77", "base_resp": map[string]any{"status_code": 0},
	}); w.Code != http.StatusOK {
		t.Fatalf("minimax file_id callback = %d %s", w.Code, w.Body.String())
	}
	mmDoneCB := waitForCallback(t, clientCBCh, "minimax file_id fetch completed")
	if fileRetrieves.Load() != 1 {
		t.Fatalf("expected immediate ResultFetcher call count=1, got %d", fileRetrieves.Load())
	}
	mmTaskObj := mmDoneCB.Body["task"].(map[string]any)
	if mmTaskObj["content"].(map[string]any)["url"] != "https://cdn.example.com/mm_fetched.mp4" {
		t.Fatalf("unexpected minimax callback content: %+v", mmDoneCB.Body)
	}

	// 6. Midjourney notifyHook rewritten to system URL and terminal callback sends MJ format.
	wMJ := doAPIKeyReq(t, f, http.MethodPost, "/mj/submit/imagine", "mj-api-secret", apiKey, map[string]any{
		"prompt": "cyberpunk cat", "notifyHook": clientHook.URL,
	})
	if wMJ.Code != http.StatusOK || !strings.Contains(wMJ.Body.String(), `"code":1`) {
		t.Fatalf("mj submit = %d %s", wMJ.Code, wMJ.Body.String())
	}
	var mjResp map[string]any
	_ = json.Unmarshal(wMJ.Body.Bytes(), &mjResp)
	mjID := mjResp["result"].(string)
	mu.Lock()
	mjSysHook := lastMJBody["notifyHook"].(string)
	mu.Unlock()
	if !strings.HasPrefix(mjSysHook, "https://gw.laiai.test/api/v1/relay/vendor-callback/"+mjID+"?sig=") {
		t.Fatalf("mj notifyHook not rewritten: %q", mjSysHook)
	}
	_, mjSig, _ := strings.Cut(mjSysHook, "?sig=")
	if w := postCB("/api/v1/relay/vendor-callback/"+mjID+"?sig="+mjSig, map[string]any{
		"id": "mj-up-1", "status": "SUCCESS", "imageUrl": "https://cdn.example.com/mj.png",
	}); w.Code != http.StatusOK {
		t.Fatalf("mj callback = %d %s", w.Code, w.Body.String())
	}
	mjDoneCB := waitForCallback(t, clientCBCh, "mj completed")
	if mjDoneCB.Body["id"] != mjID || mjDoneCB.Body["status"] != "SUCCESS" || mjDoneCB.Body["imageUrl"] != "https://cdn.example.com/mj.png" {
		t.Fatalf("unexpected MJ callback payload: %+v", mjDoneCB.Body)
	}
}

func TestAuditEdgeCasesCallbackRaceBodyEOFBaseURLInferAndImagesOptions(t *testing.T) {
	t.Setenv("PUBLIC_API_URL", "https://gw.laiai.test")
	f, db, ts, _, apiKey := setupStage2Server(t)
	db.Exec("INSERT INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")
	ts.CallbackClient = &http.Client{Timeout: 5 * time.Second}

	clientCBCh := make(chan capturedCallback, 4)
	clientHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		clientCBCh <- capturedCallback{Headers: r.Header.Clone(), Body: m}
		w.WriteHeader(http.StatusOK)
	}))
	defer clientHook.Close()

	postCB := func(urlPath string, payload any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(payload)
		req := httptest.NewRequest(http.MethodPost, urlPath, &buf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		return w
	}

	var mode atomic.Int32
	var submits atomic.Int64
	var mu sync.Mutex
	var lastUpBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v3/contents/generations/tasks" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		submits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mu.Lock()
		lastUpBody = m
		mu.Unlock()

		switch mode.Load() {
		case 1: // Fast terminal callback arrives BEFORE submit returns 504.
			upCB, _ := m["callback_url"].(string)
			sid, _ := m["safety_identifier"].(string)
			parsed, err := url.Parse(upCB)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			cbW := postCB(parsed.RequestURI(), map[string]any{
				"id":                "cgt-race-1",
				"status":            "succeeded",
				"safety_identifier": sid,
				"seed":              777,
				"content": map[string]any{
					"video_url":      "https://cdn.example.com/race.mp4",
					"last_frame_url": "https://cdn.example.com/race_last.png",
				},
				"usage": map[string]any{"completion_tokens": 100000},
			})
			if cbW.Code != http.StatusOK {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write(cbW.Body.Bytes())
				return
			}
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte(`{"error":"gateway timeout"}`))
		case 2: // 200 OK headers followed by truncated body (UnexpectedEOF inside ParseSubmit).
			hj, ok := w.(http.Hijacker)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 200\r\n\r\n{\"id\":\"cgt-eof")
			_ = rw.Flush()
			_ = conn.Close()
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cgt-unused"}`))
		}
	}))
	defer upstream.Close()

	for _, name := range []string{"ark-audit-primary", "ark-audit-backup"} {
		wCh, outCh := f.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
			"name": name, "provider": "volcengine", "base_url": upstream.URL,
			"api_key": "sk-ark-audit", "models": []string{"seedance-audit"},
			"max_concurrent_tasks": 20,
		})
		if wCh.Code != http.StatusCreated {
			t.Fatalf("create channel %s: %d %v", name, wCh.Code, outCh)
		}
	}
	arkRuleCfg := `{
		"target_type": "volcengine",
		"auth_type": "bearer",
		"path_rewrite": {"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
		"path_passthrough": ["/api/v3/contents/generations/tasks"],
		"poll_path": "/api/v3/contents/generations/tasks/${task_id}"
	}`
	createRuleAndBind(t, f, "seedance-audit", "Seedance Audit FR", "volcengine", arkRuleCfg, "Seedance Audit BR", "10")

	// 1. Fast callback wins before submit returns 504 -> CAS guard must preserve callback-merged metadata.
	mode.Store(1)
	submits.Store(0)
	wRace := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-audit", "prompt": "race test", "resolution": "720p", "duration": 5, "callback_url": clientHook.URL,
	})
	if wRace.Code != http.StatusOK || submits.Load() != 1 {
		t.Fatalf("race submit = %d submits=%d body=%s", wRace.Code, submits.Load(), wRace.Body.String())
	}
	var raceResp map[string]any
	_ = json.Unmarshal(wRace.Body.Bytes(), &raceResp)
	raceID := raceResp["id"].(string)
	var raceRow task.Task
	if err := db.Where("task_id = ?", raceID).First(&raceRow).Error; err != nil {
		t.Fatalf("load race row: %v", err)
	}
	if raceRow.Status != task.StatusSucceeded || raceRow.UpstreamTaskID != "cgt-race-1" || raceRow.ResultURL != "https://cdn.example.com/race.mp4" {
		t.Fatalf("unexpected race row: status=%s upstream=%s url=%s", raceRow.Status, raceRow.UpstreamTaskID, raceRow.ResultURL)
	}
	var raceMeta map[string]any
	if err := json.Unmarshal([]byte(raceRow.RequestMetaJSON), &raceMeta); err != nil {
		t.Fatalf("unmarshal race meta: %v (%s)", err, raceRow.RequestMetaJSON)
	}
	if raceMeta["last_frame_url"] != "https://cdn.example.com/race_last.png" {
		t.Fatalf("race overwrote last_frame_url: %s", raceRow.RequestMetaJSON)
	}
	if seed, _ := raceMeta["seed"].(float64); int64(seed) != 777 {
		t.Fatalf("race overwrote seed: %s", raceRow.RequestMetaJSON)
	}
	if boundAt, _ := raceMeta["callback_bound_at"].(float64); boundAt <= 0 {
		t.Fatalf("race overwrote callback_bound_at: %s", raceRow.RequestMetaJSON)
	}
	if awaiting, _ := raceMeta["awaiting_callback_bind"].(bool); awaiting {
		t.Fatalf("race must not reset awaiting_callback_bind=true: %s", raceRow.RequestMetaJSON)
	}
	_ = waitForCallback(t, clientCBCh, "race callback completion")

	// 2. Truncated body after HTTP 200 headers -> held for callback bind (no failover/502), later bound & settled.
	mode.Store(2)
	submits.Store(0)
	wEOF := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations/tasks", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "seedance-audit", "prompt": "eof body test", "resolution": "720p", "duration": 5, "callback_url": clientHook.URL,
	})
	if wEOF.Code != http.StatusOK {
		t.Fatalf("body EOF submit = %d %s, want 200 queued", wEOF.Code, wEOF.Body.String())
	}
	if submits.Load() != 1 {
		t.Fatalf("body EOF retried upstream %d times, want 1", submits.Load())
	}
	var eofResp map[string]any
	_ = json.Unmarshal(wEOF.Body.Bytes(), &eofResp)
	eofID := eofResp["id"].(string)
	eofSID := eofResp["safety_identifier"].(string)
	mu.Lock()
	eofCBURL, _ := lastUpBody["callback_url"].(string)
	mu.Unlock()
	_, eofSig, _ := strings.Cut(eofCBURL, "?sig=")
	var eofRow task.Task
	if err := db.Where("task_id = ?", eofID).First(&eofRow).Error; err != nil {
		t.Fatalf("load eof row: %v", err)
	}
	if eofRow.UpstreamTaskID != "" || !strings.Contains(eofRow.RequestMetaJSON, `"awaiting_callback_bind":true`) || !strings.Contains(eofRow.RequestMetaJSON, `"submit_ambiguous_reason":"submit_eof"`) {
		t.Fatalf("unexpected eof row before bind: upstream=%q meta=%s", eofRow.UpstreamTaskID, eofRow.RequestMetaJSON)
	}
	if w := postCB("/api/v1/relay/vendor-callback/"+eofID+"?sig="+eofSig, map[string]any{
		"id":                "cgt-eof-1",
		"status":            "succeeded",
		"safety_identifier": eofSID,
		"content":           map[string]any{"video_url": "https://cdn.example.com/eof_ok.mp4"},
		"usage":             map[string]any{"completion_tokens": 100000},
	}); w.Code != http.StatusOK {
		t.Fatalf("eof bind callback = %d %s", w.Code, w.Body.String())
	}
	_ = db.Where("task_id = ?", eofID).First(&eofRow)
	if eofRow.Status != task.StatusSucceeded || eofRow.UpstreamTaskID != "cgt-eof-1" || eofRow.ResultURL != "https://cdn.example.com/eof_ok.mp4" {
		t.Fatalf("eof row not bound/settled: status=%s upstream=%s url=%s", eofRow.Status, eofRow.UpstreamTaskID, eofRow.ResultURL)
	}
	_ = waitForCallback(t, clientCBCh, "eof bind completion")

	// 3. HandleVendorCallback infers video adaptor from BaseURL when provider="openai" and forward_rule_eid="".
	wInferCh, outInferCh := f.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "openai-ark-infer", "provider": "openai", "base_url": "https://ark.cn-beijing.volces.com/api/v3",
		"api_key": "sk-ark-infer", "models": []string{"infer-vid-1"},
	})
	if wInferCh.Code != http.StatusCreated {
		t.Fatalf("create infer channel: %d %v", wInferCh.Code, outInferCh)
	}
	var inferChID uint64
	if err := db.Table("channels").Select("id").Where("name = ?", "openai-ark-infer").Scan(&inferChID).Error; err != nil || inferChID == 0 {
		t.Fatalf("lookup infer channel id: err=%v id=%d", err, inferChID)
	}
	var acc ledger.Account
	if err := db.Where("type = ? AND org_id = ?", ledger.AccountUserCredit, uint64(1)).First(&acc).Error; err != nil {
		t.Fatalf("lookup user credit account: %v", err)
	}
	var holdID uint64
	if err := db.Transaction(func(tx *gorm.DB) error {
		h, _, err := ledger.CreateHold(tx, ledger.HoldInput{
			IdempotencyKey: "hold:task_infer_cb_1",
			AccountID:      acc.ID,
			Amount:         decimal.RequireFromString("1"),
			RefType:        "task",
		})
		if err != nil {
			return err
		}
		holdID = h.ID
		return nil
	}); err != nil {
		t.Fatalf("create hold for infer task: %v", err)
	}
	inferMeta, _ := json.Marshal(map[string]any{"client_callback_url": clientHook.URL})
	inferTask := task.Task{
		TaskID:          "task_infer_cb_1",
		OrgID:           acc.OrgID,
		Model:           "infer-vid-1",
		ChannelID:       inferChID,
		Provider:        "openai",
		ForwardRuleEID:  "",
		UpstreamTaskID:  "cgt-infer-1",
		Status:          task.StatusQueued,
		HoldID:          holdID,
		HoldAmountUSD:   decimal.RequireFromString("1"),
		PricePerCallUSD: decimal.RequireFromString("0.5"),
		GroupRatio:      decimal.NewFromInt(1),
		TimeMultiplier:  decimal.NewFromInt(1),
		RequestMetaJSON: string(inferMeta),
	}
	if err := db.Create(&inferTask).Error; err != nil {
		t.Fatalf("create infer task: %v", err)
	}
	inferSig := task.SignVendorCallback(inferTask.TaskID, "", ts.CallbackSecret)
	if w := postCB("/api/v1/relay/vendor-callback/"+inferTask.TaskID+"?sig="+inferSig, map[string]any{
		"id":      "cgt-infer-1",
		"status":  "succeeded",
		"content": map[string]any{"video_url": "https://cdn.example.com/inferred.mp4"},
		"usage":   map[string]any{"completion_tokens": 100000},
	}); w.Code != http.StatusOK {
		t.Fatalf("infer callback = %d %s", w.Code, w.Body.String())
	}
	var inferAfter task.Task
	_ = db.Where("task_id = ?", inferTask.TaskID).First(&inferAfter)
	if inferAfter.Status != task.StatusSucceeded || inferAfter.ResultURL != "https://cdn.example.com/inferred.mp4" {
		t.Fatalf("infer callback should settle immediately, got status=%s url=%s", inferAfter.Status, inferAfter.ResultURL)
	}
	inferDelivered := waitForCallback(t, clientCBCh, "infer callback completion")
	if inferDelivered.Body["id"] != inferTask.TaskID {
		t.Fatalf("unexpected infer callback payload: %+v", inferDelivered.Body)
	}

	// 4. /v1/images/generations rejects private options.callback_url when allow_private is disabled.
	db.Exec("DELETE FROM ext_settings WHERE name = 'advanced_custom_allow_private'")
	wBadOptImg := doAPIKeyReq(t, f, http.MethodPost, "/v1/images/generations", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "gpt-image-1", "prompt": "a tree",
		"options": map[string]any{"callback_url": "http://127.0.0.1:9999/hook"},
	})
	if wBadOptImg.Code != http.StatusBadRequest || !strings.Contains(wBadOptImg.Body.String(), "invalid callback_url") {
		t.Fatalf("images options.callback_url got %d %s, want 400 invalid callback_url", wBadOptImg.Code, wBadOptImg.Body.String())
	}
}
