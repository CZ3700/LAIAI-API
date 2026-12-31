//go:build integration

package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
)

// An override is scoped to the selected channel. Neither the precharge rule
// nor its per-request price can be reused after switching to a legacy route.
func TestPlayground2026AudioRoutesPG(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "/audio/speech") {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(fixtureMP3())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"ok"}`)
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 10)
	if err := v1compat.EnsurePresetRules(t.Context(), rig.db); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name          string
		speech        bool
		badCredential bool
		legacy        string
		want          string
	}{
		{name: "asr-lower-override", want: "0.10"},
		{name: "asr-no-fallback", badCredential: true},
		{name: "asr-free-fallback", badCredential: true, legacy: "0"},
		{name: "asr-priced-fallback", badCredential: true, legacy: "0.035", want: "0.035"},
		{name: "tts-lower-override", speech: true, want: "0.0014"},
		{name: "tts-no-fallback", speech: true, badCredential: true},
		{name: "tts-free-fallback", speech: true, badCredential: true, legacy: "0"},
		{name: "tts-priced-fallback", speech: true, badCredential: true, legacy: "0.70", want: "0.0035"},
	}
	for _, tc := range cases {
		override, base := 10, 100
		if tc.badCredential {
			override, base = base, override
		}
		id := addVendorTarget(t, rig, tc.name+"-override", "openai", up.URL, tc.name, override)
		addVendorTarget(t, rig, tc.name+"-base", "openai", up.URL, tc.name, base)
		pid := "79321"
		if tc.speech {
			pid = "78511"
		}
		mediaSQL(t, rig.db, `INSERT INTO channel_models(channel_id, model, billing_rule_id)
			SELECT ?, ?, id FROM billing_rules WHERE pid=?
			ON CONFLICT(channel_id, model) DO UPDATE SET billing_rule_id=excluded.billing_rule_id`, id, tc.name, pid)
		if tc.legacy != "" {
			mediaSQL(t, rig.db, `INSERT INTO model_prices(model,input_usd_per_1m,output_usd_per_1m,
				transcription_usd_per_call,tts_usd_per_1k_chars) VALUES (?,0,0,?,?)`, tc.name, tc.legacy, tc.legacy)
		}
		if tc.badCredential {
			mediaSQL(t, rig.db, "UPDATE channel_credentials SET credential_enc='invalid-test-envelope' WHERE channel_id=?", id)
		}
	}
	gate := mediaServer(t, rig.peer, "gateway")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := calls.Load()
			var code int
			if tc.speech {
				w, _ := gate.do(t, http.MethodPost, pg2026RelayPrefix+"/v1/audio/speech", rig.token, map[string]string{
					"model": tc.name, "input": "hello", "voice": "alloy",
				})
				code = w.Code
			} else {
				w, _ := postMultipart(t, gate, pg2026RelayPrefix+"/v1/audio/transcriptions", rig.token,
					"file", "clip.mp3", "audio/mpeg", fixtureMP3(), map[string]string{"model": tc.name})
				code = w.Code
			}
			var charge decimal.Decimal
			err := rig.db.Raw(`SELECT COALESCE(sum(captured_amount),0) FROM ledger_holds
				WHERE ref_type='usage' AND ref_id=?`, tc.name).Row().Scan(&charge)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if code < 400 || calls.Load() != start || !charge.IsZero() {
					t.Fatalf("unpriced fallback status=%d dispatches=%d charge=%s", code, calls.Load()-start, charge)
				}
				return
			}
			if !charge.Equal(decimal.RequireFromString(tc.want)) || code != 200 || calls.Load() != start+1 {
				t.Fatalf("status=%d dispatches=%d charged=%s want=%s", code, calls.Load()-start, charge, tc.want)
			}
		})
	}
}

func TestPlayground2026SharedAdmissionPG(t *testing.T) {
	for _, studioFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("studio-first-%t", studioFirst), func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					close(started)
					select {
					case <-release:
					case <-r.Context().Done():
					}
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture rejected"}}`)
			}))
			defer up.Close()
			defer unblock()
			rig := newMediaRig(t, up.URL, 10)
			setupChannelAndPrice(t, rig.app, up.URL)
			gate := mediaServer(t, rig.peer, "gateway")
			gate.srv.relay.Entrance = admission.NewEntrance(1, admission.Policy{})
			req := func(studio bool) int {
				path, token := "/v1/chat/completions", rig.key
				if studio {
					path, token = pg2026RelayPrefix+path, rig.token
				}
				w, _ := mediaReq(gate, "POST", path, token, `{"model":"test-model","messages":[{"role":"user","content":"hi"}],"max_tokens":8}`, nil)
				return w.Code
			}
			done := make(chan int, 1)
			go func() { done <- req(studioFirst) }()
			select {
			case <-started:
			case code := <-done:
				t.Fatalf("no first dispatch: %d", code)
			case <-time.After(5 * time.Second):
				t.Fatal("no first dispatch")
			}
			if code := req(!studioFirst); code != 429 || calls.Load() != 1 {
				t.Errorf("second status=%d upstream=%d", code, calls.Load())
			}
			var holds int64
			if err := rig.db.Table("ledger_holds").Where("ref_id='test-model'").Count(&holds).Error; err != nil || holds != 1 {
				t.Errorf("hold count=%d err=%v", holds, err)
			}
			if !studioFirst {
				for _, path := range []string{"/assets/persist", "/prompt-optimize", "/relay/v1/audio/speech", "/relay/v1/video/generations"} {
					w, _ := mediaReq(gate, "POST", "/api/v1/playground-2026"+path, rig.token, "{}", nil)
					if w.Code != 429 {
						t.Errorf("%s not guarded: %d", path, w.Code)
					}
				}
			}
			unblock()
			<-done
			if code := req(!studioFirst); code == 429 || calls.Load() != 2 {
				t.Errorf("capacity not released: %d upstream=%d", code, calls.Load())
			}
			policy := admission.Policy{QueueMS: 100}
			gate.srv.relay.ConfigureCapacity(policy, nil)
			entrance := admission.NewEntrance(1, policy)
			gate.srv.relay.Entrance = entrance
			hold, ok := entrance.Begin(t.Context(), rig.org, "decode")
			if !ok {
				t.Fatal("cannot reserve the only slot")
			}
			defer hold.Close()
			go func() { done <- req(studioFirst) }()
			tick := time.NewTicker(2 * time.Millisecond)
			defer tick.Stop()
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			for {
				select {
				case <-tick.C:
					if _, n := entrance.Snapshot(); n == 1 {
						hold.Close()
						select {
						case code := <-done:
							if code != http.StatusBadRequest || calls.Load() != 3 {
								t.Fatalf("queued call: status=%d upstream=%d", code, calls.Load())
							}
						case <-timer.C:
							t.Fatal("did not resume queued request")
						}
						return
					}
				case code := <-done:
					t.Fatalf("verified member did not queue: %d", code)
				case <-timer.C:
					t.Fatal("queue timed out")
				}
			}
		})
	}
}
