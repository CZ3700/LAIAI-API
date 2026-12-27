//go:build unix && g4restart

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Keep the normal failure verdict, even if an independent inspection after
// drain can explain a quota/log difference with a specific durable receipt.
func TestG4SoakCommitDiagnostics(t *testing.T) {
	for _, tc := range []rtCommitScenario{
		{"committed_unread", false, true, "unavailable"},
		{"commit_rolled_back", true, true, ""},
		{"visibility_restored", false, true, "visibility"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := exerciseM13CommitReply(t, tc)
			hotRequire(t, r.peer.Transaction(func(tx *gorm.DB) error {
				h, _, err := ledger.CreateHoldSharded(tx, r.org, ledger.AccountUserCredit, "cancelled", ledger.HoldInput{
					IdempotencyKey: "drill-release", Amount: decimal.NewFromInt(1), RefType: "relay", RefID: "cancelled",
				})
				if err != nil {
					return err
				}
				return ledger.Release(tx, h.ID)
			}))
			dir := t.TempDir()
			soakFailure(t, dir, r.peer)
			buf, err := os.ReadFile(filepath.Join(dir, "reconciliation.json"))
			hotRequire(t, err)
			var stats map[string]int64
			hotRequire(t, json.Unmarshal(buf, &stats))
			want := map[string]int64{"uncertain": 1, "commit_pending": 1, "released_holds": 1, "late_receipts": 0, "remaining_quota_mismatch": 0,
				"readbacks": 5, "captured_turns": 1, "inconsistent_captures": 0}
			switch {
			case tc.rollback:
				want["captured_turns"] = 0
			case tc.probe == "visibility":
				want["readbacks"], want["uncertain"], want["commit_pending"] = 0, 0, 0
			default:
				want["late_receipts"] = 1
			}
			for k, expected := range want {
				if got, ok := stats[k]; !ok || got != expected {
					t.Errorf("%s got %d (present %t) want %d", k, got, ok, expected)
				}
			}
			if tc.probe == "unavailable" {
				// A different turn or amount cannot explain this key's difference.
				for _, field := range []string{"sequence", "expected_usd"} {
					t.Run(field, func(t *testing.T) {
						tx := r.peer.Begin()
						hotRequire(t, tx.Error)
						defer tx.Rollback()
						hotRequire(t, tx.Exec(`UPDATE logs SET response_content=jsonb_set(response_content::jsonb,
							ARRAY['pending_settlement',?::text],'8765'::jsonb)::text WHERE error_brief='billing_unknown'`, field).Error)
						var changed struct{ LateReceipts, RemainingQuotaMismatch int64 }
						hotRequire(t, tx.Raw(soakFailureSQL).Scan(&changed).Error)
						if changed.LateReceipts != 0 || changed.RemainingQuotaMismatch != 1 {
							t.Errorf("mismatched %s still credited: %+v", field, changed)
						}
					})
				}
			}
		})
	}
}
