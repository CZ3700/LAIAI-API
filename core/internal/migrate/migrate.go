// Package migrate 是版本化 SQL 迁移执行器（设计文档红线 5：本平台永久禁用 AutoMigrate）。
//
// 约定：
//   - 迁移文件命名 NNNN_name.sql（NNNN 递增，字典序即执行序），存于仓库 migrations/
//   - 每个文件在单事务内执行；失败整体回滚，已应用版本记录在 schema_migrations
//   - 按引号和注释外的分号切分，支持 PostgreSQL 美元引号函数体
//   - 只有 Up，没有 Down——回滚靠备份恢复（旧平台 Migration runbook 决策延续）
package migrate

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// advisoryLockID：多副本并发迁移的 PostgreSQL 会话级互斥锁 key。
const advisoryLockID int64 = 7829140001

type Record struct {
	Version   string `gorm:"primaryKey;column:version"`
	AppliedAt string `gorm:"column:applied_at"`
}

func (Record) TableName() string { return "schema_migrations" }

// Up 应用 fsys 根目录下所有未应用的 *.sql 迁移，按文件名字典序。返回本次新应用的版本列表。
//
// 多副本安全：PostgreSQL 上整个迁移流程用会话级 pg_advisory_lock 串行化——N 个 core 副本同时启动时
// 只有一个进程执行迁移，其余阻塞到它释放后再跑（届时迁移已全部 applied，各自空过）。锁持在一条
// 专用连接上直到显式 pg_advisory_unlock。SQLite 测试方言无 advisory lock，靠单连接串行兜底。
func Up(db *gorm.DB, fsys fs.FS) (ran []string, err error) {
	if db.Dialector.Name() != "postgres" {
		return up(db, fsys)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("migrate: db handle: %w", err)
	}
	ctx := db.Statement.Context
	conn, err := sqlDB.Conn(ctx) // 专用连接：锁随此连接的会话存活，直到 pg_advisory_unlock
	if err != nil {
		return nil, fmt.Errorf("migrate: dedicated conn: %w", err)
	}
	defer conn.Close()
	// If lock ownership is uncertain, never put the session back in the pool.
	discard := func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", advisoryLockID); err != nil {
		discard()
		return nil, fmt.Errorf("migrate: acquire advisory lock: %w", err)
	}
	defer func() {
		// Cancellation must stop further migrations, but allow bounded cleanup.
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var released bool
		unlockErr := conn.QueryRowContext(release, "SELECT pg_advisory_unlock($1)", advisoryLockID).Scan(&released)
		if unlockErr == nil && !released {
			unlockErr = errors.New("session did not hold advisory lock")
		}
		if unlockErr != nil {
			discard()
			err = errors.Join(err, fmt.Errorf("migrate: release advisory lock: %w", unlockErr))
		}
	}()

	// Keep every per-file transaction on the lock holder. Borrowing a second
	// slot can deadlock a bounded pool and outlive the session that held the lock.
	locked := db.WithContext(ctx)
	locked.Statement.ConnPool = conn
	return up(locked, fsys)
}

// up 是迁移主体（被 Up 在持有 advisory lock 后调用；SQLite 直接调）。
func up(db *gorm.DB, fsys fs.FS) ([]string, error) {
	if err := ensureTable(db); err != nil {
		return nil, err
	}
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)

	applied := map[string]bool{}
	var records []Record
	if err := db.Find(&records).Error; err != nil {
		return nil, fmt.Errorf("migrate: read schema_migrations: %w", err)
	}
	for _, r := range records {
		applied[r.Version] = true
	}

	var ran []string
	for _, f := range files {
		version := strings.TrimSuffix(f, ".sql")
		if applied[version] {
			continue
		}
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", f, err)
		}
		stmts := splitStatements(string(raw))
		if len(stmts) == 0 {
			return nil, fmt.Errorf("migrate: %s contains no statements", f)
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			for i, s := range stmts {
				if err := tx.Exec(s).Error; err != nil {
					if isAlreadyExists(err) {
						continue
					}
					return fmt.Errorf("migrate: %s statement %d: %w", f, i+1, err)
				}
			}
			return tx.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, CURRENT_TIMESTAMP)", version).Error
		})
		if err != nil {
			return ran, err
		}
		ran = append(ran, version)
	}
	return ran, nil
}

// Status 返回 (已应用, 待应用)。
func Status(db *gorm.DB, fsys fs.FS) (applied []string, pending []string, err error) {
	if err := ensureTable(db); err != nil {
		return nil, nil, err
	}
	var records []Record
	if err := db.Order("version").Find(&records).Error; err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for _, r := range records {
		applied = append(applied, r.Version)
		seen[r.Version] = true
	}
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(files)
	for _, f := range files {
		v := strings.TrimSuffix(f, ".sql")
		if !seen[v] {
			pending = append(pending, v)
		}
	}
	return applied, pending, nil
}

func ensureTable(db *gorm.DB) error {
	// 方言通用的最小表结构（MySQL 与 SQLite 均可执行）
	return db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version VARCHAR(128) NOT NULL PRIMARY KEY,
		applied_at VARCHAR(64) NOT NULL
	)`).Error
}

// isAlreadyExists 判定「对象已存在」类错误（半应用 re-run 幂等用）。跨方言字符串匹配：
// MySQL（1050 表已存在 / 1060 重复列 / 1061 重复键名）与 SQLite（table/index already exists、
// duplicate column name）。仅在迁移=schema 唯一权威的前提下容忍（红线禁 AutoMigrate）。
func isAlreadyExists(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "42P07", "42701", "42710":
			return true
		}
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "already exists") ||
		strings.Contains(s, "duplicate column") ||
		strings.Contains(s, "duplicate key")
}
