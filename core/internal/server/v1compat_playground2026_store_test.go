//go:build integration

package server

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
)

// Interrupt only the receipt for the transaction that stores the asset row.
// The primary may already have committed it by the time the gateway sees EOF.
type studioCommitPool struct {
	*sql.DB
	rollback bool
	dropped  atomic.Bool
}

type studioAssetTx struct {
	*sql.Tx
	pool        *studioCommitPool
	writesAsset bool
}

func (p *studioCommitPool) BeginTx(ctx context.Context, opt *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opt)
	if err != nil {
		return nil, err
	}
	return &studioAssetTx{Tx: tx, pool: p}, nil
}
func (tx *studioAssetTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	if strings.Contains(q, `INSERT INTO "playground_2026_assets"`) || strings.Contains(q, `UPDATE "playground_2026_assets"`) {
		tx.writesAsset = true
	}
	return tx.Tx.QueryContext(ctx, q, args...)
}
func (tx *studioAssetTx) Commit() error {
	if !tx.writesAsset || !tx.pool.dropped.CompareAndSwap(false, true) {
		return tx.Tx.Commit()
	}
	if tx.pool.rollback {
		if err := tx.Tx.Rollback(); err != nil {
			return err
		}
	} else if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func TestPlayground2026StorageCommitPG(t *testing.T) {
	for _, scenario := range []string{"committed", "rolled-back"} {
		t.Run(scenario, func(t *testing.T) {
			var uploads, deletes atomic.Int32
			origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "PUT":
					uploads.Add(1)
				case "DELETE":
					deletes.Add(1)
				default:
					t.Errorf("unexpected operation: %s", r.Method)
				}
				w.WriteHeader(200)
			}))
			defer origin.Close()
			rig := newMediaRig(t, origin.URL, 10)
			client := origin.Client()
			client.Transport = rewriteStorageTransport{base: client.Transport, host: strings.TrimPrefix(origin.URL, "https://")}
			rig.app.srv.storageHTTPClient = client
			storage := `{"default_provider":"tos","tos_access_key":"ak","tos_secret_key":"sk","tos_endpoint":"https://tos-cn-beijing.volces.com","tos_region":"cn-beijing","tos_bucket":"demo"}`
			mediaSQL(t, rig.db, "INSERT INTO ext_settings(name,value) VALUES('storage_settings',?) ON CONFLICT(name) DO UPDATE SET value=excluded.value", storage)
			rig.app.srv.invalidateSettingsCache()
			pool, err := rig.db.DB()
			if err != nil {
				t.Fatal(err)
			}
			drop := &studioCommitPool{DB: pool, rollback: scenario == "rolled-back"}
			session := rig.db.Session(&gorm.Session{Context: t.Context()})
			session.Statement.ConnPool = drop
			rig.app.srv.db = session
			w, asset := postMultipart(t, rig.app, "/api/v1/playground-2026/assets/upload", rig.token, "file", "reef.png", "image/png", fixtureImageBytes(t), nil)
			var count int64
			if err := rig.peer.Table("playground_2026_assets").Where("org_id=? AND is_deleted=0 AND object_key<>''", rig.org).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if !drop.dropped.Load() || uploads.Load() != 1 || deletes.Load() != 0 {
				t.Errorf("dropped=%v uploads=%d deletes=%d", drop.dropped.Load(), uploads.Load(), deletes.Load())
			}
			if drop.rollback {
				if w.Code < 500 || count != 0 {
					t.Errorf("rolled back: status=%d count=%d", w.Code, count)
				}
			} else if w.Code != 201 || count != 1 || asset["id"] == nil {
				t.Errorf("lost acknowledgement: status=%d count=%d", w.Code, count)
			}
		})
	}
}
