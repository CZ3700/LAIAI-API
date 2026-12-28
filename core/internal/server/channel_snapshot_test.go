package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/laiai/laiai-next/core/internal/migrate"
	"gorm.io/gorm"
)

// Each projection reads the same isolated schema before and after the upgrade.
func openPGProjectionFixture(t *testing.T) (*gorm.DB, func() int) {
	t.Helper()
	db := openIsolatedPGTestDB(t)
	dir := os.DirFS("../../../migrations")
	versions := checkedMigrationVersions(t, dir)
	history := fstest.MapFS{}
	for _, version := range versions {
		if version >= "0016_" {
			break
		}
		name := version + ".sql"
		data, err := fs.ReadFile(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		history[name] = &fstest.MapFile{Data: data}
	}
	if ran, err := migrate.Up(db, history); err != nil || len(ran) != 15 {
		t.Fatalf("legacy migrations=%d err=%v", len(ran), err)
	}
	return db, func() int {
		t.Helper()
		if ran, err := migrate.Up(db, dir); err != nil || len(ran) != len(versions)-15 {
			t.Fatalf("upgrade migrations=%d err=%v", len(ran), err)
		}
		return len(versions)
	}
}

// Both sides of the upgrade must permit the same read-only projection,
// including disabled and organization-owned channels beyond page one.
func TestPGChannelUpgradeProjection(t *testing.T) {
	db, upgrade := openPGProjectionFixture(t)
	mediaSQL(t, db, `INSERT INTO channels (name,provider,base_url,credential_enc,owner_org_id,converter,status)
		SELECT 'fixture-'||i,'openai','local-only','omit-this-value',0,'',1 FROM generate_series(1,201) AS i`)
	names := []string{"bedrock_bearer", "coze_chat", "dify_chat", "jimeng_gateway", "spark_ws", "vertex_express", "xai_video"}
	for i, name := range names {
		mediaSQL(t, db, `INSERT INTO channels (name,provider,base_url,credential_enc,owner_org_id,converter,status)
			VALUES (?,?,'local-only','omit-this-value',?,'none',0)`, "old-"+name, name, 987654321+i)
	}

	query, err := os.ReadFile("../../../scripts/relay-conformance/history/channel_snapshot.sql")
	if err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		var text string
		err := db.Transaction(func(tx *gorm.DB) error {
			return tx.Raw(string(query)).Row().Scan(&text)
		}, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"local-only", "omit-this-value", "owner_org_id", "98765432", "fixture-", "old-"} {
			if strings.Contains(text, private) {
				t.Fatal("unnecessary channel fields exported")
			}
		}
		return text
	}
	first := read()
	var view struct {
		Version, Platform, Organization int
		Rows                            []struct {
			ID                         uint64
			Scope, Provider, Converter string
		}
	}
	if err := json.Unmarshal([]byte(first), &view); err != nil {
		t.Fatal(err)
	}
	if view.Version != 1 || view.Platform != 201 || view.Organization != len(names) || len(view.Rows) != 201+len(names) {
		t.Fatal("projection lost channels")
	}
	for i, row := range view.Rows {
		if row.ID == 0 || i > 0 && row.ID <= view.Rows[i-1].ID {
			t.Fatal("channel order")
		}
		if i < 201 {
			if row.Scope != "platform" || row.Provider != "openai" || row.Converter != "" {
				t.Fatal("unexpected platform choice")
			}
		} else if row.Scope != "organization" || row.Provider != names[i-201] || row.Converter != "none" {
			t.Fatal("missing organization choice")
		}
	}
	version := upgrade()
	if read() != first {
		t.Fatal("channel projection changed after upgrade")
	}
	t.Logf("upgrade %d to %d platform=%d organization=%d sha256=%x", 15, version, view.Platform, view.Organization, sha256.Sum256([]byte(first)))
}
