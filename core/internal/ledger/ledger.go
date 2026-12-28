// Package ledger 是 LAIAI-NEXT 的资金事实源（设计文档 §4.5）。
//
// 不变量（平台红线，见 docs/整体架构设计.md §5.1）：
//  1. 余额永不直接 UPDATE —— posted_balance/held_amount 只能由本包在过账时派生更新。
//  2. 所有资金动作必须在调用方事务 tx 内完成，journal 同写；本包任何 error 都必须导致上层回滚。
//  3. 幂等由 UNIQUE(idempotency_key) 兜底：重复请求返回首次结果，不重复记账。
//  4. journal append-only，无 UPDATE/DELETE 路径。
//
// 三原语：Hold（冻结）→ Capture（按实际用量结算）→ Release（解冻）。
// 直接过账（充值/grant 等）走 Post。available = posted_balance - held_amount。
//
// journal 生命周期口径（哪些原语写 journal、哪些只动余额列）——这是漂移自检的前提：
//   - Post                写 1 条 journal（credit/debit/grant/expire），改 posted_balance。
//   - CreateHold          不写 journal；只 +held_amount（冻结是预留，非过账）。
//   - Capture(actual>0)   写 1 条 KindCapture(delta=-actual)，改 posted_balance；并 -整笔 held。
//   - Capture(actual==0)  不写 journal；只 -整笔 held（纯解冻，无消费）。
//   - Release             不写 journal；只 -整笔 held。
//
// 由此得两条对账恒等式（CheckDrift 巡检；设计 §4.5）：
//
//	(A) posted_balance == Σ journal.delta            （append-only，过账唯一来源）
//	(B) held_amount    == Σ holds.amount WHERE status=Active （仅活跃冻结占用）
//
// 任一不成立即资金漂移——只可能源于绕开本包写余额、或局部写入损坏，必须告警人工裁定。
package ledger

import (
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"sync"
	"time"
	"weak"

	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	orgMetaCacheTTL    = 60 * time.Second
	orgMetaCacheShards = 16
)

type orgMetaKey struct {
	dbPtr   weak.Pointer[sql.DB]
	orgID   uint64
	accType string
}

type orgMetaEntry struct {
	shardCount int
	accounts   map[int]uint64
	expiresAt  time.Time
}

type orgMetaShard struct {
	mu      sync.RWMutex
	entries map[orgMetaKey]*orgMetaEntry
}

var orgMetaShards [orgMetaCacheShards]orgMetaShard

func orgShardBucket(orgID uint64) *orgMetaShard {
	return &orgMetaShards[orgID%orgMetaCacheShards]
}

func sqlDBFromGorm(tx *gorm.DB) *sql.DB {
	if tx == nil {
		return nil
	}
	sdb, err := tx.DB()
	if err != nil {
		return nil
	}
	return sdb
}

func getOrgMetaCached(tx *gorm.DB, orgID uint64, accType string) (int, uint64, bool) {
	sdb := sqlDBFromGorm(tx)
	if sdb == nil {
		return 0, 0, false
	}
	sh := orgShardBucket(orgID)
	key := orgMetaKey{dbPtr: weak.Make(sdb), orgID: orgID, accType: accType}
	now := time.Now()

	sh.mu.RLock()
	e := sh.entries[key]
	if e != nil && e.shardCount > 0 && now.Before(e.expiresAt) {
		n := e.shardCount
		var acc0 uint64
		if n <= 1 && e.accounts != nil {
			acc0 = e.accounts[0]
		}
		sh.mu.RUnlock()
		return n, acc0, true
	}
	sh.mu.RUnlock()
	return 0, 0, false
}

func getOrgShardAccountCached(tx *gorm.DB, orgID uint64, accType string, shard int) uint64 {
	sdb := sqlDBFromGorm(tx)
	if sdb == nil {
		return 0
	}
	sh := orgShardBucket(orgID)
	key := orgMetaKey{dbPtr: weak.Make(sdb), orgID: orgID, accType: accType}
	now := time.Now()

	sh.mu.RLock()
	e := sh.entries[key]
	if e != nil && now.Before(e.expiresAt) && e.accounts != nil {
		id := e.accounts[shard]
		sh.mu.RUnlock()
		return id
	}
	sh.mu.RUnlock()
	return 0
}

func putOrgMetaCached(tx *gorm.DB, orgID uint64, accType string, shardCount, shard int, accID uint64) {
	sdb := sqlDBFromGorm(tx)
	if sdb == nil || orgID == 0 || accType == "" {
		return
	}
	sh := orgShardBucket(orgID)
	key := orgMetaKey{dbPtr: weak.Make(sdb), orgID: orgID, accType: accType}
	now := time.Now()

	sh.mu.Lock()
	if sh.entries == nil {
		sh.entries = make(map[orgMetaKey]*orgMetaEntry)
	}
	if len(sh.entries) > 256 {
		for k, v := range sh.entries {
			if k.dbPtr.Value() == nil || !now.Before(v.expiresAt) {
				delete(sh.entries, k)
			}
		}
	}
	e := sh.entries[key]
	if e == nil || !now.Before(e.expiresAt) {
		e = &orgMetaEntry{
			shardCount: shardCount,
			accounts:   make(map[int]uint64),
			expiresAt:  now.Add(orgMetaCacheTTL),
		}
		sh.entries[key] = e
	}
	if shardCount > 0 {
		e.shardCount = shardCount
	}
	if accID != 0 {
		if e.accounts == nil {
			e.accounts = make(map[int]uint64)
		}
		e.accounts[shard] = accID
	}
	sh.mu.Unlock()
}

// InvalidateOrgMetaCache removes cached shard/account metadata for orgID on db.
func InvalidateOrgMetaCache(db *gorm.DB, orgID uint64) {
	sdb := sqlDBFromGorm(db)
	if sdb == nil || orgID == 0 {
		return
	}
	sh := orgShardBucket(orgID)
	wp := weak.Make(sdb)
	sh.mu.Lock()
	for _, typ := range []string{AccountUserCredit, AccountUserCommission, AccountOrgMargin, AccountPlatformRevenue} {
		delete(sh.entries, orgMetaKey{dbPtr: wp, orgID: orgID, accType: typ})
	}
	sh.mu.Unlock()
}

// 账户类型
const (
	AccountUserCredit      = "user_credit"
	AccountUserCommission  = "user_commission"
	AccountOrgMargin       = "org_margin"
	AccountPlatformRevenue = "platform_revenue"
)

// journal kind
const (
	KindCredit  = "credit"
	KindDebit   = "debit"
	KindCapture = "capture"
	KindGrant   = "grant"  // 订阅周期授予（设计 §4.6，原语 M0 预留）
	KindExpire  = "expire" // 订阅到期回收
)

// hold status
const (
	HoldActive   int8 = 0
	HoldCaptured int8 = 1
	HoldReleased int8 = 2
)

var (
	ErrInsufficientBalance = errors.New("ledger: insufficient available balance")
	ErrAccountBinding      = errors.New("ledger: account binding changed during reservation")
	ErrHoldNotActive       = errors.New("ledger: hold is not active")
	ErrCaptureExceedsHold  = errors.New("ledger: capture amount exceeds hold amount")
	ErrInvalidInput        = errors.New("ledger: invalid input")
)

type Account struct {
	ID            uint64          `gorm:"primaryKey"`
	OrgID         uint64          `gorm:"column:org_id"`
	Type          string          `gorm:"column:type"`
	Shard         int             `gorm:"column:shard"` // 账户分片号（0=主分片；规模化方案B）。默认 0=逻辑单账户。
	PostedBalance decimal.Decimal `gorm:"column:posted_balance"`
	HeldAmount    decimal.Decimal `gorm:"column:held_amount"`
}

func (Account) TableName() string { return "ledger_accounts" }

// AccountShardConfig maps org credit_shards onto organizations.
type AccountShardConfig struct {
	OrgID      uint64 `gorm:"column:id;primaryKey"`
	Type       string `gorm:"-"`
	ShardCount int    `gorm:"column:credit_shards"`
}

func (AccountShardConfig) TableName() string { return "organizations" }

// Available 返回可用余额（posted - held）。
func (a *Account) Available() decimal.Decimal { return a.PostedBalance.Sub(a.HeldAmount) }

type JournalEntry struct {
	ID             uint64          `gorm:"primaryKey"`
	IdempotencyKey string          `gorm:"column:idempotency_key"`
	AccountID      uint64          `gorm:"column:account_id"`
	Kind           string          `gorm:"column:kind"`
	Delta          decimal.Decimal `gorm:"column:delta"`
	BalanceAfter   decimal.Decimal `gorm:"column:balance_after"`
	HoldID         *uint64         `gorm:"column:hold_id"`
	RefType        string          `gorm:"column:ref_type"`
	RefID          string          `gorm:"column:ref_id"`
	Reason         string          `gorm:"column:reason"`
}

func (JournalEntry) TableName() string { return "ledger_journal" }

type Hold struct {
	ID             uint64          `gorm:"primaryKey"`
	IdempotencyKey string          `gorm:"column:idempotency_key"`
	AccountID      uint64          `gorm:"column:account_id"`
	Amount         decimal.Decimal `gorm:"column:amount"`
	CapturedAmount decimal.Decimal `gorm:"column:captured_amount"`
	Status         int8            `gorm:"column:status"`
	RefType        string          `gorm:"column:ref_type"`
	RefID          string          `gorm:"column:ref_id"`
}

func (Hold) TableName() string { return "ledger_holds" }

// EnsureAccount 取出（或创建）org 的某类型账户的**主分片(shard=0)**。幂等：UNIQUE(org_id,type,shard)。
//
// 🚨 分片表上 (org_id,type) 不再唯一（uk_account_org_type_shard），故必须显式钉 shard=0——否则
// `First WHERE org_id AND type` 在 N>1 时非确定命中任意分片（admin override 据此算 delta 会严重订偏，
// 对抗评审 high）。充值/grant/admin-override-base 等「逻辑账户级」写都入主分片；hold 走 CreateHoldSharded 选片。
func EnsureAccount(tx *gorm.DB, orgID uint64, accType string) (*Account, error) {
	if orgID == 0 || accType == "" {
		return nil, fmt.Errorf("%w: orgID/accType required", ErrInvalidInput)
	}
	return ensureAccountAt(tx, orgID, accType, 0)
}

// ensureAccountAt 取出/创建指定分片的账户行（三元唯一键幂等）。
func ensureAccountAt(tx *gorm.DB, orgID uint64, accType string, shard int) (*Account, error) {
	acc := &Account{OrgID: orgID, Type: accType, Shard: shard}
	err := tx.Where("org_id = ? AND type = ? AND shard = ?", orgID, accType, shard).First(acc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// A duplicate insert aborts a PostgreSQL transaction. Let the
		// unique key arbitrate concurrent first use, then re-read the winner.
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(acc)
		if created.Error != nil {
			return nil, created.Error
		}
		if created.RowsAffected != 0 {
			// An enclosing transaction may still roll back the new ID. Only
			// publish hints on a successful lookup of an existing account.
			return acc, nil
		}
		err = tx.Where("org_id = ? AND type = ? AND shard = ?", orgID, accType, shard).First(acc).Error
	}
	if err != nil {
		return nil, err
	}
	putOrgMetaCached(tx, orgID, accType, 0, shard, acc.ID)
	return acc, nil
}

// shardCountFor 返回 (org,type) 的分片数（无配置=1）。
func shardCountFor(tx *gorm.DB, orgID uint64, accType string) (int, error) {
	if accType != AccountUserCredit {
		return 1, nil
	}
	var row struct {
		ShardCount int `gorm:"column:credit_shards"`
	}
	err := tx.Table("organizations").Select("credit_shards").Where("id = ?", orgID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	if row.ShardCount < 1 {
		return 1, nil
	}
	return row.ShardCount, nil
}

// shardForKey 确定性哈希选片（同 key 总落同片）。幂等仍由 UNIQUE(idempotency_key) 全表兜底，与此无关。
func shardForKey(key string, n int) int {
	if n <= 1 {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return int(h.Sum32() % uint32(n))
}

// shardOrder：primary(hash 分散写热点) 优先 + 其余按升序回退。回退段全局同序限制跨分片回退死锁窗口。
func shardOrder(primary, n int) []int {
	order := make([]int, 0, n)
	order = append(order, primary)
	for s := 0; s < n; s++ {
		if s != primary {
			order = append(order, s)
		}
	}
	return order
}

// CreateHoldSharded：分片感知 hold——按 shardKey 选主分片，余额不足时按 shardOrder 跨分片回退；
// 各片皆不足才返回 ErrInsufficientBalance（=全 org 真不足）。
//
// 🚨 回退命门（对抗评审 high）：CreateHold 先插 hold 行（UNIQUE(idempotency_key) tripwire）再条件冻结；
// 某片不足时**必须 SAVEPOINT/RollbackTo 撤销该片刚插的 hold 行**，否则下一片 CreateHold 撞自己刚插的
// 同键脏行→被误判幂等命中、返回 held=0 的错误片 hold。savepoint 名只用循环序号（绝不拼 shardKey，
// 防 GORM 裸拼接 SQL 的语法破坏/注入）。RollbackTo 也释放失败片本次取得的行锁，配合 shardOrder
// 的全局同序回退消除跨分片回退死锁。
//
// 幂等：重放（同 idempotency_key）无论原 hold 落哪片，第一片 CreateHold 的前置 idem 查询即命中首次 hold
// 直接返回（already=true），不再选片/回退（注意：重放的 shardKey 可能 hash 到不同 primary，但 idem 查询
// 是全表按 key，故仍命中——绝不重复冻结）。
//
// N<=1（缺省/未分片）→ 直接走 CreateHold，与现状逐字一致（零回归，不引入 SAVEPOINT 开销）。
func CreateHoldSharded(tx *gorm.DB, orgID uint64, accType, shardKey string, in HoldInput) (*Hold, bool, error) {
	n, cachedAcc0, ok := getOrgMetaCached(tx, orgID, accType)
	if !ok {
		var err error
		n, err = shardCountFor(tx, orgID, accType)
		if err != nil {
			return nil, false, err
		}
		putOrgMetaCached(tx, orgID, accType, n, 0, 0)
	}
	if n <= 1 {
		return reserveOnShard(tx, orgID, accType, 0, cachedAcc0, in)
	}
	for attempt, shard := range shardOrder(shardForKey(shardKey, n), n) {
		accID := getOrgShardAccountCached(tx, orgID, accType, shard)
		if accID == 0 {
			acc, e := ensureAccountAt(tx, orgID, accType, shard)
			if e != nil {
				return nil, false, e
			}
			accID = acc.ID
		}
		sp := "sp_" + strconv.Itoa(attempt) // 受控字符（绝不拼 shardKey）
		if e := tx.SavePoint(sp).Error; e != nil {
			return nil, false, e
		}
		h, already, herr := reserveOnShard(tx, orgID, accType, shard, accID, in)
		if herr == nil {
			return h, already, nil // 成功 或 幂等命中：直接返回，不再换片
		}
		if !errors.Is(herr, ErrInsufficientBalance) {
			return nil, false, herr // 真错误（DB 等）→ 上抛回滚
		}
		if e := tx.RollbackTo(sp).Error; e != nil { // 撤销本片脏 hold 行 + 释放本片行锁
			return nil, false, e
		}
	}
	return nil, false, ErrInsufficientBalance // 各片皆不足 = 全 org 真不足
}

// A cached row can have come from an uncommitted account creation. Treat
// it as a hint only. A miss must leave no newly inserted hold in this
// transaction before retrying the authoritative account lookup.
func reserveOnShard(tx *gorm.DB, orgID uint64, accType string, shard int, cachedID uint64, in HoldInput) (*Hold, bool, error) {
	if cachedID != 0 && !tx.DryRun && (tx.Dialector.Name() == "postgres" || tx.Dialector.Name() == "sqlite") {
		in.AccountID = cachedID
		binding := &Account{OrgID: orgID, Type: accType, Shard: shard}
		h, replay, err := createHold(tx, in, binding)
		if !errors.Is(err, errStaleAccountHint) {
			return h, replay, err
		}
		InvalidateOrgMetaCache(tx, orgID)
		// An ID that still exists but no longer authorizes the insert is
		// not a missing account. Do not provision a new zero balance and
		// turn an ownership conflict into an insufficient-funds response.
		err = tx.Select("id").Where("id = ?", cachedID).Take(&Account{}).Error
		if err == nil {
			return nil, false, ErrAccountBinding
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, err
		}
	}
	acc, err := ensureAccountAt(tx, orgID, accType, shard)
	if err != nil {
		return nil, false, err
	}
	in.AccountID = acc.ID
	return CreateHold(tx, in)
}

// OrgAvailable 返回 (org,type) 跨所有分片的可用余额之和（Σ posted - held）。读路径与回退判定复用。
func OrgAvailable(tx *gorm.DB, orgID uint64, accType string) (decimal.Decimal, error) {
	posted, held, err := OrgBalances(tx, orgID, accType)
	if err != nil {
		return decimal.Zero, err
	}
	return posted.Sub(held), nil
}

// OrgBalances 返回 (org,type) 跨所有分片的 (Σposted, Σheld)。供 console/admin 余额展示按分片归并。
func OrgBalances(tx *gorm.DB, orgID uint64, accType string) (posted, held decimal.Decimal, err error) {
	var row struct {
		Posted decimal.Decimal `gorm:"column:posted"`
		Held   decimal.Decimal `gorm:"column:held"`
	}
	e := tx.Model(&Account{}).
		Select("COALESCE(SUM(posted_balance),0) AS posted, COALESCE(SUM(held_amount),0) AS held").
		Where("org_id = ? AND type = ?", orgID, accType).Scan(&row).Error
	return row.Posted, row.Held, e
}

// ShardAccountIDs 返回 (org,type) 所有分片账户行的 id（getLedger 流水按 account_id IN (...) 过滤用）。
func ShardAccountIDs(tx *gorm.DB, orgID uint64, accType string) ([]uint64, error) {
	var ids []uint64
	err := tx.Model(&Account{}).Where("org_id = ? AND type = ?", orgID, accType).Pluck("id", &ids).Error
	return ids, err
}

// LockOrgPosted 锁定 (org,type) 所有分片行（FOR UPDATE）并返回 Σposted_balance。
// admin override 精确订正用：持锁到事务结束，期间各分片 posted 不被改动，delta=目标-Σposted 精确。
func LockOrgPosted(tx *gorm.DB, orgID uint64, accType string) (decimal.Decimal, error) {
	q := tx
	if tx.Dialector.Name() != "sqlite" {
		q = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var accs []Account
	if err := q.Where("org_id = ? AND type = ?", orgID, accType).Find(&accs).Error; err != nil {
		return decimal.Zero, err
	}
	total := decimal.Zero
	for i := range accs {
		total = total.Add(accs[i].PostedBalance)
	}
	return total, nil
}

// RebalanceShards 在同 (org,type) 两分片间搬钱：from 片 debit、to 片 credit，成对过账 net=0，
// 保住恒等式 A（Σjournal.delta 守恒）。供 rebalancer job 抹平分片倾斜（充值默认入主分片、消费打散，
// 不抹平则非主片饿死→回退反复打主片，分片退化为入金单点）。amount 正数。
func RebalanceShards(tx *gorm.DB, orgID uint64, accType string, fromShard, toShard int, amount decimal.Decimal, idemKey string) error {
	if !amount.IsPositive() || fromShard == toShard {
		return fmt.Errorf("%w: positive amount + distinct shards required", ErrInvalidInput)
	}
	from, err := ensureAccountAt(tx, orgID, accType, fromShard)
	if err != nil {
		return err
	}
	to, err := ensureAccountAt(tx, orgID, accType, toShard)
	if err != nil {
		return err
	}
	if _, _, err := Post(tx, PostInput{ // debit from（带可用守卫，不可搬出超过其可用额）
		IdempotencyKey: "rebal_out:" + idemKey, AccountID: from.ID,
		Kind: KindDebit, Delta: amount.Neg(), RefType: "rebalance", RefID: accType,
		Reason: fmt.Sprintf("shard rebalance %d->%d", fromShard, toShard),
	}); err != nil {
		return err
	}
	_, _, err = Post(tx, PostInput{ // credit to
		IdempotencyKey: "rebal_in:" + idemKey, AccountID: to.ID,
		Kind: KindCredit, Delta: amount, RefType: "rebalance", RefID: accType,
		Reason: fmt.Sprintf("shard rebalance %d->%d", fromShard, toShard),
	})
	return err
}

// PostInput 直接过账（充值 credit、扣减 debit、订阅 grant/expire）。
type PostInput struct {
	IdempotencyKey string
	AccountID      uint64
	Kind           string
	Delta          decimal.Decimal // 有符号；credit/grant 为正，debit/expire 为负
	RefType        string
	RefID          string
	Reason         string
	AllowNegative  bool // 仅平台内部账户（如 platform_revenue 冲销）可置 true
}

// Post 过账一笔。返回 (entry, alreadyApplied, error)。
// alreadyApplied=true 表示该 idempotency_key 已记账，返回首次的 entry，余额未重复变动。
func Post(tx *gorm.DB, in PostInput) (*JournalEntry, bool, error) {
	if in.IdempotencyKey == "" || in.AccountID == 0 || in.Kind == "" || in.Delta.IsZero() {
		return nil, false, fmt.Errorf("%w: idempotency_key/account_id/kind/delta required", ErrInvalidInput)
	}
	// 幂等前置（P1-2）：已存在同键过账 → 直接返回首次结果，**不再做余额检查**。
	// 否则 debit 重放会在期间余额下降时误报 insufficient（如 admin subtract 重试）——
	// 首次早已成功扣减，重放本应原样返回，绝不能因后续余额变化翻盘。
	existing := &JournalEntry{}
	switch err := tx.Where("idempotency_key = ?", in.IdempotencyKey).First(existing).Error; {
	case err == nil:
		return existing, true, nil
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return nil, false, err
	}
	// 方案A：plain 读账户（不加 FOR UPDATE）算 balance_after 锚点。乐观模型下高并发跨事务
	// 交错时 balance_after 是尽力快照（恒等式A: posted==Σjournal.delta 不依赖它，CheckDrift 仍精确）；
	// 顺序场景（admin override 已持 LockAccount、settle 同事务内 overage）回读即精确。
	acc := &Account{}
	if err := tx.Select("posted_balance").First(acc, in.AccountID).Error; err != nil {
		return nil, false, fmt.Errorf("ledger: account %d: %w", in.AccountID, err)
	}
	newBalance := acc.PostedBalance.Add(in.Delta)
	entry := &JournalEntry{
		IdempotencyKey: in.IdempotencyKey,
		AccountID:      in.AccountID,
		Kind:           in.Kind,
		Delta:          in.Delta,
		BalanceAfter:   newBalance,
		RefType:        in.RefType,
		RefID:          in.RefID,
		Reason:         in.Reason,
	}
	// 先插 journal（UNIQUE(idempotency_key) 是并发幂等 tripwire），再条件过账：
	// 只有赢得 INSERT 的事务才继续改余额，杜绝并发同键双重过账。
	result := tx.Create(entry)
	if err := result.Error; err != nil {
		if isDuplicate(err) {
			prior, ferr := findEntryByIdem(tx, in.IdempotencyKey)
			return prior, true, ferr
		}
		return nil, false, err
	}
	if result.RowsAffected != 1 {
		return nil, false, errors.New("ledger: posting missing journal entry")
	}
	// 条件过账：posted += delta。debit 且不允许负 → 守卫 posted+delta-held>=0（held 已预留，
	// 不可被 debit 挪用）；credit/grant/AllowNegative → 无守卫必成功。守卫把参数折进算术（见 applyBalanceDelta）。
	var n int64
	var derr error
	if in.Delta.IsNegative() && !in.AllowNegative {
		n, derr = applyBalanceDelta(tx, in.AccountID, in.Delta, decimal.Zero,
			"ROUND(posted_balance + ? - held_amount, 8) >= 0", in.Delta)
	} else {
		n, derr = applyBalanceDelta(tx, in.AccountID, in.Delta, decimal.Zero, "")
	}
	if derr != nil {
		return nil, false, derr
	}
	if n == 0 {
		if in.Delta.IsNegative() && !in.AllowNegative {
			return nil, false, ErrInsufficientBalance // debit 守卫未过 → 上层回滚撤销 journal
		}
		return nil, false, fmt.Errorf("ledger: post affected 0 rows on account %d", in.AccountID)
	}
	return entry, false, nil
}

// HoldInput 冻结。
type HoldInput struct {
	IdempotencyKey string
	AccountID      uint64
	Amount         decimal.Decimal // 正数
	RefType        string
	RefID          string
}

// CreateHold 三原语之一：冻结可用余额。返回 (hold, alreadyApplied, error)。
func CreateHold(tx *gorm.DB, in HoldInput) (*Hold, bool, error) {
	return createHold(tx, in, nil)
}

var errStaleAccountHint = errors.New("ledger: account hint no longer resolves")

func reserveHoldBalance(tx *gorm.DB, h *Hold, binding *Account) (bool, error) {
	// A warm credit-account hint can be checked in the insert. Only use the
	// stored amount for the delta when it is exactly representable at scale 8.
	if binding != nil && (h.RefType == "usage" || h.RefType == "realtime") && binding.Type == AccountUserCredit &&
		tx.Dialector.Name() == "postgres" && h.Amount.Equal(h.Amount.Round(8)) {
		n, _, err := applyBalanceDeltaInternal(tx, balanceDelta{reserve: &usageReservation{hold: h, binding: binding}})
		return n != 0, err
	}
	inserted, err := insertHold(tx, h, binding)
	if err != nil || !inserted {
		return false, err
	}
	n, err := applyBalanceDelta(tx, h.AccountID, decimal.Zero, h.Amount,
		"ROUND(posted_balance - held_amount - ?, 8) >= 0", h.Amount)
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, ErrInsufficientBalance
	}
	return true, nil
}

func insertHold(tx *gorm.DB, h *Hold, binding *Account) (bool, error) {
	if binding == nil {
		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "idempotency_key"}},
			DoNothing: true,
		}).Create(h)
		if res.Error != nil && isDuplicate(res.Error) {
			return false, nil
		}
		return res.RowsAffected != 0, res.Error
	}
	// Validate the complete identity in the insertion itself. A stale
	// hint must not insert a provisional row that looks like a replay.
	row := tx.Raw(`INSERT INTO ledger_holds (idempotency_key, account_id, amount, status, ref_type, ref_id)
		SELECT ?, id, ?, ?, ?, ? FROM ledger_accounts
		WHERE id=? AND org_id=? AND type=? AND shard=?
		ON CONFLICT (idempotency_key) DO NOTHING RETURNING id`,
		h.IdempotencyKey, h.Amount, h.Status, h.RefType, h.RefID, h.AccountID, binding.OrgID, binding.Type, binding.Shard).Row()
	if row == nil {
		return false, errors.New("ledger: no result for hold reservation")
	}
	err := row.Scan(&h.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func createHold(tx *gorm.DB, in HoldInput, binding *Account) (*Hold, bool, error) {
	if in.IdempotencyKey == "" || in.AccountID == 0 || !in.Amount.IsPositive() {
		return nil, false, fmt.Errorf("%w: idempotency_key/account_id/positive amount required", ErrInvalidInput)
	}
	// 先借 UNIQUE(idempotency_key) 做单句 ON CONFLICT DO NOTHING 抢占插入（正常新请求零前置 SELECT）：
	// 若 RowsAffected==0（幂等重放）再查库原样返回首次记录且不做余额校验；若插入后条件冻结失败（余额不足），
	// 上层事务回滚（或 SAVEPOINT 回滚）会将刚插入的 hold 行一并撤销。
	h := &Hold{
		IdempotencyKey: in.IdempotencyKey,
		AccountID:      in.AccountID,
		Amount:         in.Amount,
		Status:         HoldActive,
		RefType:        in.RefType,
		RefID:          in.RefID,
	}
	inserted, err := reserveHoldBalance(tx, h, binding)
	if err != nil {
		return nil, false, err
	}
	if !inserted {
		prior := &Hold{}
		ferr := tx.Where("idempotency_key = ?", in.IdempotencyKey).First(prior).Error
		if binding != nil && errors.Is(ferr, gorm.ErrRecordNotFound) {
			return nil, false, errStaleAccountHint
		}
		return prior, true, ferr
	}
	return h, false, nil
}

// Capture 三原语之二：按实际用量结算 hold。actual ≤ hold.Amount；差额自动解冻。
// 状态机 active→captured 本身就是幂等闸（重复 capture 返回 ErrHoldNotActive）。
func Capture(tx *gorm.DB, holdID uint64, actual decimal.Decimal, reason string) (*JournalEntry, error) {
	if actual.IsNegative() {
		return nil, fmt.Errorf("%w: actual must be >= 0", ErrInvalidInput)
	}
	h, err := lockHold(tx, holdID)
	if err != nil {
		return nil, err
	}
	return captureLocked(tx, h, actual, reason)
}

func captureLocked(tx *gorm.DB, h *Hold, actual decimal.Decimal, reason string) (*JournalEntry, error) {
	if actual.IsNegative() {
		return nil, fmt.Errorf("%w: actual must be >= 0", ErrInvalidInput)
	}
	if h.Status != HoldActive {
		return nil, ErrHoldNotActive
	}
	if actual.GreaterThan(h.Amount) {
		return nil, ErrCaptureExceedsHold
	}
	// 方案A：状态机 CAS 先行（active→captured）作 capture 的并发幂等闸——只有一个事务能赢得
	// 该转移，故后续余额写与 journal 插入无需账户行锁（去掉 lockAccount FOR UPDATE 热点）。
	res := tx.Model(&Hold{}).Where("id = ? AND status = ?", h.ID, HoldActive).
		Updates(map[string]any{"status": HoldCaptured, "captured_amount": actual})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrHoldNotActive // 并发已抢走该 hold
	}
	return postCaptured(tx, h, actual, reason)
}

// postCaptured runs only after claiming an active hold in this transaction.
func postCaptured(tx *gorm.DB, h *Hold, actual decimal.Decimal, reason string) (*JournalEntry, error) {
	var (
		n      int64
		posted decimal.Decimal
		err    error
	)
	if actual.IsPositive() && tx.Dialector.Name() == "postgres" {
		n, posted, err = applyBalanceDeltaReturningPosted(tx, h.AccountID, actual.Neg(), h.Amount.Neg(),
			"ROUND(held_amount - ?, 8) >= 0", h.Amount)
	} else {
		n, err = applyBalanceDelta(tx, h.AccountID, actual.Neg(), h.Amount.Neg(),
			"ROUND(held_amount - ?, 8) >= 0", h.Amount)
	}
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("ledger: capture would drive held_amount negative on account %d (invariant violation)", h.AccountID)
	}
	var entry *JournalEntry
	if actual.IsPositive() {
		if tx.Dialector.Name() != "postgres" {
			var perr error
			posted, perr = readPosted(tx, h.AccountID)
			if perr != nil {
				return nil, perr
			}
		}
		entry = &JournalEntry{
			IdempotencyKey: fmt.Sprintf("capture:%d", h.ID), // hold 一次性，天然唯一
			AccountID:      h.AccountID,
			Kind:           KindCapture,
			Delta:          actual.Neg(),
			BalanceAfter:   posted,
			HoldID:         &h.ID,
			RefType:        h.RefType,
			RefID:          h.RefID,
			Reason:         reason,
		}
		// An insert suppressed by a database trigger can return no error
		// and no row. The caller must roll the claim and balance back.
		result := tx.Create(entry)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			return nil, errors.New("ledger: capture missing journal entry")
		}
	}
	return entry, nil
}

// SettleHoldExact 按真实成本结算 hold 的统一语义（relay 与 task 共用）：
//   - actual ≤ hold：capture(actual)，差额自动解冻
//   - actual > hold（overage）：capture 全额 + AllowNegative debit 补差——
//     journal 必须记录真实成本，绝不"封顶少收"（系统性漏收）
//
// 返回 overage 金额（零值表示未发生超额），调用方据此告警。
func SettleHoldExact(tx *gorm.DB, holdID uint64, actual decimal.Decimal, refType, refID, reason string) (decimal.Decimal, error) {
	// Only covered synchronous usage takes this fast path. RETURNING links
	// claim, balance guard and journal insert within the caller's transaction.
	// A missed claim may use the original lock path. A partial result must
	// roll back, never be retried against the same transaction.
	_, inTx := tx.Statement.ConnPool.(*sql.Tx)
	if inTx && tx.Error == nil && !tx.DryRun && tx.Dialector.Name() == "postgres" &&
		(refType == "usage" || refType == "realtime") && refID != "" && actual.IsPositive() && actual.Exponent() >= -8 {
		claim := usageCapture{holdID: holdID, actual: actual, refType: refType, refID: refID, reason: reason}
		n, _, err := applyBalanceDeltaInternal(tx, balanceDelta{usage: &claim})
		if err != nil || n != 0 {
			return decimal.Zero, err
		}
	}
	h, err := lockHold(tx, holdID)
	if err != nil {
		return decimal.Zero, err
	}
	if h.Status != HoldActive {
		return decimal.Zero, ErrHoldNotActive
	}
	if actual.LessThanOrEqual(h.Amount) {
		_, err := captureLocked(tx, h, actual, reason)
		return decimal.Zero, err
	}
	overage := actual.Sub(h.Amount)
	if inTx && tx.Error == nil && !tx.DryRun && tx.Dialector.Name() == "postgres" &&
		refType == "usage" && h.RefType == refType && refID != "" && h.RefID == refID &&
		h.Amount.IsPositive() && actual.Exponent() >= -8 {
		excess := usageExcess{hold: h, extra: overage, reason: reason}
		_, _, err := applyBalanceDeltaInternal(tx, balanceDelta{excess: &excess})
		return overage, err
	}
	if _, err := captureLocked(tx, h, h.Amount, reason); err != nil {
		return decimal.Zero, err
	}
	_, _, err = Post(tx, PostInput{
		IdempotencyKey: fmt.Sprintf("overage:%d", holdID),
		AccountID:      h.AccountID,
		Kind:           KindDebit,
		Delta:          overage.Neg(),
		RefType:        refType + "_overage",
		RefID:          refID,
		Reason:         reason,
		AllowNegative:  true,
	})
	return overage, err
}

// Release 三原语之三：全额解冻（任务失败/超时回收）。
func Release(tx *gorm.DB, holdID uint64) error {
	h, err := lockHold(tx, holdID)
	if err != nil {
		return err
	}
	if h.Status != HoldActive {
		return ErrHoldNotActive
	}
	// 方案A：状态机 CAS 先行（active→released）作幂等闸，再条件解冻 held（去账户行锁）。
	res := tx.Model(&Hold{}).Where("id = ? AND status = ?", h.ID, HoldActive).
		Update("status", HoldReleased)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrHoldNotActive // 并发已结算
	}
	n, err := applyBalanceDelta(tx, h.AccountID, decimal.Zero, h.Amount.Neg(),
		"ROUND(held_amount - ?, 8) >= 0", h.Amount)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("ledger: release would drive held_amount negative on account %d (invariant violation)", h.AccountID)
	}
	return nil
}

// SweepStuckHolds 释放超时仍 Active 的 hold（审查 H-1）。
// 兜底 relay 同步结算失败（响应已发但 capture 事务失败）留下的孤儿 hold——
// 否则这类 hold 永久冻结用户余额、无人回收。按 ref_type 过滤，避免误伤 task hold
// （task 有自己的 sweepTimedOut）。返回释放数量。
//
// 仅自动处理账户存在且冻结总额相符的情况。解冻本身不生成过账，
// 不能靠余额恒等式证明上游实际消耗已经入账。
func SweepStuckHolds(db *gorm.DB, refType string, olderThan time.Time, limit int) (int, error) {
	// 在 LIMIT 前筛选，避免坏记录反复占用整批。聚合包含同一账户的
	// 任务和未超时冻结，防止历史异常 usage 借用其他在途请求的冻结。
	balanced := db.Session(&gorm.Session{NewDB: true}).Model(&Hold{}).
		Select("ledger_holds.account_id").
		Joins("JOIN ledger_accounts a ON a.id = ledger_holds.account_id").
		Where("ledger_holds.status = ?", HoldActive).
		Group("ledger_holds.account_id, a.held_amount").
		Having("ROUND(a.held_amount - SUM(ledger_holds.amount), 8) = 0")
	var holds []Hold
	if err := db.Where("status = ? AND ref_type = ? AND created_at < ?",
		HoldActive, refType, olderThan).Where("account_id IN (?)", balanced).
		Limit(limit).Find(&holds).Error; err != nil {
		return 0, err
	}
	released := 0
	for i := range holds {
		h := &holds[i]
		err := db.Transaction(func(tx *gorm.DB) error { return Release(tx, h.ID) })
		if err != nil {
			if errors.Is(err, ErrHoldNotActive) {
				continue // 已被并发结算，跳过
			}
			return released, err
		}
		released++
	}
	return released, nil
}

// AccountDrift 描述单个账户的余额漂移（CheckDrift 结果）。Stored=账户列现值，
// Derived=由 journal / 活跃 holds 重算的应然值；两者之差即漂移量。
// MissingAccount 时只有 ID 和派生值可信，不报告账户归属、存储余额或差值。
type AccountDrift struct {
	AccountID      uint64
	MissingAccount bool
	OrgID          uint64
	Type           string
	PostedStored   decimal.Decimal
	PostedDerived  decimal.Decimal // Σ journal.delta
	HeldStored     decimal.Decimal
	HeldDerived    decimal.Decimal // Σ holds.amount WHERE active
}

func (d AccountDrift) PostedDrift() decimal.Decimal { return d.PostedStored.Sub(d.PostedDerived) }
func (d AccountDrift) HeldDrift() decimal.Decimal   { return d.HeldStored.Sub(d.HeldDerived) }

// driftScale：对账比较精度（= 货币列 DECIMAL(20,8) 的最小单位）。差值四舍五入到 8 位后非零
// 才算漂移——MySQL DECIMAL 上是精确比较（真实漂移 ≥ 1e-8 必被检出），同时吸收 SQLite
// 测试方言 NUMERIC 以 float 存储、SQL SUM 带来的亚 1e-8 浮点噪声（不会误报）。
const driftScale = 8

// CheckDrift 只读重算两条对账恒等式（见包注 A/B），返回存在漂移的账户（空=全一致）。
// 不修复（修复需人工裁定资金归属），供 ledger-drift 后台 job 周期巡检并在发现时告警。
// 两条聚合查询 + 内存比对，按 account 分组；账户无 journal/hold 时派生值视为 0。
func CheckDrift(db *gorm.DB) ([]AccountDrift, error) {
	var drifts []AccountDrift
	// PostgreSQL 的默认 READ COMMITTED 会为三次读选取不同快照。
	// 周期巡检从连接池发起；若调用方已开启事务，嵌套事务继承外层隔离级别。
	opts := &sql.TxOptions{ReadOnly: true}
	if db.Dialector.Name() == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		var accounts []Account
		if err := tx.Find(&accounts).Error; err != nil {
			return err
		}
		type sumRow struct {
			AccountID uint64          `gorm:"column:account_id"`
			S         decimal.Decimal `gorm:"column:s"` // decimal.Scan 兼容 MySQL DECIMAL([]byte) 与 SQLite REAL(float64)
		}
		postedSum := map[uint64]decimal.Decimal{}
		heldSum := map[uint64]decimal.Decimal{}

		var jr []sumRow
		if err := tx.Model(&JournalEntry{}).
			Select("account_id AS account_id, COALESCE(SUM(delta),0) AS s").
			Group("account_id").Scan(&jr).Error; err != nil {
			return err
		}
		for _, r := range jr {
			postedSum[r.AccountID] = r.S
		}
		var hr []sumRow
		if err := tx.Model(&Hold{}).Where("status = ?", HoldActive).
			Select("account_id AS account_id, COALESCE(SUM(amount),0) AS s").
			Group("account_id").Scan(&hr).Error; err != nil {
			return err
		}
		for _, r := range hr {
			heldSum[r.AccountID] = r.S
		}

		for i := range accounts {
			a := &accounts[i]
			pd, hd := postedSum[a.ID], heldSum[a.ID] // 缺省零值 decimal 即 0
			delete(postedSum, a.ID)
			delete(heldSum, a.ID)
			if a.PostedBalance.Sub(pd).Round(driftScale).IsZero() &&
				a.HeldAmount.Sub(hd).Round(driftScale).IsZero() {
				continue
			}
			drifts = append(drifts, AccountDrift{
				AccountID: a.ID, OrgID: a.OrgID, Type: a.Type,
				PostedStored: a.PostedBalance, PostedDerived: pd,
				HeldStored: a.HeldAmount, HeldDerived: hd,
			})
		}
		// 余下的分组没有账户可核对。即便多笔流水相抵净额为零也要保留。
		missing := make([]uint64, 0, len(postedSum)+len(heldSum))
		for id := range postedSum {
			missing = append(missing, id)
		}
		for id := range heldSum {
			if _, seen := postedSum[id]; !seen {
				missing = append(missing, id)
			}
		}
		slices.Sort(missing)
		for _, id := range missing {
			drifts = append(drifts, AccountDrift{
				AccountID: id, MissingAccount: true,
				PostedDerived: postedSum[id], HeldDerived: heldSum[id],
			})
		}
		return nil
	}, opts)
	return drifts, err
}

// ---- internal ----

func lockHold(tx *gorm.DB, id uint64) (*Hold, error) {
	h := &Hold{}
	q := tx
	if tx.Dialector.Name() != "sqlite" {
		q = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.First(h, id).Error; err != nil {
		return nil, fmt.Errorf("ledger: hold %d: %w", id, err)
	}
	return h, nil
}

// applyBalanceDelta 是全代码库唯一允许写余额列的位置（红线 1 的等价路径）。
// 方案A 核心：单条条件增量 UPDATE——posted/held 用 gorm.Expr 自增自减（绝不全量覆盖，杜绝
// 读改写 TOCTOU）；guard 为附加 WHERE 守卫（守住余额不变量），空串=无附加守卫。
// 返回 rowsAffected：0 表示守卫未通过（余额不足/不变量将被破坏），由调用方据此判定。
//
// 🚨 SQLite 方言铁律（已实测）：guard 里的 decimal 参数必须折进算术表达式（如 "... - ? >= 0"）
// 而非直接比较（"... >= ?"）。因 shopspring decimal 绑定为字符串(TEXT)，SQLite 下
// numeric >= text 按存储类排序恒为假（numeric < text）→ RowsAffected 永远 0；把 ? 折进算术
// 会强制 text→numeric 数值化，MySQL/SQLite 均得正确比较。直接比较形式在 MySQL 工作、SQLite 失效，
// 是最隐蔽的护栏盲区，绝不可用。
func applyBalanceDelta(tx *gorm.DB, accID uint64, postedDelta, heldDelta decimal.Decimal, guard string, guardArgs ...any) (int64, error) {
	n, _, err := applyBalanceDeltaInternal(tx, balanceDelta{
		accountID: accID, posted: postedDelta, held: heldDelta,
		guard: guard, args: guardArgs,
	})
	return n, err
}

func applyBalanceDeltaReturningPosted(tx *gorm.DB, accID uint64, postedDelta, heldDelta decimal.Decimal, guard string, guardArgs ...any) (int64, decimal.Decimal, error) {
	return applyBalanceDeltaInternal(tx, balanceDelta{
		accountID: accID, posted: postedDelta, held: heldDelta,
		guard: guard, args: guardArgs, returnPosted: true,
	})
}

// A covered PG usage charge derives both deltas from the claimed
// hold. Other postings supply their own amounts and SQL guard.
type usageCapture struct {
	holdID                 uint64
	actual                 decimal.Decimal
	refType, refID, reason string
}

type usageReservation struct {
	hold    *Hold
	binding *Account
}

type usageExcess struct {
	hold   *Hold
	extra  decimal.Decimal
	reason string
}

type balanceDelta struct {
	excess       *usageExcess
	reserve      *usageReservation
	accountID    uint64
	posted, held decimal.Decimal
	guard        string
	args         []any
	returnPosted bool
	usage        *usageCapture
}

func applyBalanceDeltaInternal(tx *gorm.DB, d balanceDelta) (int64, decimal.Decimal, error) {
	if v := d.reserve; v != nil {
		h, b := v.hold, v.binding
		row := tx.Raw(`WITH inserted AS (
   INSERT INTO ledger_holds (idempotency_key, account_id, amount, status, ref_type, ref_id)
   SELECT ?, id, ?, ?, ?, ? FROM ledger_accounts
   WHERE id=? AND org_id=? AND type=? AND shard=?
   ON CONFLICT (idempotency_key) DO NOTHING
   RETURNING id,account_id,amount
 ), frozen AS (
   UPDATE ledger_accounts a SET held_amount=ROUND(a.held_amount+h.amount,8)
   FROM inserted h WHERE a.id=h.account_id AND a.org_id=? AND a.type=? AND a.shard=?
     AND ROUND(a.posted_balance-a.held_amount-h.amount,8)>=0
   RETURNING a.id
 )
 SELECT id,EXISTS(SELECT 1 FROM frozen) FROM inserted`, h.IdempotencyKey, h.Amount, h.Status, h.RefType, h.RefID, h.AccountID, b.OrgID, b.Type, b.Shard,
			b.OrgID, b.Type, b.Shard).Row()
		if row == nil {
			return 0, decimal.Zero, errors.New("ledger: no result for usage reservation")
		}
		var frozen bool
		err := row.Scan(&h.ID, &frozen)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return 0, decimal.Zero, nil
		case err != nil:
			return 0, decimal.Zero, err
		case !frozen:
			// As in the general path the outer transaction (or shard savepoint)
			// must roll back the inserted hold before retrying a different shard.
			return 0, decimal.Zero, ErrInsufficientBalance
		}
		return 1, decimal.Zero, nil
	}
	if c := d.excess; c != nil {
		// The caller already owns this hold. Update the hot account once.
		// Link the two receipts through RETURNING so the second cannot be
		// written before the first. Each stores its own running balance.
		row := tx.Raw(`WITH claimed AS (
			UPDATE ledger_holds SET status=?, captured_amount=amount
			WHERE id=? AND status=? AND account_id=? AND amount=?
			  AND ref_type='usage' AND ref_id=?
			RETURNING id, account_id, amount, ref_id
		), charged AS (
			UPDATE ledger_accounts a
			SET posted_balance=ROUND(a.posted_balance-h.amount-?,8),
				held_amount=ROUND(a.held_amount-h.amount,8)
			FROM claimed h WHERE a.id=h.account_id AND ROUND(a.held_amount-h.amount,8)>=0
			RETURNING a.id AS account_id, a.posted_balance, h.id AS hold_id, h.amount, h.ref_id
		), captured AS (
			INSERT INTO ledger_journal (idempotency_key, account_id, kind, delta, balance_after,
				hold_id, ref_type, ref_id, reason)
			SELECT 'capture:'||hold_id::text, account_id, ?, -amount, posted_balance+?,
				hold_id, 'usage', ref_id, ? FROM charged
			RETURNING hold_id
		), posted AS (
			INSERT INTO ledger_journal (idempotency_key, account_id, kind, delta, balance_after,
				ref_type, ref_id, reason)
			SELECT 'overage:'||hold_id::text, account_id, ?, -CAST(? AS numeric), posted_balance,
				'usage_overage', ref_id, ? FROM charged JOIN captured USING (hold_id)
			RETURNING id
		)
		SELECT EXISTS(SELECT FROM claimed), EXISTS(SELECT FROM charged),
			EXISTS(SELECT FROM captured), EXISTS(SELECT FROM posted)`,
			HoldCaptured, c.hold.ID, HoldActive, c.hold.AccountID, c.hold.Amount, c.hold.RefID,
			c.extra, KindCapture, c.extra, c.reason, KindDebit, c.extra, c.reason).Row()
		if row == nil {
			return 0, decimal.Zero, errors.New("ledger: no result for excess charge")
		}
		var claimed, charged, captured, posted bool
		if err := row.Scan(&claimed, &charged, &captured, &posted); err != nil {
			return 0, decimal.Zero, err
		}
		if !claimed {
			return 0, decimal.Zero, ErrHoldNotActive
		}
		if !charged || !captured || !posted {
			return 0, decimal.Zero, errors.New("ledger: incomplete excess charge")
		}
		return 1, decimal.Zero, nil
	}
	if c := d.usage; c != nil {
		row := tx.Raw(`WITH claimed AS (
			UPDATE ledger_holds SET status=?, captured_amount=?
			WHERE id=? AND status=? AND ref_type=? AND ref_id=? AND amount>=?
			RETURNING id, account_id, amount, captured_amount, ref_type, ref_id
		), debited AS (
			UPDATE ledger_accounts a
			SET posted_balance=ROUND(a.posted_balance-h.captured_amount,8),
				held_amount=ROUND(a.held_amount-h.amount,8)
			FROM claimed h WHERE a.id=h.account_id AND ROUND(a.held_amount-h.amount,8)>=0
			RETURNING a.id AS account_id, a.posted_balance, h.id AS hold_id,
				h.captured_amount, h.ref_type, h.ref_id
		), posted AS (
			INSERT INTO ledger_journal (idempotency_key, account_id, kind, delta, balance_after,
				hold_id, ref_type, ref_id, reason)
			SELECT 'capture:' || hold_id::text, account_id, ?, -captured_amount, posted_balance,
				hold_id, ref_type, ref_id, ? FROM debited
			RETURNING hold_id
		)
		SELECT c.account_id, EXISTS(SELECT 1 FROM debited), EXISTS(SELECT 1 FROM posted)
		FROM claimed c`, HoldCaptured, c.actual, c.holdID, HoldActive, c.refType, c.refID, c.actual, KindCapture, c.reason).Row()
		if row == nil {
			return 0, decimal.Zero, errors.New("ledger: no result for usage hold claim")
		}
		var accountID uint64
		var debited, posted bool
		err := row.Scan(&accountID, &debited, &posted)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return 0, decimal.Zero, nil
		case err != nil:
			return 0, decimal.Zero, err
		case !debited:
			return 0, decimal.Zero, fmt.Errorf("ledger: capture would drive held_amount negative on account %d (invariant violation)", accountID)
		case !posted:
			return 0, decimal.Zero, errors.New("ledger: usage capture missing journal entry")
		}
		return 1, decimal.Zero, nil
	}

	accID, postedDelta, heldDelta := d.accountID, d.posted, d.held
	guard, guardArgs := d.guard, d.args
	if d.returnPosted && tx.Dialector.Name() == "postgres" && !postedDelta.IsZero() {
		var sets []string
		args := make([]any, 0, 4+len(guardArgs))
		if !postedDelta.IsZero() {
			sets = append(sets, "posted_balance = ROUND(posted_balance + ?, 8)")
			args = append(args, postedDelta)
		}
		if !heldDelta.IsZero() {
			sets = append(sets, "held_amount = ROUND(held_amount + ?, 8)")
			args = append(args, heldDelta)
		}
		query := "UPDATE ledger_accounts SET " + sets[0]
		if len(sets) == 2 {
			query += ", " + sets[1]
		}
		query += " WHERE id = ?"
		args = append(args, accID)
		if guard != "" {
			query += " AND (" + guard + ")"
			args = append(args, guardArgs...)
		}
		query += " RETURNING posted_balance"
		var out struct {
			PostedBalance decimal.Decimal `gorm:"column:posted_balance"`
		}
		res := tx.Raw(query, args...).Scan(&out)
		return res.RowsAffected, out.PostedBalance, res.Error
	}
	// ROUND(..,8) 把结果钳到货币精度（DECIMAL(20,8) 列契约）：MySQL 上对精确 DECIMAL 是恒等，
	// SQLite 上把 NUMERIC 列的 REAL(float64) 运算噪声（如 9.995→9.995000000000001）钳回 8 位，
	// 两方言存储口径一致（实为修掉旧 setBalances 时代 SQLite 存全精度、MySQL 存 8 位的隐性分叉）。
	updates := map[string]any{}
	if !postedDelta.IsZero() {
		updates["posted_balance"] = gorm.Expr("ROUND(posted_balance + ?, 8)", postedDelta)
	}
	if !heldDelta.IsZero() {
		updates["held_amount"] = gorm.Expr("ROUND(held_amount + ?, 8)", heldDelta)
	}
	if len(updates) == 0 {
		return 1, decimal.Zero, nil // 无余额变化（如 actual==0 的 capture 不动 posted）：视为成功 noop
	}
	q := tx.Model(&Account{}).Where("id = ?", accID)
	if guard != "" {
		q = q.Where(guard, guardArgs...)
	}
	res := q.Updates(updates)
	return res.RowsAffected, decimal.Zero, res.Error
}

// readPosted 回读账户 posted_balance（填 capture 的 balance_after 锚点）。
// 调用方应在已对该账户行发过写（持行锁）的事务内调用，回读即结算后真实余额。
func readPosted(tx *gorm.DB, accID uint64) (decimal.Decimal, error) {
	acc := &Account{}
	if err := tx.Select("posted_balance").First(acc, accID).Error; err != nil {
		return decimal.Zero, fmt.Errorf("ledger: account %d: %w", accID, err)
	}
	return acc.PostedBalance, nil
}

func findEntryByIdem(tx *gorm.DB, key string) (*JournalEntry, error) {
	e := &JournalEntry{}
	if err := tx.Where("idempotency_key = ?", key).First(e).Error; err != nil {
		return nil, err
	}
	return e, nil
}

func isDuplicate(err error) bool { return dberr.IsDuplicate(err) }
