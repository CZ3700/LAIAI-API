package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/shopspring/decimal"
)

func TestUnifiedRolesAndLegacyCompat(t *testing.T) {
	srv, db := setupRelayServer(t)
	ownerTok := registerAndLogin(t, srv, "u-owner@example.com")
	adminTok := registerAndLogin(t, srv, "u-admin@example.com")
	supportTok := registerAndLogin(t, srv, "u-support@example.com")
	userTok := registerAndLogin(t, srv, "u-member@example.com")

	_, ownerMe := srv.do(t, http.MethodGet, "/api/me", ownerTok, nil)
	ownerID := uint64(ownerMe["user_id"].(float64))
	_, meOrgs := srv.do(t, http.MethodGet, "/api/orgs", ownerTok, nil)
	orgsList := meOrgs["orgs"].([]any)
	if len(orgsList) != 1 || orgsList[0].(map[string]any)["role"] != identity.PlatRoleSuperadmin {
		t.Fatalf("personal org role = %v, want superadmin", orgsList)
	}

	// 新建团队组织 -> 创建者在库内与接口均表现为 superadmin。
	w, created := srv.do(t, http.MethodPost, "/api/orgs", ownerTok, map[string]string{"name": "Unified Team"})
	if w.Code != http.StatusCreated || created["role"] != identity.PlatRoleSuperadmin {
		t.Fatalf("create team org = %d %v", w.Code, created)
	}
	teamID := uint64(created["org_id"].(float64))
	_, sw := srv.do(t, http.MethodPost, "/api/auth/switch", ownerTok, map[string]any{"org_id": teamID})
	teamOwnerTok := sw["token"].(string)

	// 禁授 superadmin / owner（创建者专享），支持 admin / support / user 及历史兼容 member/billing。
	for _, forbidden := range []string{"owner", "superadmin"} {
		w, _ := srv.do(t, http.MethodPost, "/api/org/members", teamOwnerTok, map[string]string{"email": "u-member@example.com", "role": forbidden})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invite %s = %d, want 400", forbidden, w.Code)
		}
	}

	acceptInvite := func(email, reqRole, wantRole, tok string) string {
		w, out := srv.do(t, http.MethodPost, "/api/org/members", teamOwnerTok, map[string]string{"email": email, "role": reqRole})
		if w.Code != http.StatusCreated || out["role"] != wantRole {
			t.Fatalf("invite %s as %s = %d %v, want role=%s", email, reqRole, w.Code, out, wantRole)
		}
		invID := uint64(out["invitation_id"].(float64))
		w, _ = srv.do(t, http.MethodPost, fmt.Sprintf("/api/invitations/%d/accept", invID), tok, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("accept invite %s = %d", email, w.Code)
		}
		_, s := srv.do(t, http.MethodPost, "/api/auth/switch", tok, map[string]any{"org_id": teamID})
		return s["token"].(string)
	}

	teamAdminTok := acceptInvite("u-admin@example.com", "admin", "admin", adminTok)
	_ = acceptInvite("u-support@example.com", "support", "support", supportTok)
	_ = acceptInvite("u-member@example.com", "member", "user", userTok) // 历史 member 自动归并成 user

	// 团队 admin 仅可邀请 support/user，不可邀请平级 admin（403）。
	extraUserTok := registerAndLogin(t, srv, "u-extra@example.com")
	if w, _ := srv.do(t, http.MethodPost, "/api/org/members", teamAdminTok, map[string]string{"email": "u-extra@example.com", "role": "admin"}); w.Code != http.StatusForbidden {
		t.Fatalf("admin invite admin = %d, want 403", w.Code)
	}
	w, extraInv := srv.do(t, http.MethodPost, "/api/org/members", teamAdminTok, map[string]string{"email": "u-extra@example.com", "role": "support"})
	if w.Code != http.StatusCreated || extraInv["role"] != "support" {
		t.Fatalf("admin invite support = %d %v, want 201 support", w.Code, extraInv)
	}
	_, _ = srv.do(t, http.MethodPost, fmt.Sprintf("/api/invitations/%.0f/accept", extraInv["invitation_id"].(float64)), extraUserTok, nil)

	// 成员列表全部回显统一新角色，且最后一位 superadmin 受保护。
	w, memOut := srv.do(t, http.MethodGet, "/api/org/members", teamOwnerTok, nil)
	if w.Code != http.StatusOK || len(memOut["members"].([]any)) != 5 {
		t.Fatalf("list members = %d %v", w.Code, memOut)
	}
	for _, raw := range memOut["members"].([]any) {
		r := raw.(map[string]any)["role"].(string)
		if !identity.ValidRole(r) {
			t.Fatalf("unexpected non-unified member role %q", r)
		}
	}

	// 模拟数据库存量历史行（org_members.role='owner' & 'member'）：登录/查成员/预警/末位保护全链路兼容。
	if err := db.Exec("UPDATE org_members SET role = 'owner' WHERE org_id = ? AND user_id = ?", teamID, ownerID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE org_members SET role = 'owner' WHERE user_id = ? AND role = 'superadmin'", ownerID).Error; err != nil {
		t.Fatal(err)
	}
	w, loginResp := srv.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "u-owner@example.com", "password": "longenough1"})
	if w.Code != http.StatusOK || loginResp["token"] == "" {
		t.Fatalf("legacy owner login = %d %v, want 200", w.Code, loginResp)
	}
	if w, _ := srv.do(t, http.MethodDelete, fmt.Sprintf("/api/org/members/%d", ownerID), teamOwnerTok, nil); w.Code != http.StatusConflict {
		t.Fatalf("legacy last owner delete = %d, want 409", w.Code)
	}
	if w, _ := srv.do(t, http.MethodPut, "/api/org/balance-alert", teamOwnerTok, map[string]any{"low_balance_alert_usd": "5"}); w.Code != http.StatusOK {
		t.Fatalf("legacy owner putBalanceAlert = %d, want 200", w.Code)
	}
}

func TestTeamOrgJoinAndRegisterFlow(t *testing.T) {
	srv, _ := setupRelayServer(t)
	ownerTok := registerAndLogin(t, srv, "join-owner@example.com")
	outsiderTok := registerAndLogin(t, srv, "join-outsider@example.com")
	_, oMe := srv.do(t, http.MethodGet, "/api/me", outsiderTok, nil)
	outsiderID := uint64(oMe["user_id"].(float64))

	// 1. 个人组织不允许开启团队加入设置。
	if w, _ := srv.do(t, http.MethodPut, "/api/org/join-settings", ownerTok, map[string]any{"allow_join": true}); w.Code != http.StatusBadRequest {
		t.Fatalf("personal org join-settings = %d, want 400", w.Code)
	}

	// 创建团队组织并切入上下文。
	_, created := srv.do(t, http.MethodPost, "/api/orgs", ownerTok, map[string]string{"name": "Open Research"})
	teamID := uint64(created["org_id"].(float64))
	_, sw := srv.do(t, http.MethodPost, "/api/auth/switch", ownerTok, map[string]any{"org_id": teamID})
	teamOwnerTok := sw["token"].(string)

	// 默认关闭自助加入 -> outsider 直接加返 403。
	if w, _ := srv.do(t, http.MethodPost, "/api/orgs/join", outsiderTok, map[string]any{"org_id": teamID}); w.Code != http.StatusForbidden {
		t.Fatalf("join closed team = %d, want 403", w.Code)
	}

	// 不允许把自助加入默认角色设成 admin / superadmin（防自助提权）。
	if w, _ := srv.do(t, http.MethodPut, "/api/org/join-settings", teamOwnerTok, map[string]any{
		"allow_join": true, "join_default_role": "admin",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("join_default_role=admin = %d, want 400", w.Code)
	}

	// 开启凭码加入（默认角色 support，暂不公开）。
	w, js := srv.do(t, http.MethodPut, "/api/org/join-settings", teamOwnerTok, map[string]any{
		"allow_join": true, "join_public": false, "join_default_role": "support",
	})
	if w.Code != http.StatusOK || js["allow_join"] != true {
		t.Fatalf("enable join settings = %d %v", w.Code, js)
	}
	joinCode, _ := js["join_code"].(string)
	if !strings.HasPrefix(joinCode, "TM-") {
		t.Fatalf("join_code = %q, want TM-*", joinCode)
	}

	// 未公开团队不应出现在 /api/orgs/public。
	w, pubBefore := srv.do(t, http.MethodGet, "/api/orgs/public", "", nil)
	if w.Code != http.StatusOK || len(pubBefore["orgs"].([]any)) != 0 {
		t.Fatalf("non-public team leaked in public list: %d %v", w.Code, pubBefore)
	}

	// 已注册用户错码 -> 400，对码 -> 200 (support)，重复加入 -> 409。
	if w, _ := srv.do(t, http.MethodPost, "/api/orgs/join", outsiderTok, map[string]any{"join_code": "TM-WRONGCODE"}); w.Code != http.StatusBadRequest {
		t.Fatalf("wrong join code = %d, want 400", w.Code)
	}
	w, joined := srv.do(t, http.MethodPost, "/api/orgs/join", outsiderTok, map[string]any{"join_code": joinCode})
	if w.Code != http.StatusOK || joined["role"] != "support" {
		t.Fatalf("join with code = %d %v, want role=support", w.Code, joined)
	}
	if w, _ := srv.do(t, http.MethodPost, "/api/orgs/join", outsiderTok, map[string]any{"join_code": joinCode}); w.Code != http.StatusConflict {
		t.Fatalf("duplicate join = %d, want 409", w.Code)
	}

	// 普通 support 成员读取 join-settings 时禁止看到 join_code，且无权修改 join-settings (403)。
	_, osw := srv.do(t, http.MethodPost, "/api/auth/switch", outsiderTok, map[string]any{"org_id": teamID})
	outsiderTeamTok := osw["token"].(string)
	_, memJS := srv.do(t, http.MethodGet, "/api/org/join-settings", outsiderTeamTok, nil)
	if memJS["join_code"] != "" {
		t.Fatalf("non-manager leaked join_code = %v", memJS["join_code"])
	}
	if w, _ := srv.do(t, http.MethodPut, "/api/org/join-settings", outsiderTeamTok, map[string]any{"allow_join": false}); w.Code != http.StatusForbidden {
		t.Fatalf("non-manager put join-settings = %d, want 403", w.Code)
	}

	// 2. 注册时携带错误加入码 -> 400，且账号不得半落地（原子回滚）。
	if w, _ := srv.do(t, http.MethodPost, "/api/auth/register", "", map[string]any{
		"email": "bad-reg-join@example.com", "password": "longenough1", "team_join_code": "TM-BAD00000",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("register bad join code = %d, want 400", w.Code)
	}
	if w, _ := srv.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{
		"email": "bad-reg-join@example.com", "password": "longenough1",
	}); w.Code != http.StatusUnauthorized {
		t.Fatalf("rolled-back user still exists on login: %d", w.Code)
	}

	// 3. 注册时携带正确 team_join_code -> 建号同时自动入队目标团队！
	w, regJoin := srv.do(t, http.MethodPost, "/api/auth/register", "", map[string]any{
		"email": "good-reg-join@example.com", "password": "longenough1", "team_join_code": joinCode,
	})
	if w.Code != http.StatusCreated || uint64(regJoin["joined_team_org_id"].(float64)) != teamID || regJoin["joined_team_role"] != "support" {
		t.Fatalf("register with join code = %d %v", w.Code, regJoin)
	}
	regTok := registerAndLoginExisting(t, srv, "good-reg-join@example.com")
	_, regOrgs := srv.do(t, http.MethodGet, "/api/orgs", regTok, nil)
	if len(regOrgs["orgs"].([]any)) != 2 {
		t.Fatalf("registered user orgs = %v, want 2 (personal + team)", regOrgs["orgs"])
	}

	// 4. 开启公开列表 & 默认角色 user，并验证 max_members 上限封顶生效。
	w, _ = srv.doAdmin(t, http.MethodPut, fmt.Sprintf("/api/admin/orgs/%d/join-settings", teamID), map[string]any{
		"allow_join": true, "join_public": true, "join_default_role": "user",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("admin set join-settings = %d", w.Code)
	}
	w, pubAfter := srv.do(t, http.MethodGet, "/api/v1/orgs/public", "", nil)
	if w.Code != http.StatusOK || len(pubAfter["orgs"].([]any)) != 1 {
		t.Fatalf("public orgs = %d %v", w.Code, pubAfter)
	}
	pubItem := pubAfter["orgs"].([]any)[0].(map[string]any)
	if _, leaked := pubItem["join_code"]; leaked {
		t.Fatalf("public orgs endpoint leaked join_code: %v", pubItem)
	}
	// 新用户直接凭 team_org_id 注册入队 -> 成功；然后把 max_members 设为当前人数 4，第 5 人被拒 403。
	w, pubReg := srv.do(t, http.MethodPost, "/api/auth/register", "", map[string]any{
		"email": "pub-reg@example.com", "password": "longenough1", "team_org_id": teamID,
	})
	if w.Code != http.StatusCreated || pubReg["joined_team_role"] != "user" {
		t.Fatalf("register via public team_org_id = %d %v", w.Code, pubReg)
	}
	srv.doAdmin(t, http.MethodPut, fmt.Sprintf("/api/admin/orgs/%d/entitlements", teamID), map[string]any{
		"feature_images": true, "feature_video": true, "max_members": 4, "max_api_keys": 0,
	})
	if w, _ := srv.do(t, http.MethodPost, "/api/auth/register", "", map[string]any{
		"email": "overcap@example.com", "password": "longenough1", "team_org_id": teamID,
	}); w.Code != http.StatusForbidden {
		t.Fatalf("over-capacity team register = %d, want 403", w.Code)
	}
	// admin 新建团队组织 -> 201。
	w, admTeam := srv.doAdmin(t, http.MethodPost, "/api/admin/orgs", map[string]any{
		"name": "Admin Created Team", "owner_user_id": outsiderID, "allow_join": true,
	})
	if w.Code != http.StatusCreated || admTeam["name"] != "Admin Created Team" {
		t.Fatalf("admin create team = %d %v", w.Code, admTeam)
	}
}

func TestSupportReadOnlyAdminAccessAndTickets(t *testing.T) {
	srv, db := setupRelayServer(t)
	tenantTok := registerAndLogin(t, srv, "ticket-tenant@example.com")
	supportTok := registerAndLogin(t, srv, "ticket-support@example.com")
	adminTok := registerAndLogin(t, srv, "ticket-admin@example.com")

	_, tenantMe := srv.do(t, http.MethodGet, "/api/me", tenantTok, nil)
	tenantUID := uint64(tenantMe["user_id"].(float64))
	tenantOrgID := uint64(tenantMe["org_id"].(float64))
	_, supMe := srv.do(t, http.MethodGet, "/api/me", supportTok, nil)
	supportUID := uint64(supMe["user_id"].(float64))
	_, admMe := srv.do(t, http.MethodGet, "/api/me", adminTok, nil)
	adminUID := uint64(admMe["user_id"].(float64))

	db.Exec("UPDATE users SET role = ? WHERE id = ?", identity.PlatRoleSupport, supportUID)
	db.Exec("UPDATE users SET role = ? WHERE id = ?", identity.PlatRoleAdmin, adminUID)

	// 造两条跨租户业务数据（invocation + video task），带 upstream_cost_ratio=1.25（商务成本隔离探针）。
	inv := invocation.Invocation{
		OrgID:             tenantOrgID,
		UserID:            &tenantUID,
		APIKeyID:          1,
		RequestID:         "req-support-probe-1",
		Model:             "gpt-4o",
		Modality:          "chat",
		Protocol:          "openai",
		ChannelID:         7,
		Provider:          "openai",
		Status:            invocation.StatusSuccess,
		StatusCode:        http.StatusOK,
		PromptTokens:      120,
		CompletionTokens:  45,
		CostUSD:           decimal.RequireFromString("0.012"),
		UpstreamCostRatio: decimal.RequireFromString("1.25"),
		DurationMs:        320,
		CreatedAt:         time.Now().UTC(),
	}
	if err := db.Create(&inv).Error; err != nil {
		t.Fatal(err)
	}
	tsk := task.Task{
		TaskID:        "tsk-support-probe-1",
		OrgID:         tenantOrgID,
		UserID:        &tenantUID,
		APIKeyID:      1,
		Model:         "seedance-1.0",
		Modality:      "video",
		ChannelID:     7,
		Provider:      "ark",
		Status:        task.StatusQueued,
		HoldAmountUSD: decimal.RequireFromString("2.5"),
		EstTokens:     1000,
		SubmittedAt:   time.Now().UTC(),
	}
	if err := db.Create(&tsk).Error; err != nil {
		t.Fatal(err)
	}

	// 租户提交工单。
	w, tCreated := srv.do(t, http.MethodPost, "/api/tickets", tenantTok, map[string]any{
		"category":       "api",
		"subject":        "429 upstream error troubleshooting",
		"related_log_id": inv.RequestID,
		"content":        "Please help check request req-support-probe-1",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("tenant create ticket = %d %v", w.Code, tCreated)
	}
	ticketID := uint64(tCreated["ticket"].(map[string]any)["id"].(float64))

	// 普通 user 不能访问任何 support 只读后台路由（403）。
	for _, p := range []string{"/api/admin/tickets", "/api/admin/logs/unified", "/api/v1/support/logs", "/api/v1/user_levels"} {
		if w, _ := srv.do(t, http.MethodGet, p, tenantTok, nil); w.Code != http.StatusForbidden {
			t.Fatalf("plain user GET %s = %d, want 403", p, w.Code)
		}
	}

	// support 用户登录态保留 plat_role=support, role=user（防止前端将其误作 full admin）。
	w, boot := srv.do(t, http.MethodGet, "/api/v1/console/bootstrap", supportTok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bootstrap = %d", w.Code)
	}
	bootUser := boot["user"].(map[string]any)
	if bootUser["plat_role"] != "support" || bootUser["role"] != "user" {
		t.Fatalf("support bootstrap DTO = %v, want plat_role=support role=user", bootUser)
	}

	// support 允许访问全部只读客服与排查路由（200），且不能泄漏 upstream_cost_ratio！
	for _, p := range []string{
		"/api/admin/log-stats",
		"/api/admin/logs/unified",
		"/api/admin/tickets",
		fmt.Sprintf("/api/admin/tickets/%d", ticketID),
		"/api/v1/user_levels",
		"/api/v1/support/logs",
		fmt.Sprintf("/api/v1/support/logs/%d/detail", inv.ID),
		"/api/v1/support/task_logs",
		fmt.Sprintf("/api/v1/support/task_logs/%s/detail", tsk.TaskID),
		"/api/v1/tickets",
	} {
		w, body := srv.do(t, http.MethodGet, p, supportTok, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("support GET %s = %d %v, want 200", p, w.Code, body)
		}
		if p == "/api/admin/logs/unified" {
			items := body["items"].([]any)
			if len(items) == 0 {
				t.Fatalf("support unified logs empty")
			}
			for _, it := range items {
				if _, ok := it.(map[string]any)["upstream_cost_ratio"]; ok {
					t.Fatalf("support unified logs leaked upstream_cost_ratio: %v", it)
				}
			}
		}
		if p == "/api/v1/support/logs" {
			data := body["data"].([]any)
			if len(data) == 0 {
				t.Fatalf("support v1 logs empty")
			}
			for _, it := range data {
				if _, ok := it.(map[string]any)["upstream_cost_ratio"]; ok {
					t.Fatalf("support v1 logs leaked upstream_cost_ratio: %v", it)
				}
			}
		}
		if p == "/api/admin/tickets" && body["readonly"] != true {
			t.Fatalf("support admin tickets readonly = %v, want true", body["readonly"])
		}
	}

	// support 严禁改渠道/动资金/改设置/管理用户/写工单/调账（一律 403！）。
	forbiddenCalls := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, fmt.Sprintf("/api/admin/tickets/%d/reply", ticketID), map[string]any{"admin_reply": "hi"}},
		{http.MethodPatch, fmt.Sprintf("/api/admin/tickets/%d/status", ticketID), map[string]any{"status": "closed"}},
		{http.MethodPost, fmt.Sprintf("/api/v1/tickets/%d/reply", ticketID), map[string]any{"admin_reply": "hi"}},
		{http.MethodPatch, fmt.Sprintf("/api/v1/tickets/%d/status", ticketID), map[string]any{"status": "closed"}},
		{http.MethodGet, "/api/admin/channels", nil},
		{http.MethodPost, "/api/admin/channels", map[string]any{"name": "x"}},
		{http.MethodPost, "/api/admin/credits", map[string]any{"org_id": tenantOrgID, "amount_usd": "10", "reason": "x", "idempotency_key": "sup-1"}},
		{http.MethodGet, "/api/admin/users", nil},
		{http.MethodPost, "/api/admin/users", map[string]any{"email": "x@y.com", "password": "longenough1"}},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/manage", tenantUID), map[string]any{"action": "ban"}},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/role", tenantUID), map[string]any{"role": "admin"}},
		{http.MethodGet, "/api/admin/settings", nil},
		{http.MethodPut, "/api/admin/settings", map[string]any{"site_name": "hack"}},
		{http.MethodGet, "/api/admin/invocations", nil},
		{http.MethodPost, "/api/admin/orgs", map[string]any{"name": "x"}},
		{http.MethodPut, fmt.Sprintf("/api/admin/orgs/%d/join-settings", tenantOrgID), map[string]any{"allow_join": true}},
		{http.MethodPut, "/api/v1/user_levels/1", map[string]any{"name": "hack"}},
	}
	for _, tc := range forbiddenCalls {
		w, body := srv.do(t, tc.method, tc.path, supportTok, tc.body)
		if w.Code != http.StatusForbidden {
			t.Fatalf("support %s %s = %d %v, want 403", tc.method, tc.path, w.Code, body)
		}
	}

	// support 不得通过 /api/v1/logs/export 跨租户导出数据（s.callerIsAdmin 为 false -> 仅自身组织，为空）。
	if wExp, _ := srv.do(t, http.MethodGet, "/api/v1/logs/export", supportTok, nil); wExp.Code != http.StatusOK || strings.Contains(wExp.Body.String(), inv.RequestID) {
		t.Fatalf("support v1 logs export = %d body=%q, must not contain tenant log", wExp.Code, wExp.Body.String())
	}

	// support 跨租户取消他人任务（涉及退冻结资金）必须被拒绝（非本组织 404/403），任务状态维持 queued。
	if w, _ := srv.do(t, http.MethodPost, fmt.Sprintf("/api/v1/task_logs/%s/cancel", tsk.TaskID), supportTok, nil); w.Code == http.StatusOK {
		t.Fatalf("support cancelled another tenant task! got 200")
	}
	var curStatus string
	db.Raw("SELECT status FROM tasks WHERE task_id = ?", tsk.TaskID).Scan(&curStatus)
	if curStatus != task.StatusQueued {
		t.Fatalf("task status mutated = %q, want %q", curStatus, task.StatusQueued)
	}

	// full admin 回复工单成功并记录无 PII replied_by，且可看到 upstream_cost_ratio；租户侧可查到官方回复。
	w, repOut := srv.do(t, http.MethodPost, fmt.Sprintf("/api/admin/tickets/%d/reply", ticketID), adminTok, map[string]any{
		"admin_reply": "Checked upstream 429; retry succeeded.",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("admin reply ticket = %d %v", w.Code, repOut)
	}
	repliedBy := repOut["ticket"].(map[string]any)["replied_by"].(string)
	if !strings.HasPrefix(repliedBy, "user#") || strings.Contains(repliedBy, "@") {
		t.Fatalf("replied_by leaked PII or wrong format: %q", repliedBy)
	}
	w, admLogs := srv.do(t, http.MethodGet, "/api/admin/logs/unified?kind=invocation", adminTok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("admin unified logs = %d", w.Code)
	}
	admItem := admLogs["items"].([]any)[0].(map[string]any)
	if _, ok := admItem["upstream_cost_ratio"]; !ok {
		t.Fatalf("admin unified logs missing upstream_cost_ratio: %v", admItem)
	}
	w, tenantList := srv.do(t, http.MethodGet, "/api/tickets", tenantTok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant list tickets = %d", w.Code)
	}
	tItem := tenantList["tickets"].([]any)[0].(map[string]any)
	if tItem["status"] != "replied" || tItem["admin_reply"] != "Checked upstream 429; retry succeeded." {
		t.Fatalf("tenant ticket state = %v", tItem)
	}
}
