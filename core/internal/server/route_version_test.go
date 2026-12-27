package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"gorm.io/gorm"
)

// Boot two independent relay caches, including the actual pubsub worker, then
// simulate a delivered-but-lost notification by marking its outbox row sent
// inside the same transaction. The second branch can only converge by polling.
func TestR12MissedEvent(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS(filepath.Join("..", "..", "..", "migrations"))); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	kr := testKeyring(t)
	enc, err := kr.Encrypt("synthetic-key")
	if err != nil {
		t.Fatal(err)
	}
	origin := relay.Channel{Name: "controlled", Provider: "openai", Status: 1, Weight: 3, Models: "public", CredentialEnc: enc, BaseURL: "https://synthetic.invalid", UserGroupsCSV: "default"}
	org := identity.Organization{Name: "scope", Slug: "scope", Group: "default", Status: identity.StatusActive}
	for _, obj := range []any{&origin, &org} {
		if err := db.Create(obj).Error; err != nil {
			t.Fatal(err)
		}
	}
	plain, k, err := identity.IssueKey(db, identity.IssueKeyInput{OrgID: org.ID, GroupName: "default"})
	if err != nil {
		t.Fatal(err)
	}
	client := testredis.Start(t)
	const topic = "laiai:cache:invalidate"
	nodes := []*relay.Relay{relay.New(db, kr, nil, slog.Default()), relay.New(db, kr, nil, slog.Default())}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		wg.Wait()
		for _, node := range nodes {
			node.StopInvalidations()
		}
	})
	check := func(want int, limit time.Duration) uint64 {
		t.Helper()
		var primary uint64
		if err := db.Table("route_generation").Select("revision").Scan(&primary).Error; err != nil {
			t.Fatal(err)
		}
		until := time.Now().Add(limit)
		for time.Now().Before(until) {
			ready := true
			for _, r := range nodes {
				ch, err := r.PickRoutedChannel(ctx, k, "public", 0, nil, nil)
				if err != nil || ch.Weight != want || ch.RouteRevision() != primary || r.RouteWatermark() != primary {
					ready = false
				}
			}
			if ready {
				return primary
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("replicas failed to converge on revision %d in %v (%d,%d)", primary, limit, nodes[0].RouteWatermark(), nodes[1].RouteWatermark())
		return 0
	}
	for _, node := range nodes {
		node.SubscribeInvalidations(client)
		wg.Go(func() { node.RunRouteSync(ctx) })
	}
	start := check(3, 2*time.Second)
	waitUntil := time.Now().Add(time.Second)
	for {
		if counts, err := client.PubSubNumSub(ctx, topic).Result(); err == nil && counts[topic] >= 2 {
			break
		}
		if time.Now().After(waitUntil) {
			t.Fatal("subscription timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
	change := func(weight int, drop bool) {
		t.Helper()
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&relay.Channel{}).Where("id=?", origin.ID).Update("weight", weight).Error; err != nil {
				return err
			}
			if drop {
				return tx.Exec("UPDATE route_revisions SET published_at=now() WHERE published_at IS NULL").Error
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	change(7, false)
	next := check(7, time.Second)
	if next <= start {
		t.Fatal("missing revision")
	}
	for _, revision := range []uint64{next, next, start, next + 5000} {
		payload, _ := json.Marshal(map[string]any{"kind": "all", "revision": revision})
		if err := client.Publish(ctx, topic, payload).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if got := check(7, time.Second); got != next {
		t.Fatal("accepted an uncommitted watermark")
	}
	change(9, true)
	check(9, 3*time.Second)
	// Freeze the views before the revocation. Even when the subscriptions and
	// periodic workers miss it, the next dispatch must consult the primary.
	key, err := nodes[1].VerifyAPIKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	view, err := nodes[1].PinRoute(ctx)
	if err != nil {
		t.Fatal(err)
	}
	target, err := nodes[1].PickRoutedChannel(view, key, "public", 0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = nodes[1].CheckDispatch(view, key, target); err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&identity.APIKey{}).Where("id=?", key.ID).Update("status", identity.StatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if !errors.Is(n.CheckDispatch(view, key, target), relay.ErrRouteRevoked) {
			t.Error("stale permission dispatched")
		}
		if _, err := n.VerifyAPIKey(ctx, plain); !errors.Is(err, identity.ErrKeyRevoked) {
			t.Errorf("stale key cached after denial: %v", err)
		}
	}
	blocked, stop := context.WithCancel(view)
	stop()
	if nodes[1].CheckDispatch(blocked, key, target) == nil {
		t.Fatal("missing authority was accepted")
	}
	if err := db.Exec("UPDATE api_keys SET status=1 WHERE id=?", key.ID).Error; err != nil {
		t.Fatal(err)
	}
	check(9, 3*time.Second)
	key, err = nodes[0].VerifyAPIKey(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	target, err = nodes[0].PickRoutedChannel(ctx, key, "public", 0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&relay.Channel{}).Where("id=?", origin.ID).Update("status", 2).Error; err != nil {
		t.Fatal(err)
	}
	if !errors.Is(nodes[0].CheckDispatch(ctx, key, target), relay.ErrRouteRevoked) {
		t.Fatal("disabled target retained dispatch permission")
	}
	var bad int64
	if err := db.Table("route_revisions").Where("length(checksum)<>64 OR scope NOT IN ('channels','api_keys','organizations')").Count(&bad).Error; err != nil || bad != 0 {
		t.Fatalf("invalid outbox metadata %d %v", bad, err)
	}
}
