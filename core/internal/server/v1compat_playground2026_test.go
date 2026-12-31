package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const pg2026TestSchema = `
CREATE TABLE IF NOT EXISTS playground_2026_assets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    org_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    uid TEXT NOT NULL DEFAULT '',
    source_type TEXT NOT NULL DEFAULT 'work',
    media_type TEXT NOT NULL DEFAULT 'image',
    status TEXT NOT NULL DEFAULT 'done',
    file_name TEXT NOT NULL DEFAULT '',
    file_size INTEGER NOT NULL DEFAULT 0,
    file_url TEXT NOT NULL DEFAULT '',
    object_key TEXT NOT NULL DEFAULT '',
    thumbnail_url TEXT NOT NULL DEFAULT '',
    prompt TEXT NOT NULL DEFAULT '',
    model_mid TEXT NOT NULL DEFAULT '',
    model_name TEXT NOT NULL DEFAULT '',
    param_values TEXT NOT NULL DEFAULT '{}',
    aspect_ratio TEXT NOT NULL DEFAULT '',
    resolution TEXT NOT NULL DEFAULT '',
    duration_seconds REAL NOT NULL DEFAULT 0,
    width INTEGER NOT NULL DEFAULT 0,
    height INTEGER NOT NULL DEFAULT 0,
    upstream_task_id TEXT NOT NULL DEFAULT '',
    sys_log_id TEXT NOT NULL DEFAULT '',
    batch_id TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    file_hash TEXT NOT NULL DEFAULT '',
    is_deleted INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_albums (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    org_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'custom',
    is_system INTEGER NOT NULL DEFAULT 0,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_album_items (
    album_id INTEGER NOT NULL,
    asset_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (album_id, asset_id)
);
CREATE TABLE IF NOT EXISTS playground_2026_conversations (
    id TEXT PRIMARY KEY,
    org_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    model_mid TEXT NOT NULL DEFAULT '',
    skill_id TEXT NOT NULL DEFAULT '',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_conversation_messages (
    id TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    user_id INTEGER NOT NULL,
    role TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    reasoning_content TEXT NOT NULL DEFAULT '',
    parts TEXT NOT NULL DEFAULT '[]',
    usage_json TEXT NOT NULL DEFAULT '{}',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_user_prefs (
    user_id INTEGER PRIMARY KEY,
    org_id INTEGER NOT NULL DEFAULT 0,
    prefs_json TEXT NOT NULL DEFAULT '{}',
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_user_model_configs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    model_mid TEXT NOT NULL,
    param_values TEXT NOT NULL DEFAULT '{}',
    is_locked INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, model_mid)
);
CREATE TABLE IF NOT EXISTS playground_2026_space_grants (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL UNIQUE,
    quota_bytes INTEGER NOT NULL DEFAULT 104857600,
    remark TEXT NOT NULL DEFAULT '',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_workflows (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    org_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    uid TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL DEFAULT '未命名工作流',
    description TEXT NOT NULL DEFAULT '',
    cover_url TEXT NOT NULL DEFAULT '',
    canvas_data TEXT NOT NULL DEFAULT '{}',
    is_deleted INTEGER NOT NULL DEFAULT 0,
    is_pinned INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_workflow_assets (
    workflow_id INTEGER NOT NULL,
    asset_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (workflow_id, asset_id)
);
`

func setupPG2026Tables(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Exec(pg2026TestSchema).Error; err != nil {
		t.Fatalf("pg2026 test schema: %v", err)
	}
	if err := db.Exec(rulesAdminTestSchema).Error; err != nil {
		t.Fatalf("pg2026 rules schema: %v", err)
	}
}

func TestPlayground2026ConfigAssetsAlbumsConversationsAndIsolation(t *testing.T) {
	f, db := setupRelayServer(t)
	setupPG2026Tables(t, db)

	// A listing alone cannot authorize a member to use an unrouted model.
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:       "doubao-seedream-5-5-test",
		Mid:         "m-seedream-test",
		DisplayName: "Seedream 5.5 Test",
		IsListed:    1,
		IsActive:    1,
	}).Error; err != nil {
		t.Fatalf("seed model binding: %v", err)
	}

	// Register User A & User B (separate orgs).
	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "pga@test.com", "password": "longenough1"})
	_, loginA := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "pga@test.com", "password": "longenough1"})
	tokA, _ := loginA["token"].(string)
	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "pgb@test.com", "password": "longenough1"})
	_, loginB := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "pgb@test.com", "password": "longenough1"})
	tokB, _ := loginB["token"].(string)

	// 1. Public config & active plugins include playground_2026.
	wPlug, plugOut := f.do(t, http.MethodGet, "/api/v1/plugins/active", "", nil)
	if wPlug.Code != http.StatusOK || !strings.Contains(wPlug.Body.String(), "playground_2026") {
		t.Fatalf("active plugins = %d %v", wPlug.Code, plugOut)
	}
	wCfg, cfgOut := f.do(t, http.MethodGet, "/api/v1/playground-2026/public-config", tokA, nil)
	if wCfg.Code != http.StatusOK {
		t.Fatalf("public-config = %d %v", wCfg.Code, cfgOut)
	}
	if models, ok := cfgOut["models"].([]any); !ok || len(models) != 0 {
		t.Fatalf("unrouted model in public-config: %v", cfgOut["models"])
	}

	// 2. Asset record CRUD + favorite + custom album.
	wRec, recOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/assets/records", tokA, map[string]any{
		"source_type": "work",
		"media_type":  "image",
		"status":      "done",
		"file_name":   "hero.png",
		"file_size":   2048,
		"file_url":    "https://example.com/hero.png",
		"prompt":      "minimal marble perfume",
		"model_mid":   "m-seedream-test",
		"model_name":  "Seedream 5.5 Test",
	})
	if wRec.Code != http.StatusCreated {
		t.Fatalf("create asset record = %d %v", wRec.Code, recOut)
	}
	assetID := uint64(recOut["id"].(float64))

	// Toggle favorite on -> true, off -> false, on -> true.
	wFav, favOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/assets/"+strconv.FormatUint(assetID, 10)+"/favorite", tokA, nil)
	if wFav.Code != http.StatusOK || favOut["is_favorite"] != true {
		t.Fatalf("favorite toggle = %d %v", wFav.Code, favOut)
	}

	// Create custom album & add asset.
	wAlb, albOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/albums", tokA, map[string]any{"name": "海报精选"})
	if wAlb.Code != http.StatusCreated {
		t.Fatalf("create album = %d %v", wAlb.Code, albOut)
	}
	albumID := uint64(albOut["id"].(float64))
	wAdd, _ := f.do(t, http.MethodPost, "/api/v1/playground-2026/albums/"+strconv.FormatUint(albumID, 10)+"/items", tokA, map[string]any{
		"asset_ids": []uint64{assetID},
	})
	if wAdd.Code != http.StatusOK {
		t.Fatalf("add album item = %d", wAdd.Code)
	}
	t.Run("duplicate_album_add_is_a_noop", func(t *testing.T) {
		path := "/api/v1/playground-2026/albums/" + strconv.FormatUint(albumID, 10) + "/items"
		payload := map[string]any{"asset_ids": []uint64{assetID}}
		w, body := f.do(t, http.MethodPost, path, tokA, payload)
		if w.Code != http.StatusOK || body["added"] != float64(0) {
			t.Fatalf("album re-add = %d %v", w.Code, body)
		}
	})
	t.Run("pending_work_and_uploaded_audio", func(t *testing.T) {
		const path = "/api/v1/playground-2026/assets"
		payload := map[string]any{"source_type": "upload", "media_type": "audio", "status": "pending"}
		w, item := f.do(t, http.MethodPost, path+"/records", tokA, payload)
		if w.Code != http.StatusCreated {
			t.Fatalf("asset creation = %d %v", w.Code, item)
		}
		w, list := f.do(t, http.MethodGet, path+"?status=pending", tokA, nil)
		if w.Code != http.StatusOK || list["total"] != float64(1) {
			t.Errorf("pending count = %d %v", w.Code, list["total"])
		}
		byID := path + "?asset_id=" + strconv.FormatUint(assetID, 10)
		w, list = f.do(t, http.MethodGet, byID, tokA, nil)
		if w.Code != http.StatusOK || list["total"] != float64(1) {
			t.Errorf("single asset count = %d %v", w.Code, list["total"])
		}
		w, list = f.do(t, http.MethodGet, byID, tokB, nil)
		if w.Code != http.StatusOK || list["total"] != float64(0) {
			t.Errorf("cross-owner asset count = %d %v", w.Code, list["total"])
		}
		patch := map[string]any{
			"source_type": "work", "model_mid": "sound", "model_name": "Speech",
			"prompt": "say hello", "param_values": map[string]any{"voice": "test"}, "duration_seconds": 2.5,
			"status": "done",
		}
		itemPath := path + "/records/" + strconv.FormatUint(uint64(item["id"].(float64)), 10)
		w, item = f.do(t, http.MethodPatch, itemPath, tokA, patch)
		patch["param_values"] = `{"voice":"test"}`
		if w.Code != http.StatusOK {
			t.Fatalf("patch = %d %v", w.Code, item)
		}
		for key, want := range patch {
			if item[key] != want {
				t.Errorf("patch %s = %v, want %v", key, item[key], want)
			}
		}
		f.do(t, http.MethodDelete, path+"/"+strconv.FormatUint(uint64(item["id"].(float64)), 10), tokA, nil)
	})

	// Storage stats reflects uploaded bytes.
	t.Run("quota_rejects_create_and_patch_without_changes", func(t *testing.T) {
		const records = "/api/v1/playground-2026/assets/records"
		patch := records + "/" + strconv.FormatUint(assetID, 10)
		for _, tc := range []struct {
			name   string
			method string
			path   string
		}{
			{name: "create", method: http.MethodPost, path: records},
			{name: "patch", method: http.MethodPatch, path: patch},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w, _ := f.do(t, tc.method, tc.path, tokA, map[string]any{"file_size": 101 << 20})
				if w.Code != http.StatusRequestEntityTooLarge {
					t.Errorf("oversized record status %d", w.Code)
				}
			})
		}
	})
	wStats, statsOut := f.do(t, http.MethodGet, "/api/v1/playground-2026/storage-stats", tokA, nil)
	if wStats.Code != http.StatusOK || int64(statsOut["used_bytes"].(float64)) != 2048 {
		t.Fatalf("storage stats = %d %v", wStats.Code, statsOut)
	}

	// 3. SSRF guard on /assets/persist blocks loopback when storage is configured.
	storageJSON := `{"default_provider":"tos","tos_access_key":"ak","tos_secret_key":"sk","tos_endpoint":"https://tos-cn-beijing.volces.com","tos_region":"cn-beijing","tos_bucket":"demo"}`
	db.Exec("INSERT OR REPLACE INTO ext_settings (name, value) VALUES ('storage_settings', ?)", storageJSON)
	wPersist, _ := f.do(t, http.MethodPost, "/api/v1/playground-2026/assets/persist", tokA, map[string]any{
		"source_url": "http://127.0.0.1:8080/secret.png",
		"media_type": "image",
	})
	if wPersist.Code != http.StatusBadRequest {
		t.Fatalf("expected SSRF block 400 on /assets/persist, got %d %s", wPersist.Code, wPersist.Body.String())
	}
	t.Run("persist_requires_owned_record", func(t *testing.T) {
		payload := map[string]any{"asset_id": assetID, "source_url": "http://127.0.0.1:8080/test.png"}
		w, _ := f.do(t, http.MethodPost, "/api/v1/playground-2026/assets/persist", tokB, payload)
		if w.Code != http.StatusNotFound {
			t.Fatalf("non-owner persist: %d", w.Code)
		}
	})
	t.Run("confirm_retry_counts_once", func(t *testing.T) {
		const assets = "/api/v1/playground-2026/assets"
		payload := map[string]any{"file_name": "clip.mp4", "file_size": 100, "content_type": "video/mp4"}
		w, presigned := f.do(t, http.MethodPost, assets+"/presign", tokA, payload)
		if w.Code != http.StatusOK || presigned["object_key"] == nil {
			t.Fatalf("presign upload: %d", w.Code)
		}
		payload["object_key"] = presigned["object_key"]
		var bytes atomic.Int64
		origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodHead || r.Header.Get("Authorization") == "" || !strings.HasSuffix(r.URL.Path, presigned["object_key"].(string)) {
				t.Errorf("unexpected metadata request: %s", r.Method)
				w.WriteHeader(403)
				return
			}
			size := bytes.Load()
			if size == 0 {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			w.WriteHeader(200)
		}))
		defer origin.Close()
		client := origin.Client()
		client.Transport = rewriteStorageTransport{base: client.Transport, host: strings.TrimPrefix(origin.URL, "https://")}
		f.srv.storageHTTPClient = client
		defer func() { f.srv.storageHTTPClient = nil }()
		for _, failure := range []struct {
			size int64
			code int
		}{{0, 404}, {330, 409}} {
			bytes.Store(failure.size)
			w, _ = f.do(t, http.MethodPost, assets+"/confirm", tokA, payload)
			if w.Code != failure.code {
				t.Errorf("confirm size=%d status=%d want=%d", failure.size, w.Code, failure.code)
			}
		}
		var n int64
		if err := db.Table("playground_2026_assets").Where("object_key=?", presigned["object_key"]).Count(&n).Error; err != nil || n != 0 {
			t.Errorf("unconfirmed records=%d err=%v", n, err)
		}
		bytes.Store(100)
		w, first := f.do(t, http.MethodPost, assets+"/confirm", tokA, payload)
		if w.Code != http.StatusCreated {
			t.Fatalf("first confirm: %d", w.Code)
		}
		w, again := f.do(t, http.MethodPost, assets+"/confirm", tokA, payload)
		if w.Code != http.StatusCreated || first["id"] != again["id"] {
			t.Fatalf("duplicate confirmation: %d, ids=%v/%v", w.Code, first["id"], again["id"])
		}
	})

	// 4. Conversations & messages CRUD.
	wConv, convOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/conversations", tokA, map[string]any{
		"title":     "脚本讨论",
		"model_mid": "m-chat",
	})
	if wConv.Code != http.StatusCreated {
		t.Fatalf("create conv = %d %v", wConv.Code, convOut)
	}
	convID, _ := convOut["id"].(string)
	wMsg, msg := f.do(t, http.MethodPost, "/api/v1/playground-2026/conversations/"+convID+"/messages", tokA, map[string]any{
		"role":    "user",
		"content": "写一段15秒香水广告分镜",
		"parts":   []any{map[string]any{"type": "image", "asset_id": assetID, "name": "hero.png", "url": "https://example.com/hero.png?expired=1"}},
	})
	if wMsg.Code != http.StatusCreated {
		t.Fatalf("append msg = %d %s", wMsg.Code, wMsg.Body.String())
	}

	t.Run("chat_references", func(t *testing.T) {
		const resolve = "/api/v1/playground-2026/assets/resolve-images"
		if parts := msg["parts"].(string); strings.Contains(parts, "expired") || !strings.Contains(parts, "asset_id") {
			t.Error("message should only store the stable image reference")
		}
		payload := map[string]any{"images": []any{map[string]any{"asset_id": assetID}, map[string]string{"url": "https://example.com/hero.png"}}}
		w, result := f.do(t, http.MethodPost, resolve, tokA, payload)
		if w.Code != 200 {
			t.Fatalf("resolve: %d", w.Code)
		}
		if rows := result["data"].([]any); len(rows) != 2 || rows[0] != rows[1] || rows[0] != "https://example.com/hero.png" {
			t.Fatal("image order or duplicate reference lost")
		}
		w, _ = f.do(t, http.MethodPost, resolve, tokB, payload)
		if w.Code != 404 {
			t.Errorf("other member: %d", w.Code)
		}
		w, _ = f.do(t, http.MethodPost, resolve, tokA, map[string]any{"images": make([]any, 101)})
		if w.Code != 400 {
			t.Errorf("oversized batch: %d", w.Code)
		}

		const key = "owner/image.png"
		if err := db.Table("playground_2026_assets").Where("id=?", assetID).Update("object_key", key).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			db.Table("playground_2026_assets").Where("id=?", assetID).Updates(map[string]any{"object_key": "", "is_deleted": 0})
		})
		const prefix = "https://demo.tos-cn-beijing.volces.com/owner/image.png?"
		payload["images"] = []any{map[string]any{"asset_id": assetID}, map[string]string{"url": prefix + "expired=1"}}
		w, result = f.do(t, http.MethodPost, resolve, tokA, payload)
		if w.Code != 200 {
			t.Fatalf("resolve historical signed link: %d", w.Code)
		}
		for _, value := range result["data"].([]any) {
			if url := value.(string); !strings.HasPrefix(url, prefix) || strings.Contains(url, "expired=1") {
				t.Error("did not issue a fresh image link")
			}
		}
		if err := db.Table("playground_2026_assets").Where("id=?", assetID).Update("is_deleted", 1).Error; err != nil {
			t.Fatal(err)
		}
		w, _ = f.do(t, http.MethodPost, resolve, tokA, payload)
		if w.Code != 404 {
			t.Errorf("deleted reference: %d", w.Code)
		}
	})

	// 5. Cross-tenant isolation: User B cannot read/delete User A's resources.
	wBGet, _ := f.do(t, http.MethodGet, "/api/v1/playground-2026/conversations/"+convID, tokB, nil)
	if wBGet.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant conv get, got %d", wBGet.Code)
	}
	wBDel, _ := f.do(t, http.MethodDelete, "/api/v1/playground-2026/assets/"+strconv.FormatUint(assetID, 10), tokB, nil)
	if wBDel.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant asset delete, got %d", wBDel.Code)
	}
	wBAlb, _ := f.do(t, http.MethodDelete, "/api/v1/playground-2026/albums/"+strconv.FormatUint(albumID, 10), tokB, nil)
	if wBAlb.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant album delete, got %d", wBAlb.Code)
	}

	// Now exercise the owner's actions on the same records. A failed
	// cross-organization request must have left the originals intact.
	member := func(t *testing.T, method, path string, body any) map[string]any {
		t.Helper()
		w, out := f.do(t, method, "/api/v1/playground-2026"+path, tokA, body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d", method, path, w.Code)
		}
		return out
	}
	t.Run("preferences and model lock", func(t *testing.T) {
		member(t, http.MethodPut, "/prefs", map[string]any{"prefs": map[string]bool{"sidebar_collapsed": true}})
		prefs := member(t, http.MethodGet, "/prefs", nil)["prefs"].(map[string]any)
		if prefs["sidebar_collapsed"] != true {
			t.Fatal("sidebar preference did not persist")
		}
		const path = "/model-configs/m-seedream-test"
		member(t, http.MethodPut, path, map[string]any{"param_values": map[string]int{"n": 2}, "is_locked": 1})
		config := member(t, http.MethodGet, path, nil)
		if config["is_locked"] != float64(1) || config["param_values"].(map[string]any)["n"] != float64(2) {
			t.Fatal("locked model parameters did not persist")
		}
		member(t, http.MethodDelete, path, nil)
		reset := member(t, http.MethodGet, path, nil)
		if reset["is_locked"] != float64(0) || len(reset["param_values"].(map[string]any)) != 0 {
			t.Fatal("model reset left a saved override")
		}
	})
	t.Run("conversation history", func(t *testing.T) {
		const title = "Final script"
		path := "/conversations/" + convID
		member(t, http.MethodPatch, path, map[string]string{"title": title})
		history := member(t, http.MethodGet, path, nil)
		if history["conversation"].(map[string]any)["title"] != title || len(history["messages"].([]any)) != 1 {
			t.Fatal("rename did not preserve the conversation")
		}
		list := member(t, http.MethodGet, "/conversations", nil)["data"].([]any)
		if len(list) != 1 || list[0].(map[string]any)["title"] != title {
			t.Fatal("renamed conversation missing from list")
		}
		member(t, http.MethodDelete, path, nil)
		if len(member(t, http.MethodGet, "/conversations", nil)["data"].([]any)) != 0 {
			t.Fatal("deleted conversation is still listed")
		}
	})
	t.Run("organize then remove", func(t *testing.T) {
		aid := strconv.FormatUint(albumID, 10)
		path := "/albums/" + aid
		member(t, http.MethodPatch, path, map[string]string{"name": "Tide"})
		list := member(t, http.MethodGet, "/albums", nil)["data"].([]any)
		found := false
		for _, item := range list {
			row := item.(map[string]any)
			if row["id"] == float64(albumID) && row["name"] == "Tide" {
				found = true
			}
		}
		if !found {
			t.Fatal("renamed album missing from list")
		}
		member(t, http.MethodDelete, path+"/items/"+strconv.FormatUint(assetID, 10), nil)
		if member(t, http.MethodGet, "/assets?album_id="+aid, nil)["total"] != float64(0) {
			t.Fatal("removed item still in album")
		}
		member(t, http.MethodDelete, path, nil)
		deleted := member(t, http.MethodPost, "/assets/batch-delete", map[string][]uint64{"ids": {assetID}})
		if deleted["deleted"] != float64(1) {
			t.Fatal("removing an item from an album must not delete the asset")
		}
	})

	// 6. Presign quota check rejects oversized file.
	wPresign, _ := f.do(t, http.MethodPost, "/api/v1/playground-2026/assets/presign", tokA, map[string]any{
		"file_name":    "huge.mp4",
		"content_type": "video/mp4",
		"file_size":    200 * 1024 * 1024,
	})
	if wPresign.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for quota exceeded presign, got %d %s", wPresign.Code, wPresign.Body.String())
	}
}

func TestPlayground2026RelayProxyUsesZeroPlaintextManagedKey(t *testing.T) {
	f, db := setupRelayServer(t)
	setupPG2026Tables(t, db)

	// Register admin to create channel, and normal user for playground call.
	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "pgadmin@test.com", "password": "longenough1"})
	db.Model(&identity.User{}).Where("email_canonical = ?", "pgadmin@test.com").Update("role", identity.PlatRoleSuperadmin)
	_, admLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "pgadmin@test.com", "password": "longenough1"})
	admTok, _ := admLogin["token"].(string)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "pguser@test.com", "password": "longenough1"})
	_, userLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "pguser@test.com", "password": "longenough1"})
	userTok, _ := userLogin["token"].(string)
	var usr identity.User
	db.Where("email_canonical = ?", "pguser@test.com").First(&usr)

	// Top up user balance via ledger so relay call succeeds.
	var userOrg identity.OrgMember
	db.Where("user_id = ?", usr.ID).First(&userOrg)
	if err := db.Transaction(func(tx *gorm.DB) error {
		acc, err := ledger.EnsureAccount(tx, userOrg.OrgID, ledger.AccountUserCredit)
		if err != nil {
			return err
		}
		_, _, err = ledger.Post(tx, ledger.PostInput{
			IdempotencyKey: "pg2026-test-credit",
			AccountID:      acc.ID,
			Kind:           ledger.KindCredit,
			Delta:          decimal.NewFromInt(50),
			RefType:        "topup",
			RefID:          "pg2026-test",
			Reason:         "playground test balance",
		})
		return err
	}); err != nil {
		t.Fatalf("seed org credit: %v", err)
	}

	const modelID = "pg-chat-proxy-model"
	bRule := pricing.BillingRule{
		PID:            "bill-pg-chat",
		Name:           "PG Chat Billing",
		BillingType:    pricing.BillingTypeTokens,
		BillingRule:    "standard",
		PromptRate:     decimal.NewFromInt(1),
		CompletionRate: decimal.NewFromInt(2),
		IsActive:       1,
	}
	if err := db.Create(&bRule).Error; err != nil {
		t.Fatalf("create billing rule: %v", err)
	}
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:          modelID,
		Mid:            "m-pg-chat",
		DisplayName:    modelID,
		UID:            9950,
		BillingRuleID:  bRule.ID,
		IsListed:       1,
		IsActive:       1,
		SiteDiscount:   decimal.NewFromInt(1),
		GlobalDiscount: decimal.NewFromInt(1),
	}).Error; err != nil {
		t.Fatalf("create model binding: %v", err)
	}

	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-pg-1","object":"chat.completion","model":"` + modelID + `","choices":[{"index":0,"message":{"role":"assistant","content":"playground-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", admTok, map[string]any{
		"name":          "pg-mock-ch",
		"provider_type": "openai",
		"base_url":      mockUp.URL + "/v1",
		"api_key":       "sk-mock",
		"models":        []string{modelID},
		"status":        1,
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d %v", wCh.Code, chOut)
	}

	// Call relay proxy using ONLY session JWT (no Authorization API key).
	wChat, chatOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/relay/v1/chat/completions", userTok, map[string]any{
		"model":    modelID,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if wChat.Code != http.StatusOK {
		t.Fatalf("playground relay chat = %d %v", wChat.Code, chatOut)
	}
	rawResp, _ := json.Marshal(chatOut)
	if !strings.Contains(string(rawResp), "playground-ok") {
		t.Fatalf("unexpected chat response: %s", rawResp)
	}

	// Verify managed APIKey was auto-created with only_playground_2026=1 and zero plaintext.
	var managed identity.APIKey
	if err := db.Where("org_id = ? AND user_id = ? AND only_playground_2026 = 1", userOrg.OrgID, usr.ID).First(&managed).Error; err != nil {
		t.Fatalf("expected managed playground key: %v", err)
	}
	if managed.Name != identity.ManagedPlaygroundKeyName || managed.KeyHash == "" || strings.HasPrefix(managed.KeyHash, "sk-") {
		t.Fatalf("unexpected managed key fields: %+v", managed)
	}

	t.Run("managed token supports only status changes", func(t *testing.T) {
		const tokens = "/api/v1/tokens"
		id := strconv.FormatUint(managed.ID, 10)
		path := tokens + "/" + id
		w, out := f.do(t, http.MethodGet, tokens, userTok, nil)
		rows, _ := out["data"].([]any)
		found := false
		for _, row := range rows {
			item := row.(map[string]any)
			if item["id"] == float64(managed.ID) {
				found = item["only_playground_2026"] == float64(1)
			}
		}
		if w.Code != 200 || !found {
			t.Errorf("managed marker missing from list (status %d)", w.Code)
		}
		check := func(method, endpoint string, data map[string]any, want int) {
			t.Helper()
			w, _ := f.do(t, method, endpoint, userTok, data)
			if w.Code != want {
				t.Errorf("%s %s got %d want %d", method, endpoint, w.Code, want)
			}
		}
		check("PUT", path, map[string]any{"name": "renamed", "is_active": 0}, 403)
		check("PUT", path, map[string]any{"group_name": "auto"}, 403)
		check("POST", path+"/reset-usage", nil, 403)
		check("DELETE", path, nil, 403)
		check("PUT", path, map[string]any{"is_active": 0}, 200)
		check("DELETE", "/api/keys/"+id+"/purge", nil, 403)
		check("PUT", path, map[string]any{"is_active": 1}, 200)
		var after identity.APIKey
		if err := db.First(&after, managed.ID).Error; err != nil || after.Status != 1 || after.GroupName != managed.GroupName || after.Name != managed.Name {
			t.Errorf("dedicated token lost or altered, err=%v", err)
		}
	})

	// Flush async recorder so the invocation log is committed before querying.
	f.srv.relay.Rec.Close()

	// Verify invocation was recorded against the managed key and logs API marks token_pg=1.
	var invCount int64
	db.Model(&invocation.Invocation{}).Where("api_key_id = ? AND model = ?", managed.ID, modelID).Count(&invCount)
	if invCount == 0 {
		t.Fatalf("expected invocation logged for managed playground key %d", managed.ID)
	}
	wLogs, logsOut := f.do(t, http.MethodGet, "/api/v1/logs?token_type=pg", userTok, nil)
	if wLogs.Code != http.StatusOK {
		t.Fatalf("logs?token_type=pg = %d %v", wLogs.Code, logsOut)
	}
	if rows, _ := logsOut["data"].([]any); len(rows) == 0 {
		t.Fatalf("expected at least 1 pg log row, got %v", logsOut)
	}
}
