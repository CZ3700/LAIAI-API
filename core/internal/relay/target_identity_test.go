package relay

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

const targetTestSchema = `
CREATE TABLE channel_configs(id INTEGER PRIMARY KEY, provider_type TEXT, base_url TEXT, api_key_enc TEXT, status INTEGER DEFAULT 1, priority INTEGER DEFAULT 0, weight INTEGER DEFAULT 1, rate NUMERIC DEFAULT 1);
CREATE TABLE channel_sub_targets(channel_id INTEGER, config_id INTEGER, status INTEGER DEFAULT 1, priority_override INTEGER, weight_override INTEGER, rpm_limit INTEGER DEFAULT 0, model_mapping_json TEXT DEFAULT '{}', PRIMARY KEY(channel_id,config_id));
`

func targetFixture(t *testing.T) (*Relay, *Channel) {
	t.Helper()
	m, _, _ := leaseFixtures(t)
	r := New(m.db, m.kr, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(r.Client.CloseIdleConnections)
	enc, err := r.Keyring.Encrypt("synthetic-parent")
	if err != nil {
		t.Fatal(err)
	}
	ch := &Channel{Name: "ha", Provider: "openai", BaseURL: "https://fixture.invalid/account", CredentialEnc: enc, Models: "m", Status: 1, RawProviderType: "high_availability_group", ConfigJSON: `{"inherit_credential_config_ids":[11]}`}
	if err := r.DB.Create(ch).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB.Exec(targetTestSchema).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB.Exec("INSERT INTO channel_configs(id,provider_type,base_url,api_key_enc) VALUES(11,'openai',?,'')", ch.BaseURL).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB.Exec("INSERT INTO channel_sub_targets(channel_id,config_id) VALUES(?,11)", ch.ID).Error; err != nil {
		t.Fatal(err)
	}
	return r, ch
}

func TestR03LiveInheritance(t *testing.T) {
	for _, tc := range []struct{ name, mutate string }{
		{"own-changed", "UPDATE channel_configs SET api_key_enc=(SELECT credential_enc FROM channels LIMIT 1)"},
		{"grant-removed", "UPDATE channels SET config_json='{}'"},
		{"cross-provider", "UPDATE channel_configs SET provider_type='gemini'"},
		{"cross-account", "UPDATE channel_configs SET base_url=base_url || '/different'"},
		{"parent-disabled", "UPDATE channels SET status=0"},
		{"config-disabled", "UPDATE channel_configs SET status=0"},
		{"detached", "UPDATE channel_sub_targets SET status=0"},
		{"mirror-disabled", "UPDATE channel_credentials SET status=2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, ch := targetFixture(t)
			if err := r.DB.Exec("INSERT INTO channel_credentials(channel_id,status,credential_enc) VALUES(?,1,?)", ch.ID, ch.CredentialEnc).Error; err != nil {
				t.Fatal(err)
			}
			pick := func() (*Channel, error) {
				s, err := loadRouteSnapshotWithKeyring(r.DB, r.Keyring)
				if err != nil {
					t.Fatal(err)
				}
				return r.pickRoutedChannel(t.Context(), &identity.APIKey{OrgID: 1}, s, "m", 0, nil, nil, "", nil, 0)
			}
			sub, err := pick()
			if err != nil || !sub.inheritedCredential {
				t.Fatal("explicit inheritance not routed")
			}
			id, enc, plain, ok := r.dispatchCredential(t.Context(), sub, 1, 0, "m")
			if !ok || enc != ch.CredentialEnc || plain != "synthetic-parent" {
				t.Fatal("incorrect account selection")
			}
			validate := func() error { return ValidateDispatchCredential(t.Context(), r.DB, sub, 1, id, "m", enc) }
			if err := validate(); err != nil {
				t.Fatalf("valid inherited authority refused: %v", err)
			}
			if !r.currentProtocolAccounts(t.Context(), sub) {
				t.Fatal("native account recheck disagrees")
			}
			if err := r.DB.Exec(tc.mutate).Error; err != nil {
				t.Fatal(err)
			}
			if validate() == nil {
				t.Fatal("stale inherited scope authorized")
			}
			if tc.name != "own-changed" {
				if _, err := pick(); err == nil {
					t.Fatal("unusable target still discoverable")
				}
			}
		})
	}
}

func TestR03CredentialAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		pool, child bool
	}{
		{"missing", "", false, false},
		{"empty-envelope", "", false, false},
		{"whitespace", "  ", false, false},
		{"placeholder", "placeholder-key", false, false},
		{"pool", "placeholder-key", true, false},
		{"subtarget", "placeholder-key", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			g := newMediaGateway(t, "openai", "m", "{}", func(w http.ResponseWriter, req *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
			})
			enc, err := g.Keyring.Encrypt(tc.value)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "missing" {
				enc = ""
			}
			exec := func(q string, args ...any) {
				t.Helper()
				if err := g.DB.Exec(q, args...).Error; err != nil {
					t.Fatal(err)
				}
			}
			switch {
			case tc.pool:
				exec("INSERT INTO channel_credentials(channel_id,credential_enc) VALUES(1,?)", enc)
			case tc.child:
				exec(targetTestSchema)
				exec("INSERT INTO channel_configs(id,provider_type,base_url,api_key_enc) SELECT 11,provider,base_url,? FROM channels", enc)
				exec("INSERT INTO channel_sub_targets(channel_id,config_id) VALUES(1,11)")
			default:
				exec("UPDATE channels SET credential_enc=?", enc)
			}
			key := &identity.APIKey{OrgID: 1}
			models, err := g.VisibleModelsForKey(key)
			if err != nil {
				t.Fatal(err)
			}
			if _, visible := models["alias"]; visible {
				t.Error("unusable identity advertised")
			}
			if _, err := g.PickRoutedChannel(t.Context(), key, "alias", 0, nil, nil); err == nil {
				t.Error("unusable identity selected")
			}
			ch, err := LoadChannelForID(g.DB, 1)
			if err != nil {
				t.Fatal(err)
			}
			if tc.child {
				HydrateChannelConfig(g.DB, ch, 11)
			}
			if _, _, _, ok := g.dispatchCredential(t.Context(), ch, 1, 0, "alias"); ok {
				t.Error("unusable identity returned by selector")
			}
			if result := g.TestChannel(t.Context(), ch, "alias"); result.OK || result.Status != 0 {
				t.Error("diagnostic sent an unusable identity")
			}
			if result := g.ProbeExistingChannel(t.Context(), ch); result.OK || len(result.Tried) != 0 {
				t.Error("discovery sent an unusable identity")
			}
			resp := g.post(t, t.Context(), "/v1/embeddings", "application/json", []byte(`{"model":"alias","input":"hi"}`))
			if resp.StatusCode == 200 || hits.Load() != 0 {
				t.Errorf("status=%d total sends=%d", resp.StatusCode, hits.Load())
			}
			g.checkCost(t, "0")
		})
	}
}

func TestR03SelfHostedProbe(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		if req.Header.Get("Authorization") != "" {
			t.Error("unexpected authorization on keyless probe")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
	}))
	defer up.Close()
	r := &Relay{Client: up.Client()}
	for _, provider := range []string{"ollama", "vllm", "xinference"} {
		if !r.ProbeChannel(t.Context(), "", up.URL, provider, false).OK {
			t.Errorf("keyless discovery denied for %s", provider)
		}
	}
	for _, key := range []string{"", "placeholder-key"} {
		if r.ProbeChannel(t.Context(), key, up.URL, "openai", false).OK {
			t.Error("missing identity was probed")
		}
	}
	if hits.Load() != 3 {
		t.Errorf("discovery calls=%d want 3", hits.Load())
	}
}

func TestR04EffectiveTarget(t *testing.T) {
	for _, forms := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprintf("ha-%v-%v", forms[0], forms[1]), func(t *testing.T) {
			s := &routeSnapshot{autoByModel: map[string][]*routedCandidate{}}
			for i := range 3 {
				ch := &Channel{ID: uint64(i + 1), Provider: "openai", CredentialEnc: "synthetic", Models: "m"}
				if i < 2 {
					if forms[i] {
						ch.RawProviderType = "high_availability_group"
						ch.subTargets = []ChannelSubTargetMeta{{ChannelID: ch.ID, ConfigID: 11, APIKeyEnc: "synthetic"}}
					} else {
						ch.PresetID = 11
					}
				}
				s.autoByModel["m"] = append(s.autoByModel["m"], &routedCandidate{ch: ch, effectivePriority: 3 - i})
			}
			rc := newRouteCursor(&Relay{}, &identity.APIKey{GroupName: "auto"}, s, "m", nil, nil, "", nil, 0)
			first, err := rc.next(t.Context())
			if err != nil || first.ID != 1 {
				t.Fatal("missing primary")
			}
			rc.fail(first, 0, false)
			backup, err := rc.next(t.Context())
			if err != nil || backup.ID != 3 {
				t.Fatal("duplicate config consumed the backup attempt")
			}
		})
	}
}

func TestR06CredentialVetoBeforeDispatch(t *testing.T) {
	var hits atomic.Int32
	g := newMediaGateway(t, "openai", "m", "{}", func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		if req.Header.Get("Authorization") != "Bearer synthetic-backup" {
			t.Error("wrong alternate identity")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{}")
	})
	g.ConfigureDispatchLimit(1)
	g.ConfigureRates(admission.RatePolicy{ProviderRPM: map[string]int{"openai": 1}}, testredis.Start(t))
	enc, err := g.Keyring.Encrypt("synthetic-backup")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.DB.Exec("INSERT INTO channels(id,name,provider,base_url,credential_enc,models,priority) SELECT 2,'backup',provider,base_url,?,models,-1 FROM channels", enc).Error; err != nil {
		t.Fatal(err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(t.Context(), "POST", "/v1/embeddings", nil)
	inv := &invocation.Invocation{Model: "alias", RequestID: newRequestID()}
	defer closeForward(c)
	resp, winner, aborted := g.forwardWithFailover(c, inv, func(string, int, string) {}, forwardOpts{
		model: "alias", key: &identity.APIKey{OrgID: 1}, hold: &ledger.Hold{ID: 100}, modality: "embeddings",
		build: func(ctx context.Context, ch *Channel, credential string) (*http.Request, error) {
			if ch.ID == 1 {
				if err := g.DB.Exec("UPDATE channels SET credential_enc='' WHERE id=1").Error; err != nil {
					t.Fatal(err)
				}
			}
			req, err := http.NewRequestWithContext(ctx, "POST", ch.BaseURL, nil)
			if err == nil {
				req.Header.Set("Authorization", "Bearer "+credential)
			}
			return req, err
		},
	})
	if resp != nil {
		defer resp.Body.Close()
	}
	if aborted || winner == nil || winner.ID != 2 || inv.Attempts != 1 || hits.Load() != 1 {
		t.Errorf("aborted=%t sends=%d attempts=%d", aborted, hits.Load(), inv.Attempts)
	}
	state, err := g.ReadCircuit(t.Context(), &Channel{ID: 1})
	if err != nil || state.Failures != 0 || state.Probing {
		t.Fatalf("local veto recorded as network failure: %+v %v", state, err)
	}
	if counters, ok := g.Metrics()["dispatch_denials"].(map[string]int64); !ok || counters["credential"] != 1 {
		t.Error("missing credential denial on successful failover")
	}
	g.checkCost(t, "0")
}

func TestR03SelfHostedLegacyEnvelope(t *testing.T) {
	for _, provider := range []string{"ollama", "vllm", "xinference"} {
		t.Run(provider, func(t *testing.T) {
			g := newMediaGateway(t, provider, "m", "{}", func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Authorization") != "" {
					t.Error("keyless target received an authorization header")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
			})
			enc, err := g.Keyring.Encrypt("")
			if err != nil {
				t.Fatal(err)
			}
			if err := g.DB.Exec("UPDATE channels SET credential_enc=?", enc).Error; err != nil {
				t.Fatal(err)
			}
			ch, err := g.PickRoutedChannel(t.Context(), &identity.APIKey{OrgID: 1}, "alias", 0, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !g.TestChannel(t.Context(), ch, "alias").OK || !g.ProbeExistingChannel(t.Context(), ch).OK {
				t.Fatal("self-hosted keyless target lost")
			}
		})
	}
}

func TestR03ManagedInheritance(t *testing.T) {
	r, ch := targetFixture(t)
	if err := r.DB.Exec("INSERT INTO channel_credentials(channel_id,status,credential_enc) VALUES(?,1,?)", ch.ID, ch.CredentialEnc).Error; err != nil {
		t.Fatal(err)
	}
	target := CredentialTarget{ChannelID: ch.ID, CredentialID: 1}
	m := NewCredentialManager(r.DB, r.Keyring)
	if err := m.Enroll(t.Context(), target, CredentialAPIKey, "project", "test-account", 0); err != nil {
		t.Fatal(err)
	}
	sub, err := r.PickRoutedChannel(t.Context(), &identity.APIKey{OrgID: 1}, "m", 0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, enc, _, ok := r.dispatchCredential(t.Context(), sub, 1, 0, "m")
	if !ok || ValidateDispatchCredential(t.Context(), r.DB, sub, 1, id, "m", enc) != nil {
		t.Fatal("managed parent not available to declared sub-target")
	}
	RecordCredentialResponse(t.Context(), r.DB, sub, id, "m", enc, &http.Response{StatusCode: 401})
	if state, err := m.State(t.Context(), target); err != nil || state.State != "paused" {
		t.Fatal("rejection did not pause the source credential")
	}
	if _, _, _, ok := r.dispatchCredential(t.Context(), sub, 1, 0, "m"); ok {
		t.Fatal("suspended parent account reused by child")
	}
	if ValidateDispatchCredential(t.Context(), r.DB, sub, 1, id, "m", enc) == nil {
		t.Fatal("stale authorization reused")
	}
}

func TestR08SubCredentialIsolation(t *testing.T) {
	var good, bad atomic.Int32
	g := newMediaGateway(t, "openai", "m", "{}", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.Header.Get("Authorization") {
		case "Bearer bad":
			bad.Add(1)
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"code":"invalid_api_key"}}`)
		case "Bearer good":
			good.Add(1)
			fmt.Fprint(w, `{"model":"m","data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":3}}`)
		default:
			t.Error("unexpected account")
			w.WriteHeader(400)
		}
	})
	exec := func(q string, args ...any) {
		t.Helper()
		if err := g.DB.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(targetTestSchema)
	exec("INSERT INTO ext_settings(name,value) VALUES('channel_auto_disable','true'),('channel_disable_threshold','1')")
	for i, plain := range []string{"bad", "good"} {
		enc, err := g.Keyring.Encrypt(plain)
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO channel_configs(id,provider_type,base_url,api_key_enc,priority) SELECT ?,provider,base_url,?,? FROM channels", 11+i, enc, 2-i)
		exec("INSERT INTO channel_sub_targets(channel_id,config_id) VALUES(1,?)", 11+i)
	}
	cli := testredis.Start(t)
	g.UseRedisRateLimiter(cli)
	second := New(g.DB, g.Keyring, nil, g.Log)
	t.Cleanup(second.Client.CloseIdleConnections)
	second.UseRedisRateLimiter(cli)
	key := &identity.APIKey{OrgID: 1}
	pick := func() *Channel {
		t.Helper()
		ch, err := second.PickRoutedChannel(t.Context(), key, "alias", 0, nil, nil)
		if err != nil || ch.SelectedConfigID != 11 {
			t.Fatal("missing primary")
		}
		return ch
	}
	original := pick()
	state, err := second.ReadCircuit(t.Context(), original)
	if err != nil {
		t.Fatal(err)
	}
	resp := g.post(t, t.Context(), "/v1/embeddings", "application/json", []byte(`{"model":"alias","input":"hi"}`))
	if resp.StatusCode != 200 || bad.Load() != 1 || good.Load() != 1 {
		t.Errorf("status=%d bad=%d good=%d", resp.StatusCode, bad.Load(), good.Load())
	}
	g.checkCost(t, "0.000003")
	if p, s, err := second.AdmitTarget(t.Context(), original); p != nil || err != nil || !s.Melted {
		t.Fatalf("bad account not isolated across nodes %+v %v", s, err)
	}
	// A fresh request skips the cooled account, preserving the only send.
	g.ConfigureDispatchLimit(1)
	resp = g.post(t, t.Context(), "/v1/embeddings", "application/json", []byte(`{"model":"alias","input":"hi"}`))
	if resp.StatusCode != 200 || bad.Load() != 1 || good.Load() != 2 {
		t.Errorf("retry status=%d bad=%d good=%d", resp.StatusCode, bad.Load(), good.Load())
	}
	g.checkCost(t, "0.000006")
	after, err := second.ReadCircuit(t.Context(), original)
	if err != nil || after.Revision != state.Revision || after.Failures != 0 {
		t.Error("credential rejection counted as a network failure")
	}
	var parent Channel
	if err := g.DB.First(&parent, 1).Error; err != nil || parent.Status != 1 || parent.SuggestDisableReason != "" {
		t.Error("credential rejection affected parent")
	}
	enc, err := g.Keyring.Encrypt("rotated")
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE channel_configs SET api_key_enc=? WHERE id=11", enc)
	second.InvalidateCache(KindAll, "")
	p, _, err := second.AdmitTarget(t.Context(), pick())
	if err != nil || p == nil {
		t.Fatal("replacement credential blocked")
	}
	p.Finish(CircuitSuccess)
}

// The same upstream can have distinct authorized accounts. Network failures
// exclude it entirely. Credential rejections exclude only the selected account.
func TestR04EffectiveTargetDistinctAccounts(t *testing.T) {
	for _, kind := range []string{"preset", "ha", "pool"} {
		t.Run(kind, func(t *testing.T) {
			s := &routeSnapshot{autoByModel: map[string][]*routedCandidate{}}
			for i, enc := range []string{"first", "first", "other"} {
				id := uint64(1 + i)
				ch := &Channel{ID: id, Provider: "openai", CredentialEnc: enc, BaseURL: "https://fixture.invalid/a", Models: "m", PresetID: 11}
				switch kind {
				case "ha":
					ch.RawProviderType = "high_availability_group"
					ch.ConfigJSON = `{"inherit_credential_config_ids":[11]}`
					ch.subTargets = []ChannelSubTargetMeta{{ChannelID: id, ConfigID: 11, ProviderType: "openai", BaseURL: ch.BaseURL}}
					ch.compile()
				case "pool":
					ch.Credentials = []ChannelCredential{{ID: id, ChannelID: id, CredentialEnc: enc, Status: CredentialActive}}
				}
				s.autoByModel["m"] = append(s.autoByModel["m"], &routedCandidate{ch: ch, effectivePriority: 3 - i})
			}
			rc := newRouteCursor(&Relay{}, &identity.APIKey{GroupName: "auto"}, s, "m", nil, nil, "", nil, 0)
			first, err := rc.next(t.Context())
			if err != nil || first.ID != 1 {
				t.Fatal("missing first account")
			}
			var id uint64
			if kind == "pool" {
				id = 1
			}
			rc.fail(first, id, true)
			backup, err := rc.next(t.Context())
			if err != nil || backup.ID != 3 {
				t.Fatal("alternate account lost or previously rejected credential retried")
			}
			rc.fail(backup, 0, false)
			if _, err := rc.next(t.Context()); err == nil {
				t.Fatal("retried a failed upstream")
			}
		})
	}
}

func TestR03CredentialAvailabilityForTasks(t *testing.T) {
	ch := Channel{Provider: "ollama", BaseURL: "http://127.0.0.1", CredentialEnc: "legacy"}
	if !ch.AllowsCredentialValue(0, "") || !ch.AllowsCredentialValue(1, "fixture") {
		t.Fatal("valid self-hosted identity rejected")
	}
	if ch.AllowsCredentialValue(1, "") || ch.AllowsCredentialValue(0, "  ") || ch.AllowsCredentialValue(0, " placeholder-key ") {
		t.Fatal("unusable identity admitted")
	}
	for _, alter := range []func(*Channel){
		func(c *Channel) { c.Provider = "openai" },
		func(c *Channel) { c.BaseURL = "" },
		func(c *Channel) { c.CredentialEnc = "" },
		func(c *Channel) { c.PresetID = 8 },
		func(c *Channel) { c.OwnerOrgID = 9 },
		func(c *Channel) { c.SelectedConfigID = 10 },
		func(c *Channel) { c.RawProviderType = "high_availability_group" },
		func(c *Channel) { c.hasSubRelations = true },
		func(c *Channel) { c.credentialUnavailable = true },
		func(c *Channel) { c.Credentials = []ChannelCredential{{ID: 11}} },
	} {
		target := ch
		alter(&target)
		if target.AllowsCredentialValue(0, "") {
			t.Fatal("keyless access outside an explicit single self-hosted deployment")
		}
	}
}

func TestR03CredentialAvailabilityMixed(t *testing.T) {
	for _, kind := range []string{"pool", "ha"} {
		t.Run(kind, func(t *testing.T) {
			var hits atomic.Int32
			g := newMediaGateway(t, "openai", "m", "{}", func(w http.ResponseWriter, req *http.Request) {
				hits.Add(1)
				if req.Header.Get("Authorization") != "Bearer synthetic-healthy" {
					t.Error("unexpected credential")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"model":"m","data":[{"index":0,"embedding":[1]}],"usage":{"prompt_tokens":3}}`)
			})
			g.ConfigureDispatchLimit(1)
			exec := func(q string, args ...any) {
				t.Helper()
				if err := g.DB.Exec(q, args...).Error; err != nil {
					t.Fatal(err)
				}
			}
			if kind == "ha" {
				exec(targetTestSchema)
			}
			for i, value := range []string{"placeholder-key", "", "synthetic-healthy"} {
				enc, err := g.Keyring.Encrypt(value)
				if err != nil {
					t.Fatal(err)
				}
				if kind == "pool" {
					exec("INSERT INTO channel_credentials(channel_id,credential_enc) VALUES(1,?)", enc)
				} else {
					exec("INSERT INTO channel_configs(id,provider_type,base_url,api_key_enc,priority) SELECT ?,provider,base_url,?,? FROM channels", 11+i, enc, 3-i)
					exec("INSERT INTO channel_sub_targets(channel_id,config_id) VALUES(1,?)", 11+i)
				}
			}
			key := &identity.APIKey{OrgID: 1}
			models, err := g.VisibleModelsForKey(key)
			if err != nil || models["alias"] != "openai" {
				t.Fatal("healthy sibling missing from catalog")
			}
			ch, err := g.PickRoutedChannel(t.Context(), key, "alias", 0, nil, nil)
			if err != nil || kind == "pool" && (len(ch.Credentials) != 1 || ch.Credentials[0].ID != 3) || kind == "ha" && ch.SelectedConfigID != 13 {
				t.Fatal("invalid candidate still present")
			}
			resp := g.post(t, t.Context(), "/v1/embeddings", "application/json", []byte(`{"model":"alias","input":"hi"}`))
			if resp.StatusCode != 200 || hits.Load() != 1 {
				t.Errorf("status=%d sends=%d", resp.StatusCode, hits.Load())
			}
			g.checkCost(t, "0.000003")
		})
	}
}

func TestR08SubCredentialRealtimeRejection(t *testing.T) {
	var hits atomic.Int32
	g := newMediaGateway(t, "openai", "m", "{}", func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})
	exec := func(q string) {
		t.Helper()
		if err := g.DB.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(targetTestSchema)
	exec("INSERT INTO ext_settings(name,value) VALUES('channel_auto_disable','true'),('channel_disable_threshold','1')")
	exec("INSERT INTO channel_configs(id,provider_type,base_url,api_key_enc) SELECT 11,provider,base_url,credential_enc FROM channels")
	exec("INSERT INTO channel_sub_targets(channel_id,config_id) VALUES(1,11)")
	for _, want := range []int{http.StatusBadGateway, http.StatusServiceUnavailable} {
		req, err := http.NewRequestWithContext(t.Context(), "GET", g.URL+"/v1/realtime?model=alias", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+mediaTestKey)
		resp, err := g.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want || hits.Load() != 1 {
			t.Errorf("handshake status=%d want %d sends=%d", resp.StatusCode, want, hits.Load())
		}
	}
	state, err := g.ReadCircuit(t.Context(), &Channel{ID: 1, SelectedConfigID: 11})
	if err != nil || state.Failures != 0 {
		t.Errorf("handshake credential failure treated as a network error: %+v %v", state, err)
	}
	g.checkCost(t, "0")
}

func TestR03LiveInheritanceProvider(t *testing.T) {
	r, _ := targetFixture(t)
	if err := r.DB.Exec("UPDATE channels SET provider='anthropic'").Error; err != nil {
		t.Fatal(err)
	}
	// A legacy empty provider inherits exactly the provider approved by
	// routing. A whitespace-only value must not switch to the OpenAI adapter.
	if err := r.DB.Exec("UPDATE channel_configs SET provider_type='  '").Error; err != nil {
		t.Fatal(err)
	}
	key := &identity.APIKey{OrgID: 1}
	catalog, err := r.VisibleModelsForKey(key)
	if err != nil || catalog["m"] != "anthropic" {
		t.Fatal("missing authorized provider")
	}
	ch, err := r.PickRoutedChannel(t.Context(), key, "m", 0, nil, nil)
	if err != nil || ch.Provider != catalog["m"] {
		t.Fatal("dispatch provider differs from approved provider")
	}
	id, enc, _, ok := r.dispatchCredential(t.Context(), ch, 1, 0, "m")
	if !ok || ValidateDispatchCredential(t.Context(), r.DB, ch, 1, id, "m", enc) != nil {
		t.Fatal("approved provider unavailable")
	}
}
