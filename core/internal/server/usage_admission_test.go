package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"gorm.io/gorm"
)

func TestUsageAdmissionUntilFunded(t *testing.T) {
	srv, db := setupRelayServer(t)
	checkUsageAdmission(t, srv, db)
}

func TestPGUsageAdmissionUntilFunded(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES ('email_verification_enabled','false')
		ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	checkUsageAdmission(t, mediaServer(t, db, "all"), db)
}

func checkUsageAdmission(t *testing.T, srv *gin999, db *gorm.DB) {
	t.Helper()
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-admission","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":10}}`))
	}))
	t.Cleanup(up.Close)
	setupChannelAndPrice(t, srv, up.URL)
	key, org := seedUserWithCredit(t, srv, "usage-admission@example.com", "")
	request := func() int {
		w, _ := srv.do(t, "POST", "/v1/chat/completions", key, map[string]any{
			"model": "test-model", "messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		return w.Code
	}
	for i := range 3 {
		if code := request(); code != http.StatusPaymentRequired || calls.Load() != 0 {
			t.Errorf("empty attempt %d returned %d with %d upstream calls", i+1, code, calls.Load())
		}
	}
	var count int64
	if err := db.Model(&ledger.Hold{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("holds for declined requests=%d err=%v", count, err)
	}
	grantCredit(t, srv, org, "10", "usage-admission")
	if code := request(); code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("funded request returned %d with %d upstream calls", code, calls.Load())
	}
	if err := db.Model(&ledger.Hold{}).Where("status=? AND captured_amount>0", ledger.HoldCaptured).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("captures after funding=%d err=%v", count, err)
	}
	if d, err := ledger.CheckDrift(db); err != nil || len(d) != 0 {
		t.Fatalf("ledger drift=%d err=%v", len(d), err)
	}
}
