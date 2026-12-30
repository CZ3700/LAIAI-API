package identity

import (
	"errors"
	"testing"
	"time"
)

func TestEnsureManagedPlaygroundKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		change  string
		wantErr error
	}{
		{name: "reuse"},
		{name: "disabled", change: "UPDATE api_keys SET status=0", wantErr: ErrKeyRevoked},
		{name: "expired", change: "UPDATE api_keys SET expires_at='2021-01-01 00:00:00'", wantErr: ErrKeyExpired},
		{name: "removed", change: "DELETE FROM org_members", wantErr: ErrNotActiveMember},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := setupDB(t)
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pool.Close() })
			pool.SetMaxOpenConns(1)
			if err := db.Exec(`
				INSERT INTO organizations (id, slug, name) VALUES (1, 'studio', 'Studio');
				INSERT INTO users (id, email, email_canonical) VALUES (1, 'studio@example.test', 'studio@example.test');
				INSERT INTO org_members (org_id, user_id) VALUES (1,1)`).Error; err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			key, err := EnsureManagedPlaygroundKey(t.Context(), db, 1, 1, now)
			if err != nil || key.OnlyPlayground2026 != 1 {
				t.Fatalf("initial key: %v", err)
			}
			if tc.change != "" {
				if err := db.Exec(tc.change).Error; err != nil {
					t.Fatal(err)
				}
			}
			again, err := EnsureManagedPlaygroundKey(t.Context(), db, 1, 1, now)
			if !errors.Is(err, tc.wantErr) || (err == nil && again.ID != key.ID) {
				t.Fatalf("unexpected replacement or error: got %v, want %v", err, tc.wantErr)
			}
		})
	}
}
