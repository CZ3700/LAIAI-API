package server

import (
	"encoding/csv"
	"strings"
	"testing"
	"time"
)

func TestV1ConsoleHistoryDeepPages(t *testing.T) {
	srv, db := setupRelayServer(t)
	token, uid, org := registerAdminWithOrg(t, srv, db, "history-pages@example.test", "HistoryPages")
	stamp := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := db.Exec(`WITH RECURSIVE nums(n) AS (
 SELECT 1 UNION ALL SELECT n + 1 FROM nums WHERE n < 5003
 ) INSERT INTO tasks(task_id,org_id,user_id,api_key_id,model,channel_id,provider,status,hold_id,submitted_at)
 SELECT 'job-' || n,?,?,0,'video-a',1,'local','succeeded',n,? FROM nums`, org, uid, stamp).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO logs(org_id,user_id,api_key_id,request_id,model,modality,channel_id,provider,status,status_code,created_at) VALUES
 (?,?,0,'inv-first','text-a','chat',1,'local','succeeded',200,?),
 (?,?,0,'job-2','video-a','video',1,'local','succeeded',200,?),
 (?,?,0,'inv-last','text-b','chat',1,'local','succeeded',200,?)`, org, uid, stamp.Add(time.Minute), org, uid, stamp, org, uid, stamp.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}

	for _, q := range []struct {
		url  string
		keys []string
	}{
		{"?page=51&per_page=100", []string{"task:4", "task:3", "task:2", "task:1", "inv:3"}},
		{"?page=1&per_page=2", []string{"inv:1", "task:5003"}},
		{"?page=5003&per_page=1&action_type=video", []string{"task:1"}},
		{"?page=9223372036854775807&per_page=100", nil},
	} {
		w, resp := srv.do(t, "GET", "/api/v1/task_logs"+q.url, token, nil)
		data, ok := resp["data"].([]any)
		if w.Code != 200 || !ok || len(data) != len(q.keys) {
			t.Errorf("query=%s status=%d rows=%d total=%v", q.url, w.Code, len(data), resp["total"])
			continue
		}
		for i, v := range data {
			if key := v.(map[string]any)["row_key"]; key != q.keys[i] {
				t.Errorf("query=%s i=%d got %v want %s", q.url, i, key, q.keys[i])
			}
		}
	}
}

func TestV1ConsoleHistoryExports(t *testing.T) {
	srv, db := setupRelayServer(t)
	token, uid, org := registerAdminWithOrg(t, srv, db, "history-export@example.test", "HistoryExport")
	stamp := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := db.Exec(`INSERT INTO logs(org_id,user_id,api_key_id,request_id,model,modality,channel_id,provider,status,status_code,created_at) VALUES
 (?,?,0,'most-recent','=model','chat',1,'local','succeeded',200,?),
 (?,?,0,'earlier','normal','chat',1,'local','succeeded',200,?)`, org, uid, stamp, org, uid, stamp.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"/api/v1/logs/export", "/api/v1/task_logs/export"} {
		w, _ := srv.do(t, "GET", url, token, nil)
		rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
		if err != nil || w.Code != 200 || len(rows) != 3 || rows[1][1] != "most-recent" || rows[1][2] != "'=model" {
			t.Errorf("%s status=%d rows=%v err=%v", url, w.Code, rows, err)
		}
	}
	// Simulate one unavailable read source in this test's in-memory database.
	if err := db.Exec("ALTER TABLE logs RENAME TO offline_logs").Error; err != nil {
		t.Fatal(err)
	}
	w, _ := srv.do(t, "GET", "/api/v1/task_logs/export", token, nil)
	if w.Code != 500 || strings.Contains(w.Header().Get("Content-Type"), "csv") {
		t.Errorf("unexpected partial export status=%d", w.Code)
	}
}

func TestV1ConsoleHistoryArchiveScope(t *testing.T) {
	srv, db := setupRelayServer(t)
	token, uid, org := registerAdminWithOrg(t, srv, db, "history-archive@example.test", "HistoryArchive")
	stamp := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := db.Exec(`INSERT INTO logs_archive(org_id,user_id,request_id,model,status,status_code,created_at,archived_at)
 VALUES (?,?,'inv-archived','archived-model','succeeded',200,?,?)`, org, uid, stamp, stamp).Error; err != nil {
		t.Fatal(err)
	}
	w, resp := srv.do(t, "GET", "/api/v1/task_logs?scope=archive", token, nil)
	if w.Code != 200 || resp["total"] != float64(1) || !strings.Contains(w.Body.String(), "inv-archived") {
		t.Errorf("archive status=%d total=%v", w.Code, resp["total"])
	}
}

func TestV1ConsoleHistoryPostgres(t *testing.T) {
	r := newMediaRig(t, "http://127.0.0.1:1", 10)
	when := time.Now().UTC().Add(-time.Hour)
	mediaSQL(t, r.db, `INSERT INTO tasks(task_id,org_id,model,status,submitted_at)
 SELECT 'history-' || n,?,'video-test','succeeded',?::timestamptz + make_interval(secs => n)
 FROM generate_series(1,5001) n`, r.org, when.Add(-2*time.Hour))
	mediaSQL(t, r.db, `INSERT INTO logs(org_id,request_id,model,modality,status,status_code,created_at) VALUES
 (?, 'latest-invocation', 'text-test','chat','success',200,?),
 (?, 'history-10','video-test','video','success',200,?)`, r.org, when, r.org, when)
	w, resp := r.app.do(t, "GET", "/api/v1/task_logs?scope=self&page=51&per_page=100", r.token, nil)
	data, ok := resp["data"].([]any)
	if w.Code != 200 || !ok || resp["total"] != float64(5002) || len(data) != 2 ||
		data[0].(map[string]any)["task_id"] != "history-2" || data[1].(map[string]any)["task_id"] != "history-1" {
		t.Fatalf("deep page status=%d total=%v rows=%d", w.Code, resp["total"], len(data))
	}
	w, _ = r.app.do(t, "GET", "/api/v1/task_logs/export?scope=self", r.token, nil)
	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil || w.Code != 200 || len(rows) != 5001 || rows[1][1] != "latest-invocation" || rows[5000][1] != "history-3" {
		t.Errorf("export status=%d rows=%d err=%v", w.Code, len(rows), err)
	}
}
