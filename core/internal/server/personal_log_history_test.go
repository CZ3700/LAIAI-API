package server

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestPersonalLogHistory(t *testing.T) {
	app, db := setupRelayServer(t)
	checkPersonalLogHistory(t, app, db)
}

func TestPGPersonalLogHistory(t *testing.T) {
	app, db, _ := routeAdminPG(t)
	checkPersonalLogHistory(t, app, db)
}

func checkPersonalLogHistory(t *testing.T, app *gin999, db *gorm.DB) {
	admin, _, other := registerAdminWithOrg(t, app, db, "history-admin@example.test", "history admin")
	login := map[string]string{"email": "history-user@example.test", "password": "test-history-account"}
	if w, _ := app.do(t, http.MethodPost, "/api/auth/register", "", login); w.Code != 201 {
		t.Fatalf("register status %d", w.Code)
	}
	w, session := app.do(t, http.MethodPost, "/api/auth/login", "", login)
	token, ok := session["token"].(string)
	org, numeric := session["org_id"].(float64)
	if w.Code != 200 || !ok || token == "" || !numeric || org <= 0 || uint64(org) == other {
		t.Fatal("missing distinct owner")
	}
	stamp := time.Now().UTC().Truncate(time.Second)
	insert := func(table string, id int, owner uint64, request, status string, at time.Time) {
		t.Helper()
		mediaSQL(t, db, "INSERT INTO "+table+` (id,org_id,api_key_id,request_id,model,modality,status,status_code,prompt_tokens,completion_tokens,cost_usd,created_at,request_content,upstream_req_content)
 VALUES (?,?,0,?,'test-model','chat',?,200,12,3,0.125,?,'synthetic-body','synthetic-upstream')`, id, owner, request, status, at)
	}
	insert("logs", 8501, uint64(org), "own-recent", "success", stamp)
	insert("logs_archive", 8502, uint64(org), "own-tie", "success", stamp)
	insert("logs_archive", 8503, uint64(org), "own-old", "failed", stamp.Add(-48*time.Hour))
	insert("logs", 8504, other, "foreign-recent", "success", stamp)
	insert("logs_archive", 8505, other, "foreign-old", "success", stamp)
	all := []string{"own-tie", "own-recent", "own-old"}
	list := func(t *testing.T, who, query, source string, count int, ids []string) map[string]any {
		t.Helper()
		r, out := doWithTimezone(t, app, http.MethodGet, "/api/v1/logs?"+query, who, "UTC")
		if r.Code != 200 || out["total"] != float64(count) || out["data_source"] != source {
			t.Fatalf("list status=%d count=%v source=%v, want %d %s", r.Code, out["total"], out["data_source"], count, source)
		}
		if out["page"] != float64(1) || count == 0 {
			for _, key := range []string{"success_count", "fail_count", "total_prompt_tokens", "total_completion_tokens", "total_cost"} {
				if out[key] != float64(0) {
					t.Errorf("unexpected %s for empty or later page", key)
				}
			}
		}
		rows, ok := out["data"].([]any)
		if !ok || len(rows) != len(ids) {
			t.Fatalf("list rows=%d want %d", len(rows), len(ids))
		}
		for i, item := range rows {
			row, ok := item.(map[string]any)
			if !ok || row["log_id"] != ids[i] || row["request_id"] != ids[i] {
				t.Fatalf("request mismatch at %d", i)
			}
			if who == token || strings.Contains(strings.ToLower(query), "self") {
				for _, name := range []string{"request_content", "response_content", "upstream_req_content", "billing_detail", "org_id", "provider", "channel_name", "upstream_request_id"} {
					if _, found := row[name]; found {
						t.Fatalf("unexpected field %s", name)
					}
				}
			}
		}
		return out
	}
	for _, scope := range []string{"", "scope=self"} {
		t.Run("list-"+scope, func(t *testing.T) {
			out := list(t, token, scope, "combined", 3, all)
			for k, want := range map[string]float64{"total_prompt_tokens": 36, "total_completion_tokens": 9, "total_cost": 0.375, "success_count": 2, "fail_count": 1} {
				if out[k] != want {
					t.Errorf("%s got %v want %v", k, out[k], want)
				}
			}
		})
	}
	t.Run("page", func(t *testing.T) {
		for i, id := range all {
			list(t, token, fmt.Sprintf("scope=self&page=%d&per_page=1", i+1), "combined", 3, []string{id})
		}
		list(t, token, "scope=self&page=4&per_page=1", "combined", 3, nil)
	})
	t.Run("filters", func(t *testing.T) {
		list(t, token, "scope=self&log_id=own-old", "combined", 1, all[2:])
		list(t, token, "scope=self&start_date="+stamp.Format("2006-01-02"), "combined", 2, all[:2])
		list(t, token, fmt.Sprintf("scope=self&org_id=%d&log_id=foreign", other), "combined", 0, nil)
	})
	t.Run("detail", func(t *testing.T) {
		for id, request := range map[int]string{8501: "own-recent", 8502: "own-tie", 8503: "own-old", 8504: "", 8505: ""} {
			want := http.StatusOK
			if request == "" {
				want = http.StatusNotFound
			}
			r, d := doWithTimezone(t, app, http.MethodGet, fmt.Sprintf("/api/v1/logs/%d/detail", id), token, "UTC")
			mismatch := d["id"] != float64(id) || d["is_archived"] != (id != 8501) || d["request_id"] != request
			if r.Code != want || (want == 200 && mismatch) || strings.Contains(r.Body.String(), "synthetic-upstream") {
				t.Errorf("detail %d status=%d, want %d and correct scope", id, r.Code, want)
			}
		}
	})
	t.Run("export", func(t *testing.T) {
		r, _ := doWithTimezone(t, app, http.MethodGet, "/api/v1/logs/export?scope=self", token, "UTC")
		rows, err := csv.NewReader(r.Body).ReadAll()
		if r.Code != 200 || err != nil || len(rows) != 4 || len(rows[0]) != 8 || rows[0][1] != "log_id" {
			t.Fatalf("CSV status=%d rows=%d error=%v", r.Code, len(rows), err)
		}
		// The CSV must contain the same newest records as the list, even
		// when a backfilled archive entry has a larger ID.
		for i, want := range all {
			if rows[i+1][1] != want || rows[i+1][7] != "0.125" {
				t.Errorf("CSV unexpected row %d", i+1)
			}
		}
	})
	t.Run("separate", func(t *testing.T) {
		list(t, token, "scope=hot", "hot", 1, []string{"own-recent"})
		list(t, admin, "", "hot", 2, []string{"foreign-recent", "own-recent"})
		list(t, admin, "scope=archive", "archive", 3, []string{"foreign-old", "own-tie", "own-old"})
	})
	t.Run("staff-self", func(t *testing.T) {
		for _, scope := range []string{"scope=self", "scope=%20SELF%20"} {
			list(t, admin, scope, "combined", 2, []string{"foreign-old", "foreign-recent"})
		}
	})
}
