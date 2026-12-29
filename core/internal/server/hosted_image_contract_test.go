package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Validate the optional model against the actual destination, not its public
// alias. A valid-looking URL cannot override a contradictory receipt.
func TestE05HostedImageReceiptIdentity(t *testing.T) {
	for _, host := range imageHostCases {
		t.Run(host.vendor, func(t *testing.T) {
			var reply atomic.Value
			var draws atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				draws.Add(1)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, reply.Load().(string))
			}))
			defer up.Close()
			r := host.setup(t, up.URL)
			base := host.gateway(t, r)
			for _, tc := range []struct {
				name, fields string
				ok           bool
			}{
				{"matched", fmt.Sprintf(`"model":%q`, host.generate), true},
				{"wrong_model", `"model":"other-image-model"`, false},
				{"unfinished", `"finished":false`, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					const ref = "https://cdn.invalid/result.png"
					reply.Store("{" + tc.fields + "," + strings.TrimPrefix(host.reply(ref), "{"))
					before, sent := hostLedger(t, r), draws.Load()
					code, raw := hostSend(t, base, "POST", standardGenerate, r.key, "application/json", []byte(hostedGenerate))
					after := hostLedger(t, r)
					if draws.Load()-sent != 1 {
						t.Fatalf("unexpected dispatch count %d", draws.Load()-sent)
					}
					if tc.ok {
						if code != 200 || !bytes.Contains(raw, []byte(ref)) || after.Captures != before.Captures+1 || after.Releases != before.Releases {
							t.Fatalf("matching receipt rejected HTTP=%d ledger=%+v", code, after)
						}
					} else if code != 502 || bytes.Contains(raw, []byte(ref)) || after.Captures != before.Captures || after.Releases != before.Releases+1 {
						t.Fatalf("invalid receipt delivered or charged HTTP=%d before=%+v after=%+v", code, before, after)
					}
				})
			}
		})
	}
}

// The platform may reach a private object store. A customer cannot use the
// server's loopback address. Inline validated bytes or reject without a charge.
func TestE05HostedImagePrivateReference(t *testing.T) {
	for _, host := range imageHostCases {
		t.Run(host.vendor, func(t *testing.T) {
			frame := fixtureImageBytes(t)
			var gets atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "GET" {
					gets.Add(1)
					if req.URL.RequestURI() != "/frame.png" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
						t.Error("unexpected object request")
					}
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(frame)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, host.reply("http://"+req.Host+"/frame.png"))
			}))
			defer up.Close()
			r := host.setup(t, up.URL)
			mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
			base := host.gateway(t, r)
			for _, explicit := range []bool{false, true} {
				body := hostedEdit
				if explicit {
					body = strings.TrimSuffix(body, "}") + `,"response_format":"url"}`
				}
				before, n := hostLedger(t, r), gets.Load()
				code, raw := hostSend(t, base, "POST", standardEdit, r.key, "application/json", []byte(body))
				after := hostLedger(t, r)
				if bytes.Contains(raw, []byte(up.URL)) {
					t.Errorf("exposed a private reference explicitURL=%t HTTP=%d", explicit, code)
				}
				if code == 200 {
					if explicit || gets.Load()-n != 1 || !bytes.Contains(raw, []byte(`"b64_json":"`+fixtureImageBase64+`"`)) ||
						after.Captures != before.Captures+1 || after.Releases != before.Releases {
						t.Errorf("private result was not delivered inline explicitURL=%t ledger=%+v", explicit, after)
					}
				} else if code != 502 && code != 400 || after.Captures != before.Captures || after.Releases-before.Releases > 1 {
					t.Errorf("unexpected private result rejection HTTP=%d ledger=%+v", code, after)
				}
			}
		})
	}
}

func TestE05HostedImageEquivalentSizes(t *testing.T) {
	for _, host := range imageHostCases {
		t.Run(host.vendor, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, host.reply("https://cdn.invalid/result.png"))
			}))
			defer up.Close()
			r := host.setup(t, up.URL)
			rule := createTestBillingRule(t, r.app, "hosted image dimensions", 0, 0)
			mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='requests',billing_rule='image_resolution_io',fixed_rate=0.01,
				pricing_tiers='[{"resolution":"1k","rate":0.05,"input_rate":0.01},{"resolution":"2k","rate":0.12,"input_rate":0.02},{"resolution":"4k","rate":0.24,"input_rate":0.04}]' WHERE id=?`, rule)
			mediaSQL(t, r.db, `INSERT INTO model_rule_bindings(model,billing_rule_id) VALUES ('img-test',?),('img-gen',?)`, rule, rule)
			base := host.gateway(t, r)
			for _, tc := range []struct{ size, generate, edit string }{
				{"2048x2048", "0.12", "0.14"},
				{"2K", "0.12", "0.14"},
				{"4096x4096", "0.24", "0.28"},
				{"4K", "0.24", "0.28"},
			} {
				if host.vendor == "alibaba" && tc.size != "2048x2048" {
					continue
				}
				for _, op := range []struct{ path, model, body, cost string }{
					{standardGenerate, "img-gen", hostedGenerate, tc.generate},
					{standardEdit, "img-test", hostedEdit, tc.edit},
				} {
					body := strings.TrimSuffix(op.body, "}") + fmt.Sprintf(`,"size":%q}`, tc.size)
					before := hostLedger(t, r)
					code, _ := hostSend(t, base, "POST", op.path, r.key, "application/json", []byte(body))
					after := hostLedger(t, r)
					var exact bool
					err := r.peer.Raw(`SELECT amount=? AND captured_amount=? FROM ledger_holds WHERE ref_id=? ORDER BY id DESC LIMIT 1`, op.cost, op.cost, op.model).Scan(&exact).Error
					if err != nil || !exact || code != 200 || after.Captures != before.Captures+1 {
						t.Errorf("%s size=%s HTTP=%d expected hold and capture of %s err=%v", op.path, tc.size, code, op.cost, err)
					}
				}
			}
		})
	}
}
