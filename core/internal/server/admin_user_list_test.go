package server

import (
	"testing"

	"gorm.io/gorm"
)

func TestAdminUserListBeforePagination(t *testing.T) {
	srv, db := setupRelayServer(t)
	checkUserPages(t, srv, db)
}

func TestAdminUserListPostgres(t *testing.T) {
	rig := newMediaRig(t, "http://127.0.0.1:1", 10)
	checkUserPages(t, rig.app, rig.db)
}

func checkUserPages(t *testing.T, srv *gin999, db *gorm.DB) {
	t.Helper()
	token, _, _ := registerAdminWithOrg(t, srv, db, "reviewer@example.test", "Reviewer")
	_, first, org1 := registerAdminWithOrg(t, srv, db, "coast-first@example.test", "CoastOne")
	_, second, org2 := registerAdminWithOrg(t, srv, db, "coast-second@example.test", "CoastTwo")
	now := srv.srv.now()
	older := now.AddDate(0, 0, -63)
	mediaSQL(t, db, "UPDATE users SET role='user', pay_enabled=0, model_discounts=?, created_at=? WHERE id=?", `{"coastal":0.9}`, older, first)
	mediaSQL(t, db, "UPDATE users SET role='user', created_at=? WHERE id=?", now, second)
	mediaSQL(t, db, `INSERT INTO ledger_accounts(org_id,type,shard,posted_balance,held_amount)
 SELECT ?,'user_credit',0,11,0 WHERE NOT EXISTS(SELECT 1 FROM ledger_accounts WHERE org_id=? AND type='user_credit')`, org1, org1)
	mediaSQL(t, db, `UPDATE ledger_accounts SET posted_balance=11 WHERE org_id=? AND type='user_credit'`, org1)
	mediaSQL(t, db, `INSERT INTO logs_archive(id,org_id,user_id,request_id,model,status,status_code,cost_usd,created_at,archived_at)
 VALUES (8887,?,?,'coast1','model','succeeded',200,8,?,?), (8888,?,?,'coast2','model','succeeded',200,5,?,?)`, org1, first, older, now, org1, first, older, now)
	mediaSQL(t, db, `INSERT INTO logs(org_id,user_id,api_key_id,request_id,model,modality,channel_id,provider,status,status_code,cost_usd,created_at)
 VALUES (?,?,1,'coast3','model','text',1,'test','succeeded',200,2,?)`, org2, second, now)
	const base = "/api/admin/users?scope=users&q=coast-&page_size=1&"
	for _, tc := range []struct {
		q     string
		id    uint64
		total int
	}{
		{"sort=created_asc", first, 2}, {"sort=created_asc&page=2", second, 2},
		{"sort=balance_desc", first, 2}, {"sort=balance_asc", second, 2},
		{"sort=calls_desc", first, 2}, {"sort=spend_desc", first, 2}, {"sort=spend_desc&period=month", second, 2},
		{"sort=spend_asc&period=month", first, 2},
		{"feature=pay_disabled", first, 1}, {"feature=model_discount", first, 1},
	} {
		w, body := srv.do(t, "GET", base+tc.q, token, nil)
		items, _ := body["items"].([]any)
		if w.Code != 200 || len(items) != 1 || body["total"] != float64(tc.total) || items[0].(map[string]any)["id"] != float64(tc.id) {
			t.Errorf("%s: status=%d count=%v want %d, first id %d", tc.q, w.Code, body["total"], tc.total, tc.id)
		}
	}
	for _, suffix := range []string{"sort=wrong", "feature=wrong", "period=year", "page=9223372036854775807"} {
		w, _ := srv.do(t, "GET", "/api/admin/users?scope=users&"+suffix, token, nil)
		if w.Code != 400 {
			t.Errorf("%s: status=%d", suffix, w.Code)
		}
	}
}
