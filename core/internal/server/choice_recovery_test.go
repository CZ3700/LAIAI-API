//go:build relayrecovery

package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
)

// A separate recovery experiment preserves the original immediate sequence
// verdict. It never changes breaker thresholds, clocks or channel state.
func TestR08ChoiceCircuitRecovery(t *testing.T) {
	t.Run("standby", func(t *testing.T) { verifyChoiceRecovery(t, true) })
	t.Run("cooldown", func(t *testing.T) { verifyChoiceRecovery(t, false) })
}

func verifyChoiceRecovery(t *testing.T, withStandby bool) {
	const good = `{"id":"choice","object":"chat.completion","model":"fx-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"healthy"}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`
	const marker = `{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"untrusted"}}`
	bad := []string{
		`{"choices":[]}`,
		fmt.Sprintf(`{"choices":[%s,%s]}`, marker, strings.Replace(marker, "index\":0", "index\":1", 1)),
		fmt.Sprintf(`{"choices":[%s]}`, strings.Replace(marker, "index\":0", "index\":1", 1)),
		fmt.Sprintf(`{"choices":[%s]}`, strings.Replace(marker, `"stop"`, `null`, 1)),
		fmt.Sprintf(`{"choices":[%s],"error":{"type":"upstream_error","message":"fixture-failure"}}`, marker),
	}
	probing, release := make(chan struct{}), make(chan struct{})
	var sends, standby atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		n := int(sends.Add(1))
		if n <= len(bad) {
			fmt.Fprint(w, bad[n-1])
			return
		}
		if n == len(bad)+1 && !withStandby {
			close(probing)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
				return
			}
		}
		fmt.Fprint(w, good)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	digest := f.publish(t, f.singleChoicePackage(t, false, nil), "")
	f.switchVersion(t, digest, "activate", 0, 200)
	run := func() *httptest.ResponseRecorder { return f.chat(t, "", textInput()) }
	for i := range bad {
		w := run()
		if w.Code < 400 || sends.Load() != int32(i+1) || strings.Contains(w.Body.String(), "untrusted") {
			t.Fatalf("invalid #%d status=%d sent=%d", i+1, w.Code, sends.Load())
		}
	}
	opened := time.Now()
	blocked := run()
	after, _ := strconv.Atoi(blocked.Header().Get("Retry-After"))
	t.Logf("open code=%d sends=%d retry_after=%d", blocked.Code, sends.Load(), after)
	if blocked.Code != 503 || sends.Load() != 5 || after < 1 || after > 30 {
		t.Fatal("incorrect circuit response")
	}
	assertPaid := func(completed int64) {
		t.Helper()
		want := decimal.NewFromInt(10).Sub(decimal.New(completed*5, -6))
		posted, held, err := ledger.OrgBalances(f.db, f.org, ledger.AccountUserCredit)
		var n int64
		if e := f.db.Table("ledger_journal").Where("kind='capture'").Count(&n).Error; e != nil {
			t.Fatal(e)
		}
		if err != nil || !posted.Equal(want) || !held.IsZero() || n != completed {
			t.Fatalf("paid=%d posted=%s held=%s captures=%d err=%v", completed, posted, held, n, err)
		}
	}
	assertPaid(0)
	healthy := func(w *httptest.ResponseRecorder, label string) {
		t.Helper()
		if w.Code != 200 || !strings.Contains(w.Body.String(), label) || w.Header().Get("Retry-After") != "" {
			t.Fatalf("expected %s status=%d retry_after_set=%t", label, w.Code, w.Header().Get("Retry-After") != "")
		}
	}
	if withStandby {
		spare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			standby.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, strings.Replace(good, "healthy", "standby", 1))
		}))
		defer spare.Close()
		w, channel := f.srv.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
			"name": "standby", "provider": "fixture", "base_url": spare.URL, "api_key": "backup-local", "models": []string{"fx-model"},
		})
		if w.Code != 201 {
			t.Fatalf("create standby=%d", w.Code)
		}
		f.post(t, digest, "activate", map[string]any{"org_id": f.org, "channel_id": channel["id"], "model": "fx-model", "expected_revision": 0, "rollout_bps": 10000}, 200)
		healthy(run(), "standby")
		if sends.Load() != 5 || standby.Load() != 1 {
			t.Fatalf("primary=%d spare=%d", sends.Load(), standby.Load())
		}
		assertPaid(1)
		t.Log("standby code=200 primary=5 standby=1 captures=1 active=0")
		return
	}
	time.Sleep(time.Until(opened.Add(30*time.Second + 200*time.Millisecond)))
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- run() }()
	select {
	case <-probing:
	case w := <-first:
		t.Fatalf("probe missing status=%d", w.Code)
	case <-time.After(3 * time.Second):
		t.Fatal("probe timed out")
	}
	second := run()
	close(release)
	healthy(<-first, "healthy")
	if second.Code != 503 || sends.Load() != 6 {
		t.Fatalf("competing probe code=%d sends=%d", second.Code, sends.Load())
	}
	healthy(run(), "healthy")
	if sends.Load() != 7 {
		t.Fatal("incorrect recovery dispatch count")
	}
	assertPaid(2)
	t.Log("cooldown probe=200 concurrent=503 next=200 primary=7 captures=2 active=0")
}
