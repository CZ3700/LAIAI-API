package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestPGLedgerUpgradeProjection(t *testing.T) {
	query, err := os.ReadFile("../../../scripts/relay-conformance/history/ledger_snapshot.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"in_flight", "drained", "damaged"} {
		t.Run(phase, func(t *testing.T) {
			verifyLedgerUpgradeProjection(t, string(query), phase)
		})
	}
}

func verifyLedgerUpgradeProjection(t *testing.T, query, phase string) {
	t.Helper()
	db, upgrade := openPGProjectionFixture(t)
	read := func(want map[string]int) {
		t.Helper()
		var text string
		err := db.Transaction(func(tx *gorm.DB) error {
			return tx.Raw(query).Row().Scan(&text)
		}, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]int
		if json.Unmarshal([]byte(text), &got) != nil || !maps.Equal(got, want) {
			t.Fatal("incorrect ledger projection fields or counts")
		}
		t.Logf("ledger projection %s", text)
	}
	var unexpected string
	if err := db.Raw(query).Row().Scan(&unexpected); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("query must require a read-only transaction, err=%v", err)
	}
	expected := map[string]int{
		"version": 1, "account_rows": 0, "journal_rows": 0, "hold_rows": 0, "task_rows": 0,
		"active_holds": 0, "pending_tasks": 0, "missing_accounts": 0,
		"posted_drift": 0, "held_drift": 0, "invalid_holds": 0,
		"capture_mismatch": 0, "orphan_captures": 0, "task_binding": 0,
		"task_state": 0, "unbound_active_tasks": 0,
	}
	read(expected)
	var a, b, overage, running uint64
	err := db.Transaction(func(tx *gorm.DB) error {
		acc, err := ledger.EnsureAccount(tx, 88001, ledger.AccountUserCredit)
		if err != nil {
			return err
		}
		second, err := ledger.EnsureAccount(tx, 88002, ledger.AccountUserCredit)
		if err != nil {
			return err
		}
		a, b = acc.ID, second.ID
		_, _, err = ledger.Post(tx, ledger.PostInput{
			IdempotencyKey: "seed-private", AccountID: a, Kind: ledger.KindCredit, Delta: decimal.NewFromInt(60),
		})
		if err != nil {
			return err
		}
		for _, item := range []struct {
			id, state string
			cost      int64
		}{
			{"private-pending", "running", 0}, {"private-free", "succeeded", 0},
			{"private-failure", "failed", 0}, {"private-overage", "succeeded", 7},
		} {
			h, _, err := ledger.CreateHold(tx, ledger.HoldInput{
				IdempotencyKey: "task:" + item.id, AccountID: a, Amount: decimal.NewFromInt(5),
				RefType: "task", RefID: item.id,
			})
			if err != nil {
				return err
			}
			switch item.state {
			case "succeeded":
				_, err = ledger.SettleHoldExact(tx, h.ID, decimal.NewFromInt(item.cost), "task", item.id, "fixture")
				if item.cost > 0 {
					overage = h.ID
				}
			case "failed":
				err = ledger.Release(tx, h.ID)
			case "running":
				running = h.ID
			}
			if err != nil {
				return err
			}
			mediaSQL(t, tx, `INSERT INTO tasks (task_id,org_id,model,status,hold_id,hold_amount_usd)
				VALUES (?,88001,'fixture',?,?,5)`, item.id, item.state, h.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	expected["account_rows"] = 2
	expected["hold_rows"], expected["task_rows"] = 4, 4
	expected["journal_rows"] = 3 // credit, capture and separate overage debit
	expected["active_holds"], expected["pending_tasks"] = 1, 1

	switch phase {
	case "drained":
		if err := db.Transaction(func(tx *gorm.DB) error {
			mediaSQL(t, tx, "UPDATE tasks SET status='cancelled' WHERE hold_id=?", running)
			return ledger.Release(tx, running)
		}); err != nil {
			t.Fatal(err)
		}
		expected["active_holds"], expected["pending_tasks"] = 0, 0
	case "damaged":
		addHistoricalLedgerAnomalies(t, db, a, b, overage)
		expected["hold_rows"], expected["task_rows"], expected["journal_rows"] = 11, 8, 11
		expected["active_holds"], expected["missing_accounts"] = 3, 2
		expected["posted_drift"], expected["held_drift"] = 2, 1
		expected["invalid_holds"], expected["capture_mismatch"], expected["orphan_captures"] = 1, 3, 1
		expected["task_binding"], expected["task_state"], expected["unbound_active_tasks"] = 3, 1, 1
	}
	read(expected)
	version := upgrade()
	read(expected)
	t.Logf("0015 to %04d, read-only projection preserved all %d counts", version, len(expected)-1)
}

func addHistoricalLedgerAnomalies(t *testing.T, db *gorm.DB, a, b, overage uint64) {
	t.Helper()
	// Build damaged historical records in the test schema only. Equal and opposite
	// differences must remain visible per account, including 1e-8 and net zero.
	err := db.Transaction(func(tx *gorm.DB) error {
		mediaSQL(t, tx, `INSERT INTO ledger_journal
			(idempotency_key,account_id,kind,delta,balance_after,hold_id) VALUES
			('orphan-a',80001,'credit',1,1,NULL),('orphan-b',80001,'debit',-1,0,NULL),
			('tiny',?,'credit',0.00000001,1,NULL),
			('dangling',?,'capture',-0.00000001,0,81001),
			('duplicate',?,'capture',-5,0,?),('balance',?,'credit',5,5,NULL)`, a, b, b, overage, b)
		mediaSQL(t, tx, `INSERT INTO ledger_holds
			(id,idempotency_key,account_id,amount,status,captured_amount,ref_type,ref_id) VALUES
			(82001,'absent',80002,1,0,0,'usage','missing'),
			(82002,'stranded',?,0.00000001,0,0,'task','missing'),
			(82003,'cross',?,5,2,0,'task','private-cross'),
			(82004,'state',?,5,2,0,'task','private-state'),
			(82005,'broken',?,1,1,2,'usage','broken'),
			(82006,'wrong-id',?,1,2,0,'task','other'),
			(82007,'mislabelled',?,5,1,5,'usage','original')`, a, b, a, a, a, b)
		// Matching the amount with no net change cannot prove the reference.
		mediaSQL(t, tx, `INSERT INTO ledger_journal
			(idempotency_key,account_id,kind,delta,balance_after,hold_id,ref_type,ref_id) VALUES
			('same-amount',?,'capture',-5,0,82007,'usage','different'),
			('counterpart',?,'credit',5,5,NULL,'','')`, b, b)
		mediaSQL(t, tx, `INSERT INTO tasks (task_id,org_id,model,status,hold_id) VALUES
			('private-cross',88001,'fixture','failed',82003),
			('private-state',88001,'fixture','succeeded',82004),
			('private-missing',88001,'fixture','failed',84001),
			('private-wrong',88001,'fixture','failed',82006)`)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
