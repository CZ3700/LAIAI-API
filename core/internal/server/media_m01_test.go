package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

const mediaPath = "/v1/videos"
const mediaArkPath = "/api/v3/contents/generations/tasks"
const mediaBody = `{"model":"seedance-test","content":[{"type":"text","text":"a sunset"}]}`

type mediaRig struct {
	db, peer   *gorm.DB
	app, other *gin999
	org        uint64
	key, token string
	policy     map[string]any
}

func mediaSQL(t *testing.T, db *gorm.DB, stmt string, args ...any) {
	t.Helper()
	if err := db.Exec(stmt, args...).Error; err != nil {
		t.Fatal(err)
	}
}

func mediaServer(t *testing.T, db *gorm.DB, role string) *gin999 {
	t.Helper()
	return vendorServer(t, db, role, nil)
}

func vendorServer(t *testing.T, db *gorm.DB, role string, vendors VendorIngress) *gin999 {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	kr := testKeyring(t)
	svc := task.NewService(db, kr, log)
	svc.Client.Timeout = 15 * time.Second
	t.Cleanup(svc.Client.CloseIdleConnections)
	rec := invocation.NewRecorder(db, log)
	t.Cleanup(rec.Close)
	engine, srv := NewWithServer(db, Options{
		VendorIngress: vendors,
		Role:          role, AuthSecret: testSecret, AdminToken: []byte(testAdminToken),
		Keyring: kr, AuthRateBurst: 100000, Mailer: &captureMailer{},
		Recorder: rec, TaskService: svc, Log: log,
	})
	return &gin999{engine: engine, srv: srv}
}

func newMediaRig(t *testing.T, upstream string, rpm int) *mediaRig {
	t.Helper()
	return newMediaRigBeforeServe(t, upstream, rpm, nil)
}

func newMediaRigBeforeServe(t *testing.T, upstream string, rpm int, before func(*gorm.DB)) *mediaRig {
	t.Helper()
	dsn := createIsolatedPGSchema(t)
	db, peer := openPGTestPool(t, dsn), openPGTestPool(t, dsn)
	dir := os.DirFS(filepath.Join("..", "..", "..", "migrations"))
	checkedMigrationVersions(t, dir)
	if _, err := migrate.Up(db, dir); err != nil {
		t.Fatal(err)
	}
	if ran, err := migrate.Up(peer, dir); err != nil || len(ran) != 0 {
		t.Fatalf("peer migrate=%v %v", ran, err)
	}
	type backend struct {
		Schema string
		Pid    int
	}
	var a, b backend
	for _, pair := range []struct {
		db     *gorm.DB
		target *backend
	}{{db, &a}, {peer, &b}} {
		// Use the same pool sizing as the standalone worker (cmd/core/main.go).
		pool, err := pair.db.DB()
		if err != nil {
			t.Fatal(err)
		}
		pool.SetMaxOpenConns(32)
		pool.SetMaxIdleConns(16)
		if err := pair.db.Raw("SELECT current_schema() AS schema, pg_backend_pid() AS pid").Scan(pair.target).Error; err != nil {
			t.Fatal(err)
		}
	}
	if a.Schema == "" || a.Schema != b.Schema || a.Pid == b.Pid {
		t.Fatalf("not independent connections: %+v %+v", a, b)
	}
	mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	if before != nil {
		before(db)
	}
	app := mediaServer(t, db, "all")
	setupTaskEnv(t, app, db, upstream)
	mediaSQL(t, db, "UPDATE channels SET max_concurrent_tasks=128")
	token, id := seedUserSession(t, app, "media@example.com")
	grantCredit(t, app, id, "5000", "media-test")
	key := issueControlledKey(t, app, token, nil)
	if _, err := identity.VerifyKey(peer, key, time.Now()); err != nil {
		t.Fatalf("row not visible in peer: %v", err)
	}
	rig := &mediaRig{db: db, peer: peer, app: app, other: mediaServer(t, peer, "all"), org: uint64(id), key: key, token: token,
		policy: map[string]any{"org_ids": []uint64{uint64(id)}, "models": map[string]any{"seedance-test": map[string]any{"create_rpm": rpm}}}}
	rig.configure(t)
	return rig
}

func (r *mediaRig) configure(t *testing.T) {
	t.Helper()
	value, err := json.Marshal(r.policy)
	if err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES ('media.workflow',?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`, string(value))
}

func mediaReq(app *gin999, method, path, key, body string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	app.engine.ServeHTTP(w, req)
	var obj map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &obj)
	return w, obj
}

// The durable counter is a fixed PostgreSQL minute, not a sliding 60 s
// interval. Start the two-allow/one-deny assertion away from its reset.
func mediaAdmissionMinute(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	for range 2 {
		var ms int64
		if err := db.WithContext(t.Context()).Raw("SELECT floor(extract(epoch FROM clock_timestamp())*1000)::bigint").Scan(&ms).Error; err != nil {
			t.Fatal(err)
		}
		left := 60000 - ms%60000
		if left >= 5000 {
			return ms / 60000
		}
		select {
		case <-time.After(time.Duration(left+50) * time.Millisecond):
		case <-t.Context().Done():
			t.Fatal("cancelled before the admission window")
		}
	}
	t.Fatal("unable to start within a fresh admission window")
	return 0
}

func TestM01Admission(t *testing.T) {
	for _, path := range []string{mediaPath, mediaArkPath, "/ent/v2/text2video", "/text-to-video/seedance-test", "/api/v1/services/aigc/video-generation/video-synthesis", "/api/v1/tools/enhance-video"} {
		t.Run(path, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 2)
			other, org := seedUserWithCredit(t, r.app, "other@example.com", "10")
			r.policy["org_ids"] = []uint64{r.org, uint64(org)}
			r.configure(t)
			minute := mediaAdmissionMinute(t, r.db)
			const bucket = "model:seedance-test"
			// An exhausted earlier minute must not block the current one.
			mediaSQL(t, r.db, "INSERT INTO task_create_windows(bucket,minute,used) VALUES(?,?,2)", bucket, minute-1)
			for i, test := range []struct {
				app *gin999
				key string
			}{{r.app, r.key}, {r.other, other}, {r.other, r.key}} {
				w, _ := mediaReq(test.app, "POST", path, test.key, mediaBody, nil)
				if i < 2 && (w.Code < 200 || w.Code >= 300) {
					t.Fatalf("request %d: %d %s", i+1, w.Code, w.Body.String())
				}
				if i == 2 && (w.Code != 429 || w.Header().Get("Retry-After") == "") {
					t.Fatalf("request 3: %d, want 429 with Retry-After in minute %d", w.Code, minute)
				}
			}
			if n := ark.submits.Load(); n != 2 {
				t.Fatalf("submitted %d, want 2", n)
			}
			var counters []struct{ Minute, Used int64 }
			if err := r.peer.Raw("SELECT minute,used FROM task_create_windows WHERE bucket=? ORDER BY minute", bucket).Scan(&counters).Error; err != nil {
				t.Fatal(err)
			}
			if len(counters) != 2 || counters[0].Minute != minute-1 || counters[1].Minute != minute || counters[0].Used != 2 || counters[1].Used != 2 {
				t.Fatalf("unexpected per-minute creation counters: %v", counters)
			}
		})
	}
	t.Run("scope", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 20)
		id := submitVideoTask(t, r.app, r.key)
		sameOrg := issueControlledKey(t, r.app, r.token, nil)
		otherOrg, _ := seedUserWithCredit(t, r.app, "other@example.com", "10")
		for _, key := range []string{sameOrg, otherOrg} {
			for _, op := range []struct{ method, path string }{{"GET", mediaPath + "/" + id}, {"GET", mediaArkPath + "/" + id}, {"GET", mediaPath + "/" + id + "/content"}, {"DELETE", mediaPath + "/" + id}} {
				w, _ := mediaReq(r.app, op.method, op.path, key, "", nil)
				if w.Code != 404 {
					t.Errorf("%s %s returned %d want 404", op.method, op.path, w.Code)
				}
			}
		}
		k, err := identity.VerifyKey(r.db, sameOrg, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		r.policy["shared_readers"] = map[string][]uint64{fmt.Sprint(r.org): {k.ID}}
		r.configure(t)
		if w, _ := mediaReq(r.app, "GET", mediaPath+"/"+id, sameOrg, "", nil); w.Code != 200 {
			t.Errorf("explicit share %d", w.Code)
		}
		mediaSQL(t, r.db, `INSERT INTO tasks(task_id,org_id,api_key_id,model,provider) SELECT 'other-family',org_id,api_key_id,model,'vidu' FROM tasks WHERE task_id=?`, id)
		w, obj := mediaReq(r.app, "GET", mediaArkPath+"?page_size=1", r.key, "", nil)
		if w.Code != 200 || obj["total"] != float64(1) || strings.Contains(w.Body.String(), "other-family") {
			t.Errorf("family: %d %s", w.Code, w.Body.String())
		}
		mediaSQL(t, r.db, "UPDATE api_keys SET status=0 WHERE key_hash=?", identity.KeyHash(r.key))
		w, _ = mediaReq(r.app, "POST", mediaPath, r.key, mediaBody, nil)
		if w.Code != 401 || ark.submits.Load() != 1 {
			t.Errorf("revoked key: %d submits=%d", w.Code, ark.submits.Load())
		}
	})
	t.Run("legacy duplicate cannot transfer another key's task", func(t *testing.T) {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			io.WriteString(w, `{"id":"remote-unchanged"}`)
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		delete(r.policy, "org_ids")
		r.configure(t)
		id := submitVideoTask(t, r.app, r.key)
		second := issueControlledKey(t, r.app, r.token, nil)
		other, _ := seedUserWithCredit(t, r.app, "unrelated@example.com", "500")
		for _, key := range []string{second, other} {
			w, _ := mediaReq(r.other, "POST", mediaPath, key, mediaBody, nil)
			if w.Code != 409 || strings.Contains(w.Body.String(), id) {
				t.Errorf("unauthorized alias status=%d id_shared=%v", w.Code, strings.Contains(w.Body.String(), id))
			}
		}
		if w, _ := mediaReq(r.app, "GET", mediaPath+"/"+id, r.key, "", nil); w.Code != 200 {
			t.Fatalf("original task unavailable %d", w.Code)
		}
	})
	t.Run("shared dependency preview", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 20)
		id := submitVideoTask(t, r.app, r.key)
		_ = issueControlledKey(t, r.app, r.token, nil)
		mediaSQL(t, r.db, `INSERT INTO tasks(task_id,org_id,api_key_id,model,provider) SELECT 'legacy-unknown',org_id,0,model,'vidu' FROM tasks WHERE task_id=?`, id)
		path := "/api/admin/task-access-impact?org_id=" + fmt.Sprint(r.org)
		if w, _ := mediaReq(r.app, "GET", path, r.key, "", nil); w.Code == 200 {
			t.Fatal("ordinary key read administrative preview")
		}
		w, obj := r.app.doAdmin(t, "GET", path, nil)
		if w.Code != 200 || obj["unattributed_tasks"] != float64(1) || obj["potentially_shared_tasks"] != float64(1) || strings.Contains(w.Body.String(), id) {
			t.Fatalf("preview %d %s", w.Code, w.Body.String())
		}
		var audits int64
		if err := r.db.Model(&AuditLog{}).Where("action=? AND target=?", "task_access_impact", fmt.Sprint(r.org)).Count(&audits).Error; err != nil || audits != 1 {
			t.Fatalf("preview audit=%d %v", audits, err)
		}
	})
	t.Run("unavailable read scope", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 10)
		id := submitVideoTask(t, r.app, r.key)
		mediaSQL(t, r.db, `UPDATE ext_settings SET value='bad-policy' WHERE name='media.workflow'`)
		for _, op := range []struct{ method, path string }{
			{"GET", mediaPath + "/" + id}, {"GET", mediaArkPath + "/" + id}, {"GET", "/ent/v2/tasks/" + id + "/creations"},
			{"GET", "/v2/query/video_generation/" + id}, {"GET", "/api/v1/tasks/" + id}, {"GET", mediaPath + "/" + id + "/content"},
			{"HEAD", "/v1/tasks/" + id + "/artifacts/1/content"}, {"DELETE", mediaPath + "/" + id}, {"DELETE", mediaArkPath + "/" + id},
		} {
			w, _ := mediaReq(r.app, op.method, op.path, r.key, "", nil)
			if w.Code != 503 || w.Header().Get("Retry-After") == "" {
				t.Errorf("indeterminate %s %s=%d", op.method, op.path, w.Code)
			}
		}
		if run := readRun(t, r.db, id); run.Phase != "bound" {
			t.Fatalf("changed task %+v", run)
		}
	})
	t.Run("unavailable entitlement", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 20)
		mediaSQL(t, r.db, "ALTER TABLE organizations RENAME COLUMN feature_video TO offline_video")
		w, _ := mediaReq(r.app, "POST", mediaPath, r.key, mediaBody, nil)
		if w.Code != 503 || w.Header().Get("Retry-After") == "" || ark.submits.Load() != 0 {
			t.Fatalf("entitlement failure %d submits=%d", w.Code, ark.submits.Load())
		}
	})
}
