package task

import (
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestManagedTaskContinuation(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer up.Close()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	kr, err := crypto.NewKeyring("test:"+base64.StdEncoding.EncodeToString(make([]byte, 32)), "test")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../../../migrations/*_adapter_drivers_pg.sql")
	if err != nil || len(files) != 1 {
		t.Fatal("missing credential migration")
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	// SQLite exercises the shared tables. TestPGExtensionLifecycle checks the trigger.
	tables, _, _ := strings.Cut(string(raw), "-- PostgreSQL route outbox")
	for _, sql := range []string{
		"CREATE TABLE channels(id INTEGER PRIMARY KEY,provider TEXT,base_url TEXT,credential_enc TEXT,owner_org_id INTEGER DEFAULT 0,status INTEGER DEFAULT 1)",
		"CREATE TABLE channel_credentials(id INTEGER PRIMARY KEY,channel_id INTEGER,status INTEGER,credential_enc TEXT)",
		tables,
	} {
		if err = db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	mgr := relay.NewCredentialManager(db, kr)
	s := NewService(db, kr, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer s.Client.CloseIdleConnections()
	t.Run("placeholder", func(t *testing.T) {
		enc, e := kr.Encrypt("placeholder-key")
		if e != nil {
			t.Fatal(e)
		}
		if e = db.Exec("INSERT INTO channels(id,provider,base_url,credential_enc) VALUES(90,?,?,?)", "volcengine", up.URL, enc).Error; e != nil {
			t.Fatal(e)
		}
		ch := new(relay.Channel)
		if e = db.First(ch, 90).Error; e != nil {
			t.Fatal(e)
		}
		job := &Task{ChannelID: 90, OrgID: 1, Provider: "volcengine", Model: "m", UpstreamTaskID: "job-1"}
		if _, _, _, e = s.taskCredential(t.Context(), job, ch); e == nil {
			t.Error("task accepted placeholder")
		}
		if _, ok := s.resolveChannelCredential(t.Context(), ch, 1, 0, "m"); ok {
			t.Error("cascade accepted placeholder")
		}
		before := calls.Load()
		_ = s.sendUpstreamCancel(t.Context(), job, "/v1/jobs/${task_id}", "")
		if calls.Load() != before {
			t.Error("cancel sent despite unavailable credentials")
		}
	})
	for i, provider := range []string{"volcengine", "midjourney"} {
		id := uint64(i + 1)
		enc, err := kr.Encrypt("synthetic")
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Exec("INSERT INTO channels(id,provider,base_url,credential_enc) VALUES(?,?,?,?)", id, provider, up.URL, enc).Error; err != nil {
			t.Fatal(err)
		}
		target := relay.CredentialTarget{ChannelID: id}
		if err = mgr.Enroll(t.Context(), target, "api_key", "test", "fixture", 0); err != nil {
			t.Fatal(err)
		}
		if err = mgr.ChangeState(t.Context(), target, 1, "paused"); err != nil {
			t.Fatal(err)
		}
		ch := &relay.Channel{}
		if err = db.First(ch, id).Error; err != nil {
			t.Fatal(err)
		}
		if _, _, ok := relay.CredentialForContinuation(t.Context(), db, ch, 1, 0, "m"); ok {
			t.Fatal("normal continuation unexpectedly allowed")
		}
		task := &Task{ChannelID: id, OrgID: 1, Provider: provider, Model: "m", UpstreamTaskID: "job-1"}
		before := calls.Load()
		dispatch := func() {
			if i == 0 {
				_ = s.sendUpstreamCancel(t.Context(), task, "/v1/jobs/${task_id}", "")
			} else {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("GET", "/fetch", nil)
				s.mjProxyFetch(c, task)
			}
		}
		dispatch()
		if _, ok := s.resolveChannelCredential(t.Context(), ch, 1, 0, "m"); ok {
			t.Error("cascade obtained paused credential")
		}
		if calls.Load() != before {
			t.Errorf("%s used paused managed credential for continuation", provider)
		}
		if err := mgr.ChangeState(t.Context(), target, 2, "active"); err != nil {
			t.Fatal(err)
		}
		dispatch()
		state, err := mgr.State(t.Context(), target)
		if err != nil || state.State != "paused" || calls.Load() != before+1 {
			t.Errorf("missing authenticated %s rejection", provider)
		}
		dispatch()
		if calls.Load() != before+1 {
			t.Errorf("repeated rejected %s dispatch", provider)
		}
	}
}
