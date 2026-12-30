//go:build integration

package server

import (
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
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
)

// Exercise the actual preset rules used by the model catalog, not just the
// fallback OpenAI adapter. The gateway must accept studio sessions and the
// normalized task query must work for a native media-kit submission.
func TestPlayground2026SchemeRelayPG(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	up := startDocsSmokeUpstream(t, &paths, &mu)
	defer up.Close()
	rig := newMediaRig(t, up.URL, 5)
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
		{"vve-sd", "volcengine_media_enhance", "78242", "17799"},
	} {
		var bill pricing.BillingRule
		if err := rig.db.Where("pid = ?", tc.billing).First(&bill).Error; err != nil {
			t.Fatal(err)
		}
		var rule forward.ForwardRule
		if err := rig.db.Where("eid = ?", tc.forwarding).First(&rule).Error; err != nil {
			t.Fatal(err)
		}
		row := pricing.ModelRuleBinding{
			Model: tc.model, Mid: "studio-" + tc.model, DisplayName: tc.model, UID: uint64(91000 + i),
			BillingRuleID: bill.ID, ForwardRuleIDs: fmt.Sprintf("[%d]", rule.ID), IsListed: 1, IsActive: 1,
		}
		if err := rig.db.Save(&row).Error; err != nil {
			t.Fatal(err)
		}
		w, _ := rig.app.do(t, http.MethodPost, "/api/v1/channels", admin, map[string]any{
			"name": "studio-" + tc.model, "provider_type": tc.provider, "base_url": up.URL,
			"api_key": "test-only", "models": []string{tc.model}, "status": 1,
		})
		if w.Code != http.StatusCreated {
			t.Fatalf("create channel for %s = %d", tc.model, w.Code)
		}
	}
	gate := mediaServer(t, rig.peer, "gateway")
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
		{"video", "/api/v1/tools/enhance-video", map[string]any{"model": "vve-sd", "video_url": "https://example.com/raw.mp4", "resolution": "1080p", "mode": "standard", "scene": "aigc", "fps": 60}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, out := gate.do(t, http.MethodPost, pg2026RelayPrefix+tc.path, rig.token, tc.body)
			if w.Code != http.StatusOK {
				t.Fatalf("submit %s = %d %v", tc.name, w.Code, out["error"])
			}
			switch tc.name {
			case "speech":
				if !strings.HasPrefix(w.Header().Get("Content-Type"), "audio/") || w.Body.Len() == 0 {
					t.Fatal("missing speech content")
				}
			case "video":
				id, _ := out["task_id"].(string)
				if id == "" {
					t.Fatal("missing task id")
				}
				rig.app.srv.taskService.PollOnce(t.Context())
				w, task := gate.do(t, http.MethodGet, pg2026RelayPrefix+"/v1/tasks/"+id, rig.token, nil)
				if w.Code != http.StatusOK || task["status"] != "succeeded" || !strings.Contains(w.Body.String(), "mediakit.mp4") {
					t.Fatalf("studio query = %d status=%v", w.Code, task["status"])
				}
			default:
				if !strings.Contains(w.Body.String(), "img-0.png") {
					t.Fatal("missing image result")
				}
			}
		})
	}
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
	var interrupted atomic.Bool
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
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
		w, _ = f.do(t, http.MethodPost, assets+"/persist", owner, persist)
		interrupted.Store(false)
		if w.Code != http.StatusBadGateway || uploads.Load() != 0 {
			t.Fatalf("incomplete transfer: status=%d storage writes=%d", w.Code, uploads.Load())
		}
		for range 2 {
			w, stored := f.do(t, http.MethodPost, assets+"/persist", owner, persist)
			if w.Code != http.StatusOK || stored["persisted"] != true || stored["file_size"] != float64(12) {
				t.Fatalf("persist: status=%d reason=%v", w.Code, stored["reason"])
			}
		}
		if uploads.Load() != 1 {
			t.Fatalf("storage PUT requests: %d", uploads.Load())
		}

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
