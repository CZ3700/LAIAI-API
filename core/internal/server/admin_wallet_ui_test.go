package server

import (
	"fmt"
	"testing"
	"time"
)

// Pagination limits the list, never the financial totals. Dates in this view
// are local to the reviewing administrator, like the order history filters.
func TestAdminWalletPeriodAndPages(t *testing.T) {
	srv, db := setupRelayServer(t)
	token, user, org := registerAdminWithOrg(t, srv, db, "wallet-window@example.test", "WalletWindow")
	at := time.Date(2026, 3, 31, 16, 5, 0, 0, time.UTC)
	for _, account := range []string{"user_credit", "user_commission"} {
		if err := db.Exec(`INSERT INTO ledger_accounts (org_id,type,shard,posted_balance,held_amount)
            SELECT ?,?,0,0,0 WHERE NOT EXISTS (SELECT 1 FROM ledger_accounts WHERE org_id=? AND type=?)`, org, account, org, account).Error; err != nil {
			t.Fatal(err)
		}
	}
	add := func(key, account, kind, ref string, amount int, when time.Time) {
		t.Helper()
		if err := db.Exec(`INSERT INTO ledger_journal(idempotency_key, account_id, kind, delta, balance_after, ref_type, ref_id, reason, created_at)
            SELECT ?,id,?,?,0,?,?,'',? FROM ledger_accounts WHERE org_id=? AND type=? LIMIT 1`, key, kind, amount, ref, key, when, org, account).Error; err != nil {
			t.Fatal(err)
		}
	}
	add("earlier", "user_credit", "grant", "admin_gift", 1000, at.Add(-time.Hour))
	for i := 0; i < 203; i++ {
		add(fmt.Sprintf("ord-%03d", i), "user_credit", "credit", "topup", 2, at)
		add(fmt.Sprintf("promo-%03d", i), "user_credit", "grant", "redemption", 1, at)
		add(fmt.Sprintf("comm-%03d", i), "user_commission", "credit", "commission", 3, at)
	}
	add("video", "user_credit", "debit", "ark_video_consume", -42, at)
	add("deduct", "user_credit", "debit", "admin_deduct", -5, at)
	add("gift", "user_credit", "grant", "admin_gift", 7, at)
	add("refund", "user_credit", "debit", "redemption_refund", -1, at)
	add("transfer", "user_commission", "debit", "commission_transfer", -16, at)
	add("return", "user_commission", "debit", "clawback", -2, at)
	if err := db.Exec(`INSERT INTO logs_archive(org_id,user_id,request_id,model,status,status_code,cost_usd,created_at,archived_at)
        VALUES (?,?,'order-archive','model','succeeded',200,7,?,?)`, org, user, at, at).Error; err != nil {
		t.Fatal(err)
	}
	endpoint := fmt.Sprintf("/api/admin/users/%d/wallet-details?start_date=2026-04-01&end_date=2026-04-01", user)
	get := func(extra string) map[string]any {
		t.Helper()
		w, body := doWithTimezone(t, srv, "GET", endpoint+extra, token, "Asia/Shanghai")
		if w.Code != 200 {
			t.Fatalf("wallet status=%d, message=%v", w.Code, body["error"])
		}
		return body
	}
	for _, suffix := range []string{"", "&tab=system&page=11&page_size=20", "&tab=gift&page=11&page_size=20", "&tab=commission&page=11&page_size=20"} {
		data := get(suffix)
		summary := data["summary"].(map[string]any)
		for k, want := range map[string]float64{"period_recharge": 401, "period_gift": 209, "period_redemption": 202, "period_admin_gift": 7, "period_commission_earned": 609, "period_commission_clawback": 2, "period_commission_transfer": 16, "period_spend": 7, "total_spend": 7} {
			if summary[k] != want {
				t.Errorf("%s %s = %v, want %.0f", suffix, k, summary[k], want)
			}
		}
		for _, key := range []string{"system", "gift", "commission"} {
			entries, ok := data[key+"_entries"].([]any)
			want := 200
			if suffix != "" {
				want = 0
				if suffix == "&tab="+key+"&page=11&page_size=20" {
					want = 5
				}
			}
			if !ok || len(entries) != want || data[key+"_total"] != float64(205) {
				t.Errorf("%s %s got %d of %v, want %d of 205", suffix, key, len(entries), data[key+"_total"], want)
			}
			if key == "system" && want == 5 && len(entries) == 5 && entries[4].(map[string]any)["order_no"] != "ord-000" {
				t.Error("missing oldest entry")
			}
		}
	}
	for _, suffix := range []string{"&tab=nope", "&tab=gift&page=9223372036854775807", "&page_size=800", "&page=0"} {
		if w, _ := srv.do(t, "GET", endpoint+suffix, token, nil); w.Code != 400 {
			t.Errorf("%s = %d", suffix, w.Code)
		}
	}
	if err := db.Exec("DROP TABLE ledger_journal").Error; err != nil {
		t.Fatal(err)
	}
	if w, _ := srv.do(t, "GET", endpoint, token, nil); w.Code != 500 {
		t.Errorf("missing ledger status=%d", w.Code)
	}
}

func TestAdminWalletPeriodPostgres(t *testing.T) {
	r := newMediaRig(t, "http://127.0.0.1:1", 10)
	token, uid, org := registerAdminWithOrg(t, r.app, r.db, "pg-wallet@example.test", "PGWallet")
	mediaSQL(t, r.db, `INSERT INTO ledger_accounts (org_id,type,shard,posted_balance,held_amount)
        SELECT ?,'user_credit',0,0,0 WHERE NOT EXISTS (SELECT 1 FROM ledger_accounts WHERE org_id=? AND type='user_credit')`, org, org)
	at := time.Date(2026, 3, 31, 16, 5, 0, 0, time.UTC)
	mediaSQL(t, r.db, `INSERT INTO ledger_journal(idempotency_key,account_id,kind,delta,balance_after,ref_type,ref_id,reason,created_at)
        SELECT 'wallet-'||n,(SELECT id FROM ledger_accounts WHERE type='user_credit' AND org_id=? LIMIT 1),
        'credit',0.00129257,0,'topup','topup-'||n,'',? FROM generate_series(1,201) n`, org, at)
	w, data := doWithTimezone(t, r.app, "GET", fmt.Sprintf("/api/admin/users/%d/wallet-details?tab=system&page=11&page_size=20&start_date=2026-04-01&end_date=2026-04-01", uid), token, "Asia/Shanghai")
	if w.Code != 200 || data["system_total"] != float64(201) || len(data["system_entries"].([]any)) != 1 || data["summary"].(map[string]any)["period_recharge"] != float64(0.25980657) {
		t.Fatalf("wallet status=%d count=%v summary=%v", w.Code, data["system_total"], data["summary"])
	}
}
