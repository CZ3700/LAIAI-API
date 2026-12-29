package server

import (
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestWalletHistory(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		srv, db := setupRelayServer(t)
		checkWalletHistory(t, srv, db)
	})
	t.Run("postgres", func(t *testing.T) {
		r := newMediaRig(t, "http://127.0.0.1:1", 10)
		checkWalletHistory(t, r.app, r.db)
	})
}

func checkWalletHistory(t *testing.T, srv *gin999, db *gorm.DB) {
	t.Helper()
	token, uid, org := registerAdminWithOrg(t, srv, db, "own-wallet@example.test", "OwnWallet")
	_, _, other := registerAdminWithOrg(t, srv, db, "next-wallet@example.test", "NextWallet")
	at := time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC) // Midnight in New York. The day lasts 23 hours.
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO ledger_accounts (org_id,type,shard,posted_balance,held_amount)
	    SELECT ?,'user_credit',0,0,0 WHERE NOT EXISTS (SELECT 1 FROM ledger_accounts WHERE org_id=? AND type='user_credit')`, org, org)
	exec("UPDATE ledger_accounts SET posted_balance=10, held_amount=1.25 WHERE org_id=? AND type='user_credit'", org)
	exec(`INSERT INTO logs_archive(id,api_key_id,org_id,user_id,request_id,model,status,status_code,cost_usd,created_at,archived_at)
	    VALUES (333,1,?,?,'my-archive','model','succeeded',200,7,?,?),(334,1,?,?,'not-mine','model','succeeded',200,799,?,?)`,
		org, uid, at, at, other, uid, at, at)
	exec(`INSERT INTO logs(api_key_id,org_id,user_id,request_id,model,status,status_code,cost_usd,created_at)
	    VALUES (1,?,?,'my-recent','model','succeeded',200,3,?)`, org, uid, at)
	add := func(owner uint64, number, provider string, status int8, when time.Time) {
		exec(`INSERT INTO topup_orders(order_no,org_id,provider,amount_usd,pay_amount,pay_currency,status,created_at)
		    VALUES (?,?,?,2,2,'USD',?,?)`, number, owner, provider, status, when.Unix())
	}
	add(org, "first", "original", topupPaid, at)
	add(org, "last", "original", topupPaid, at.Add(23*time.Hour-time.Second))
	add(org, "early", "original", topupPaid, at.Add(-time.Second))
	add(org, "late", "original", topupPaid, at.Add(23*time.Hour))
	add(org, "pending", "original", topupPending, at)
	for i := 0; i < 100; i++ {
		add(org, fmt.Sprintf("more-%03d", i), "next", topupFailed, at)
	}
	add(other, "outside", "other", topupPaid, at)
	fetch := func(path string, status int) map[string]any {
		t.Helper()
		w, data := doWithTimezone(t, srv, "GET", path, token, "America/New_York")
		if w.Code != status {
			t.Fatalf("%s: status %d, want %d", path, w.Code, status)
		}
		return data
	}
	const wallet = "/api/v1/user/wallet"
	summary := fetch(wallet, 200)
	for key, want := range map[string]string{"total_consumed": "10", "spent": "10", "total_recharged": "8", "available_balance": "8.75", "held": "1.25", "balance": "10"} {
		if fmt.Sprint(summary[key]) != want {
			t.Errorf("%s = %v, want %s", key, summary[key], want)
		}
	}
	if legacy := fetch("/api/ledger?page=0", 200); legacy["page"] != float64(1) {
		t.Fatal("the original zero page should resolve to the first ledger page")
	}
	fetch("/api/ledger?page=9223372036854775807", 400)
	const path = "/api/v1/user/recharge_records"
	if legacy := fetch(path, 200); len(legacy["data"].([]any)) != 100 || legacy["total"] != float64(100) {
		t.Fatal("unpaged request lost its original limit")
	}
	page := fetch(path+"?page=11&page_size=10&focus_order=outside", 200)
	items := page["data"].([]any)
	if page["total"] != float64(105) || len(items) != 5 || items[4].(map[string]any)["order_no"] != "first" || page["focused"] != nil {
		t.Fatalf("last page or org scope wrong: total %v, rows %d", page["total"], len(items))
	}
	filtered := fetch(path+"?page=2&page_size=1&provider=original&status=paid&start_date=2026-03-08&end_date=2026-03-08&focus_order=pending", 200)
	rows := filtered["data"].([]any)
	if filtered["total"] != float64(2) || len(rows) != 1 || rows[0].(map[string]any)["order_no"] != "first" ||
		fmt.Sprint(filtered["providers"]) != "[next original]" || fmt.Sprint(filtered["statuses"]) != "[0 1 2]" {
		t.Fatalf("date window, provider or status: total %v, rows %d", filtered["total"], len(rows))
	}
	focused, ok := filtered["focused"].(map[string]any)
	if !ok || focused["order_no"] != "pending" || focused["status"] != float64(0) || focused["provider_ref"] != nil {
		t.Fatal("checkout not available outside the filtered page")
	}
	for _, suffix := range []string{"?page=0", "?page_size=101", "?page=9223372036854775807", "?status=other", "?end_date=invalid", "?start_date=2026-01-02&end_date=2026-01-01"} {
		fetch(path+suffix, 400)
	}
	if db.Dialector.Name() == "sqlite" {
		exec("DROP TABLE ledger_journal")
		fetch("/api/ledger", 500)
		exec("DROP TABLE topup_orders")
		fetch(wallet, 500)
	}
}
