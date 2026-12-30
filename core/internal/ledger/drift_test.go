package ledger

import (
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestSweepStuckHoldsWithAccountDrift(t *testing.T) {
	db := setupDB(t)
	stale := seedAccount(t, db, 20, "50")
	healthy := seedAccount(t, db, 21, "50")
	// A legacy reservation never incremented held_amount. A later task's
	// legitimate hold is large enough that a blind release would succeed.
	for _, h := range []Hold{
		{AccountID: stale.ID, Amount: d("2"), RefType: "usage", IdempotencyKey: "old"},
		{AccountID: 900, Amount: d("3"), RefType: "usage", IdempotencyKey: "orphan"},
	} {
		if err := db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
	reserve := func(id uint64, key, ref string) {
		mustTx(t, db, func(tx *gorm.DB) error {
			_, _, err := CreateHold(tx, HoldInput{AccountID: id, Amount: d("8"), RefType: ref, IdempotencyKey: key})
			return err
		})
	}
	reserve(stale.ID, "stale-task", "task")
	reserve(healthy.ID, "healthy-task", "task")
	reserve(healthy.ID, "healthy-usage", "usage")
	for _, want := range []int{1, 0} {
		n, err := SweepStuckHolds(db, "usage", time.Now().UTC().Add(time.Hour), 1)
		if err != nil || n != want {
			t.Fatalf("released=%d want=%d err=%v", n, want, err)
		}
		for _, a := range []*Account{stale, healthy} {
			if got := reload(t, db, a.ID); !got.HeldAmount.Equal(d("8")) {
				t.Fatalf("account %d held=%s", a.ID, got.HeldAmount)
			}
		}
	}
	if d, err := CheckDrift(db); err != nil || len(d) != 2 || d[0].AccountID != stale.ID || d[0].MissingAccount || !d[1].MissingAccount || d[1].AccountID != 900 {
		t.Fatalf("manual review evidence=%+v err=%v", d, err)
	}
}

// 健康账本（hold→capture + post + 一个活跃 hold + 一个已 release 的 hold）→ 无漂移。
func TestCheckDriftClean(t *testing.T) {
	db := setupDB(t)
	acc := seedAccount(t, db, 1, "100")

	// hold 25 → capture 20（差额 5 自动解冻；journal -20）
	var h1 uint64
	mustTx(t, db, func(tx *gorm.DB) error {
		h, _, e := CreateHold(tx, HoldInput{IdempotencyKey: "h1", AccountID: acc.ID, Amount: d("25")})
		h1 = h.ID
		return e
	})
	mustTx(t, db, func(tx *gorm.DB) error { _, e := Capture(tx, h1, d("20"), ""); return e })
	// 直接过账一笔 credit
	mustTx(t, db, func(tx *gorm.DB) error {
		_, _, e := Post(tx, PostInput{IdempotencyKey: "c1", AccountID: acc.ID, Kind: KindCredit, Delta: d("10")})
		return e
	})
	// 一个仍活跃的 hold（应计入 held），一个 release 的 hold（不计入）
	var h3 uint64
	mustTx(t, db, func(tx *gorm.DB) error {
		_, _, e := CreateHold(tx, HoldInput{IdempotencyKey: "h2-active", AccountID: acc.ID, Amount: d("7")})
		return e
	})
	mustTx(t, db, func(tx *gorm.DB) error {
		h, _, e := CreateHold(tx, HoldInput{IdempotencyKey: "h3-rel", AccountID: acc.ID, Amount: d("3")})
		h3 = h.ID
		return e
	})
	mustTx(t, db, func(tx *gorm.DB) error { return Release(tx, h3) })

	// posted = 100 - 20 + 10 = 90；held = 仅活跃的 7
	if a := reload(t, db, acc.ID); !a.PostedBalance.Equal(d("90")) || !a.HeldAmount.Equal(d("7")) {
		t.Fatalf("precondition: posted=%s held=%s, want 90/7", a.PostedBalance, a.HeldAmount)
	}
	drifts, err := CheckDrift(db)
	if err != nil {
		t.Fatalf("CheckDrift: %v", err)
	}
	if len(drifts) != 0 {
		t.Fatalf("healthy ledger drift = %+v, want none", drifts)
	}
}

// 注入 posted 漂移（绕开本包直接 UPDATE 余额列，红线 1 违例）→ CheckDrift 必检出，且报出
// stored/derived 与漂移量。
func TestCheckDriftDetectsPostedTamper(t *testing.T) {
	db := setupDB(t)
	acc := seedAccount(t, db, 2, "50") // posted=50, journal Σ=50

	// 绕开 ledger 包，直接篡改余额列（模拟 bug / 越权写）
	if e := db.Exec(`UPDATE ledger_accounts SET posted_balance = 999 WHERE id = ?`, acc.ID).Error; e != nil {
		t.Fatal(e)
	}
	drifts, err := CheckDrift(db)
	if err != nil {
		t.Fatalf("CheckDrift: %v", err)
	}
	if len(drifts) != 1 {
		t.Fatalf("drift count = %d, want 1", len(drifts))
	}
	dft := drifts[0]
	if !dft.PostedStored.Equal(d("999")) || !dft.PostedDerived.Equal(d("50")) {
		t.Fatalf("posted stored/derived = %s/%s, want 999/50", dft.PostedStored, dft.PostedDerived)
	}
	if !dft.PostedDrift().Equal(d("949")) {
		t.Fatalf("posted drift = %s, want 949", dft.PostedDrift())
	}
}

// 注入 held 漂移（活跃 hold 与 held_amount 不一致）→ CheckDrift 必检出。
func TestCheckDriftDetectsHeldTamper(t *testing.T) {
	db := setupDB(t)
	acc := seedAccount(t, db, 3, "100")
	mustTx(t, db, func(tx *gorm.DB) error {
		_, _, e := CreateHold(tx, HoldInput{IdempotencyKey: "hx", AccountID: acc.ID, Amount: d("10")})
		return e
	})
	// 篡改 held（少冻结 4）
	if e := db.Exec(`UPDATE ledger_accounts SET held_amount = 6 WHERE id = ?`, acc.ID).Error; e != nil {
		t.Fatal(e)
	}
	drifts, err := CheckDrift(db)
	if err != nil {
		t.Fatalf("CheckDrift: %v", err)
	}
	if len(drifts) != 1 || !drifts[0].HeldStored.Equal(d("6")) || !drifts[0].HeldDerived.Equal(d("10")) {
		t.Fatalf("held drift = %+v, want stored 6 derived 10", drifts)
	}
}

func mustTx(t *testing.T, db *gorm.DB, fn func(tx *gorm.DB) error) {
	t.Helper()
	if err := db.Transaction(fn); err != nil {
		t.Fatalf("tx: %v", err)
	}
}

// Only the journal and active holds take part in the two balance equations.
// Include accounts appearing solely in either aggregate and preserve net-zero groups.
func TestCheckDriftMissingAccounts(t *testing.T) {
	db := setupDB(t)
	seedAccount(t, db, 1, "50")
	for _, j := range []JournalEntry{
		{IdempotencyKey: "orphan-1", AccountID: 12, Delta: d("5"), Kind: KindCredit},
		{IdempotencyKey: "orphan-2", AccountID: 12, Delta: d("-5"), Kind: KindDebit},
		{IdempotencyKey: "orphan-3", AccountID: 11, Delta: d("2.25"), Kind: KindCredit},
	} {
		if err := db.Create(&j).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []Hold{
		{IdempotencyKey: "orphan-h1", AccountID: 11, Amount: d("2")},
		{IdempotencyKey: "orphan-h2", AccountID: 10, Amount: d("0.25")},
		{IdempotencyKey: "orphan-h3", AccountID: 10, Amount: d("1.5")},
		{IdempotencyKey: "orphan-h4", AccountID: 10, Amount: d("1.5"), Status: HoldReleased},
		{IdempotencyKey: "orphan-h5", AccountID: 13, Amount: d("3"), Status: HoldReleased},
	} {
		if err := db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		got, err := CheckDrift(db)
		if err != nil || len(got) != 3 {
			t.Fatalf("missing accounts %+v err=%v", got, err)
		}
		for i, want := range []struct {
			id           uint64
			posted, held string
		}{{10, "0", "1.75"}, {11, "2.25", "2"}, {12, "0", "0"}} {
			g := got[i]
			if !g.MissingAccount || g.AccountID != want.id || !g.PostedDerived.Equal(d(want.posted)) || !g.HeldDerived.Equal(d(want.held)) {
				t.Fatalf("missing account %d: %+v", want.id, g)
			}
		}
	}
}
