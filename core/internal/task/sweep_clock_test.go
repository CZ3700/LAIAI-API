package task

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Keep the stored offset independent of the sweeper clock. The second pass
// covers equality at the cutoff and a one-microsecond move past it.
func TestLegacySweepAbsoluteDeadline(t *testing.T) {
	east := time.FixedZone("east", 8*3600)
	west := time.FixedZone("west", -7*3600)
	for _, tc := range []struct {
		name           string
		stored, worker *time.Location
	}{
		{"utc-east", time.UTC, east}, {"east-west", east, west}, {"west-utc", west, time.UTC}, {"utc", time.UTC, time.UTC},
	} {
		for _, kind := range []string{"bind", "run"} {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				db := openCascadeTestDB(t)
				s := NewService(db, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
				s.CallbackBindTimeout = 15 * time.Minute
				s.TaskTimeout = 30 * time.Minute
				started := time.Date(2026, 12, 31, 23, 59, 59, 123400000, time.UTC)
				now := started.In(tc.worker)
				s.Now = func() time.Time { return now }
				ttl := s.TaskTimeout
				tk := Task{TaskID: "offset-task", OrgID: 1, Model: "local-video", ChannelID: 1, Provider: "volcengine", Status: StatusRunning, UpstreamTaskID: "known", SubmittedAt: started.In(tc.stored), HoldAmountUSD: decimal.NewFromInt(2)}
				if kind == "bind" {
					ttl = s.CallbackBindTimeout
					tk.UpstreamTaskID = ""
				}
				err := db.Transaction(func(tx *gorm.DB) error {
					a, err := ledger.EnsureAccount(tx, tk.OrgID, ledger.AccountUserCredit)
					if err != nil {
						return err
					}
					_, _, err = ledger.Post(tx, ledger.PostInput{AccountID: a.ID, Kind: ledger.KindCredit, Delta: decimal.NewFromInt(10), IdempotencyKey: "clock-credit"})
					if err != nil {
						return err
					}
					h, _, err := ledger.CreateHold(tx, ledger.HoldInput{AccountID: a.ID, Amount: tk.HoldAmountUSD, RefType: "task", RefID: tk.TaskID, IdempotencyKey: "offset-hold"})
					if err != nil {
						return err
					}
					tk.HoldID = h.ID
					return tx.Create(&tk).Error
				})
				if err != nil {
					t.Fatal(err)
				}
				for _, elapsed := range []time.Duration{0, ttl - time.Microsecond, ttl, ttl + time.Microsecond, ttl + time.Hour} {
					now = started.Add(elapsed).In(tc.worker)
					s.sweepTimedOut()
					var got Task
					var hold ledger.Hold
					if err := db.First(&got, tk.ID).Error; err != nil {
						t.Fatal(err)
					}
					if err := db.First(&hold, tk.HoldID).Error; err != nil {
						t.Fatal(err)
					}
					status, held := StatusRunning, ledger.HoldActive
					if elapsed > ttl {
						status, held = StatusFailed, ledger.HoldReleased
					}
					if got.Status != status || hold.Status != held || !got.SubmittedAt.Equal(started) {
						t.Fatalf("elapsed=%v status=%s hold=%d want %s/%d submitted=%v", elapsed, got.Status, hold.Status, status, held, got.SubmittedAt)
					}
				}
				if d, err := ledger.CheckDrift(db); err != nil || len(d) != 0 {
					t.Fatalf("drift=%+v err=%v", d, err)
				}
			})
		}
	}
}
