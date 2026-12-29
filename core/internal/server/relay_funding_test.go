package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/migrate"
)

// A fresh organization has no account row. A failed first hold must not leave
// a usable account hint for a second request, even if the account insert
// rolled back. The same process must accept a later, genuinely funded call.
func TestRelayFundingAfterRepeated402(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		app, _ := setupRelayServer(t)
		checkRepeatedRejection(t, app)
	})
	t.Run("postgres", func(t *testing.T) {
		db := openIsolatedPGTestDB(t)
		if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
			t.Fatal(err)
		}
		mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
		checkRepeatedRejection(t, mediaServer(t, db, "all"))
	})
}

func checkRepeatedRejection(t *testing.T, app *gin999) {
	t.Helper()
	db := app.srv.db
	var sent atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"cmpl-credit","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"received"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`)
	}))
	t.Cleanup(up.Close)
	setupChannelAndPrice(t, app, up.URL)
	key, org := seedUserWithCredit(t, app, "funding@example.com", "")
	var accounts int64
	if err := db.Model(&ledger.Account{}).Where("org_id=? AND type=?", uint64(org), ledger.AccountUserCredit).Count(&accounts).Error; err != nil || accounts != 0 {
		t.Fatalf("fixture must start with no credit account: count=%d err=%v", accounts, err)
	}
	post := func() int {
		w, _ := app.do(t, http.MethodPost, "/v1/chat/completions", key, map[string]any{
			"model": "test-model", "messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		return w.Code
	}
	for attempt := 1; attempt <= 3; attempt++ {
		code := post()
		var n struct{ Holds, Debits int64 }
		if err := db.Raw(`SELECT (SELECT COUNT(*) FROM ledger_holds) AS holds,
			(SELECT COUNT(*) FROM ledger_journal WHERE kind IN ('capture','debit')) AS debits`).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if code != http.StatusPaymentRequired || sent.Load() != 0 || n.Holds != 0 || n.Debits != 0 {
			t.Fatalf("unfunded attempt %d: status=%d sends=%d holds=%d debits=%d", attempt, code, sent.Load(), n.Holds, n.Debits)
		}
	}
	grantCredit(t, app, org, "10", "after-repeated-rejection")
	if code := post(); code != http.StatusOK || sent.Load() != 1 {
		t.Fatalf("funded call: status=%d total sends=%d", code, sent.Load())
	}
	var holds []ledger.Hold
	if err := db.Find(&holds).Error; err != nil {
		t.Fatal(err)
	}
	cost := decimal.RequireFromString("0.005")
	if len(holds) != 1 || holds[0].Status != ledger.HoldCaptured || !holds[0].CapturedAmount.Equal(cost) {
		t.Fatal("expected only the funded call to capture 0.005")
	}
	var charges []ledger.JournalEntry
	if err := db.Where("kind IN ?", []string{ledger.KindCapture, ledger.KindDebit}).Find(&charges).Error; err != nil {
		t.Fatal(err)
	}
	if len(charges) != 1 || charges[0].Kind != ledger.KindCapture || !charges[0].Delta.Equal(cost.Neg()) ||
		charges[0].AccountID != holds[0].AccountID || charges[0].HoldID == nil || *charges[0].HoldID != holds[0].ID {
		t.Fatal("expected one matching journal debit for the funded call")
	}
	var account ledger.Account
	if err := db.Where("id=? AND org_id=? AND type=?", holds[0].AccountID, uint64(org), ledger.AccountUserCredit).Take(&account).Error; err != nil {
		t.Fatal(err)
	}
	if !account.PostedBalance.Equal(decimal.RequireFromString("9.995")) || !account.HeldAmount.IsZero() {
		t.Fatalf("funded balance=%s held=%s", account.PostedBalance, account.HeldAmount)
	}
	if drifts, err := ledger.CheckDrift(db); err != nil || len(drifts) != 0 {
		t.Fatalf("ledger drift count=%d err=%v", len(drifts), err)
	}
}
