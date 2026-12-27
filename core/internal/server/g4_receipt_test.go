//go:build unix && g4restart

package server

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/shopspring/decimal"
)

// Run against the peer connection after the recorder and websocket have
// stopped. Mutations below live only in the disposable test transaction.
func TestG4ReadOnlyReceipt(t *testing.T) {
	raw, err := os.ReadFile("../../../scripts/relay-conformance/soak/receipt.sql")
	hotRequire(t, err)
	for _, tc := range []rtCommitScenario{
		{"commit_late", false, true, "unavailable"},
		{"commit_rolled_back", true, true, ""},
		{"already_confirmed", false, true, "visibility"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := exerciseM13CommitReply(t, tc)
			pool, err := r.peer.DB()
			hotRequire(t, err)
			var request string
			var key uint64
			hotRequire(t, pool.QueryRowContext(t.Context(),
				"SELECT request_id,api_key_id FROM logs WHERE org_id=$1 AND modality='realtime'", r.org).Scan(&request, &key))
			check := func(t *testing.T, tx *sql.Tx, wantDelivery string, org, keyID uint64, req string, seq int) {
				t.Helper()
				var capture, logged, used decimal.Decimal
				var delivery string
				err := tx.QueryRowContext(t.Context(), string(raw), org, keyID, req, seq).Scan(&capture, &logged, &used, &delivery)
				if wantDelivery == "" {
					if !errors.Is(err, sql.ErrNoRows) {
						t.Fatalf("expected no affirmative receipt, got %v", err)
					}
					return
				}
				hotRequire(t, err)
				if !capture.Equal(decimal.RequireFromString("3.04")) || !logged.IsZero() || !used.Equal(capture) || delivery != wantDelivery {
					t.Errorf("unexpected values %v %v %v %q", capture, logged, used, delivery)
				}
			}
			tx, err := pool.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
			hotRequire(t, err)
			defer tx.Rollback()
			if tc.probe != "unavailable" {
				check(t, tx, "", r.org, key, request, 1)
				return
			}
			check(t, tx, "none", r.org, key, request, 1)
			check(t, tx, "", r.org+1, key, request, 1)
			check(t, tx, "", r.org, key+1, request, 1)
			check(t, tx, "", r.org, key, request+"x", 1)
			check(t, tx, "", r.org, key, request, 2)
			hotRequire(t, tx.Rollback())

			t.Run("turn_and_sequence_differ", func(t *testing.T) {
				tx, err := pool.BeginTx(t.Context(), nil)
				hotRequire(t, err)
				defer tx.Rollback()
				for _, stmt := range []string{
					"UPDATE invocation_attempts SET attempt=2, delivery='partial' WHERE operation='turn'",
					"UPDATE logs SET response_content=jsonb_set(response_content::jsonb,'{pending_settlement,turn}','2')::text",
					"SET TRANSACTION READ ONLY",
				} {
					_, err = tx.ExecContext(t.Context(), stmt)
					hotRequire(t, err)
				}
				check(t, tx, "partial", r.org, key, request, 1)
				check(t, tx, "", r.org, key, request, 2)
			})

			changes := []struct{ name, sql string }{
				{"writable", ""},
				{"conflicting_delivery", `INSERT INTO invocation_attempts
                    SELECT (jsonb_populate_record(NULL::invocation_attempts,to_jsonb(a) || '{"event_seq":9,"delivery":"delivered"}')).*
                    FROM invocation_attempts a WHERE operation='turn'`},
				{"delivered", "UPDATE invocation_attempts SET delivery='delivered' WHERE operation='turn'"},
				{"wrong_turn", "UPDATE invocation_attempts SET attempt=42 WHERE operation='turn'"},
				{"lost_content", "UPDATE logs SET response_content=''"},
				{"malformed", "UPDATE logs SET response_content='{'"},
				{"duplicate_metadata", `UPDATE logs SET response_content='{"pending_settlement":null,'||substr(response_content,2)`},
				{"other_stage", `UPDATE logs SET response_content=jsonb_set(response_content::jsonb,'{pending_settlement,stage}','"quota"')::text`},
				{"wrong_charge", `UPDATE logs SET response_content=jsonb_set(response_content::jsonb,'{pending_settlement,expected_usd}','"3.05"')::text`},
				{"false_sequence", `UPDATE logs SET response_content=jsonb_set(response_content::jsonb,'{pending_settlement,sequence}','"1"')::text`},
				{"released", "UPDATE ledger_holds SET status=2 WHERE ref_type='realtime'"},
				{"binding", "UPDATE ledger_holds SET ref_id='wrong' WHERE ref_type='realtime'"},
				{"amount", "UPDATE ledger_journal SET delta=0 WHERE ref_type='realtime'"},
				{"duplicate_capture", `INSERT INTO ledger_journal (idempotency_key, account_id, kind, delta, balance_after, hold_id, ref_type, ref_id)
                    SELECT 'extra',account_id,kind,delta,balance_after,hold_id,ref_type,ref_id FROM ledger_journal WHERE ref_type='realtime' AND kind='capture'`},
			}
			for _, change := range changes {
				t.Run(change.name, func(t *testing.T) {
					tx, err := pool.BeginTx(t.Context(), nil)
					hotRequire(t, err)
					defer tx.Rollback()
					if change.sql != "" {
						result, err := tx.ExecContext(t.Context(), change.sql)
						hotRequire(t, err)
						rows, err := result.RowsAffected()
						hotRequire(t, err)
						if rows != 1 {
							t.Fatalf("fixture changed %d rows", rows)
						}
						_, err = tx.ExecContext(t.Context(), "SET TRANSACTION READ ONLY")
						hotRequire(t, err)
					}
					check(t, tx, "", r.org, key, request, 1)
				})
			}
		})
	}
}
