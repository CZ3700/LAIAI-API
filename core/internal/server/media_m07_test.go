package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ark"
)

// A single PG schema, two independent processes, and local-only media and
// Ark APIs. No vendor credential or external source participates in this test.
type mediaAssetRig struct {
	*mediaRig
	backing                                             *httptest.Server
	groups, assets, creates, deletes                    atomic.Int64
	failDeletion, failSecond, dropResponse, failedQuery atomic.Bool
	consumeUnknown, decline, dropGroup                  atomic.Bool
	version                                             atomic.Int64
	seen                                                sync.Map
	refs                                                sync.Map
}

func setupAssetRig(t *testing.T) *mediaAssetRig {
	t.Helper()
	r := &mediaAssetRig{}
	r.backing = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			if strings.HasSuffix(req.URL.Path, ".png") {
				// Equal length, same URL, and no stable ETag.
				fmt.Fprintf(w, "content:%s/%d", req.URL.Path, r.version.Load())
				return
			}
			id := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
			fmt.Fprintf(w, `{"id":%q,"status":"succeeded","content":{"video_url":"https://example.invalid/out"}}`, id)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch req.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			n := r.groups.Add(1)
			if r.dropGroup.Swap(false) {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
				return
			}
			fmt.Fprintf(w, `{"Result":{"Id":"group-%d"}}`, n)
		case "CreateAsset":
			n := r.assets.Add(1)
			url, _ := body["URL"].(string)
			if count, _ := r.seen.LoadOrStore(url, &atomic.Int64{}); count != nil {
				count.(*atomic.Int64).Add(1)
			}
			if strings.Contains(url, "/second.png") && r.failSecond.Swap(false) {
				w.WriteHeader(400)
				io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"invalid"}}}`)
				return
			}
			if strings.Contains(url, "/lost.png") && r.dropResponse.Swap(false) {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
				return
			}
			fmt.Fprintf(w, `{"Result":{"Id":"asset-%d"}}`, n)
		case "GetAsset":
			if r.failedQuery.Swap(false) {
				w.WriteHeader(503)
				return
			}
			fmt.Fprintf(w, `{"Result":{"Id":%q,"Status":"Active"}}`, body["Id"])
		case "DeleteAsset":
			r.deletes.Add(1)
			if r.failDeletion.Load() {
				w.WriteHeader(500)
				return
			}
			io.WriteString(w, `{"Result":{}}`)
		default:
			n := r.creates.Add(1)
			b, _ := json.Marshal(body["content"])
			if !strings.Contains(string(b), "asset://") || strings.Contains(string(b), "private") {
				t.Error("unconverted input sent to generation")
			}
			r.refs.Store(n, string(b))
			if r.decline.Load() || r.consumeUnknown.Load() {
				if r.decline.Load() {
					w.Header().Set("X-Task-Accepted", "false")
				}
				w.WriteHeader(503)
				return
			}
			fmt.Fprintf(w, `{"id":"job-%d"}`, n)
		}
	}))
	t.Cleanup(r.backing.Close)
	r.mediaRig = newMediaRig(t, r.backing.URL, 500)
	setConfig := func(k, v string) {
		mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`, "plugin_cfg:asset_manager:"+k, v)
	}
	setConfig("volc_access_key", "synthetic-ak")
	enc, err := testKeyring(t).Encrypt("test-only")
	if err != nil {
		t.Fatal(err)
	}
	setConfig("volc_secret_key", enc)
	setConfig("volc_endpoint", r.backing.URL)
	rule, _ := createTestForwardRule(t, r.app, "Asset conversion fixture", "volcengine", "视频", map[string]any{
		"target_type": "volcengine", "auth_type": "bearer", "asset_convert": true, "asset_convert_ns": "asset_manager",
		"path_rewrite": map[string]any{"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
	})
	mediaSQL(t, r.db, "UPDATE channels SET default_forward_rule_id=? WHERE name='ark'", rule)
	mediaSQL(t, r.db, "UPDATE channel_models SET forward_rule_id=? WHERE model='seedance-test'", rule)
	r.app, r.other = mediaServer(t, r.db, "all"), mediaServer(t, r.peer, "all")
	for _, app := range []*gin999{r.app, r.other} {
		app.srv.SetArkTestHooks(r.backing.Client(), r.backing.URL, time.Millisecond)
	}
	return r
}
func (r *mediaAssetRig) assetBody(files ...string) string {
	items := []map[string]any{{"type": "text", "text": "media reference"}}
	for _, f := range files {
		items = append(items, map[string]any{"type": "image_url", "image_url": map[string]any{"url": r.backing.URL + "/" + f + ".png?ticket=private"}})
	}
	b, _ := json.Marshal(map[string]any{"model": "seedance-test", "content": items})
	return string(b)
}
func (r *mediaAssetRig) submit(t *testing.T, key string, files ...string) string {
	t.Helper()
	w, obj := mediaReq(r.app, "POST", "/v1/video/generations", key, r.assetBody(files...), nil)
	if w.Code != 202 {
		t.Fatalf("submit=%d %s", w.Code, w.Body.String())
	}
	return obj["id"].(string)
}
func (r *mediaAssetRig) count(t *testing.T, query string, want int, args ...any) {
	t.Helper()
	var n int
	if err := r.db.Raw(query, args...).Scan(&n).Error; err != nil || n != want {
		t.Fatalf("%s=%d, want %d, err=%v", query, n, want, err)
	}
}

func TestM07AssetLifecycle(t *testing.T) {
	for _, mode := range []string{"disallow", "wildcard", "allow", "ambiguous"} {
		t.Run("raw fallback "+mode, func(t *testing.T) {
			r := setupAssetRig(t)
			r.decline.Store(mode != "ambiguous")
			r.consumeUnknown.Store(mode == "ambiguous")
			var calls atomic.Int32
			raw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(req.Body)
				if err != nil || !strings.Contains(string(body), "ticket=private") || strings.Contains(string(body), "asset://") {
					t.Error("raw route lost authorized input")
				}
				io.WriteString(w, `{"id":"raw-client"}`)
			}))
			t.Cleanup(raw.Close)
			w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
				"name": "raw", "provider": "volcengine", "base_url": raw.URL, "api_key": "synthetic-test", "models": []string{"seedance-test"},
			})
			if w.Code != 201 {
				t.Fatalf("create raw route=%d", w.Code)
			}
			var id uint64
			if err := r.db.Raw("SELECT id FROM channels WHERE name='raw'").Scan(&id).Error; err != nil || id == 0 {
				t.Fatalf("raw route %d: %v", id, err)
			}
			grant := map[string]any{"channel_id": id}
			if mode != "wildcard" {
				grant["channel_config_id"] = 0
			}
			if mode != "disallow" {
				r.policy["raw_media_inputs"] = []map[string]any{grant}
				r.configure(t)
			}
			r.mediaRig.forceOrder(t, "ark", "raw")
			w, o := mediaReq(r.app, "POST", "/v1/video/generations", r.key, r.assetBody("first"), nil)
			if r.creates.Load() != 1 || r.assets.Load() != 1 {
				t.Fatalf("first route %d sends, uploads %d", r.creates.Load(), r.assets.Load())
			}
			switch mode {
			case "allow":
				if w.Code != 202 || calls.Load() != 1 {
					t.Fatalf("authorized raw fallback %d calls=%d", w.Code, calls.Load())
				}
			case "ambiguous":
				if w.Code != 202 || o["phase"] != "confirming" || calls.Load() != 0 {
					t.Fatalf("unknown acceptance %d calls=%d", w.Code, calls.Load())
				}
			default:
				if w.Code < 400 || calls.Load() != 0 {
					t.Fatalf("unauthorized raw fallback %d calls=%d", w.Code, calls.Load())
				}
			}
		})
	}

	t.Run("concurrency tenant account and digest", func(t *testing.T) {
		r := setupAssetRig(t)
		var wg sync.WaitGroup
		start := make(chan struct{})
		body := r.assetBody("same")
		for i := range 20 {
			wg.Go(func() {
				<-start
				app := []*gin999{r.app, r.other}[i%2]
				w, _ := mediaReq(app, "POST", "/v1/video/generations", r.key, body, nil)
				if w.Code != 202 {
					t.Errorf("submit %d = %d %s", i, w.Code, w.Body.String())
				}
			})
		}
		close(start)
		wg.Wait()
		if r.creates.Load() != 20 || r.groups.Load() != 1 || r.assets.Load() != 1 {
			t.Fatalf("generations=%d groups=%d uploads=%d", r.creates.Load(), r.groups.Load(), r.assets.Load())
		}
		r.count(t, "SELECT count(*) FROM task_asset_refs WHERE released_at IS NULL", 20)
		r.count(t, "SELECT count(*) FROM asset_claims WHERE kind='asset' AND state='ready'", 1)
		r.count(t, "SELECT count(*) FROM plugin_assets WHERE file_url LIKE '%private%'", 0)
		r.count(t, "SELECT count(*) FROM tasks WHERE billing_detail LIKE '%private%'", 0)
		r.version.Store(1)
		r.submit(t, r.key, "same")
		if r.assets.Load() != 2 {
			t.Fatal("same URL, modified equal-length source reused")
		}
		other, id := seedUserWithCredit(t, r.app, "media-other@example.com", "100")
		r.policy["org_ids"] = []uint64{r.org, uint64(id)}
		r.configure(t)
		r.submit(t, other, "same")
		if r.assets.Load() != 3 || r.groups.Load() != 2 {
			t.Fatalf("tenant isolation uploads=%d groups=%d", r.assets.Load(), r.groups.Load())
		}
		mediaSQL(t, r.db, "UPDATE ext_settings SET value='rotated-account' WHERE name='plugin_cfg:asset_manager:volc_access_key'")
		r.submit(t, r.key, "same")
		if r.assets.Load() != 4 || r.groups.Load() != 3 {
			t.Fatal("account rotation reused old group or asset")
		}
		t.Logf("concurrent requests=20, first account groups=1 uploads=1, tenants=2, accounts=2, versions=2, total uploads=%d", r.assets.Load())
	})
	t.Run("partial batch and transient query", func(t *testing.T) {
		r := setupAssetRig(t)
		r.failSecond.Store(true)
		body := r.assetBody("first", "second")
		w, _ := mediaReq(r.app, "POST", "/v1/video/generations", r.key, body, nil)
		if w.Code < 400 || r.creates.Load() != 0 {
			t.Fatal("partial batch accepted")
		}
		r.count(t, "SELECT count(*) FROM task_asset_refs WHERE released_at IS NULL", 0)
		r.submit(t, r.key, "first", "second")
		first, _ := r.seen.Load(r.backing.URL + "/first.png?ticket=private")
		if first == nil || first.(*atomic.Int64).Load() != 1 || r.assets.Load() != 3 {
			t.Errorf("completed item uploaded again; uploads=%d", r.assets.Load())
		}
		r.failedQuery.Store(true)
		w, _ = mediaReq(r.other, "POST", "/v1/video/generations", r.key, r.assetBody("transient"), nil)
		if w.Code >= 400 {
			r.submit(t, r.key, "transient")
		}
		if r.assets.Load() != 4 {
			t.Error("known asset ID recreated after GetAsset error")
		}
	})
	t.Run("unknown create never redispatched", func(t *testing.T) {
		r := setupAssetRig(t)
		r.dropResponse.Store(true)
		for _, app := range []*gin999{r.app, r.other} {
			w, _ := mediaReq(app, "POST", "/v1/video/generations", r.key, r.assetBody("lost"), nil)
			if w.Code < 400 || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("lost receipt response=%d", w.Code)
			}
		}
		if r.assets.Load() != 1 || r.creates.Load() != 0 {
			t.Fatalf("unknown create replayed uploads=%d", r.assets.Load())
		}
		r.count(t, "SELECT count(*) FROM asset_claims WHERE state='confirming'", 1)
	})
	t.Run("cleanup lease retry and release", func(t *testing.T) {
		r := setupAssetRig(t)
		id := r.submit(t, r.key, "same")
		age := func() {
			mediaSQL(t, r.db, `UPDATE asset_claims SET last_used_at=clock_timestamp()-interval '10 days',expires_at=clock_timestamp()-interval '1 day',next_due=clock_timestamp() WHERE kind='asset'`)
		}
		age()
		if n, err := r.app.srv.CleanupExpiredArkAssets(t.Context()); err != nil || n != 0 || r.deletes.Load() != 0 {
			t.Fatalf("active deletion n=%d err=%v", n, err)
		}
		r.other.srv.taskService.PollOnce(t.Context())
		r.count(t, "SELECT count(*) FROM task_asset_refs WHERE task_id=? AND released_at IS NOT NULL", 1, id)
		age()
		r.failDeletion.Store(true)
		n, _ := r.app.srv.CleanupExpiredArkAssets(t.Context())
		if n != 0 || r.deletes.Load() != 1 {
			t.Fatalf("failed deletion n=%d deletes=%d", n, r.deletes.Load())
		}
		r.count(t, "SELECT count(*) FROM asset_claims WHERE kind='asset' AND state='delete_pending'", 1)
		r.count(t, "SELECT count(*) FROM plugin_assets WHERE asset_id='asset-1'", 1)
		r.failDeletion.Store(false)
		age()
		n, err := r.other.srv.CleanupExpiredArkAssets(t.Context())
		if err != nil || n != 1 || r.deletes.Load() != 2 {
			t.Fatalf("delete recovery n=%d deletes=%d err=%v", n, r.deletes.Load(), err)
		}
		r.count(t, "SELECT count(*) FROM plugin_assets WHERE asset_id='asset-1'", 0)
		r.submit(t, r.key, "same")
		if r.assets.Load() != 2 {
			t.Fatal("deleted asset reused")
		}
	})
	t.Run("direct removal cannot invalidate a running reference", func(t *testing.T) {
		r := setupAssetRig(t)
		r.submit(t, r.key, "same")
		w, _ := mediaReq(r.app, "POST", "/api?Action=DeleteAsset", r.key, `{"Id":"asset-1"}`, nil)
		if w.Code != 409 || r.deletes.Load() != 0 {
			t.Fatalf("manual removal status=%d deletes=%d", w.Code, r.deletes.Load())
		}
		r.count(t, "SELECT count(*) FROM task_asset_refs WHERE released_at IS NULL", 1)
		r.count(t, "SELECT count(*) FROM plugin_assets WHERE asset_id='asset-1'", 1)
		mediaSQL(t, r.db, "DELETE FROM plugin_assets WHERE asset_id='asset-1'")
		w, _ = mediaReq(r.app, "POST", mediaPath, r.key, r.assetBody("same"), nil)
		if w.Code < 400 || r.creates.Load() != 1 {
			t.Fatalf("missing ownership mapping reused %d creates=%d", w.Code, r.creates.Load())
		}
	})
	t.Run("external deletion pause and contested state", func(t *testing.T) {
		r := setupAssetRig(t)
		r.submit(t, r.key, "external")
		r.other.srv.taskService.PollOnce(t.Context())
		mediaSQL(t, r.db, `UPDATE asset_claims SET can_delete=false,last_used_at=clock_timestamp()-interval '10 days',expires_at=clock_timestamp()-interval '1 day',next_due=clock_timestamp() WHERE kind='asset'`)
		r.policy["pause_asset_cleanup"] = true
		r.configure(t)
		if n, err := r.app.srv.CleanupExpiredArkAssets(t.Context()); err != nil || n != 0 {
			t.Fatalf("pause n=%d %v", n, err)
		}
		delete(r.policy, "pause_asset_cleanup")
		r.configure(t)
		mediaSQL(t, r.db, `UPDATE asset_claims SET state='deleting',lease_until=clock_timestamp()+interval '1 minute' WHERE kind='asset'`)
		if w, _ := mediaReq(r.app, "POST", mediaPath, r.key, r.assetBody("external"), nil); w.Code < 400 || r.creates.Load() != 1 {
			t.Fatal("deleting claim reused")
		}
		mediaSQL(t, r.db, `UPDATE asset_claims SET lease_until=clock_timestamp()-interval '1 minute' WHERE kind='asset'`)
		if n, err := r.app.srv.CleanupExpiredArkAssets(t.Context()); err != nil || n != 1 || r.deletes.Load() != 0 {
			t.Fatalf("external local release n=%d deletes=%d err=%v", n, r.deletes.Load(), err)
		}
		r.count(t, "SELECT count(*) FROM plugin_assets WHERE asset_id='asset-1'", 0)
	})
	t.Run("unverified native references blocked on every route", func(t *testing.T) {
		var sent atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { sent.Add(1); io.WriteString(w, `{"id":"bad"}`) }))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 5)
		for _, body := range []string{`{"model":"seedance-test","images":["asset://unowned"]}`, `{"model":"seedance-test","content":[{"type":"image_url","image_url":{"url":"asset://unowned"}}]}`} {
			w, _ := mediaReq(r.app, "POST", mediaPath, r.key, body, nil)
			if w.Code < 400 || sent.Load() != 0 {
				t.Errorf("unscoped asset sent status=%d upstream=%d", w.Code, sent.Load())
			}
		}
	})
	t.Run("historical ownership cannot be claimed", func(t *testing.T) {
		r := setupAssetRig(t)
		for _, kind := range []string{"group", "asset"} {
			if ark.EnsureOwnedOrClaimAssetOrGroup(r.db, kind, "unknown-external", r.org, 1, ark.PluginAssetManager) == nil {
				t.Errorf("unowned %s adopted", kind)
			}
		}
	})
}
