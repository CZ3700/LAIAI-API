package server

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/migrate"
)

// No environment is imported except the existing isolated test database.
// Run each drift case in a private schema, leaving no persistent objects.
func TestPGVerifyStartupDoesNotMigrate(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	dir := os.DirFS("../../../migrations")
	verify := func(t *testing.T, want bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		err := migrate.VerifyPGHead(ctx, db, dir)
		if (err == nil) != want {
			t.Fatalf("verified=%t want=%t err=%v", err == nil, want, err)
		}
	}
	verify(t, false)
	var rows int64
	if err := db.Raw("SELECT COUNT(*) FROM pg_class WHERE relnamespace=current_schema()::regnamespace").Scan(&rows).Error; err != nil || rows != 0 {
		t.Fatalf("schema changed during check: objects=%d err=%v", rows, err)
	}
	first := os.DirFS(t.TempDir())
	if err := migrate.VerifyPGHead(t.Context(), db, first); err == nil {
		t.Fatal("empty kit accepted")
	}
	applied, err := migrate.Up(db, dir)
	if err != nil || len(applied) != len(checkedMigrationVersions(t, dir)) {
		t.Fatal("setup failed", err)
	}
	verify(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := migrate.VerifyPGHead(ctx, db, dir); err == nil {
		t.Fatal("ignored cancellation")
	}
	for _, tc := range []struct{ name, damage, restore string }{
		{"unexpected-migration", "INSERT INTO schema_migrations(version,applied_at) VALUES('9999_unknown',CURRENT_TIMESTAMP)", "DELETE FROM schema_migrations WHERE version='9999_unknown'"},
		{"missing-migration", "ALTER TABLE schema_migrations RENAME TO held_history", "ALTER TABLE held_history RENAME TO schema_migrations"},
		{"mismatched-history", "UPDATE schema_migrations SET version='0027_unexpected' WHERE version='0027_key_usage_checkpoints_pg'", "UPDATE schema_migrations SET version='0027_key_usage_checkpoints_pg' WHERE version='0027_unexpected'"},
		{"missing-table", "ALTER TABLE task_steps RENAME TO held_steps", "ALTER TABLE held_steps RENAME TO task_steps"},
		{name: "missing-poll-function",
			damage:  "ALTER FUNCTION laiai_poll_progress RENAME TO held_poll",
			restore: "ALTER FUNCTION held_poll RENAME TO laiai_poll_progress"},
		{name: "poll-without-observation-time",
			damage: `ALTER FUNCTION laiai_poll_progress RENAME TO held_poll;
				CREATE FUNCTION laiai_poll_progress(bigint,varchar,varchar,bigint,varchar,varchar,bigint,bigint,bigint,timestamptz)
				RETURNS void LANGUAGE plpgsql AS $$ BEGIN RETURN; END $$`,
			restore: "DROP FUNCTION laiai_poll_progress; ALTER FUNCTION held_poll RENAME TO laiai_poll_progress"},
		{"old-name", "CREATE VIEW invocations AS SELECT id FROM logs", "DROP VIEW invocations"},
		{"partial-index", "DROP INDEX uidx_usage_daily_stats_dims; CREATE UNIQUE INDEX uidx_usage_daily_stats_dims ON usage_daily_stats (stat_date, org_id, user_id, model,api_key_id,channel_id,action_type) WHERE org_id>0", "DROP INDEX uidx_usage_daily_stats_dims; CREATE UNIQUE INDEX uidx_usage_daily_stats_dims ON usage_daily_stats (stat_date, org_id, user_id, model,api_key_id,channel_id,action_type)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := func(q string) {
				t.Helper()
				if err := db.Exec(q).Error; err != nil {
					t.Fatal(err)
				}
			}
			exec(tc.damage)
			defer exec(tc.restore)
			verify(t, false)
		})
		verify(t, true)
	}
}
