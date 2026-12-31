package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"gorm.io/gorm"
)

// VerifyPGHead is the startup check for an externally migrated deployment.
// Unlike Status it must never create a table, including on an empty database.
func VerifyPGHead(ctx context.Context, db *gorm.DB, dir fs.FS) error {
	if db == nil || db.Dialector.Name() != "postgres" {
		return errors.New("postgres required")
	}
	versions, err := reviewedVersions(dir)
	if err != nil {
		return err
	}
	tables, err := CreatedTables(dir)
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, q := range []string{"SET LOCAL lock_timeout='400ms'", "SET LOCAL statement_timeout='3s'"} {
			if err := tx.Exec(q).Error; err != nil {
				return err
			}
		}
		var names []string
		if err := tx.Raw(`SELECT relname FROM pg_catalog.pg_class
               WHERE relnamespace=current_schema()::regnamespace
                 AND relkind IN ('r','p') AND pg_catalog.pg_table_is_visible(oid)
                 AND current_setting('transaction_read_only')='on'`).Scan(&names).Error; err != nil {
			return err
		}
		if !slices.Contains(names, "schema_migrations") {
			return errors.New("migration history missing")
		}
		var actual []string
		if err := tx.Raw(`SELECT version FROM schema_migrations ORDER BY version COLLATE "C" LIMIT ?`, len(versions)+1).Scan(&actual).Error; err != nil {
			return err
		}
		if !slices.Equal(actual, versions) {
			return errors.New("database migration history does not match the image")
		}
		for _, name := range tables {
			if !slices.Contains(names, name) {
				return fmt.Errorf("required table %q missing", name)
			}
		}
		var ok bool
		if err := tx.Raw(headDimensions).Scan(&ok).Error; err != nil {
			return err
		}
		if !ok {
			return errors.New("log layout, usage dimensions or poll progress function do not match")
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
}

func reviewedVersions(dir fs.FS) ([]string, error) {
	data, err := fs.ReadFile(dir, "versions.txt")
	if err != nil {
		return nil, err
	}
	versions := strings.Fields(string(data))
	files, err := fs.Glob(dir, "*.sql")
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 || len(files) != len(versions) {
		return nil, errors.New("incomplete migration inventory")
	}
	for i, v := range versions {
		if !strings.HasPrefix(v, fmt.Sprintf("%04d_", i+1)) || files[i] != v+".sql" {
			return nil, fmt.Errorf("unmatched migration at position %d", i+1)
		}
	}
	return versions, nil
}

// History alone would accept an old conflict target or a partially restored
// index. Check the objects needed by the writers before starting any role.
const headDimensions = `WITH keys AS (
    SELECT i.indisprimary, array_agg(a.attname::text ORDER BY k.n) AS cols
    FROM pg_catalog.pg_index i
    CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(attnum,n)
    JOIN pg_catalog.pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.attnum
    WHERE i.indrelid='usage_daily_stats'::regclass
      AND i.indisvalid AND i.indisready AND i.indisunique AND i.indimmediate
      AND i.indpred IS NULL AND i.indexprs IS NULL AND k.n<=i.indnkeyatts
    GROUP BY i.indexrelid,i.indisprimary
)
SELECT EXISTS(SELECT 1 FROM keys WHERE indisprimary AND cols=ARRAY['id'])
   AND EXISTS(SELECT 1 FROM keys WHERE NOT indisprimary
              AND cols=ARRAY['stat_date','org_id','user_id','model','api_key_id','channel_id','action_type'])
   AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_class WHERE relnamespace=current_schema()::regnamespace
                   AND relname IN ('invocations','invocations_archive'))
   AND EXISTS(SELECT 1 FROM pg_catalog.pg_class WHERE oid='invocation_attempts'::regclass AND relkind='p')
   AND EXISTS(SELECT 1 FROM pg_catalog.pg_proc p
              WHERE p.pronamespace=current_schema()::regnamespace
                AND p.oid=to_regprocedure('laiai_poll_progress(bigint,varchar,varchar,bigint,varchar,varchar,bigint,bigint,bigint,timestamptz,timestamptz)')
                AND p.prokind='f' AND p.prorettype='void'::regtype AND NOT p.prosecdef AND p.provolatile='v'
                AND has_function_privilege(p.oid,'EXECUTE'))
   AND EXISTS(SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='users'::regclass AND attname='uid' AND NOT attisdropped)`
