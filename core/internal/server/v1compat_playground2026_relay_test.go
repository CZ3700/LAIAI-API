//go:build integration

package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
)

// Require the native request shape and signed controls of both presets.
// Two results keep the response a manifest, just as the studio receives it.
func studioSeedAudioUpstream() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model   string `json:"model"`
			Prompt  string `json:"text_prompt"`
			Content []struct {
				Text  string `json:"text"`
				Audio struct {
					URL string `json:"url"`
				} `json:"audio_url"`
			} `json:"content"`
			AudioConfig struct {
				Speed  int `json:"speech_rate"`
				Volume int `json:"loudness_rate"`
				Pitch  int `json:"pitch_rate"`
			} `json:"audio_config"`
		}
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "invalid audio request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/v3/tts/create":
			if body.Model != "seed-audio-1.0" || body.Prompt != "Sea" {
				http.Error(w, "missing 1.0 audio prompt", http.StatusBadRequest)
				return
			}
		case "/api/v3/contents/generations":
			if body.Model != "doubao-seed-audio-1-5-261128" || len(body.Content) != 2 ||
				body.Content[0].Audio.URL != "https://cdn.example.com/reference.mp3" || body.Content[1].Text != "Sea" {
				http.Error(w, "missing 1.5 audio prompt or reference", http.StatusBadRequest)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		c := body.AudioConfig
		if c.Speed != -20 || c.Volume != 12 || c.Pitch != 3 {
			http.Error(w, "missing audio adjustments", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"fixture","content":{"audios":[{"url":"https://cdn.example.com/first.mp3"},{"url":"https://cdn.example.com/second.mp3"}]}}`)
	}))
}

// Exercise the actual preset rules used by the model catalog, not just the
// fallback OpenAI adapter. The gateway must accept studio sessions and the
// normalized task query must work for a native media-kit submission.
func TestPlayground2026SchemeRelayPG(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	up := startDocsSmokeUpstream(t, &paths, &mu)
	defer up.Close()
	seed := studioSeedAudioUpstream()
	defer seed.Close()
	rig := newMediaRig(t, up.URL, 20)
	if err := v1compat.EnsurePresetRules(t.Context(), rig.db); err != nil {
		t.Fatal(err)
	}
	admin, _, _ := registerAdminWithOrg(t, rig.app, rig.db, "qa-admin@example.test", "Admin")
	for i, tc := range []struct {
		model, provider, billing, forwarding string
	}{
		{"mediakit-img-enh", "openai", "78243", "13366"},
		{"mediakit-img-bg", "openai", "78244", "12070"},
		{"tts-1", "openai", "78511", "12887"},
		{"tts-token-price", "openai", "71742", "12887"},
		{"gpt-image-1", "openai", "79321", "18257"},
		{"gpt-image-char-rate", "openai", "78511", "18257"},
		{"gpt-image-tiered", "openai", "79321", "18257"},
		{"gpt-image-compatible", "openai", "79321", "19823"},
		{"whisper-1", "openai", "79321", "12887"},
		{"whisper-misconfigured", "openai", "78511", "12887"},
		{"gpt-4o-transcribe", "openai", "71742", "12887"},
		{"whisper-duration", "openai", "78242", "12887"},
		{"qwen-audio-gen", "openai", "78511", "12887"},
		{"seed-audio-1.0", "openai", "77403", "15884"},
		{"doubao-seed-audio-1-5-261128", "openai", "77404", "15885"},
		{"vve-sd", "volcengine_media_enhance", "78242", "17799"},
		{"vve-ft", "volcengine_media_enhance", "78242", "17799"},
		{"vve-gt", "volcengine_media_enhance", "78242", "17799"},
	} {
		var bill pricing.BillingRule
		if err := rig.db.Where("pid = ?", tc.billing).First(&bill).Error; err != nil {
			t.Fatal(err)
		}
		if tc.model == "gpt-image-tiered" {
			bill.ID, bill.PID, bill.Name = 0, "99161", "quality only"
			bill.FixedRate, bill.BillingRule = decimal.Zero, "image_size_pixel"
			bill.PricingTiers = `[{"size":"1024x1024","quality_pricing":true,"rate_high":"0.4","rate_medium":"0"}]`
			if err := rig.db.Create(&bill).Error; err != nil {
				t.Fatal(err)
			}
		}
		var rule forward.ForwardRule
		if err := rig.db.Where("eid = ?", tc.forwarding).First(&rule).Error; err != nil {
			t.Fatal(err)
		}
		row := pricing.ModelRuleBinding{
			Model: tc.model, Mid: fmt.Sprintf("studio-%d", i), DisplayName: tc.model, UID: uint64(91000 + i),
			BillingRuleID: bill.ID, ForwardRuleIDs: fmt.Sprintf("[%d]", rule.ID), IsListed: 1, IsActive: 1,
		}
		if tc.model == "whisper-1" || tc.model == "tts-token-price" || tc.model == "tts-1" || tc.model == "gpt-image-char-rate" {
			row.PreDeduction = decimal.NewFromInt(1)
		}
		if err := rig.db.Save(&row).Error; err != nil {
			t.Fatal(err)
		}
		endpoint := up.URL
		if strings.Contains(tc.model, "seed-audio") {
			endpoint = seed.URL
		}
		w, _ := rig.app.do(t, http.MethodPost, "/api/v1/channels", admin, map[string]any{
			"name": "studio-" + tc.model, "provider_type": tc.provider, "base_url": endpoint,
			"api_key": "test-only", "models": []string{tc.model}, "status": 1,
		})
		if w.Code != http.StatusCreated {
			t.Fatalf("create channel for %s = %d", tc.model, w.Code)
		}
	}
	// The most preferred channel overrides a valid ASR price with a TTS
	// rate. It must never receive recordings, even on a retry.
	var invalidCalls atomic.Int32
	invalid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		invalidCalls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer invalid.Close()
	speechChannel := addVendorTarget(
		t,
		rig,
		"only-speech",
		"openai",
		invalid.URL,
		"whisper-1",
		10000,
	)
	mediaSQL(
		t,
		rig.db,
		`INSERT INTO channel_models(channel_id, model, billing_rule_id)
			SELECT ?, 'whisper-1', id FROM billing_rules WHERE pid='78511'
			ON CONFLICT(channel_id, model) DO UPDATE SET billing_rule_id=excluded.billing_rule_id`,
		speechChannel,
	)
	adminNode := mediaServer(t, rig.db, "admin")
	checkCatalog := func(t *testing.T, enabled bool) {
		t.Helper()
		w, public := adminNode.do(t, http.MethodGet, "/api/v1/playground-2026/public-config", rig.token, nil)
		rows, _ := public["models"].([]any)
		ids := map[string]bool{}
		for _, row := range rows {
			ids[row.(map[string]any)["model_id"].(string)] = true
		}
		if w.Code != http.StatusOK || ids["whisper-1"] != enabled || ids["whisper-misconfigured"] ||
			ids["gpt-4o-transcribe"] || ids["whisper-duration"] || ids["tts-token-price"] || ids["gpt-image-char-rate"] || !enabled && len(ids) != 0 {
			t.Errorf("member catalog (enabled=%t) status=%d models=%v", enabled, w.Code, ids)
		}
	}
	t.Run("read-only member catalog on separate admin", func(t *testing.T) {
		checkCatalog(t, true)
		var count int64
		err := rig.db.Table("api_keys").Where("org_id=? AND only_playground_2026=1", rig.org).Count(&count).Error
		if err != nil || count != 0 {
			t.Fatalf("reading catalog issued %d credentials: %v", count, err)
		}
	})
	gate := mediaServer(t, rig.peer, "gateway")
	t.Run("catalog retry and primary reads", func(t *testing.T) {
		const prefix = "/api/v1/playground-2026"
		active := adminNode.srv.relay
		adminNode.srv.relay = nil
		w, cfg := adminNode.do(t, http.MethodGet, prefix+"/public-config", rig.token, nil)
		adminNode.srv.relay = active
		if w.Code != http.StatusOK || cfg["catalog_unavailable"] != true {
			t.Fatalf("missing partial failure flag, status=%d", w.Code)
		}
		checkCatalog(t, true)

		stale := rig.peer.Begin(&sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if stale.Error != nil {
			t.Fatal(stale.Error)
		}
		defer stale.Rollback()
		var listed int
		if err := stale.Table("model_rule_bindings").Select("is_listed").Where("model=?", "whisper-1").Row().Scan(&listed); err != nil || listed != 1 {
			t.Fatalf("snapshot: %d, %v", listed, err)
		}
		adminNode.srv.readDB = stale
		defer func() { adminNode.srv.readDB = nil }()
		mediaSQL(t, rig.db, "UPDATE model_rule_bindings SET is_listed=0 WHERE model='whisper-1'")
		defer mediaSQL(t, rig.db, "UPDATE model_rule_bindings SET is_listed=1 WHERE model='whisper-1'")
		w, cfg = adminNode.do(t, http.MethodGet, prefix+"/public-config", rig.token, nil)
		if w.Code != http.StatusOK || cfg["catalog_unavailable"] != false || strings.Contains(w.Body.String(), `"model_id":"whisper-1"`) {
			t.Errorf("unlisted model still visible or retry failed: %d", w.Code)
		}
		w, conv := adminNode.do(t, http.MethodPost, prefix+"/conversations", rig.token, map[string]string{"title": "test"})
		if w.Code != http.StatusCreated {
			t.Fatalf("new conversation: %d", w.Code)
		}
		path := prefix + "/conversations/" + conv["id"].(string)
		w, _ = adminNode.do(t, http.MethodPost, path+"/messages", rig.token, map[string]string{"role": "user", "content": "hello"})
		if w.Code != http.StatusCreated {
			t.Fatalf("new message: %d", w.Code)
		}
		w, res := adminNode.do(t, http.MethodGet, path, rig.token, nil)
		msgs, _ := res["messages"].([]any)
		if w.Code != http.StatusOK || len(msgs) != 1 {
			t.Errorf("stale chat, status=%d messages=%d", w.Code, len(msgs))
		}
	})
	t.Run("non-default image tier", func(t *testing.T) {
		w, _ := adminNode.do(t, http.MethodGet, "/api/v1/playground-2026/public-config", rig.token, nil)
		if !strings.Contains(w.Body.String(), `"model_id":"gpt-image-tiered"`) {
			t.Error("missing high-only image model from catalog")
		}
		for _, tc := range []struct {
			name string
			code int
		}{{"medium", 400}, {"high", 200}} {
			t.Run(tc.name, func(t *testing.T) {
				w, _ := gate.do(t, http.MethodPost, pg2026RelayPrefix+"/v1/images/generations", rig.token, map[string]string{
					"model": "gpt-image-tiered", "prompt": "test", "size": "1024x1024", "quality": tc.name,
				})
				if w.Code != tc.code {
					t.Errorf("status=%d want=%d", w.Code, tc.code)
				}
			})
		}
		var exact bool
		if err := rig.db.Raw("SELECT count(*)=1 AND bool_and(captured_amount=0.4) FROM ledger_holds WHERE ref_id='gpt-image-tiered'").Scan(&exact).Error; err != nil || !exact {
			t.Errorf("expected a single high tier charge: %v", err)
		}
	})
	t.Run("no character pricing for images", func(t *testing.T) {
		mu.Lock()
		before := len(paths)
		mu.Unlock()
		w, _ := gate.do(t, http.MethodPost, pg2026RelayPrefix+"/v1/images/generations", rig.token, map[string]string{"model": "gpt-image-char-rate", "prompt": "test"})
		mu.Lock()
		calls := len(paths) - before
		mu.Unlock()
		var holds int64
		err := rig.db.Table("ledger_holds").Where("ref_id='gpt-image-char-rate'").Count(&holds).Error
		if w.Code != http.StatusBadRequest || calls != 0 || err != nil || holds != 0 {
			t.Errorf("status=%d dispatches=%d holds=%d err=%v", w.Code, calls, holds, err)
		}
	})
	t.Run("organization media gates", func(t *testing.T) {
		const config = "/api/v1/playground-2026/public-config"
		check := func(enabled bool) {
			t.Helper()
			w, res := adminNode.do(t, http.MethodGet, config, rig.token, nil)
			if w.Code != 200 {
				t.Fatalf("config: %d", w.Code)
			}
			seen := map[string]bool{}
			for _, item := range res["models"].([]any) {
				m := item.(map[string]any)
				seen[m["model_id"].(string)] = true
			}
			if seen["gpt-image-1"] != enabled || seen["vve-sd"] != enabled || !seen["whisper-1"] {
				t.Errorf("media enabled=%v got models %v", enabled, seen)
			}
		}
		mediaSQL(t, rig.db, "UPDATE organizations SET feature_images=false,feature_video=false WHERE id=?", rig.org)
		check(false)
		w, _ := gate.do(t, http.MethodPost, pg2026RelayPrefix+"/v1/images/generations", rig.token, map[string]string{"model": "gpt-image-1", "prompt": "test"})
		if w.Code != http.StatusForbidden {
			t.Errorf("disabled image status=%d", w.Code)
		}
		mediaSQL(t, rig.db, "UPDATE organizations SET feature_images=true,feature_video=true WHERE id=?", rig.org)
		check(true)
	})
	t.Run("no token pricing for speech", func(t *testing.T) {
		w, _ := gate.do(t, http.MethodPost, pg2026RelayPrefix+"/v1/audio/speech", rig.token, map[string]string{"model": "tts-token-price", "input": "hello"})
		var holds int64
		err := rig.db.Table("ledger_holds").Where("ref_id='tts-token-price'").Count(&holds).Error
		if w.Code != http.StatusBadRequest || err != nil || holds != 0 {
			t.Errorf("status=%d holds=%d err=%v", w.Code, holds, err)
		}
	})
	if err := gate.srv.warmCaches(t.Context(), func() {}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path string
		body       map[string]any
	}{
		{"enhance", "/api/v1/tools-sync/enhance-image", map[string]any{"model": "mediakit-img-enh", "image": "https://example.com/input.png"}},
		{"remove", "/api/v1/tools-sync/remove-image-background", map[string]any{"model": "mediakit-img-bg", "image": "https://example.com/input.png"}},
		{"speech", "/v1/audio/speech", map[string]any{"model": "tts-1", "input": "Hello", "voice": "alloy", "response_format": "mp3"}},
		{"audio", "/v1/audio/generations", map[string]any{"model": "qwen-audio-gen", "input": "Sea", "voice": "alloy", "response_format": "mp3"}},
		{"generate", "/v1/images/generations", map[string]any{"model": "gpt-image-1", "prompt": "Reef", "n": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, out := gate.do(t, http.MethodPost, pg2026RelayPrefix+tc.path, rig.token, tc.body)
			if w.Code != http.StatusOK {
				t.Fatalf("submit %s = %d %v", tc.name, w.Code, out["error"])
			}
			switch tc.name {
			case "speech", "audio":
				if tc.name == "speech" {
					var exact bool
					err := rig.peer.Raw(`SELECT count(*)=1 AND count(j.id)=1 AND bool_and(h.status=? AND h.amount=1
						AND h.captured_amount=0.0014 AND j.delta=-0.0014)
						FROM ledger_holds h LEFT JOIN ledger_journal j ON j.hold_id=h.id AND j.kind=?
						WHERE h.ref_type='usage' AND h.ref_id='tts-1'`, ledger.HoldCaptured, ledger.KindCapture).Scan(&exact).Error
					if err != nil || !exact {
						t.Fatalf("expected character charge, err=%v", err)
					}
				}
				if !strings.HasPrefix(w.Header().Get("Content-Type"), "audio/") || w.Body.Len() == 0 {
					t.Fatal("missing audio content")
				}
			default:
				if !strings.Contains(w.Body.String(), "img-0.png") {
					t.Fatal("missing image result")
				}
			}
		})
	}
	for _, model := range []string{"seed-audio-1.0", "doubao-seed-audio-1-5-261128"} {
		t.Run(model, func(t *testing.T) {
			payload := map[string]any{
				"model": model, "input": "Sea", "response_format": "mp3",
				"speech_rate": -20, "loudness_rate": 12, "pitch_rate": 3,
			}
			if model != "seed-audio-1.0" {
				payload["references"] = []map[string]string{{"audio_url": "https://cdn.example.com/reference.mp3"}}
			}
			data, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			w, _ := mediaReq(gate, http.MethodPost, pg2026RelayPrefix+"/v1/audio/generations", rig.token, string(data), map[string]string{"Accept": "audio/*"})
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "second.mp3") {
				t.Fatalf("expected audio manifest, status=%d", w.Code)
			}
		})
	}
	for _, model := range []string{"gpt-image-1", "gpt-image-compatible"} {
		t.Run("edit/"+model, func(t *testing.T) {
			w, _ := postMultipart(t, gate, pg2026RelayPrefix+"/v1/images/edits", rig.token,
				"image", "reef.png", "image/png", fixtureImageBytes(t), map[string]string{"model": model, "prompt": "Reef"})
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/edited.png") {
				t.Fatalf("missing edited image, status=%d", w.Code)
			}
		})
	}
	t.Run("transcription", func(t *testing.T) {
		gate.srv.FlushKeyUsage(t.Context())
		mediaSQL(t, rig.db, "UPDATE api_keys SET quota_limit=1000,used_amount=0 WHERE only_playground_2026=1 AND org_id=?", rig.org)
		gate = mediaServer(t, rig.peer, "gateway")
		w, out := postMultipart(t, gate, pg2026RelayPrefix+"/v1/audio/transcriptions", rig.token,
			"file", "clip.mp3", "audio/mpeg", fixtureMP3(), map[string]string{"model": "whisper-1"})
		transcribed := w.Code == http.StatusOK && out["text"] == "smoke transcription ok"
		if !transcribed || invalidCalls.Load() != 0 {
			t.Fatalf("transcription status=%d calls to mispriced channel=%d", w.Code, invalidCalls.Load())
		}
		var exact bool
		err := rig.peer.Raw(`SELECT count(*)=1 AND count(j.id)=1 AND bool_and(h.status=? AND h.amount=1
			AND h.captured_amount=0.1 AND j.delta=-0.1)
			FROM ledger_holds h LEFT JOIN ledger_journal j ON j.hold_id=h.id AND j.kind=?
			WHERE h.ref_type='usage' AND h.ref_id='whisper-1'`, ledger.HoldCaptured, ledger.KindCapture).Scan(&exact).Error
		if err != nil || !exact {
			t.Fatalf("expected one capture at the per-request rate, err=%v", err)
		}
		var settled bool
		if err := rig.peer.Raw("SELECT used_amount=0.1 FROM api_keys WHERE only_playground_2026=1 AND org_id=?", rig.org).Scan(&settled).Error; err != nil || !settled {
			t.Fatalf("expected key usage to match final charge, err=%v", err)
		}
	})
	for _, model := range []string{"whisper-misconfigured", "gpt-4o-transcribe", "whisper-duration"} {
		t.Run("reject incompatible transcription rate/"+model, func(t *testing.T) {
			mu.Lock()
			before := len(paths)
			mu.Unlock()
			w, _ := postMultipart(t, gate, pg2026RelayPrefix+"/v1/audio/transcriptions", rig.token,
				"file", "clip.mp3", "audio/mpeg", fixtureMP3(), map[string]string{"model": model})
			mu.Lock()
			calls := len(paths) - before
			mu.Unlock()
			rejected := w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), "pricing unavailable")
			if !rejected || calls != 0 {
				t.Fatalf("expected rejection before upstream, status=%d upstream calls=%d", w.Code, calls)
			}
			var holds int64
			err := rig.peer.Model(&ledger.Hold{}).Where("ref_id = ?", model).Count(&holds).Error
			if err != nil || holds != 0 {
				t.Fatalf("unexpected hold for unpriced audio, holds=%d err=%v", holds, err)
			}
		})
	}
	// All three paths can return a task ID even if the submit fails later.
	// Check the result specific to each mode through the shared task API.
	for _, tc := range []struct{ mode, model, path, result string }{
		{"standard", "vve-sd", "/api/v1/tools/enhance-video", "/mediakit.mp4"},
		{"fast", "vve-ft", "/api/v1/tools/enhance-video-fast", "/fast-mediakit.mp4"},
		{"generative", "vve-gt", "/api/v1/tools/enhance-video-generative", "/generative-mediakit.mp4"},
	} {
		t.Run("video/"+tc.mode, func(t *testing.T) {
			w, out := gate.do(t, http.MethodPost, pg2026RelayPrefix+tc.path, rig.token, map[string]any{
				"model": tc.model, "video_url": "https://example.com/raw.mp4", "resolution": "1080p",
				"mode": tc.mode, "scene": "aigc", "fps": 60,
			})
			id, _ := out["task_id"].(string)
			if w.Code != http.StatusOK || id == "" {
				t.Fatalf("missing task id, status=%d", w.Code)
			}
			rig.app.srv.taskService.PollOnce(t.Context())
			w, task := gate.do(t, http.MethodGet, pg2026RelayPrefix+"/v1/tasks/"+id, rig.token, nil)
			if w.Code != http.StatusOK || task["status"] != "succeeded" || !strings.Contains(w.Body.String(), tc.result) {
				t.Fatalf("expected %s, query=%d status=%v", tc.result, w.Code, task["status"])
			}
		})
	}
	t.Run("member model and route limits", func(t *testing.T) {
		const update = "UPDATE api_keys SET model_limits=?, group_name=? WHERE only_playground_2026=1 AND org_id=?"
		mediaSQL(t, rig.db, update, "unavailable-model", "", rig.org)
		checkCatalog(t, false)
		mediaSQL(t, rig.db, update, "", "unavailable-group", rig.org)
		checkCatalog(t, false)
		mediaSQL(t, rig.db, update, "", "", rig.org)
		checkCatalog(t, true)
	})
	mediaSQL(t, rig.db, "UPDATE api_keys SET status=0 WHERE only_playground_2026=1 AND org_id=?", rig.org)
	checkCatalog(t, false)
}

func TestPlayground2026RelayMultiInstancePG(t *testing.T) {
	ark := newMockArk(t)
	rig := newMediaRig(t, ark.srv.URL, 5)
	nodes := []*gin999{rig.app, rig.other}
	admin, _, _ := registerAdminWithOrg(t, rig.app, rig.db, "admin@example.test", "Studio admin")
	for _, node := range nodes {
		if err := node.srv.warmCaches(t.Context(), func() {}); err != nil {
			t.Fatal(err)
		}
	}
	runBoth := func(method, path, body string) []int {
		codes := make([]int, len(nodes))
		var wg sync.WaitGroup
		for i, node := range nodes {
			wg.Go(func() {
				w, _ := mediaReq(node, method, path, rig.token, body, nil)
				codes[i] = w.Code
			})
		}
		wg.Wait()
		slices.Sort(codes)
		return codes
	}
	// Simultaneous first use on two API instances should create one managed key.
	codes := runBoth(http.MethodGet, pg2026RelayPrefix+"/v1/tasks/task_unavailable", "")
	if !slices.Equal(codes, []int{http.StatusNotFound, http.StatusNotFound}) {
		t.Fatalf("managed key first use: %v", codes)
	}
	var count int64
	err := rig.db.Table("api_keys").Where("org_id=? AND only_playground_2026=1", rig.org).Count(&count).Error
	if err != nil || count != 1 {
		t.Fatalf("managed keys %d: %v", count, err)
	}
	// A pair of administrative edits must not discard each other's changes,
	// even when the setting has never been saved on this installation.
	t.Run("concurrent first scheme edits", func(t *testing.T) {
		const path = "/api/v1/admin/playground-2026/schemes"
		var wg sync.WaitGroup
		for i, node := range nodes {
			wg.Go(func() {
				body := fmt.Sprintf(`{"id":"custom%d","type":"chat","name":"Custom","endpoint":"/v1/chat/completions"}`, i)
				w, _ := mediaReq(node, http.MethodPost, path, admin, body, nil)
				if w.Code != http.StatusOK {
					t.Errorf("save %d: %d", i, w.Code)
				}
			})
		}
		wg.Wait()
		w, out := rig.other.do(t, http.MethodGet, path, admin, nil)
		rows, _ := out["data"].([]any)
		found := map[string]bool{}
		for _, row := range rows {
			found[row.(map[string]any)["id"].(string)] = true
		}
		if w.Code != http.StatusOK || !found["custom0"] || !found["custom1"] {
			t.Fatalf("missing saved schemes: status=%d ids=%v", w.Code, found)
		}
	})
	const config = "/api/v1/admin/playground-2026/config"
	payload := map[string]any{
		"default_quota_mb": 1,
		"prompt_optimize":  map[string]any{"enabled": false},
		"error_mappings":   []any{},
	}
	w, _ := rig.app.do(t, http.MethodPut, config, admin, payload)
	if w.Code != http.StatusOK {
		t.Fatalf("admin save %d", w.Code)
	}
	const studio = "/api/v1/playground-2026"
	w, public := rig.other.do(t, http.MethodGet, studio+"/public-config", rig.token, nil)
	mappings, _ := public["error_mappings"].([]any)
	if w.Code != http.StatusOK || public["default_quota_mb"] != float64(1) || len(mappings) != 0 {
		t.Errorf("peer config: %d, quota=%v, rules=%d", w.Code, public["default_quota_mb"], len(mappings))
	}
	w, _ = rig.other.do(t, http.MethodPost, studio+"/assets/records", rig.token, map[string]any{"file_size": 2 << 20})
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("peer accepted oversized record: %d", w.Code)
	}
	codes = runBoth(http.MethodPost, studio+"/assets/records", `{"file_size":786432,"media_type":"image"}`)
	if !slices.Equal(codes, []int{http.StatusCreated, http.StatusRequestEntityTooLarge}) {
		t.Fatalf("concurrent quota decision: %v", codes)
	}
	w, stats := rig.other.do(t, http.MethodGet, studio+"/storage-stats", rig.token, nil)
	if w.Code != http.StatusOK || stats["used_bytes"] != float64(786432) || stats["quota_bytes"] != float64(1<<20) {
		t.Fatalf("final usage: %d %v", w.Code, stats)
	}
}

func TestPlayground2026RelayTaskContentPG(t *testing.T) {
	ark := newMockArk(t)
	rig := newMediaRig(t, ark.srv.URL, 5)
	f := rig.app
	owner := rig.token
	other, _ := seedUserSession(t, f, "other@example.test")
	mediaSQL(t, rig.db, `INSERT INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`)
	var interrupted, chunked atomic.Bool
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		if chunked.Load() {
			_, _ = io.WriteString(w, "sample-")
			w.(http.Flusher).Flush()
			if interrupted.Load() {
				panic(http.ErrAbortHandler)
			}
			_, _ = io.WriteString(w, "video")
			return
		}
		if interrupted.Load() {
			w.Header().Set("Content-Length", "120")
			_, _ = io.WriteString(w, "sample-video")
			return
		}
		http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader("sample-video"))
	}))
	t.Cleanup(media.Close)
	route := pg2026RelayPrefix + "/v1/video/generations"
	payload := map[string]any{
		"model":   "seedance-test",
		"content": []map[string]any{{"type": "text", "text": "snow"}},
	}
	w, out := f.do(t, http.MethodPost, route, owner, payload)
	if w.Code != http.StatusAccepted {
		t.Fatalf("managed task create = %d %v", w.Code, out)
	}
	taskID := out["id"].(string)
	ark.queryState.Store(fmt.Sprintf(`{"id":"cgt-1","status":"succeeded",
		"content":{"video_url":"%s/clip.mp4"},"usage":{"completion_tokens":1000}}`, media.URL))
	rig.other.srv.taskService.PollOnce(t.Context())
	path := pg2026RelayPrefix + "/v1/tasks/" + taskID
	w, out = f.do(t, http.MethodGet, path, owner, nil)
	if w.Code != http.StatusOK || out["status"] != "succeeded" {
		t.Fatalf("managed task query = %d %v", w.Code, out)
	}
	w, items := f.do(t, http.MethodGet, path+"/artifacts", owner, nil)
	artifacts, _ := items["artifacts"].([]any)
	if w.Code != http.StatusOK || len(artifacts) != 1 {
		t.Fatalf("artifact list = %d count=%d", w.Code, len(artifacts))
	}
	for _, tc := range []struct {
		name  string
		route string
	}{
		{name: "video", route: route + "/" + taskID + "/content"},
		{name: "videos", route: pg2026RelayPrefix + "/v1/videos/" + taskID + "/content"},
		{name: "artifact", route: path + "/artifacts/1/content"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := f.doRaw(t, http.MethodGet, tc.route, owner)
			if w.Code != http.StatusOK || w.Body.String() != "sample-video" {
				t.Fatalf("GET content = %d %q", w.Code, w.Body.String())
			}
			part, _ := mediaReq(f, http.MethodGet, tc.route, owner, "", map[string]string{"Range": "bytes=7-11"})
			if part.Code != http.StatusPartialContent || part.Body.String() != "video" ||
				part.Header().Get("Content-Range") != "bytes 7-11/12" {
				t.Fatalf("range = %d %q", part.Code, part.Body.String())
			}
			if w := f.doRaw(t, http.MethodHead, tc.route, owner); w.Code != http.StatusOK || w.Body.Len() != 0 {
				t.Fatalf("HEAD content = %d bytes=%d", w.Code, w.Body.Len())
			}
			if w := f.doRaw(t, http.MethodGet, tc.route, other); w.Code != http.StatusNotFound {
				t.Fatalf("cross-organization content = %d", w.Code)
			}
			if w := f.doRaw(t, http.MethodGet, tc.route, ""); w.Code != http.StatusUnauthorized {
				t.Fatalf("anonymous content = %d", w.Code)
			}
		})
	}
	t.Run("persist_task_artifact_once", func(t *testing.T) {
		var uploads atomic.Int32
		store := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil || r.Method != http.MethodPut || string(data) != "sample-video" {
				t.Errorf("unexpected storage request: method=%s, bytes=%d", r.Method, len(data))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			uploads.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(store.Close)
		client := store.Client()
		client.Transport = rewriteStorageTransport{base: client.Transport, host: strings.TrimPrefix(store.URL, "https://")}
		f.srv.storageHTTPClient = client
		storage := `{"default_provider":"tos","tos_access_key":"ak","tos_secret_key":"sk",
			"tos_endpoint":"https://tos-cn-beijing.volces.com","tos_region":"cn-beijing","tos_bucket":"demo"}`
		mediaSQL(t, rig.db, `INSERT INTO ext_settings(name,value) VALUES('storage_settings',?)
			ON CONFLICT(name) DO UPDATE SET value=excluded.value`, storage)
		f.srv.invalidateSettingsCache()
		const assets = "/api/v1/playground-2026/assets"
		payload := map[string]any{"media_type": "video", "status": "pending", "upstream_task_id": taskID}
		w, asset := f.do(t, http.MethodPost, assets+"/records", owner, payload)
		if w.Code != http.StatusCreated {
			t.Fatalf("record: %d", w.Code)
		}
		source := fmt.Sprintf("/v1/tasks/%s/artifacts/1/content", taskID)
		persist := map[string]any{"asset_id": asset["id"], "source_url": source, "media_type": "video"}
		interrupted.Store(true)
		for _, stream := range []bool{false, true} {
			chunked.Store(stream)
			w, _ = f.do(t, http.MethodPost, assets+"/persist", owner, persist)
			if w.Code != http.StatusBadGateway || uploads.Load() != 0 {
				t.Fatalf("incomplete transfer (chunked=%t): status=%d storage writes=%d", stream, w.Code, uploads.Load())
			}
		}
		interrupted.Store(false)
		for range 2 {
			w, stored := f.do(t, http.MethodPost, assets+"/persist", owner, persist)
			if w.Code != http.StatusOK || stored["persisted"] != true || stored["file_size"] != float64(12) {
				t.Fatalf("persist: status=%d reason=%v", w.Code, stored["reason"])
			}
		}
		if uploads.Load() != 1 {
			t.Fatalf("storage PUT requests: %d", uploads.Load())
		}
		t.Run("fallback multipart upload", func(t *testing.T) {
			w, row := postMultipart(t, f, assets+"/upload", owner,
				"file", "clip.mp4", "video/mp4", []byte("sample-video"), map[string]string{"media_type": "video"})
			if w.Code != http.StatusCreated || row["source_type"] != "upload" || row["file_size"] != float64(12) || uploads.Load() != 2 {
				t.Fatalf("fallback upload: status=%d source=%v size=%v writes=%d", w.Code, row["source_type"], row["file_size"], uploads.Load())
			}
		})

		// End-to-end: save a task result, favorite it, and use that same
		// stored object in both the original workflow and its independent copy.
		t.Run("reuse saved result", func(t *testing.T) {
			const workflows = "/api/v1/playground-2026/workflows"
			favorite := fmt.Sprintf("%s/%.0f/favorite", assets, asset["id"])
			if w, _ := f.do(t, http.MethodPost, favorite, owner, nil); w.Code != http.StatusOK {
				t.Fatalf("favorite saved result: %d", w.Code)
			}
			w, wf := f.do(t, http.MethodPost, workflows, owner, map[string]string{"name": "Studio"})
			if w.Code != http.StatusCreated {
				t.Fatalf("create workflow: %d", w.Code)
			}
			original := fmt.Sprintf("%s/%.0f", workflows, wf["id"])
			link := map[string]any{"asset_ids": []any{asset["id"]}}
			if w, _ := f.do(t, http.MethodPost, original+"/assets", owner, link); w.Code != http.StatusOK {
				t.Fatalf("attach saved result: %d", w.Code)
			}
			w, copyWF := f.do(t, http.MethodPost, original+"/duplicate", owner, nil)
			if w.Code != http.StatusCreated || copyWF["asset_count"] != float64(1) {
				t.Fatalf("duplicate saved result: %d", w.Code)
			}
			copyPath := fmt.Sprintf("%s/%.0f", workflows, copyWF["id"])
			w, instance := f.do(t, http.MethodGet, copyPath, owner, nil)
			rows, _ := instance["assets"].([]any)
			if w.Code != http.StatusOK || len(rows) != 1 {
				t.Fatalf("reopen workflow: %d assets=%d", w.Code, len(rows))
			}
			video, _ := rows[0].(map[string]any)
			if video["id"] != asset["id"] || video["is_favorite"] != true || video["file_size"] != float64(12) {
				t.Fatalf("linked result metadata: id=%v favorite=%v bytes=%v", video["id"], video["is_favorite"], video["file_size"])
			}
			if w, _ := f.do(t, http.MethodGet, copyPath, other, nil); w.Code != http.StatusNotFound {
				t.Fatalf("workflow ownership: %d", w.Code)
			}
		})
	})
	mediaSQL(t, rig.db, "UPDATE api_keys SET status=0 WHERE only_playground_2026=1 AND org_id=?", rig.org)
	w, _ = f.do(t, http.MethodPost, route, owner, payload)
	if w.Code != http.StatusForbidden || ark.submits.Load() != 1 {
		t.Fatalf("disabled key: status %d, submissions %d", w.Code, ark.submits.Load())
	}
}
