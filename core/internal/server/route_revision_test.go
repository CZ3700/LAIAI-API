package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"gorm.io/gorm"
)

func TestR01ConfigReadOnly(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	if err := v1compat.EnsurePresetRules(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE forward_rules SET name=?, remark=? WHERE eid=?", "manual-name", "retain-this", "18992").Error; err != nil {
		t.Fatal(err)
	}
	w := adminDo(t, f, "POST", "/api/v1/channel-configs", map[string]any{"name": "protected", "provider_type": "openai", "base_url": "https://example.test", "api_key": "synthetic", "rate": 1, "weight": 2}, true)
	var cfg struct{ Data struct{ ID uint64 } }
	if json.Unmarshal(w.Body.Bytes(), &cfg) != nil || cfg.Data.ID == 0 {
		t.Fatalf("config %d", w.Code)
	}
	id := createTestV1Channel(t, f, map[string]any{"name": "read-only", "provider_type": "high_availability_group", "models": []string{"m"}, "groups": []string{"default"}, "status": 1, "config": map[string]any{"sub_channels": []uint64{cfg.Data.ID}}})
	for _, s := range []string{
		"UPDATE channel_groups SET status=0,priority_override=88 WHERE channel_id=?",
		"UPDATE channel_models SET enabled=0,weight_override=44 WHERE channel_id=?",
		"UPDATE channel_sub_targets SET rpm_limit=7,priority_override=14 WHERE channel_id=?",
	} {
		res := db.Exec(s, id)
		if res.Error != nil || res.RowsAffected != 1 {
			t.Fatalf("prepare %v affected=%d", res.Error, res.RowsAffected)
		}
	}
	// Compare every persisted field except the deliberately edited channel
	// note and its own modification time. Never print credentials on failure.
	read := func() map[string][]map[string]any {
		out := map[string][]map[string]any{}
		for _, table := range []string{"forward_rules", "billing_rules", "channel_models", "channel_groups", "channel_sub_targets", "channel_configs", "channels", "channel_credentials", "model_rule_bindings"} {
			var rows []map[string]any
			if err := db.Table(table).Order("rowid").Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			if table == "channels" {
				for _, row := range rows {
					delete(row, "updated_at")
					delete(row, "remark")
				}
			}
			out[table] = rows
		}
		return out
	}
	before := read()
	for range 2 {
		if err := f.srv.WarmCaches(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for range 10 {
		for _, path := range []string{"/api/admin/forward-rules", "/api/v1/forward-rules", "/api/v1/billing-rules", "/api/v1/models", "/api/v1/channels"} {
			if w := adminDo(t, f, http.MethodGet, path, nil, true); w.Code != 200 {
				t.Fatalf("GET %s = %d", path, w.Code)
			}
		}
	}
	afterRead := read()
	for table, v := range before {
		if !reflect.DeepEqual(v, afterRead[table]) {
			t.Errorf("reads mutated %s", table)
		}
	}
	w = adminDo(t, f, http.MethodPut, fmt.Sprintf("/api/v1/channels/%d", id), map[string]any{"remark": "operator note"}, true)
	if w.Code != 200 {
		t.Fatalf("PATCH status %d", w.Code)
	}
	after := read()
	for table, v := range before {
		if !reflect.DeepEqual(v, after[table]) {
			t.Errorf("unrelated edit mutated %s", table)
		}
	}
	var got relay.Channel
	if db.First(&got, id).Error != nil || got.Remark != "operator note" {
		t.Fatal("requested update was not applied")
	}
}

func routingMaintenanceDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS(filepath.Join("..", "..", "..", "migrations"))); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestR01RoutingMaintenance(t *testing.T) {
	db := routingMaintenanceDB(t)
	if err := RunRoutingMaintenance(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Table("forward_rules").Count(&count).Error; err != nil || count < 57 {
		t.Fatalf("presets %d %v", count, err)
	}
	if err := db.Exec(`UPDATE forward_rules SET name='operator owned', config_json='{"target_type":"manual"}' WHERE eid='18992'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := RunRoutingMaintenance(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var after int64
	var rule forward.ForwardRule
	if db.Table("forward_rules").Count(&after).Error != nil || after != count || db.First(&rule, "eid=?", "18992").Error != nil || rule.Name != "operator owned" || !strings.Contains(rule.ConfigJSON, "manual") {
		t.Fatalf("destructive re-run %d -> %d", count, after)
	}
}

func TestR01RoutingMaintenanceKeepsDisabledGroup(t *testing.T) {
	db := routingMaintenanceDB(t)
	if err := db.Exec(`UPDATE group_ratios SET display_name='', description='private group',
		is_public=0, status=0, sort_order=7, ratio=1.25, allowed_levels_json='[3]' WHERE name='default'`).Error; err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if err := RunRoutingMaintenance(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		var group ServiceGroup
		if err := db.First(&group, "name = ?", "default").Error; err != nil {
			t.Fatal(err)
		}
		if group.DisplayName != "默认分组" || group.Description != "private group" || group.IsPublic != 0 ||
			group.Status != 0 || group.SortOrder != 7 || group.Ratio.String() != "1.25" || group.AllowedLevelsJSON != "[3]" {
			t.Fatalf("round %d changed an existing group: %+v", i, group)
		}
	}
}

func TestR01RoutingMaintenanceUsesEffectiveRelations(t *testing.T) {
	db := routingMaintenanceDB(t)
	for _, statement := range []string{
		`INSERT INTO channel_configs(id,name) VALUES (9711,'old-target')`,
		`INSERT INTO channels(id,name,provider,base_url,models,user_groups_csv,config_json,sub_channels_json)
		  VALUES (9701,'current','openai','https://one.invalid','disabled,removed','partner','{"sub_channels":[]}','[9711]'),
		         (9702,'legacy','openai','https://two.invalid','fresh,fresh','','{}','[]'),
		         (9703,'bounded','openai','https://three.invalid','live,deleted','fallback','{}','[]')`,
		`INSERT INTO channel_models(channel_id,model,enabled,weight_override)
		  VALUES (9701,'disabled',0,17),(9703,'live',1,19)`,
		`INSERT INTO channel_groups(channel_id,group_name,status,priority_override)
		  VALUES (9703,'keep',0,7)`,
		`INSERT INTO ext_settings(name,value) VALUES ('v1_channel_meta_json',
		  '{"9701":{"user_groups":["default"],"config":{"sub_channels":[9711]}},
		    "9702":{"user_groups":["legacy"],"config":{"sub_channels":[9711]}}}')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	for round := 0; round <= 2; round++ {
		if round > 0 {
			if err := RunRoutingMaintenance(t.Context(), db); err != nil {
				t.Fatal(err)
			}
		}
		models, err := loadActivePublicChannelModelsTx(db)
		if err != nil || models["disabled"] || models["removed"] || models["deleted"] || !models["fresh"] || !models["live"] {
			t.Errorf("round %d: model relation precedence changed: %v err=%v", round, models, err)
		}
		if round == 0 {
			continue
		}
		for _, check := range []struct {
			name, table, predicate string
			want                   int64
		}{
			{"CSV before settings", "channel_groups", "channel_id=9701 AND group_name='partner' AND status=1", 1},
			{"old group stays absent", "channel_groups", "channel_id=9701 AND group_name='default'", 0},
			{"explicit empty children", "channel_sub_targets", "channel_id=9701", 0},
			{"disabled override retained", "channel_models", "channel_id=9701 AND model='disabled' AND enabled=0 AND weight_override=17", 1},
			{"absent stays absent", "channel_models", "channel_id IN (9701,9703) AND model IN ('removed','deleted')", 0},
			{"legacy model still imported", "channel_models", "channel_id=9702 AND model='fresh' AND enabled=1", 1},
			{"legacy group still imported", "channel_groups", "channel_id=9702 AND group_name='legacy' AND status=1", 1},
			{"legacy child still imported", "channel_sub_targets", "channel_id=9702 AND config_id=9711", 1},
			{"disabled group retained", "channel_groups", "channel_id=9703 AND group_name='keep' AND status=0 AND priority_override=7", 1},
			{"no alternate group", "channel_groups", "channel_id=9703 AND group_name!='keep'", 0},
		} {
			var got int64
			if err := db.Table(check.table).Where(check.predicate).Count(&got).Error; err != nil || got != check.want {
				t.Errorf("round %d %s: got %d want %d err=%v", round, check.name, got, check.want, err)
			}
		}
	}
}

func TestR01RoutingMaintenanceInvalidLegacyMetadata(t *testing.T) {
	db := routingMaintenanceDB(t)
	if err := db.Exec(`INSERT INTO ext_settings(name,value) VALUES ('v1_channel_meta_json','{"1":{"user_groups":"private-sample"}}')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE group_ratios SET display_name='' WHERE name='default'`).Error; err != nil {
		t.Fatal(err)
	}
	err := RunRoutingMaintenance(t.Context(), db)
	if err == nil || strings.Contains(err.Error(), "private-sample") {
		t.Fatal("malformed channel metadata must abort without reporting its value")
	}
	var group ServiceGroup
	if err := db.First(&group, "name = ?", "default").Error; err != nil || group.DisplayName != "" {
		t.Fatal("metadata failure committed an earlier write")
	}
}

func TestR01RoutingMaintenanceReservesExistingIDs(t *testing.T) {
	db := routingMaintenanceDB(t)
	if err := db.Exec(`INSERT INTO model_rule_bindings (model,uid,mid) VALUES
		('orphan',0,''), ('owner',41,'m-42'), ('second',40,'m-42-1')`).Error; err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if err := RunRoutingMaintenance(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		var rows []struct {
			Model string
			UID   uint64
			Mid   string
		}
		if err := db.Table("model_rule_bindings").Select("model,uid,mid").
			Where("model IN ?", []string{"owner", "orphan", "second"}).Order("model").Scan(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != 3 || rows[0].UID != 42 || rows[0].Mid != "m-42-2" ||
			rows[1].UID != 41 || rows[1].Mid != "m-42" || rows[2].UID != 40 || rows[2].Mid != "m-42-1" {
			t.Fatalf("round %d drifted from reserved identifiers: %+v", i, rows)
		}
	}
}

func TestR01RoutingMaintenanceRejectsAmbiguousMID(t *testing.T) {
	db := routingMaintenanceDB(t)
	if err := db.Exec(`UPDATE group_ratios SET display_name='' WHERE name='default'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO model_rule_bindings (model,uid,mid) VALUES
		('orphan',0,''), ('owner',41,'300071')`).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{db: db}
	if err := s.updateV1ModelExt(db, "orphan", func(ext *v1ModelExt) { ext.Mid = "300071" }); err != nil {
		t.Fatal(err)
	}
	if preview, err := InspectRoutingMaintenance(t.Context(), db); err != nil || !preview.Blocked() || preview.MIDConflicts != 1 {
		t.Fatalf("missed legacy MID conflict: %+v err=%v", preview, err)
	}
	if err := RunRoutingMaintenance(t.Context(), db); err == nil || !strings.Contains(err.Error(), "legacy MID conflict") {
		t.Fatalf("expected explicit legacy conflict, got %v", err)
	}
	var unchanged int64
	if err := db.Raw(`SELECT COUNT(*) FROM group_ratios g, model_rule_bindings b
		WHERE g.name='default' AND g.display_name='' AND b.model='orphan' AND b.uid=0 AND b.mid=''`).Scan(&unchanged).Error; err != nil || unchanged != 1 {
		t.Fatalf("conflict leaked a partial write: %d %v", unchanged, err)
	}
}

func TestR01RelationPatch(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	id := createTestV1Channel(t, f, map[string]any{"name": "test", "models": []string{"keep", "drop"}, "groups": []string{"default", "edge"}, "status": 1, "config": map[string]any{"retain": true}})
	path := fmt.Sprintf("/api/v1/channels/%d", id)
	for _, sql := range []string{"UPDATE channel_groups SET status=0,priority_override=88 WHERE channel_id=? AND group_name='edge'", "UPDATE channel_models SET enabled=0,weight_override=44 WHERE channel_id=? AND model='keep'"} {
		if err := db.Exec(sql, id).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []map[string]any{
		{"name": "renamed"},
		{"models": []string{"keep", "add"}, "groups": []string{"default", "edge"}, "config": map[string]any{"other": 1}},
		{"groups": []string{}, "models": []string{}},
		{"groups": []string{"edge", "default"}, "models": []string{"keep", "add"}},
	} {
		w := adminDo(t, f, "PUT", path, p, true)
		if w.Code != 200 {
			t.Fatalf("patch %v = %d", p, w.Code)
		}
		if groups, ok := p["groups"].([]string); ok && len(groups) == 0 {
			if !strings.Contains(w.Body.String(), `"groups":[]`) {
				t.Fatal("empty membership fell back to default")
			}
			var n int64
			if err := db.Table("channel_groups").Where("channel_id=? AND status=1", id).Count(&n).Error; err != nil || n != 0 {
				t.Fatal("retained groups after clearing")
			}
		}
	}
	var cm relay.ChannelModelMeta
	var cg relay.ChannelGroupMeta
	var ch relay.Channel
	if db.Where("channel_id=? AND model='keep'", id).Take(&cm).Error != nil || cm.Enabled != 0 || cm.WeightOverride != 44 {
		t.Error("disabled model changed")
	}
	if db.Where("channel_id=? AND group_name='edge'", id).Take(&cg).Error != nil || cg.Status != 0 || cg.PriorityOverride == nil || *cg.PriorityOverride != 88 {
		t.Error("disabled group changed")
	}
	if db.First(&ch, id).Error != nil || !strings.Contains(ch.ConfigJSON, `"retain":true`) || ch.Name != "renamed" {
		t.Error("partial configuration overwritten")
	}
	for _, p := range []map[string]any{{"name": "illegal", "config": map[string]any{"sub_channels": []uint64{4711}}}, {"name": "illegal", "model_mapping": map[string]string{"re:[": "x"}}} {
		if w := adminDo(t, f, "PUT", path, p, true); w.Code != 400 {
			t.Fatalf("invalid %v got %d", p, w.Code)
		}
	}
	if db.First(&ch, id).Error != nil || ch.Name != "renamed" {
		t.Error("failed patch persisted")
	}
	if err := db.Exec("CREATE TRIGGER force_rollback BEFORE INSERT ON channel_models BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	if w := adminDo(t, f, "PUT", path, map[string]any{"name": "bad", "models": []string{"new"}}, true); w.Code != 500 {
		t.Fatalf("fault %d", w.Code)
	}
	if db.First(&ch, id).Error != nil || ch.Name != "renamed" {
		t.Error("rollback failed")
	}
}
func TestR01RuleReferences(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	for i := 1; i <= 3; i++ {
		r := forward.ForwardRule{ID: uint64(i), EID: fmt.Sprint(13000 + i), Name: fmt.Sprint("rule_", i), IsActive: 1, Category: "聊天", ConfigJSON: "{}"}
		if i == 3 {
			r.Category = "视频"
		}
		if err := db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}
	origin := pricing.ModelRuleBinding{Model: "public", ModelAlias: "manual", UID: 88, Mid: "m-88", Remark: "retain", ForwardRuleIDs: "[1,2]", IsActive: 1, IsListed: 1, EnableLogContent: 1}
	if err := db.Create(&origin).Error; err != nil {
		t.Fatal(err)
	}
	if w := adminDo(t, f, "PUT", "/api/admin/model-rule-bindings/public", map[string]any{"display_name": "label"}, true); w.Code != 200 {
		t.Fatalf("binding patch %d", w.Code)
	}
	var b pricing.ModelRuleBinding
	if db.First(&b, "model=?", "public").Error != nil || b.ForwardRuleIDs != "[1,2]" || b.UID != 88 || b.Remark != "retain" || b.EnableLogContent != 1 || b.ModelAlias != "manual" || b.DisplayName != "label" {
		t.Error("binding lost hidden fields")
	}
	id := createTestV1Channel(t, f, map[string]any{"name": "active", "models": []string{"public"}, "default_forward_rule_id": 1, "model_forward_rules": map[string]uint64{"public": 1}})
	path := "/api/admin/forward-rules/1"
	w := adminDo(t, f, "PUT", path, map[string]any{"is_active": false}, true)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "public") || !strings.Contains(w.Body.String(), "channel_ids") {
		t.Errorf("reference guard %d", w.Code)
	}
	for _, rid := range []int{1, 3, 999} {
		if w := adminDo(t, f, "PUT", path, map[string]any{"is_active": false, "replacement_rule_id": rid}, true); w.Code != 409 {
			t.Errorf("incompatible %d accepted", rid)
		}
	}
	if w := adminDo(t, f, "PUT", path, map[string]any{"is_active": false, "replacement_rule_id": 2}, true); w.Code != 200 {
		t.Fatalf("replacement %d", w.Code)
	}
	var ch relay.Channel
	var cm relay.ChannelModelMeta
	if db.First(&b, "model=?", "public").Error != nil || b.ForwardRuleIDs != "[2]" || db.First(&ch, id).Error != nil || ch.DefaultForwardRuleID != 2 || db.Where("channel_id=?", id).Take(&cm).Error != nil || cm.ForwardRuleID != 2 {
		t.Error("partial replacement")
	}
	path = "/api/admin/forward-rules/2"
	if w := adminDo(t, f, "DELETE", path, nil, true); w.Code != 409 {
		t.Fatal("dangling delete")
	}
	if w := adminDo(t, f, "PUT", path, map[string]any{"is_active": false, "disable_dependents": true}, true); w.Code != 200 {
		t.Fatalf("disable dependencies %d", w.Code)
	}
	if db.First(&b, "model=?", "public").Error != nil || b.IsActive != 0 || db.First(&ch, id).Error != nil || ch.Status == 1 || db.Where("channel_id=?", id).Take(&cm).Error != nil || cm.Enabled == 1 {
		t.Error("incomplete dependency disable")
	}
}

func TestR01SnapshotSwap(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS(filepath.Join("..", "..", "..", "migrations"))); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	kr := testKeyring(t)
	enc, err := kr.Encrypt("snapshot-fixture")
	if err != nil {
		t.Fatal(err)
	}
	ch := relay.Channel{Name: "a", Provider: "openai", BaseURL: "https://a.invalid", CredentialEnc: enc, Models: "public", Status: 1, Weight: 1, UserGroupsCSV: "default"}
	cfg := func(tag string) string {
		return fmt.Sprintf(`{"path_rewrite":{"old":"/v1/chat/completions","new":"/%s/{model}"}}`, tag)
	}
	rule := forward.ForwardRule{ID: 1, EID: "17001", Name: "rule_a", Category: "聊天", ConfigJSON: cfg("a"), IsActive: 1}
	b := pricing.ModelRuleBinding{Model: "public", ModelAlias: "a", IsActive: 1, IsListed: 1, ForwardRuleIDs: "[1]"}
	for _, row := range []any{&ch, &rule, &b} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	r := relay.New(db, kr, nil, slog.Default())
	key := &identity.APIKey{OrgID: 77, GroupName: "default"}
	generation := func() uint64 {
		var rev uint64
		if err := db.Table("route_generation").Select("revision").Scan(&rev).Error; err != nil {
			t.Fatal(err)
		}
		return rev
	}
	start := generation()
	before, err := r.PinRoute(ctx)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(ctx context.Context, want string) error {
		got, err := r.PickRoutedChannel(ctx, key, "public", 0, nil, nil)
		if err != nil {
			return err
		}
		fwd, err := r.ResolveChannelRule(ctx, got, "public", "聊天", "/v1/chat/completions")
		if err != nil {
			return err
		}
		if fwd == nil || r.ResolveUpstreamModel(got, "public") != want || got.BaseURL != "https://"+want+".invalid" || fwd.UpstreamPath != "/"+want+"/"+want || got.RouteRevision() == 0 {
			return fmt.Errorf("mixed route want %s revision %d", want, got.RouteRevision())
		}
		return nil
	}
	if err := verify(before, "a"); err != nil {
		t.Fatal(err)
	}
	update := func(tag string, abort bool) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&relay.Channel{}).Where("id=?", ch.ID).Update("base_url", "https://"+tag+".invalid").Error; err != nil {
				return err
			}
			if err := tx.Model(&pricing.ModelRuleBinding{}).Where("model=?", "public").Update("model_alias", tag).Error; err != nil {
				return err
			}
			if err := tx.Model(&forward.ForwardRule{}).Where("id=?", rule.ID).Update("config_json", cfg(tag)).Error; err != nil {
				return err
			}
			if abort {
				return errors.New("abort")
			}
			return nil
		})
	}
	if err := update("b", true); err == nil || generation() != start {
		t.Fatal("rolled-back revision published")
	}
	var wg sync.WaitGroup
	begin := make(chan struct{})
	ready := make(chan struct{}, 1000)
	result := make(chan error, 1000)
	for i := range 1000 {
		wg.Go(func() {
			view := before
			want := "a"
			ready <- struct{}{}
			<-begin
			if i%2 == 1 {
				next, err := r.PinRoute(ctx)
				if err != nil {
					result <- err
					return
				}
				view = next
				want = "b"
			}
			result <- verify(view, want)
		})
	}
	for range 1000 {
		<-ready
	}
	if err := update("b", false); err != nil {
		close(begin)
		wg.Wait()
		t.Fatal(err)
	}
	r.InvalidateCache(relay.KindAll, "")
	close(begin)
	wg.Wait()
	close(result)
	for err := range result {
		if err != nil {
			t.Fatal(err)
		}
	}
	bver := generation()
	if bver <= start {
		t.Fatal("revision did not advance")
	}
	if err := db.Model(&forward.ForwardRule{}).Where("id=?", rule.ID).Update("config_json", "{bad").Error; err != nil {
		t.Fatal(err)
	}
	r.InvalidateCache(relay.KindAll, "")
	if _, err := r.PinRoute(ctx); err == nil {
		t.Fatal("invalid rule compiled")
	}
	if err := verify(before, "a"); err != nil {
		t.Fatalf("previously pinned view changed: %v", err)
	}
	if err := update("a", false); err != nil {
		t.Fatal(err)
	}
	r.InvalidateCache(relay.KindAll, "")
	view, err := r.PinRoute(ctx)
	if err != nil || generation() <= bver {
		t.Fatalf("republish %v", err)
	}
	if err := verify(view, "a"); err != nil {
		t.Fatal(err)
	}
}
