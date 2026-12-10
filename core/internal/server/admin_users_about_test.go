package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAdminCreateUserWithRoleAndRBAC(t *testing.T) {
	srv, db := setupRelayServer(t)

	mkSession := func(email, role string) string {
		srv.do(t, "POST", "/api/auth/register", "", map[string]string{"email": email, "password": "longenough1"})
		_, login := srv.do(t, "POST", "/api/auth/login", "", map[string]string{"email": email, "password": "longenough1"})
		tok := login["token"].(string)
		_, me := srv.do(t, "GET", "/api/me", tok, nil)
		uid := uint64(me["user_id"].(float64))
		if err := db.Exec("UPDATE users SET role = ? WHERE id = ?", role, uid).Error; err != nil {
			t.Fatal(err)
		}
		return tok
	}

	adminTok := mkSession("op-admin@example.com", "admin")
	suTok := mkSession("op-super@example.com", "superadmin")

	// 1. Regular admin can create standard user (role="user"), but cannot create elevated roles or custom billing group.
	wOK, outOK := srv.do(t, "POST", "/api/admin/users", adminTok, map[string]any{
		"email":        "normal-created@example.com",
		"password":     "Password123",
		"display_name": "Normal Created",
		"admin_remark": "created by admin",
	})
	if wOK.Code != http.StatusCreated {
		t.Fatalf("admin create regular user = %d body=%v", wOK.Code, outOK)
	}
	if outOK["role"] != "user" || outOK["group"] != "default" {
		t.Fatalf("unexpected default role/group: %v", outOK)
	}

	for _, forbiddenRole := range []string{"support", "admin", "superadmin"} {
		wForb, outForb := srv.do(t, "POST", "/api/admin/users", adminTok, map[string]any{
			"email":    "esc-" + forbiddenRole + "@example.com",
			"password": "Password123",
			"role":     forbiddenRole,
		})
		if wForb.Code != http.StatusForbidden {
			t.Fatalf("admin create role=%s = %d body=%v, want 403", forbiddenRole, wForb.Code, outForb)
		}
	}

	wGrpForb, _ := srv.do(t, "POST", "/api/admin/users", adminTok, map[string]any{
		"email":    "esc-group@example.com",
		"password": "Password123",
		"role":     "user",
		"group":    "vip",
	})
	if wGrpForb.Code != http.StatusForbidden {
		t.Fatalf("admin assign custom group = %d, want 403", wGrpForb.Code)
	}

	// 2. Superadmin can create users with any valid platform role & billing group, and login works immediately.
	wSu, outSu := srv.do(t, "POST", "/api/admin/users", suTok, map[string]any{
		"email":        "ops-new-admin@example.com",
		"password":     "AdminPass999",
		"display_name": "Ops New Admin",
		"role":         "admin",
		"group":        "enterprise",
		"admin_remark": "multi-role ops",
	})
	if wSu.Code != http.StatusCreated {
		t.Fatalf("superadmin create admin user = %d body=%v", wSu.Code, outSu)
	}
	if outSu["role"] != "admin" || outSu["group"] != "enterprise" {
		t.Fatalf("created user mismatch: %v", outSu)
	}

	wLogin, outLogin := srv.do(t, "POST", "/api/auth/login", "", map[string]any{
		"email":    "ops-new-admin@example.com",
		"password": "AdminPass999",
	})
	if wLogin.Code != http.StatusOK || outLogin["token"] == nil {
		t.Fatalf("created admin failed login: %d %v", wLogin.Code, outLogin)
	}
	newAdminTok := outLogin["token"].(string)
	if wOv, _ := srv.do(t, "GET", "/api/admin/overview", newAdminTok, nil); wOv.Code != http.StatusOK {
		t.Fatalf("newly created admin cannot access overview: %d", wOv.Code)
	}

	// 3. Duplicate email -> 409, invalid role -> 400, short password -> 400.
	if wDup, _ := srv.do(t, "POST", "/api/admin/users", suTok, map[string]any{
		"email":    "ops-new-admin@example.com",
		"password": "AdminPass999",
		"role":     "user",
	}); wDup.Code != http.StatusConflict {
		t.Fatalf("duplicate email = %d, want 409", wDup.Code)
	}
	if wBadRole, _ := srv.do(t, "POST", "/api/admin/users", suTok, map[string]any{
		"email":    "bad-role@example.com",
		"password": "Password123",
		"role":     "godmode",
	}); wBadRole.Code != http.StatusBadRequest {
		t.Fatalf("invalid role = %d, want 400", wBadRole.Code)
	}
	if wShortPW, _ := srv.do(t, "POST", "/api/admin/users", suTok, map[string]any{
		"email":    "short-pw@example.com",
		"password": "123",
		"role":     "user",
	}); wShortPW.Code != http.StatusBadRequest {
		t.Fatalf("short password = %d, want 400", wShortPW.Code)
	}

	// 4. Audit log must record user_create without leaking email PII.
	var audit struct {
		Action string
		Detail string
	}
	if err := db.Raw("SELECT action, detail FROM audit_logs WHERE action = ? ORDER BY id DESC LIMIT 1", "user_create").Scan(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if audit.Action != "user_create" || strings.Contains(audit.Detail, "@") {
		t.Fatalf("unexpected audit record: %+v", audit)
	}
}

func TestSystemAboutMultiRoleClusterDiscovery(t *testing.T) {
	db := setupRelayDBForTB(t)
	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	kr := testKeyring(t)

	_, gwSrv := NewWithServer(db, Options{
		AuthSecret:    testSecret,
		AdminToken:    []byte(testAdminToken),
		Keyring:       kr,
		AuthRateBurst: 100000,
		Role:          "gateway",
		InstanceName:  "gw-node-1",
		ListenAddr:    ":8081",
		Log:           discardLog,
	})
	admEngine, admSrv := NewWithServer(db, Options{
		AuthSecret:    testSecret,
		AdminToken:    []byte(testAdminToken),
		Keyring:       kr,
		AuthRateBurst: 100000,
		Role:          "admin",
		InstanceName:  "adm-node-1",
		ListenAddr:    ":8082",
		Log:           discardLog,
	})
	_, wkSrv := NewWithServer(db, Options{
		AuthSecret:    testSecret,
		AdminToken:    []byte(testAdminToken),
		Keyring:       kr,
		AuthRateBurst: 100000,
		Role:          "worker",
		InstanceName:  "wk-node-1",
		ListenAddr:    ":8083",
		IsLeader:      func() bool { return true },
		Log:           discardLog,
	})

	ctx := context.Background()
	gwSnap := gwSrv.PublishNodeHeartbeat(ctx)
	wkSnap := wkSrv.PublishNodeHeartbeat(ctx)
	_ = admSrv.PublishNodeHeartbeat(ctx)

	now := time.Now().UTC()
	staleNode := gwSnap
	staleNode.InstanceID = "gateway-stale-888"
	staleNode.InstanceName = "gw-stale"
	staleNode.HeartbeatUnixMs = now.Add(-30 * time.Second).UnixMilli()
	staleBytes, _ := json.Marshal(staleNode)
	if err := db.Exec("INSERT INTO ext_settings (name, value) VALUES (?, ?)", clusterNodeDBKeyPrefix+staleNode.InstanceID, string(staleBytes)).Error; err != nil {
		t.Fatal(err)
	}

	deadNode := wkSnap
	deadNode.InstanceID = "worker-dead-999"
	deadNode.InstanceName = "wk-dead"
	deadNode.HeartbeatUnixMs = now.Add(-2 * time.Minute).UnixMilli()
	deadBytes, _ := json.Marshal(deadNode)
	if err := db.Exec("INSERT INTO ext_settings (name, value) VALUES (?, ?)", clusterNodeDBKeyPrefix+deadNode.InstanceID, string(deadBytes)).Error; err != nil {
		t.Fatal(err)
	}

	w, out := doReqHTTP(admEngine, "GET", "/api/v1/system/about", "", testAdminToken, nil)
	if w.Code != http.StatusOK || out["success"] != true {
		t.Fatalf("GET /api/v1/system/about = %d body=%v", w.Code, out)
	}

	orch, _ := out["orchestration"].(map[string]any)
	if orch == nil || orch["mode"] != "multi-role" || orch["discovery"] != "database" {
		t.Fatalf("unexpected orchestration payload: %v", orch)
	}
	if int(orch["total_nodes"].(float64)) != 4 || int(orch["online_nodes"].(float64)) != 3 {
		t.Fatalf("counts mismatch: total=%v online=%v", orch["total_nodes"], orch["online_nodes"])
	}
	roleCounts, _ := orch["role_counts"].(map[string]any)
	if int(roleCounts["gateway"].(float64)) != 2 || int(roleCounts["admin"].(float64)) != 1 || int(roleCounts["worker"].(float64)) != 1 {
		t.Fatalf("role_counts mismatch: %v", roleCounts)
	}

	rt, _ := out["runtime"].(map[string]any)
	if rt["instance_name"] != "adm-node-1" || rt["is_self"] != true || rt["role"] != "admin" {
		t.Fatalf("runtime self mismatch: %v", rt)
	}
	if rt["goroutines"].(float64) <= 0 || rt["memory_total_bytes"].(float64) <= 0 {
		t.Fatalf("expected non-zero runtime telemetry: %v", rt)
	}

	// Expired node must be garbage collected from ext_settings.
	var deadCount int64
	if err := db.Table("ext_settings").Where("name = ?", clusterNodeDBKeyPrefix+"worker-dead-999").Count(&deadCount).Error; err != nil {
		t.Fatal(err)
	}
	if deadCount != 0 {
		t.Fatalf("expected expired node to be deleted, still present")
	}

	// Graceful shutdown deregisters gateway node immediately.
	gwSrv.RemoveNodeHeartbeat(ctx)
	wAfter, outAfter := doReqHTTP(admEngine, "GET", "/api/v1/system/about", "", testAdminToken, nil)
	if wAfter.Code != http.StatusOK {
		t.Fatalf("second about failed: %d", wAfter.Code)
	}
	orchAfter := outAfter["orchestration"].(map[string]any)
	if int(orchAfter["total_nodes"].(float64)) != 3 {
		t.Fatalf("after RemoveNodeHeartbeat total_nodes = %v, want 3", orchAfter["total_nodes"])
	}
}
