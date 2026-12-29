package server

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

func TestV1ChannelTargetSettings(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	checkV1ChannelTargetSettings(t, f, db)
}

func TestPGV1ChannelTargetSettings(t *testing.T) {
	f, db, _ := routeAdminPG(t)
	checkV1ChannelTargetSettings(t, f, db)
}

func checkV1ChannelTargetSettings(t *testing.T, f *gin999, db *gorm.DB) {
	type obj = map[string]any
	const root = "/api/v1/channels"
	preset := func(name string) uint64 {
		t.Helper()
		w := adminDo(t, f, "POST", "/api/v1/channel-configs", obj{"name": name, "provider_type": "openai", "base_url": "http://127.0.0.1:1", "status": 1}, true)
		var resp struct{ Data struct{ ID uint64 } }
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Data.ID == 0 {
			t.Fatalf("create upstream: %d", w.Code)
		}
		return resp.Data.ID
	}
	a, b, other := preset("ocean-a"), preset("ocean-b"), preset("unrelated")
	defaults := obj{"status": 1, "rpm_limit": 0, "model_mapping": obj{}}
	edited := obj{"priority": 0, "weight": 17, "status": 0, "rpm_limit": 9, "model_mapping": obj{"tidal": "tidal-1"}}
	change := func(id uint64, from, to obj) obj { return obj{"config_id": id, "before": from, "after": to} }
	ch := createTestV1Channel(t, f, obj{"provider_type": "high_availability_group", "name": "ocean", "status": 0,
		"config":         obj{"sub_channels": []uint64{a, b}},
		"target_changes": []obj{change(a, defaults, edited)},
	})
	load := func(id uint64) ChannelSubTargetRow {
		t.Helper()
		var r ChannelSubTargetRow
		if err := db.Where("channel_id=? AND config_id=?", ch, id).First(&r).Error; err != nil {
			t.Fatal(err)
		}
		return r
	}
	checkEdited := func() {
		t.Helper()
		r := load(a)
		if r.Status != 0 || r.PriorityOverride == nil || *r.PriorityOverride != 0 || r.WeightOverride == nil || *r.WeightOverride != 17 || r.RPMLimit != 9 || r.ModelMappingJSON != "{\"tidal\":\"tidal-1\"}" {
			t.Errorf("effective routing state did not match submitted edits: %+v", r)
		}
	}
	checkEdited()
	put := func(body obj, want int) {
		t.Helper()
		w := adminDo(t, f, "PUT", fmt.Sprintf("%s/%d", root, ch), body, true)
		if w.Code != want {
			t.Fatalf("save: got %d want %d", w.Code, want)
		}
	}
	checkV1RuntimeLimits(t, db, ch, put)
	// A legacy full save or stale display copy must not reactivate disabled targets.
	put(obj{"config": obj{"sub_channels": []uint64{a, b}, "upstream_overrides": obj{fmt.Sprint(a): obj{"weight": 64}}}}, 200)
	checkEdited()
	w := adminDo(t, f, "GET", root, nil, true)
	var out struct {
		Data []struct {
			ID     uint64
			Config struct {
				Overrides map[string]struct {
					Status *int
					Weight int
				} `json:"upstream_overrides"`
				Aliases map[string]map[string]string `json:"ha_model_mapping"`
			}
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal("reload list")
	}
	found := false
	for _, row := range out.Data {
		if row.ID != ch {
			continue
		}
		o := row.Config.Overrides[fmt.Sprint(a)]
		found = o.Status != nil && *o.Status == 0 && o.Weight == 17 && row.Config.Aliases["tidal"][fmt.Sprint(a)] == "tidal-1"
	}
	if !found {
		t.Error("editor did not return actual override and model alias")
	}
	// Check the whole transaction rolls back, including edits before a stale target.
	put(obj{"name": "wrong", "target_changes": []obj{change(b, defaults, edited), change(a, defaults, edited)}}, 409)
	if load(b).Status != 1 {
		t.Error("partial write on conflict")
	}
	var name string
	if err := db.Table("channels").Where("id=?", ch).Pluck("name", &name).Error; err != nil || name != "ocean" {
		t.Errorf("name rollback: %v %s", err, name)
	}
	for _, bad := range [][]obj{
		{change(other, defaults, edited)}, {change(a, edited, defaults), change(a, defaults, edited)},
		{change(a, edited, obj{"status": -1})}, {change(a, edited, obj{"status": 1, "rpm_limit": -1})},
		{change(a, edited, obj{"status": 1, "weight": 0})}, {change(a, edited, obj{"status": 1, "model_mapping": obj{"tidal": " "}})},
	} {
		put(obj{"target_changes": bad}, 400)
	}
	checkEdited()
	put(obj{"expected_sub_channels": []uint64{b}, "config": obj{"sub_channels": []uint64{a}}}, 409)
	var stored relay.Channel
	if err := db.First(&stored, ch).Error; err != nil {
		t.Fatal(err)
	}
	meta := f.srv.loadV1ChannelMetaMap()[ch]
	chosen, choices, err := f.srv.v1ProbeTargets(db, &stored, meta, nil)
	if err != nil || chosen == nil || chosen.ID != b || len(choices) != 2 || choices[1].Status != 0 {
		t.Fatalf("default did not skip disabled upstream: %v", err)
	}
	for _, id := range []uint64{a, other} {
		if _, _, err := f.srv.v1ProbeTargets(db, &stored, meta, &id); err == nil {
			t.Fatal("probed a disabled or unrelated upstream")
		}
	}
	enabled := obj{"priority": 9, "weight": 17, "status": 1, "rpm_limit": 9, "model_mapping": obj{"tidal": "tidal-1"}}
	put(obj{"target_changes": []obj{change(a, edited, enabled)}}, 200)
	chosen, _, err = f.srv.v1ProbeTargets(db, &stored, meta, nil)
	if err != nil || chosen == nil || chosen.ID != a || stored.UpstreamModel("tidal") != "tidal-1" {
		t.Fatalf("probe does not use saved aliases: %v", err)
	}

	put(obj{"target_changes": []obj{change(a, enabled, defaults)}}, 200)
	r := load(a)
	if r.Status != 1 || r.RPMLimit != 0 || r.PriorityOverride != nil || r.WeightOverride != nil || r.ModelMappingJSON != "{}" {
		t.Errorf("overrides did not reset: %+v", r)
	}
}

func checkV1RuntimeLimits(t *testing.T, db *gorm.DB, id uint64, put func(map[string]any, int)) {
	t.Helper()
	type obj = map[string]any
	check := func(limit int, first, idle, total time.Duration) {
		t.Helper()
		var stored relay.Channel
		if err := db.First(&stored, id).Error; err != nil {
			t.Fatal(err)
		}
		if stored.EffectiveMaxConcurrent(3) != limit || stored.EffectiveFirstByteTimeout(time.Second) != first ||
			stored.EffectiveStreamChunkIdleTimeout(time.Minute) != idle || stored.EffectiveStreamMaxDuration(time.Hour) != total {
			t.Error("relay did not apply channel request limits")
		}
		var settings obj
		if err := json.Unmarshal([]byte(stored.ConfigJSON), &settings); err != nil || settings["tos_storage_days"] != float64(7) {
			t.Error("unrelated provider configuration changed")
		}
	}
	put(obj{"config": obj{"max_concurrent_streams": 9, "first_byte_timeout_seconds": 15, "tos_storage_days": 7}}, 200)
	check(9, 15*time.Second, time.Minute, time.Hour)
	put(obj{"config": obj{
		"max_concurrent_streams": nil, "first_byte_timeout_seconds": nil,
		"max_concurrent": 7, "first_byte_timeout": "500ms",
		"stream_chunk_idle_timeout": "1.25s", "stream_max_duration": "1m30s",
	}}, 200)
	check(7, 500*time.Millisecond, 1250*time.Millisecond, 90*time.Second)
	put(obj{"config": obj{"max_concurrent": nil, "first_byte_timeout": nil, "stream_chunk_idle_timeout": nil, "stream_max_duration": nil}}, 200)
	check(3, time.Second, time.Minute, time.Hour)
}
