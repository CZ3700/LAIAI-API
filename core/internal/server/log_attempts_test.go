package server

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

func traceLogFixture(t *testing.T, r *mediaRig, attempts int, status string) invocation.Invocation {
	t.Helper()
	row := invocation.Invocation{RequestID: idgen.NewLogID(), OrgID: r.org, Model: "public-model", Attempts: attempts, Status: status, CreatedAt: time.Now().UTC()}
	if err := r.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func traceEventFixture(inv invocation.Invocation, attempt, seq int) invocation.Attempt {
	return invocation.Attempt{RequestID: inv.RequestID, OrgID: inv.OrgID, Attempt: attempt, EventSeq: seq, RouteRevision: 78, AdapterVersion: "mapping-1.2.3", Protocol: "responses", Operation: "responses", FirstByteUs: 12, DispatchUs: 7, ReleasedUs: 40, Terminal: "completed", Delivery: "delivered", Effect: "accepted", Committed: true, StatusCode: 200}
}

func traceItems(t *testing.T, out map[string]any, n int) []any {
	t.Helper()
	items, ok := out["attempts"].([]any)
	if !ok || len(items) != n {
		t.Fatalf("page size %d, want %d", len(items), n)
	}
	return items
}

func TestE08AttemptProjection(t *testing.T) {
	rig := newMediaRig(t, "http://127.0.0.1:1", 10)
	inv := traceLogFixture(t, rig, 2, "success")
	first := traceEventFixture(inv, 1, 1)
	first.Terminal, first.Effect, first.Delivery, first.Committed, first.StatusCode = "failed", "not_sent", "none", false, 0
	first.ErrorFamily, first.RetryReason = "connect", "connect"
	second := traceEventFixture(inv, 2, 1)
	if err := rig.db.Create(&[]invocation.Attempt{first, second}).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/logs/%d/attempts", inv.ID)
	admin := fmt.Sprintf("/api/admin/logs/%d/attempts", inv.ID)
	other, _ := seedUserSession(t, rig.app, "trace-other@example.com")
	for _, archived := range []bool{false, true} {
		if archived {
			now := time.Now().UTC()
			mediaSQL(t, rig.db, "UPDATE logs SET created_at=? WHERE id=?", now.AddDate(0, 0, -90), inv.ID)
			if n, err := invocation.ArchiveOldInvocations(t.Context(), rig.db, time.UTC, now, 30, 10); err != nil || n != 1 {
				t.Fatalf("archive=%d err=%v", n, err)
			}
		}
		w, out := rig.other.do(t, "GET", path+"?detail=true&scope=admin", rig.token, nil)
		if w.Code != 200 || out["request_id"] != inv.RequestID || out["model"] != inv.Model || out["complete"] != true || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Errorf("summary status=%d model=%v complete=%v", w.Code, out["model"], out["complete"])
		}
		items := traceItems(t, out, 2)
		for _, i := range items {
			item := i.(map[string]any)
			for name := range item {
				switch name {
				case "attempt", "event_seq", "terminal", "delivery", "retryable", "reason":
				default:
					t.Errorf("unexpected user field %q", name)
				}
			}
			if item["retryable"] != false || item["reason"] == nil {
				t.Errorf("invalid retry summary for completed chain")
			}
		}
		if items[0].(map[string]any)["terminal"] != "failed" || items[1].(map[string]any)["delivery"] != "delivered" {
			t.Error("summary lost event order")
		}
		w, _ = rig.other.do(t, "GET", path+"?org_id=1", other, nil)
		if w.Code != 404 || strings.Contains(w.Body.String(), inv.RequestID) {
			t.Errorf("tenant isolation status=%d", w.Code)
		}
		w, _ = rig.other.do(t, "GET", admin, rig.token, nil)
		if w.Code != 403 {
			t.Errorf("ordinary user got admin status %d", w.Code)
		}
		w, out = rig.other.doAdmin(t, "GET", admin, nil)
		if w.Code != 200 {
			t.Errorf("admin status=%d", w.Code)
			continue
		}
		detail := traceItems(t, out, 2)[0].(map[string]any)
		if detail["route_revision"] != float64(78) || detail["adapter_version"] != "mapping-1.2.3" || detail["retry_reason"] != "connect" || detail["dispatch_us"] != float64(7) || detail["org_id"] != nil {
			t.Fatal("authorized detail missed route, retry or dispatch")
		}
	}
	var reads int64
	if err := rig.db.Table("audit_logs").Where("action=? AND target=?", "invocation_attempts_read", fmt.Sprint(inv.ID)).Count(&reads).Error; err != nil || reads != 2 {
		t.Fatalf("admin read audits=%d err=%v", reads, err)
	}
}

func TestE06AttemptPages(t *testing.T) {
	rig := newMediaRig(t, "http://127.0.0.1:1", 10)
	inv := traceLogFixture(t, rig, 129, "success")
	events := make([]invocation.Attempt, 0, 130)
	for i := 1; i <= 129; i++ {
		row := traceEventFixture(inv, i, 1)
		if i == 128 {
			row.Terminal = "pending"
		}
		events = append(events, row)
	}
	events = append(events, traceEventFixture(inv, 128, 2))
	if err := rig.db.Create(&events).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/logs/%d/attempts", inv.ID)
	w, first := rig.other.do(t, "GET", path, rig.token, nil)
	cursor, _ := first["next_cursor"].(string)
	if w.Code != 200 || first["recorded"] != float64(130) || first["expected"] != float64(130) || first["complete"] != true || first["has_more"] != true || cursor == "" {
		t.Fatalf("first status=%d recorded=%v expected=%v complete=%v cursor=%q", w.Code, first["recorded"], first["expected"], first["complete"], cursor)
	}
	traceItems(t, first, 128)
	w, last := rig.other.do(t, "GET", path+"?cursor="+url.QueryEscape(cursor), rig.token, nil)
	if w.Code != 200 || last["has_more"] != false || last["next_cursor"] != nil || last["complete"] != true || last["recorded"] != float64(130) {
		t.Fatalf("final page status=%d next=%v", w.Code, last["next_cursor"])
	}
	items := traceItems(t, last, 2)
	start, end := items[0].(map[string]any), items[1].(map[string]any)
	if start["attempt"] != float64(128) || start["event_seq"] != float64(2) || end["attempt"] != float64(129) {
		t.Fatal("cursor lost an event within an attempt")
	}
	for _, bad := range []string{"", "0.1", "2.0", "1", "2.1.1", "-2.2", "2.1&cursor=3.1", "2147483648.1"} {
		w, _ = rig.other.do(t, "GET", path+"?cursor="+bad, rig.token, nil)
		if w.Code != 400 {
			t.Errorf("invalid cursor %q status=%d", bad, w.Code)
		}
	}
}

func TestE06AttemptCompleteness(t *testing.T) {
	rig := newMediaRig(t, "http://127.0.0.1:1", 10)
	for _, tc := range []struct {
		name, status, terminal, effect string
		attempts, attempt, seq         int
		complete, retryable            bool
	}{
		{"gap", "upstream_error", "failed", "not_sent", 2, 2, 1, false, false},
		{"missing_event", "success", "completed", "accepted", 1, 1, 2, false, false},
		{"pending", "pending", "pending", "accepted", 1, 1, 1, false, false},
		{"late_usage", "success", "pending_usage", "accepted", 1, 1, 1, false, false},
		{"unknown", "upstream_error", "unknown", "unknown", 1, 1, 1, false, false},
		{"ambiguous", "upstream_error", "failed", "unknown", 1, 1, 1, true, false},
		{"not_sent", "upstream_error", "failed", "not_sent", 1, 1, 1, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := traceLogFixture(t, rig, tc.attempts, tc.status)
			row := traceEventFixture(inv, tc.attempt, tc.seq)
			row.Terminal, row.Effect, row.Committed, row.Delivery = tc.terminal, tc.effect, false, "none"
			if err := rig.db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/v1/logs/%d/attempts", inv.ID)
			w, out := rig.other.do(t, "GET", path, rig.token, nil)
			if w.Code != 200 || out["complete"] != tc.complete {
				t.Errorf("summary status=%d complete=%v", w.Code, out["complete"])
			}
			item := traceItems(t, out, 1)[0].(map[string]any)
			if item["retryable"] != tc.retryable {
				t.Errorf("retry suggestion=%v", item["retryable"])
			}
		})
	}
}

func TestE06AttemptTaskStages(t *testing.T) {
	rig := newMediaRig(t, "http://127.0.0.1:1", 10)
	inv := traceLogFixture(t, rig, 2, "success")
	draft := traceEventFixture(inv, 1, 1)
	draft.Protocol, draft.Operation, draft.Terminal, draft.Delivery = "media", "task_create", "draft_ready", "none"
	final := traceEventFixture(inv, 2, 1)
	final.Protocol, final.Operation, final.Delivery = "media", "task_enhance", "available"
	if err := rig.db.Create(&[]invocation.Attempt{draft, final}).Error; err != nil {
		t.Fatal(err)
	}
	userPath := fmt.Sprintf("/api/v1/logs/%d/attempts", inv.ID)
	adminPath := fmt.Sprintf("/api/admin/logs/%d/attempts", inv.ID)
	w, out := rig.other.do(t, "GET", userPath, rig.token, nil)
	items := traceItems(t, out, 2)
	if w.Code != 200 || out["complete"] != true || items[0].(map[string]any)["terminal"] != "pending" || items[1].(map[string]any)["delivery"] != "available" {
		t.Fatalf("status=%d complete=%v first=%v final=%v", w.Code, out["complete"], items[0].(map[string]any)["terminal"], items[1].(map[string]any)["delivery"])
	}
	other, _ := seedUserSession(t, rig.app, "attempt-support@example.com")
	for _, tc := range []struct {
		role   string
		status int
	}{{"support", 403}, {"admin", 200}, {"user", 403}} {
		mediaSQL(t, rig.db, "UPDATE users SET role=? WHERE email=?", tc.role, "attempt-support@example.com")
		w, _ := rig.other.do(t, "GET", adminPath, other, nil)
		if w.Code != tc.status {
			t.Errorf("admin path for %s: %d", tc.role, w.Code)
		}
		w, _ = rig.other.do(t, "GET", userPath, other, nil)
		if w.Code != 404 {
			t.Errorf("organization path for %s: %d", tc.role, w.Code)
		}
	}
}
