package relay

import (
	"database/sql"
	"reflect"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Use the real PostgreSQL binder and Row callback without opening a connection.
func slotDryRun(t testing.TB) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: &sql.DB{}}), &gorm.Config{
		DisableAutomaticPing: true, DryRun: true, Logger: logger.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// Freeze the statement shape before changing how the two placeholders are bound.
func slotReferenceSQL(withGeneration bool) string {
	const columns = `SELECT c.status,c.provider,c.base_url,COALESCE(k.id,0),
            CASE WHEN k.id IS NULL THEN 1 ELSE k.status END,
            CASE WHEN k.id IS NULL THEN c.credential_enc ELSE k.credential_enc END`
	const sources = ` channels c LEFT JOIN channel_credentials k ON k.channel_id=c.id
        WHERE c.id=$1 AND c.owner_org_id=$2 AND (k.id IS NULL OR k.id>0)
          AND NOT EXISTS (SELECT 1 FROM credential_leases WHERE channel_id=c.id)
          AND NOT EXISTS (SELECT 1 FROM channel_credentials WHERE channel_id=c.id OFFSET 1)`
	query := columns + " FROM" + sources
	if withGeneration {
		query = columns + ",g.revision,g.access_revision FROM route_generation g CROSS JOIN" + sources + " AND g.singleton=1"
	}
	return query
}

func TestDirectSlotStatement(t *testing.T) {
	for _, tc := range []struct {
		name       string
		generation *routeGeneration
	}{
		{"selection", nil},
		{"dispatch", &routeGeneration{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := slotDryRun(t)
			var gotSQL string
			var gotArgs []any
			var calls int
			err := db.Callback().Row().Before("gorm:row").Register("test:statement", func(tx *gorm.DB) {
				calls++
				gotSQL = tx.Statement.SQL.String()
				gotArgs = append([]any(nil), tx.Statement.Vars...)
			})
			if err != nil {
				t.Fatal(err)
			}
			wantSQL := slotReferenceSQL(tc.generation != nil)
			for i, ch := range []Channel{
				{ID: 20, OwnerOrgID: 0},
				{ID: 321, OwnerOrgID: 654},
				{ID: 1<<62 + 1, OwnerOrgID: 1<<61 + 7},
			} {
				// DryRun does not return a row. Never admit an absent result.
				if _, direct, err := readDirectSlot(db, &ch, tc.generation); direct || err != ErrCredentialUnavailable {
					t.Fatalf("empty result admitted or wrong error: direct=%t err=%v", direct, err)
				}
				if calls != i+1 || gotSQL != wantSQL || !reflect.DeepEqual(gotArgs, []any{ch.ID, ch.OwnerOrgID}) {
					t.Fatalf("unexpected statement after %d reads: calls=%d sql=%q args=%v", i+1, calls, gotSQL, gotArgs)
				}
			}
		})
	}
}

// Include the same GORM session and callback cost on both revisions. This
// benchmark measures statement construction only, not PostgreSQL latency.
func BenchmarkDirectSlotStatement(b *testing.B) {
	for _, tc := range []struct {
		name       string
		generation *routeGeneration
	}{
		{"selection", nil},
		{"dispatch", &routeGeneration{}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			db := slotDryRun(b)
			ch := &Channel{ID: 321, OwnerOrgID: 654}
			b.ReportAllocs()
			for b.Loop() {
				readDirectSlot(db, ch, tc.generation)
			}
		})
	}
}
