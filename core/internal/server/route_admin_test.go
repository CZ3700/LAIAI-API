package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func routeAdminPG(t *testing.T) (*gin999, *gorm.DB, string) {
	t.Helper()
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, "INSERT INTO ext_settings(name,value) VALUES('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value=excluded.value")
	f := mediaServer(t, db, "all")
	allowPrivateForE2ETest(t, f)
	key, _ := seedUserWithCredit(t, f, "route-admin@example.com", "10")
	return f, db, key
}

func adminRouteChat(t *testing.T, f *gin999, key, model string) int {
	t.Helper()
	w, _ := f.do(t, "POST", "/v1/chat/completions", key, map[string]any{
		"model": model, "messages": []map[string]string{{"role": "user", "content": "hello"}}, "max_tokens": 8,
	})
	return w.Code
}

// Warm the old route, edit through the other API and verify cold dispatch.
// Checking only the encrypted mirror cannot detect a stale active child.
func TestR01PGAdminRotation(t *testing.T) {
	f, db, key := routeAdminPG(t)
	up := newMultiKeyUpstream(t)
	for _, create := range []string{"admin", "v1"} {
		t.Run(create, func(t *testing.T) {
			model := "rotation-" + create
			addPrice(t, f, model)
			old := "synthetic-old-" + create
			w := adminDo(t, f, "POST", "/api/"+create+"/channels", map[string]any{
				"name": model, "provider": "openai", "provider_type": "openai", "base_url": up.srv.URL,
				"models": []string{model}, "api_key": old,
			}, true)
			var ch relay.Channel
			if w.Code != 201 || db.Where("name=?", model).Take(&ch).Error != nil {
				t.Fatalf("channel creation failed, status=%d", w.Code)
			}
			f.srv.relay.InvalidateCache(relay.KindAll, "")
			if code := adminRouteChat(t, f, key, model); code != 200 || up.hitsFor(old) != 1 {
				t.Fatalf("could not dispatch through original channel, status=%d hits=%d", code, up.hitsFor(old))
			}
			edits := []string{"v1", "admin"}
			if create == "v1" {
				slices.Reverse(edits)
			}
			for _, via := range edits {
				next := "synthetic-next-" + create + "-" + via
				w = adminDo(t, f, "PUT", fmt.Sprintf("/api/%s/channels/%d", via, ch.ID), map[string]any{"api_key": next}, true)
				if w.Code != 200 || strings.Contains(w.Body.String(), next) || strings.Contains(w.Body.String(), "enc:v1:") {
					t.Fatalf("%s edit failed or exposed a credential (%d)", via, w.Code)
				}
				f.srv.relay.InvalidateCache(relay.KindAll, "")
				if code := adminRouteChat(t, f, key, model); code != 200 || up.hitsFor(next) != 1 || up.hitsFor(old) != 1 {
					t.Fatalf("%s acknowledged rotation but dispatch disagrees, status=%d", via, code)
				}
				var creds []relay.ChannelCredential
				if db.First(&ch, ch.ID).Error != nil || db.Where("channel_id=?", ch.ID).Find(&creds).Error != nil ||
					len(creds) != 1 || creds[0].CredentialEnc != ch.CredentialEnc || creds[0].Fingerprint != relay.CredentialFingerprint(next) {
					t.Fatal("credential mirror, active slot and fingerprint disagree")
				}
				old = next
			}
		})
	}
}

func TestR01PGAdminModelEdits(t *testing.T) {
	f, db, key := routeAdminPG(t)
	var calls atomic.Int32
	var seen atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid upstream body")
		}
		seen.Store(body.Model)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`, body.Model)
	}))
	defer up.Close()
	for _, name := range []string{"old", "new", "blocked"} {
		addPrice(t, f, name)
	}
	id := createTestV1Channel(t, f, map[string]any{
		"name": "mapped", "provider_type": "openai", "base_url": up.URL, "api_key": "synthetic",
		"models": []string{"old", "blocked"}, "model_mapping": map[string]string{"old": "first"},
	})
	mediaSQL(t, db, "UPDATE channel_models SET enabled=0,weight_override=7 WHERE channel_id=? AND model='blocked'", id)
	check := func(active, mapped string, listed []string) {
		t.Helper()
		f.srv.relay.InvalidateCache(relay.KindAll, "")
		w := adminDo(t, f, "GET", "/api/v1/channels", nil, true)
		var rows struct{ Data []struct{ Models []string } }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows.Data) != 1 || !slices.Equal(rows.Data[0].Models, listed) {
			t.Errorf("admin list after edit = %v, want models %v", rows.Data, listed)
		}
		list, _ := f.do(t, "GET", "/v1/models", key, nil)
		for _, m := range []string{"old", "new", "blocked"} {
			before := calls.Load()
			code := adminRouteChat(t, f, key, m)
			visible := strings.Contains(list.Body.String(), `"id":"`+m+`"`)
			want := m == active
			if list.Code != 200 || visible != want || (code == 200) != want || calls.Load()-before != int32(b2i8(want)) || want && seen.Load() != mapped {
				t.Errorf("model %s, visible=%t HTTP=%d sent=%d upstream=%v, want active=%q mapped=%q", m, visible, code, calls.Load()-before, seen.Load(), active, mapped)
			}
		}
	}
	edit := func(via, action string, patch map[string]any) {
		t.Helper()
		method := "PUT"
		if action != "" {
			method = "POST"
		}
		w := adminDo(t, f, method, fmt.Sprintf("/api/%s/channels/%d%s", via, id, action), patch, true)
		if w.Code != 200 {
			t.Fatalf("%s %s edit failed with HTTP %d", via, action, w.Code)
		}
	}
	initial := []string{"old", "blocked"}
	edit("admin", "", map[string]any{"model_mapping": map[string]string{"old": "second"}})
	check("old", "second", initial)
	edit("admin", "", map[string]any{"models": []string{"new"}, "model_mapping": map[string]string{"new": "third"}})
	check("new", "third", []string{"new"})
	edit("admin", "", map[string]any{"models": []string{}, "priority": 2})
	check("", "", nil)
	edit("v1", "", map[string]any{"model_mapping": map[string]string{}})
	edit("admin", "", map[string]any{"models": []string{"new", "blocked"}})
	check("new", "new", []string{"new", "blocked"})
	edit("admin", "/mark-removed", map[string]any{"models": []string{"new", "blocked"}})
	check("", "", nil)
	edit("admin", "/apply-models", map[string]any{"models": []string{"old"}})
	check("old", "old", []string{"old"})
	var blocked relay.ChannelModelMeta
	if db.Where("channel_id=? AND model='blocked'", id).Take(&blocked).Error != nil || blocked.Enabled != 0 || blocked.WeightOverride != 7 {
		t.Fatal("disabled relation was changed")
	}
}

func TestR01AdminCredentialGuard(t *testing.T) {
	for _, via := range []string{"admin", "v1"} {
		for _, active := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("%s/%d-active", via, active), func(t *testing.T) {
				f, db := setupRulesAdminTest(t)
				keys := []string{"synthetic-one", "synthetic-two"}
				if active == 0 {
					keys = keys[:1]
				}
				id := seedMultiKeyChannel(t, f, "https://synthetic.invalid", "polling", keys)
				if active != 2 {
					mediaSQL(t, db, "UPDATE channel_credentials SET status=0 WHERE id=(SELECT min(id) FROM channel_credentials WHERE channel_id=?)", id)
				}
				read := func() (relay.Channel, []relay.ChannelCredential) {
					t.Helper()
					var ch relay.Channel
					var slots []relay.ChannelCredential
					if db.First(&ch, id).Error != nil || db.Where("channel_id=?", id).Order("id").Find(&slots).Error != nil {
						t.Fatal("cannot load credential state")
					}
					return ch, slots
				}
				ch, before := read()
				w := adminDo(t, f, "PUT", fmt.Sprintf("/api/%s/channels/%d", via, id), map[string]any{"priority": 42, "api_key": "synthetic-replacement"}, true)
				after, slots := read()
				if w.Code != 400 && w.Code != 409 || after.Priority != ch.Priority || after.CredentialEnc != ch.CredentialEnc || !reflect.DeepEqual(slots, before) {
					t.Fatalf("ambiguous credential edit was not rejected atomically, status=%d", w.Code)
				}
			})
		}
	}
}

func TestR01AdminPricePatch(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	const model = "rate-fixture"
	seed := func(t *testing.T) {
		t.Helper()
		w := adminDo(t, f, "POST", "/api/admin/model-prices", map[string]any{
			"model": model, "input_usd_per_1m": "2", "output_usd_per_1m": "6", "image_usd": "7", "per_call_usd": "8",
			"cached_input_usd_per_1m": "1", "tts_usd_per_1k_chars": "2", "transcription_usd_per_call": "3", "audio_input_usd_per_1m": "4", "audio_output_usd_per_1m": "5",
		}, true)
		if w.Code != 200 {
			t.Fatalf("seed price %d", w.Code)
		}
	}
	check := func(t *testing.T, output, image string) {
		t.Helper()
		var p relay.ModelPrice
		if err := db.Where("model=?", model).Take(&p).Error; err != nil {
			t.Fatal(err)
		}
		rates := []decimal.Decimal{p.CachedInputUSDPer1M, p.TTSPer1KChars, p.TranscriptionPerCall, p.AudioInputUSDPer1M, p.AudioOutputUSDPer1M, p.InputUSDPer1M, p.OutputUSDPer1M, p.ImageUSD, p.PerCallUSD}
		for i, want := range []string{"1", "2", "3", "4", "5", "2", output, image, "8"} {
			if !rates[i].Equal(decimal.RequireFromString(want)) {
				t.Errorf("rate %d = %s want %s", i, rates[i], want)
			}
		}
	}
	t.Run("v1", func(t *testing.T) {
		seed(t)
		upsertTestV1Model(t, f, map[string]any{"model_id": model, "name": "renamed"})
		check(t, "6", "7")
		upsertTestV1Model(t, f, map[string]any{"model_id": model, "output_usd_per_1m": "12.34"})
		check(t, "12.34", "7")
	})
	t.Run("admin snapshot", func(t *testing.T) {
		seed(t)
		w := adminDo(t, f, "POST", "/api/admin/model-prices", map[string]any{"model": model, "input_usd_per_1m": "2", "output_usd_per_1m": "3", "image_usd": "0", "per_call_usd": "8",
			"cached_input_usd_per_1m": "1", "tts_usd_per_1k_chars": "2", "transcription_usd_per_call": "3", "audio_input_usd_per_1m": "4", "audio_output_usd_per_1m": "5"}, true)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		check(t, "3", "0")
		seed(t)
		w = adminDo(t, f, "POST", "/api/admin/model-prices", map[string]any{"model": model, "input_usd_per_1m": "2", "output_usd_per_1m": "3"}, true)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		var p relay.ModelPrice
		if err := db.Where("model=?", model).Take(&p).Error; err != nil {
			t.Fatal(err)
		}
		for _, amount := range []decimal.Decimal{p.CachedInputUSDPer1M, p.TTSPer1KChars, p.TranscriptionPerCall, p.AudioInputUSDPer1M, p.AudioOutputUSDPer1M, p.ImageUSD, p.PerCallUSD} {
			if !amount.IsZero() {
				t.Errorf("omitted legacy snapshot price retained %s", amount)
			}
		}
	})
}

func TestR01AdminKeylessAndMaskedInput(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	up := newMultiKeyUpstream(t)
	for _, mode := range []string{"openai", "volcengine", "comfyui"} {
		id := createTestV1Channel(t, f, map[string]any{"name": mode, "provider_type": mode, "base_url": up.srv.URL, "models": []string{mode}, "api_key": " "})
		var row relay.Channel
		if db.First(&row, id).Error != nil || row.CredentialEnc != "" || activeKeyCount(t, db, id) != 0 {
			t.Errorf("%s should be stored without a fabricated identity", mode)
		}
	}
	id := seedMultiKeyChannel(t, f, up.srv.URL, "random", []string{"synthetic"})
	var original relay.Channel
	if db.First(&original, id).Error != nil {
		t.Fatal("cannot read channel")
	}
	for _, via := range []string{"v1", "admin"} {
		for _, k := range []string{"  ", "••••••••", "sk-ab****cd"} {
			w := adminDo(t, f, "PUT", fmt.Sprintf("/api/%s/channels/%d", via, id), map[string]any{"api_key": k, "priority": 3}, true)
			var after relay.Channel
			if w.Code != 200 || db.First(&after, id).Error != nil || after.Priority != 3 || after.CredentialEnc != original.CredentialEnc {
				t.Errorf("%s form mask or blank key changed stored identity (status=%d)", via, w.Code)
			}
		}
	}
	for _, input := range []struct{ method, path string }{
		{"POST", "/api/admin/channels"}, {"POST", "/api/v1/channels"},
		{"PUT", fmt.Sprintf("/api/admin/channels/%d", id)}, {"PUT", fmt.Sprintf("/api/v1/channels/%d", id)},
		{"POST", fmt.Sprintf("/api/admin/channels/%d/credentials", id)}, {"POST", "/api/v1/channel-configs"},
		{"POST", "/api/admin/channels/probe"}, {"POST", "/api/admin/diagnostics/check"},
	} {
		w := adminDo(t, f, input.method, input.path, map[string]any{"name": "placeholder", "base_url": up.srv.URL, "provider": "openai", "models": []string{"x"}, "api_key": " placeholder-key "}, true)
		if w.Code != 400 {
			t.Errorf("%s %s accepted the placeholder, status=%d", input.method, input.path, w.Code)
		}
	}
	if up.hitsFor("placeholder-key") != 0 {
		t.Error("management diagnostics sent a placeholder")
	}
}

func TestR01AdminLegacyMirror(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	old := "synthetic-old"
	id := seedMultiKeyChannel(t, f, "https://synthetic.invalid", "random", []string{old})
	mediaSQL(t, db, "DELETE FROM channel_credentials WHERE channel_id=?", id)
	w := adminDo(t, f, "POST", fmt.Sprintf("/api/admin/channels/%d/credentials", id), map[string]any{"api_key": "synthetic-add"}, true)
	if w.Code != 201 || activeKeyCount(t, db, id) != 2 {
		t.Fatalf("adding a key shadowed the previous legacy credential, status=%d", w.Code)
	}
}

func TestR01AdminRollback(t *testing.T) {
	for _, via := range []string{"admin", "v1"} {
		t.Run(via, func(t *testing.T) {
			f, db := setupRulesAdminTest(t)
			id := seedMultiKeyChannel(t, f, "https://synthetic.invalid", "random", []string{"synthetic-original"})
			mediaSQL(t, db, "CREATE TRIGGER reject_model BEFORE INSERT ON channel_models BEGIN SELECT RAISE(ABORT,'synthetic failure'); END")
			w := adminDo(t, f, "PUT", fmt.Sprintf("/api/%s/channels/%d", via, id), map[string]any{"api_key": "synthetic-change", "models": []string{"rejected"}}, true)
			var row relay.Channel
			var slot relay.ChannelCredential
			if w.Code != 500 || db.First(&row, id).Error != nil || row.Models != "test-model" || db.Where("channel_id=?", id).Take(&slot).Error != nil || slot.CredentialEnc != row.CredentialEnc || slot.Fingerprint != relay.CredentialFingerprint("synthetic-original") {
				t.Fatalf("partial write after model relation failure, status=%d", w.Code)
			}
		})
	}
}

func TestR01AdminSelfHostedIdentity(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	for _, provider := range []string{"ollama", "vllm", "xinference"} {
		id := createTestV1Channel(t, f, map[string]any{"name": provider, "provider_type": provider, "models": []string{"local"}, "base_url": "http://127.0.0.1:12345/v1"})
		var ch relay.Channel
		if db.First(&ch, id).Error != nil {
			t.Fatal("missing self-hosted target")
		}
		if plain, err := f.srv.keyring.Decrypt(ch.CredentialEnc); err != nil || plain != "" || activeKeyCount(t, db, id) != 0 {
			t.Errorf("%s did not preserve explicit keyless identity", provider)
		}
	}
}

func TestR01AdminImportPreservesRelationships(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	addChannel(t, f, "legacy", "openai", "https://synthetic.invalid", []string{"kept"})
	var ch relay.Channel
	if db.First(&ch).Error != nil {
		t.Fatal("missing channel")
	}
	w := adminDo(t, f, "POST", "/api/admin/model-prices", map[string]any{"model": "added", "input_usd_per_1m": "2", "output_usd_per_1m": "6", "cached_input_usd_per_1m": "1"}, true)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	importModel := func() {
		t.Helper()
		w := adminDo(t, f, "POST", "/api/v1/channels/import-probed-models", map[string]any{"channel_id": ch.ID, "models": []map[string]any{{"model_id": "vendor", "target_model_id": "added", "output_usd_per_1m": 7}}}, true)
		if w.Code != 200 {
			t.Fatalf("import HTTP %d", w.Code)
		}
	}
	importModel()
	var p relay.ModelPrice
	if db.Where("model='added'").Take(&p).Error != nil || !p.CachedInputUSDPer1M.Equal(decimal.NewFromInt(1)) || !p.InputUSDPer1M.Equal(decimal.NewFromInt(2)) || !p.OutputUSDPer1M.Equal(decimal.NewFromInt(7)) {
		t.Error("import lost existing prices")
	}
	var active []string
	if db.Table("channel_models").Where("channel_id=? AND enabled=1", ch.ID).Order("model").Pluck("model", &active).Error != nil || !slices.Equal(active, []string{"added", "kept"}) {
		t.Errorf("first import shadowed existing models: %v", active)
	}
	mediaSQL(t, db, "UPDATE channel_models SET enabled=0,weight_override=11 WHERE channel_id=? AND model='added'", ch.ID)
	importModel()
	var saved relay.ChannelModelMeta
	if db.Where("channel_id=? AND model='added'", ch.ID).Take(&saved).Error != nil || saved.Enabled != 0 || saved.WeightOverride != 11 || saved.UpstreamModel != "vendor" {
		t.Error("reimport re-enabled or reset an operator-disabled model")
	}
}

func TestR01AdminHistoricalConfigProbe(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	var calls, auth atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" {
			auth.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"group_ratio":{"test":1}}`)
	}))
	defer up.Close()
	f.srv.upstreamHTTP = up.Client()
	enc, err := f.srv.keyring.Encrypt("placeholder-key")
	if err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, "INSERT INTO channel_configs(id,name,provider_type,base_url,api_key_enc) VALUES(1,'old','openai',?,?)", up.URL, enc)
	w := adminDo(t, f, "POST", "/api/v1/channel-configs/upstream-groups", map[string]any{"config_id": 1}, true)
	if w.Code != 200 || calls.Load() != 1 || auth.Load() != 0 {
		t.Errorf("historical group lookup sent a placeholder, HTTP=%d calls=%d auth=%d", w.Code, calls.Load(), auth.Load())
	}
	w = adminDo(t, f, "PUT", "/api/v1/channel-configs/1", map[string]any{"api_key": "placeholder-key"}, true)
	if w.Code != 400 {
		t.Errorf("config edit accepted placeholder: HTTP=%d", w.Code)
	}
}

func TestR01PGAdminManagedGuard(t *testing.T) {
	f, db, _ := routeAdminPG(t)
	id := seedMultiKeyChannel(t, f, "https://synthetic.invalid", "random", []string{"synthetic"})
	var key relay.ChannelCredential
	if db.Where("channel_id=?", id).Take(&key).Error != nil {
		t.Fatal("missing credential")
	}
	target := relay.CredentialTarget{ChannelID: id, CredentialID: key.ID}
	if err := f.srv.credentialLeases.Enroll(t.Context(), target, relay.CredentialAPIKey, "demo", "account", 0); err != nil {
		t.Fatal(err)
	}
	for _, via := range []string{"admin", "v1"} {
		w := adminDo(t, f, "PUT", fmt.Sprintf("/api/%s/channels/%d", via, id), map[string]any{"priority": 7, "api_key": "synthetic-edit"}, true)
		if w.Code != 409 {
			t.Fatalf("%s modified managed credential: HTTP=%d", via, w.Code)
		}
	}
	w := adminDo(t, f, "POST", fmt.Sprintf("/api/admin/channels/%d/credential-leases/rotate", id), map[string]any{"credential_id": key.ID, "version": 1, "api_key": "placeholder-key"}, true)
	if w.Code != 400 {
		t.Errorf("managed rotation accepted a placeholder: HTTP=%d", w.Code)
	}
	var ch relay.Channel
	if db.First(&ch, id).Error != nil || ch.Priority == 7 || ch.CredentialEnc != key.CredentialEnc {
		t.Error("managed channel changed")
	}
}

func TestR01PGAdminPresetBinding(t *testing.T) {
	f, db, key := routeAdminPG(t)
	up := newMultiKeyUpstream(t)
	w, out := f.doAdmin(t, "POST", "/api/v1/channel-configs", map[string]any{"name": "preset", "provider_type": "openai", "base_url": up.srv.URL, "api_key": "synthetic-preset"})
	if w.Code != 201 {
		t.Fatal("preset creation failed")
	}
	cfgID := uint64(out["data"].(map[string]any)["id"].(float64))
	id := seedMultiKeyChannel(t, f, up.srv.URL, "random", []string{"synthetic-original"})
	edit := func(path string, body map[string]any, identity string) {
		t.Helper()
		w := adminDo(t, f, "PUT", path, body, true)
		if w.Code != 200 {
			t.Fatalf("preset edit HTTP %d", w.Code)
		}
		f.srv.relay.InvalidateCache(relay.KindAll, "")
		if code := adminRouteChat(t, f, key, "test-model"); code != 200 || up.hitsFor(identity) != 1 || up.hitsFor("synthetic-original") != 0 {
			t.Errorf("preset change used a stale key, HTTP=%d", code)
		}
		var ch relay.Channel
		var slot relay.ChannelCredential
		if db.First(&ch, id).Error != nil || db.Where("channel_id=?", id).Take(&slot).Error != nil || slot.CredentialEnc != ch.CredentialEnc || slot.Fingerprint != relay.CredentialFingerprint(identity) {
			t.Error("preset mirror or fingerprint stale")
		}
	}
	edit(fmt.Sprintf("/api/v1/channels/%d", id), map[string]any{"preset_id": cfgID}, "synthetic-preset")
	edit(fmt.Sprintf("/api/v1/channel-configs/%d", cfgID), map[string]any{"api_key": "synthetic-next"}, "synthetic-next")
	multi := seedMultiKeyChannel(t, f, up.srv.URL, "polling", []string{"synthetic-one", "synthetic-two"})
	w = adminDo(t, f, "PUT", fmt.Sprintf("/api/v1/channels/%d", multi), map[string]any{"preset_id": cfgID}, true)
	var ch relay.Channel
	if w.Code != 400 && w.Code != 409 || db.First(&ch, multi).Error != nil || ch.PresetID != 0 || activeKeyCount(t, db, multi) != 2 {
		t.Errorf("ambiguous preset switch was not rolled back, status=%d", w.Code)
	}
}

func TestR01AdminIncrementalEditsIgnoreStaleCSV(t *testing.T) {
	for _, operation := range []string{"apply", "import"} {
		t.Run(operation, func(t *testing.T) {
			f, db := setupRulesAdminTest(t)
			id := createTestV1Channel(t, f, map[string]any{"name": "drift", "models": []string{"hidden", "live"}, "api_key": "synthetic"})
			mediaSQL(t, db, "UPDATE channel_models SET enabled=-1 WHERE channel_id=? AND model='hidden'", id)
			mediaSQL(t, db, "UPDATE channels SET models='hidden' WHERE id=?", id)
			path := fmt.Sprintf("/api/admin/channels/%d/apply-models", id)
			req := map[string]any{"models": []string{"new"}}
			if operation == "import" {
				path = "/api/v1/channels/import-probed-models"
				req = map[string]any{"channel_id": id, "model_ids": []string{"new"}}
			}
			w := adminDo(t, f, "POST", path, req, true)
			var active []string
			if w.Code != 200 || db.Table("channel_models").Where("channel_id=? AND enabled=1", id).Order("model").Pluck("model", &active).Error != nil || !slices.Equal(active, []string{"live", "new"}) {
				t.Errorf("incremental update applied stale membership: HTTP=%d models=%v", w.Code, active)
			}
		})
	}
}

func TestR01AdminBoundKeyScope(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	id := seedMultiKeyChannel(t, f, "https://synthetic.invalid", "random", []string{"synthetic-original"})
	mediaSQL(t, db, "INSERT INTO channel_configs(id,name,provider_type,base_url,api_key_enc) SELECT 1,'child',provider,base_url,credential_enc FROM channels WHERE id=?", id)
	mediaSQL(t, db, "INSERT INTO channel_sub_targets(channel_id,config_id,status) VALUES(?,1,1)", id)
	for _, via := range []string{"admin", "v1"} {
		w := adminDo(t, f, "PUT", fmt.Sprintf("/api/%s/channels/%d", via, id), map[string]any{"api_key": "synthetic-change"}, true)
		if w.Code != 400 && w.Code != 409 {
			t.Errorf("%s treated a child slot as a standalone key, HTTP=%d", via, w.Code)
		}
	}
	preset := createTestV1Channel(t, f, map[string]any{"name": "preset", "preset_id": 1, "models": []string{"x"}})
	w := adminDo(t, f, "PUT", fmt.Sprintf("/api/v1/channels/%d", preset), map[string]any{"preset_id": 0, "api_key": "synthetic-direct"}, true)
	var ch relay.Channel
	if w.Code != 200 || db.First(&ch, preset).Error != nil || ch.PresetID != 0 || activeKeyCount(t, db, preset) != 1 {
		t.Errorf("explicit preset detachment with replacement failed, HTTP=%d", w.Code)
	}
}

func TestR01AdminPresetPreservesChild(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	for _, name := range []string{"primary", "child"} {
		w := adminDo(t, f, "POST", "/api/v1/channel-configs", map[string]any{"name": name, "provider_type": "openai", "base_url": "https://synthetic.invalid", "api_key": "synthetic-" + name}, true)
		if w.Code != 201 {
			t.Fatalf("create %s: HTTP=%d", name, w.Code)
		}
	}
	id := createTestV1Channel(t, f, map[string]any{
		"name": "mixed", "provider_type": "openai", "preset_id": 1, "models": []string{"x"},
		"config": map[string]any{"sub_channels": []int{2}},
	})
	w := adminDo(t, f, "PUT", "/api/v1/channel-configs/1", map[string]any{"api_key": "synthetic-change"}, true)
	var slot relay.ChannelCredential
	if w.Code != 200 || db.Where("channel_id=?", id).Take(&slot).Error != nil || slot.Fingerprint != relay.CredentialFingerprint("synthetic-child") {
		t.Errorf("preset rotation changed an independent child slot, HTTP=%d", w.Code)
	}
}
