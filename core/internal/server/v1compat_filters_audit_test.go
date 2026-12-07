package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"gorm.io/gorm"
)

func doWithTimezone(t *testing.T, srv *gin999, method, path, token, tz string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if tz != "" {
		req.Header.Set("X-Timezone", tz)
	}
	w := httptest.NewRecorder()
	srv.engine.ServeHTTP(w, req)
	out := map[string]any{}
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &out)
	}
	return w, out
}

func registerAdminWithOrg(t *testing.T, srv *gin999, db *gorm.DB, email, displayName string) (string, uint64, uint64) {
	t.Helper()
	srv.do(t, "POST", "/api/auth/register", "", map[string]string{
		"email":        email,
		"password":     "longenough1",
		"display_name": displayName,
	})
	if err := db.Exec("UPDATE users SET role = 'superadmin' WHERE email_canonical = ?", email).Error; err != nil {
		t.Fatalf("promote admin: %v", err)
	}
	_, login := srv.do(t, "POST", "/api/auth/login", "", map[string]string{
		"email":    email,
		"password": "longenough1",
	})
	token := login["token"].(string)
	orgID := uint64(login["org_id"].(float64))
	var userID uint64
	if err := db.Raw("SELECT id FROM users WHERE email_canonical = ?", email).Scan(&userID).Error; err != nil || userID == 0 {
		t.Fatalf("query user id for %s: %v (got %d)", email, err, userID)
	}
	return token, userID, orgID
}

func TestParseV1TimeBound(t *testing.T) {
	t.Parallel()
	shanghai, ok := parseRequestTimezone("Asia/Shanghai")
	if !ok {
		t.Fatal("expected Asia/Shanghai location")
	}

	cases := []struct {
		name  string
		raw   string
		isEnd bool
		loc   *time.Location
		want  time.Time
		ok    bool
	}{
		{
			name:  "datetime start in Asia/Shanghai",
			raw:   "2026-12-07 00:00:00",
			isEnd: false,
			loc:   shanghai,
			want:  time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC),
			ok:    true,
		},
		{
			name:  "datetime midnight end stays exclusive half-open",
			raw:   "2026-12-08 00:00:00",
			isEnd: true,
			loc:   shanghai,
			want:  time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC),
			ok:    true,
		},
		{
			name:  "datetime non-midnight end advances one second",
			raw:   "2026-12-07 14:30:25",
			isEnd: true,
			loc:   shanghai,
			want:  time.Date(2026, 12, 7, 6, 30, 26, 0, time.UTC),
			ok:    true,
		},
		{
			name:  "date-only end advances one full day",
			raw:   "2026-12-07",
			isEnd: true,
			loc:   shanghai,
			want:  time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC),
			ok:    true,
		},
		{
			name:  "rfc3339 end advances one second on non-midnight",
			raw:   "2026-12-07T06:30:25Z",
			isEnd: true,
			loc:   time.UTC,
			want:  time.Date(2026, 12, 7, 6, 30, 26, 0, time.UTC),
			ok:    true,
		},
		{
			name:  "empty returns false",
			raw:   "   ",
			isEnd: false,
			loc:   shanghai,
			ok:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, gotOK := parseV1TimeBound(tc.raw, tc.isEnd, tc.loc)
			if gotOK != tc.ok {
				t.Fatalf("parseV1TimeBound(%q) ok=%v, want %v", tc.raw, gotOK, tc.ok)
			}
			if tc.ok && !got.Equal(tc.want) {
				t.Fatalf("parseV1TimeBound(%q) = %s, want %s", tc.raw, got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
		})
	}
}

func TestV1LogsFiltersAndRPM(t *testing.T) {
	srv, db := setupRelayServer(t)
	dbExec := func(sql string, args ...any) {
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}

	adminTok, adminUID, adminOrg := registerAdminWithOrg(t, srv, db, "admin-logs@example.com", "AdminOne")

	srv.do(t, "POST", "/api/auth/register", "", map[string]string{
		"email":        "alice@example.com",
		"password":     "longenough1",
		"display_name": "AliceDev",
	})
	_, aliceLogin := srv.do(t, "POST", "/api/auth/login", "", map[string]string{
		"email":    "alice@example.com",
		"password": "longenough1",
	})
	aliceOrg := uint64(aliceLogin["org_id"].(float64))
	var aliceUID uint64
	db.Raw("SELECT id FROM users WHERE email_canonical = 'alice@example.com'").Scan(&aliceUID)

	dbExec(`INSERT INTO api_keys (org_id, user_id, name, prefix, kid, key_hash, status, group_name, high_availability)
		VALUES (?, ?, 'vip-ha-key', 'sk-laiai-vip1', '002999', 'hash-vip', 1, 'vip', 1)`, adminOrg, adminUID)
	dbExec(`INSERT INTO api_keys (org_id, user_id, name, prefix, kid, key_hash, status, group_name, high_availability)
		VALUES (?, ?, 'std-key', 'sk-laiai-std1', '001111', 'hash-std', 1, 'default', 0)`, aliceOrg, aliceUID)

	var vipKeyID, stdKeyID uint64
	db.Raw("SELECT id FROM api_keys WHERE kid = '002999'").Scan(&vipKeyID)
	db.Raw("SELECT id FROM api_keys WHERE kid = '001111'").Scan(&stdKeyID)

	shanghai, _ := parseRequestTimezone("Asia/Shanghai")
	nowUTC := time.Now().UTC()
	recentTS := nowUTC.Add(-20 * time.Second).Format("2006-01-02 15:04:05")
	twoDaysAgoTS := nowUTC.AddDate(0, 0, -2).Format("2006-01-02 15:04:05")

	// 6 recent logs across different groups, modalities, statuses, and keys + 1 old archived log
	dbExec(`INSERT INTO invocations (org_id, user_id, api_key_id, request_id, model, modality, channel_id, provider, status, status_code, prompt_tokens, completion_tokens, cost_usd, group_name, created_at)
		VALUES
		(?, ?, ?, 'req-vip-1', 'gpt-4o', 'chat', 1, 'openai', 'success', 200, 100, 50, 0.01, 'vip', ?),
		(?, ?, ?, 'req-vip-2', 'doubao-video', 'video', 1, 'doubao', 'success', 200, 10, 20, 0.02, 'vip', ?),
		(?, ?, ?, 'req-def-1', 'claude-sonnet', 'chat', 1, 'anthropic', 'upstream_error', 429, 20, 0, 0, 'default', ?),
		(?, ?, ?, 'req-def-2', 'tts-1', 'audio_speech', 1, 'openai', 'processing', 0, 10, 0, 0, 'default', ?),
		(?, ?, ?, 'req-vip-3', 'gpt-4o-mini', 'chat', 1, 'openai', 'success', 200, 30, 10, 0.005, 'vip', ?),
		(?, ?, ?, 'req-vip-4', 'gpt-4o', 'image', 1, 'openai', 'success', 200, 40, 10, 0.005, 'vip', ?)`,
		adminOrg, adminUID, vipKeyID, recentTS,
		adminOrg, adminUID, vipKeyID, recentTS,
		aliceOrg, aliceUID, stdKeyID, recentTS,
		aliceOrg, aliceUID, stdKeyID, recentTS,
		adminOrg, adminUID, vipKeyID, recentTS,
		adminOrg, adminUID, vipKeyID, recentTS,
	)
	dbExec(`INSERT INTO invocations_archive (id, org_id, user_id, api_key_id, request_id, model, modality, channel_id, provider, status, status_code, prompt_tokens, completion_tokens, cost_usd, group_name, created_at)
		VALUES (9001, ?, ?, ?, 'req-old-vip', 'gpt-4o', 'chat', 1, 'openai', 'success', 200, 50, 25, 0.01, 'vip', ?)`,
		adminOrg, adminUID, vipKeyID, twoDaysAgoTS)

	// 15-minute datetime range in Asia/Shanghai should exclude 2-day-old archive row and yield rpm = 6 / 15 = 0.4
	winStartLocal := nowUTC.Add(-15*time.Minute).In(shanghai).Format("2006-01-02 15:04:05")
	winEndLocal := nowUTC.In(shanghai).Format("2006-01-02 15:04:05")
	baseQuery := fmt.Sprintf("/api/v1/logs?page=1&per_page=20&start_date=%s&end_date=%s",
		url.QueryEscape(winStartLocal), url.QueryEscape(winEndLocal))

	w, out := doWithTimezone(t, srv, "GET", baseQuery, adminTok, "Asia/Shanghai")
	if w.Code != http.StatusOK {
		t.Fatalf("logs 15m status = %d: %v", w.Code, out)
	}
	if got := int(out["total"].(float64)); got != 6 {
		t.Fatalf("logs 15m total = %d, want 6", got)
	}
	if got := out["rpm"].(float64); got < 0.35 || got > 0.45 {
		t.Fatalf("logs 15m rpm = %v, want ~0.40", got)
	}
	if got := int(out["live_rpm"].(float64)); got != 6 {
		t.Fatalf("logs 15m live_rpm = %d, want 6", got)
	}

	cases := []struct {
		name      string
		extra     string
		wantTotal int
	}{
		{name: "user_group vip within 15m", extra: "&user_group=vip", wantTotal: 4},
		{name: "user_group default within 15m", extra: "&user_group=default", wantTotal: 2},
		{name: "user_id by email", extra: "&user_id=alice@example.com", wantTotal: 2},
		{name: "user_id by numeric UID", extra: fmt.Sprintf("&user_id=%d", aliceUID), wantTotal: 2},
		{name: "token_type ha", extra: "&token_type=ha", wantTotal: 4},
		{name: "token_type normal", extra: "&token_type=normal", wantTotal: 2},
		{name: "status processing", extra: "&status=processing", wantTotal: 1},
		{name: "status fail", extra: "&status=fail", wantTotal: 1},
		{name: "status_code 429", extra: "&status_code=429", wantTotal: 1},
		{name: "action_type 视觉", extra: "&action_type=" + url.QueryEscape("视觉"), wantTotal: 2},
		{name: "action_type 其它", extra: "&action_type=" + url.QueryEscape("其它"), wantTotal: 1},
		{name: "search_keyword by KID", extra: "&search_keyword=001111", wantTotal: 2},
		{name: "search_keyword by request_id", extra: "&search_keyword=req-vip-2", wantTotal: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, resp := doWithTimezone(t, srv, "GET", baseQuery+tc.extra, adminTok, "Asia/Shanghai")
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d: %v", w.Code, resp)
			}
			if got := int(resp["total"].(float64)); got != tc.wantTotal {
				t.Fatalf("query %q total = %d, want %d", tc.extra, got, tc.wantTotal)
			}
		})
	}

	// Archive inclusion check without 15m time restriction
	w, allVIP := doWithTimezone(t, srv, "GET", "/api/v1/logs?page=1&per_page=20&user_group=vip", adminTok, "Asia/Shanghai")
	if w.Code != http.StatusOK {
		t.Fatalf("all vip status = %d", w.Code)
	}
	if got := int(allVIP["total"].(float64)); got != 5 {
		t.Fatalf("all vip total (hot + archive) = %d, want 5", got)
	}
}

func TestV1TaskLogsFilters(t *testing.T) {
	srv, db := setupRelayServer(t)
	dbExec := func(sql string, args ...any) {
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}

	adminTok, adminUID, adminOrg := registerAdminWithOrg(t, srv, db, "admin-tasks@example.com", "AdminTask")
	nowUTC := time.Now().UTC()
	shanghai, _ := parseRequestTimezone("Asia/Shanghai")
	todayTS := nowUTC.Add(-5 * time.Minute).Format("2006-01-02 15:04:05")
	oldTS := nowUTC.AddDate(0, 0, -3).Format("2006-01-02 15:04:05")

	dbExec(`INSERT INTO tasks (task_id, org_id, user_id, api_key_id, model, modality, channel_id, provider, status, hold_id, group_name, submitted_at)
		VALUES
		('t-vid-ok', ?, ?, 0, 'seedance-pro', 'video', 1, 'doubao', 'succeeded', 1, 'vip', ?),
		('t-vid-fail', ?, ?, 0, 'seedance-pro', 'video', 1, 'doubao', 'failed', 2, 'default', ?),
		('t-aud-run', ?, ?, 0, 'suno-v4', 'audio', 1, 'suno', 'running', 3, 'vip', ?),
		('t-old-vid', ?, ?, 0, 'seedance-pro', 'video', 1, 'doubao', 'succeeded', 4, 'vip', ?)`,
		adminOrg, adminUID, todayTS,
		adminOrg, adminUID, todayTS,
		adminOrg, adminUID, todayTS,
		adminOrg, adminUID, oldTS,
	)

	startStr := nowUTC.Add(-15 * time.Minute).In(shanghai).Format("2006-01-02 15:04:05")
	endStr := nowUTC.In(shanghai).Format("2006-01-02 15:04:05")
	base := fmt.Sprintf("/api/v1/task_logs?start_date=%s&end_date=%s", url.QueryEscape(startStr), url.QueryEscape(endStr))

	cases := []struct {
		name      string
		extra     string
		wantTotal int
	}{
		{name: "time window excludes old task", extra: "", wantTotal: 3},
		{name: "user_group vip", extra: "&user_group=vip", wantTotal: 2},
		{name: "user_group default", extra: "&user_group=default", wantTotal: 1},
		{name: "status fail maps to failed", extra: "&status=fail", wantTotal: 1},
		{name: "status processing maps to queued/running", extra: "&status=processing", wantTotal: 1},
		{name: "user_id by email", extra: "&user_id=admin-tasks@example.com", wantTotal: 3},
		{name: "action_type 视觉", extra: "&action_type=" + url.QueryEscape("视觉"), wantTotal: 2},
		{name: "action_type 其它 excludes chat/image/video", extra: "&action_type=" + url.QueryEscape("其它"), wantTotal: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, resp := doWithTimezone(t, srv, "GET", base+tc.extra, adminTok, "Asia/Shanghai")
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d: %v", w.Code, resp)
			}
			if got := int(resp["total"].(float64)); got != tc.wantTotal {
				t.Fatalf("query %q total = %d, want %d", tc.extra, got, tc.wantTotal)
			}
		})
	}
}

func TestV1FinanceAdminAndArkFilters(t *testing.T) {
	srv, db := setupRelayServer(t)
	dbExec := func(sql string, args ...any) {
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}

	adminTok, adminUID, adminOrg := registerAdminWithOrg(t, srv, db, "admin-fin@example.com", "AdminFin")

	// Register invited user referred by adminOrg
	var affCode string
	db.Raw("SELECT aff_code FROM organizations WHERE id = ?", adminOrg).Scan(&affCode)
	srv.do(t, "POST", "/api/auth/register", "", map[string]string{
		"email":        "bob@example.com",
		"password":     "longenough1",
		"display_name": "BobBuyer",
		"inviter_code": affCode,
	})
	_, bobLogin := srv.do(t, "POST", "/api/auth/login", "", map[string]string{
		"email":    "bob@example.com",
		"password": "longenough1",
	})
	bobOrg := uint64(bobLogin["org_id"].(float64))

	shanghai, _ := parseRequestTimezone("Asia/Shanghai")
	nowUTC := time.Now().UTC()
	recentTS := nowUTC.Add(-5 * time.Minute).Format("2006-01-02 15:04:05")
	oldTS := nowUTC.AddDate(0, 0, -5).Format("2006-01-02 15:04:05")

	// Orders: stripe paid now, epay closed now, alipay old
	dbExec(`INSERT INTO topup_orders (order_no, org_id, provider, amount_usd, pay_amount, pay_currency, status, trade_no, created_at, paid_at)
		VALUES
		('ORD-NOW-1', ?, 'stripe', 50, 50, 'USD', 1, 'TR-1', ?, ?),
		('ORD-NOW-2', ?, 'epay', 20, 140, 'CNY', 2, 'TR-2', ?, 0),
		('ORD-OLD-3', ?, 'alipay', 100, 700, 'CNY', 1, 'TR-3', ?, ?)`,
		bobOrg, nowUTC.Add(-3*time.Minute).Unix(), nowUTC.Add(-2*time.Minute).Unix(),
		adminOrg, nowUTC.Add(-3*time.Minute).Unix(),
		bobOrg, nowUTC.AddDate(0, 0, -5).Unix(), nowUTC.AddDate(0, 0, -5).Unix(),
	)

	startTime := url.QueryEscape(nowUTC.Add(-10 * time.Minute).In(shanghai).Format("2006-01-02 15:04:05"))
	endTime := url.QueryEscape(nowUTC.In(shanghai).Format("2006-01-02 15:04:05"))

	// OrderDetails sends user_id query param + payment_method filter + datetime range
	orderPath := fmt.Sprintf("/api/v1/finance/orders?user_id=bob&payment_method=stripe&start_time=%s&end_time=%s", startTime, endTime)
	w, ordOut := doWithTimezone(t, srv, "GET", orderPath, adminTok, "Asia/Shanghai")
	if w.Code != http.StatusOK {
		t.Fatalf("orders status = %d: %v", w.Code, ordOut)
	}
	if got := int(ordOut["total"].(float64)); got != 1 {
		t.Fatalf("orders total = %d, want 1", got)
	}
	pmRaw := ordOut["payment_methods"].([]any)
	if len(pmRaw) < 3 {
		t.Fatalf("payment_methods should stay global while filtered, got %v", pmRaw)
	}

	// Recharges: test referrer filter and datetime range
	var bobAccID uint64
	db.Raw("SELECT id FROM ledger_accounts WHERE org_id = ? AND type = 'user_credit' LIMIT 1", bobOrg).Scan(&bobAccID)
	if bobAccID == 0 {
		dbExec("INSERT INTO ledger_accounts (org_id, type, shard, posted_balance, held_amount) VALUES (?, 'user_credit', 0, 50, 0)", bobOrg)
		db.Raw("SELECT id FROM ledger_accounts WHERE org_id = ? AND type = 'user_credit' LIMIT 1", bobOrg).Scan(&bobAccID)
	}
	dbExec(`INSERT INTO ledger_journal (idempotency_key, account_id, kind, delta, balance_after, ref_type, ref_id, reason, created_at)
		VALUES
		('k-now', ?, 'credit', 50, 50, 'topup', 'ORD-NOW-1', 'online', ?),
		('k-old', ?, 'credit', 100, 150, 'topup', 'ORD-OLD-3', 'old', ?)`,
		bobAccID, recentTS,
		bobAccID, oldTS,
	)

	rechPath := fmt.Sprintf("/api/v1/finance/recharges?referrer=%d&start_time=%s&end_time=%s", adminUID, startTime, endTime)
	w, rechOut := doWithTimezone(t, srv, "GET", rechPath, adminTok, "Asia/Shanghai")
	if w.Code != http.StatusOK {
		t.Fatalf("recharges status = %d: %v", w.Code, rechOut)
	}
	if got := int(rechOut["total"].(float64)); got != 1 {
		t.Fatalf("recharges total = %d, want 1", got)
	}

	// Finance daily-stats upper bound & all-time model_stats
	dbExec(`INSERT INTO invocations (org_id, user_id, api_key_id, request_id, model, modality, channel_id, provider, status, status_code, prompt_tokens, completion_tokens, cost_usd, group_name, created_at)
		VALUES
		(?, ?, 0, 'fin-old', 'model-old', 'chat', 1, 'openai', 'success', 200, 10, 10, 1.5, 'default', ?),
		(?, ?, 0, 'fin-new', 'model-new', 'chat', 1, 'openai', 'success', 200, 10, 10, 2.5, 'default', ?)`,
		adminOrg, adminUID, oldTS,
		adminOrg, adminUID, recentTS,
	)
	oldDay := nowUTC.AddDate(0, 0, -5).In(shanghai).Format("2006-01-02")
	histPath := fmt.Sprintf("/api/v1/finance/daily-stats?start_date=%s&end_date=%s", oldDay, oldDay)
	w, histOut := doWithTimezone(t, srv, "GET", histPath, adminTok, "Asia/Shanghai")
	if w.Code != http.StatusOK {
		t.Fatalf("hist daily-stats status = %d: %v", w.Code, histOut)
	}
	mStats := histOut["model_stats"].([]any)
	if len(mStats) != 1 || mStats[0].(map[string]any)["model"] != "model-old" {
		t.Fatalf("historical model_stats should exclude newer days, got %v", mStats)
	}

	w, allOut := doWithTimezone(t, srv, "GET", "/api/v1/finance/daily-stats", adminTok, "Asia/Shanghai")
	if w.Code != http.StatusOK {
		t.Fatalf("all daily-stats status = %d: %v", w.Code, allOut)
	}
	allModels := allOut["model_stats"].([]any)
	if len(allModels) < 2 {
		t.Fatalf("all-time model_stats should include old+new models, got %v", allModels)
	}

	// Admin users search q case-insensitive & non-null empty items
	w, usrOut := srv.doAdmin(t, "GET", "/api/admin/users?q=BOB", nil)
	if w.Code != http.StatusOK || int(usrOut["total"].(float64)) != 1 {
		t.Fatalf("admin users q=BOB = %d %v", w.Code, usrOut)
	}
	w, emptyUsr := srv.doAdmin(t, "GET", "/api/admin/users?q=no-such-user-xyz", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("admin users empty status = %d", w.Code)
	}
	if _, ok := emptyUsr["items"].([]any); !ok {
		t.Fatalf("expected non-null [] items in admin users response, got %T", emptyUsr["items"])
	}
}
