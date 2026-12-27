package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	standardGenerate = "/v1/images/generations"
	standardEdit     = "/v1/images/edits"
	hostedGenerate   = `{"model":"img-gen","prompt":"fixture"}`
	hostedPNG        = "data:image/png;base64," + fixtureImageBase64
	hostedEdit       = `{"model":"img-test","prompt":"fixture","image":"` + hostedPNG + `"}`
	hostedSeedream   = "doubao-seedream-4-5-251128"
)

type imageHostCase struct {
	vendor, provider, dialect, path, generate, edit string
}

var imageHostCases = []imageHostCase{
	{"doubao", "volcengine", "volcengine_image", "/api/v3/images/generations", hostedSeedream, hostedSeedream},
	{"alibaba", "dashscope", "dashscope_image", aliMulti, "qwen-image-plus", "qwen-image-edit-plus"},
}

func (v imageHostCase) setup(t *testing.T, base string) *mediaRig {
	t.Helper()
	r := newMediaRig(t, base, 100)
	setupImagesChannel(t, r.app, base)
	mapping := fmt.Sprintf(`{"img-gen":%q,"img-test":%q}`, v.generate, v.edit)
	rule := fmt.Sprintf(`{"target_type":%q,"auth_type":"bearer","path_rewrites":[{"old":"/v1/images/generations","new":%q},{"old":"/v1/images/edits","new":%q}]}`, v.dialect, v.path, v.path)
	mediaSQL(t, r.db, `INSERT INTO forward_rules(eid,name,category,config_json) VALUES ('photo','photo','图片',?)`, rule)
	mediaSQL(t, r.db, `UPDATE channels SET provider=?,models='img-gen,img-test',model_mapping=?,
		default_forward_rule_id=(SELECT id FROM forward_rules WHERE eid='photo') WHERE name='img-mock'`, v.provider, mapping)
	mediaSQL(t, r.db, `INSERT INTO model_prices(model,input_usd_per_1m,output_usd_per_1m,image_usd) VALUES('img-gen',0,0,0.04)`)
	return r
}

func (v imageHostCase) gateway(t *testing.T, r *mediaRig) string {
	t.Helper()
	app := mediaServer(t, r.peer, "gateway")
	enableHostMedia(t, app, fmt.Sprintf(`[{"model":"img-gen","vendor":%q,"operations":["image_generate"]},
		{"model":"img-test","vendor":%q,"operations":["image_edit"]}]`, v.vendor, v.vendor))
	server := httptest.NewServer(app.engine)
	t.Cleanup(server.Close)
	return server.URL
}

func (v imageHostCase) wire(edit bool, n int) string {
	if v.vendor == "doubao" {
		ref := ""
		if edit {
			ref = `,"image":"` + hostedPNG + `"`
		}
		return `{"model":"` + hostedSeedream + `","prompt":"fixture","size":"2k"` + ref + `}`
	}
	model, ref := v.generate, ""
	if edit {
		model, ref = v.edit, `{"image":"`+hostedPNG+`"},`
	}
	return fmt.Sprintf(`{"model":%q,"input":{"messages":[{"role":"user","content":[%s{"text":"fixture"}]}]},"parameters":{"n":%d}}`, model, ref, n)
}

func (v imageHostCase) reply(ref string) string {
	if v.vendor == "doubao" {
		return fmt.Sprintf(`{"created":1700000000,"request_id":"private-receipt","data":[{"url":%q,"note":"private-note"}]}`, ref)
	}
	return fmt.Sprintf(`{"request_id":"private-receipt","output":{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":[{"image":%q}]}}]},"usage":{"image_count":17}}`, ref)
}

func TestE05HostedImageWires(t *testing.T) {
	for _, tc := range imageHostCases {
		t.Run(tc.vendor, func(t *testing.T) {
			const ref = "https://cdn.invalid/frame.png"
			var calls, wrong atomic.Int32
			var want atomic.Value
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				calls.Add(1)
				raw, err := io.ReadAll(q.Body)
				if q.Method != "POST" || q.URL.RequestURI() != tc.path || q.Header.Get("Authorization") != "Bearer sk-upstream-secret" ||
					q.Header.Get("Cookie") != "" || q.Header.Get("Content-Type") != "application/json" ||
					q.Header.Get("X-DashScope-Async") != "" || q.Header.Get("X-DashScope-Sse") != "" ||
					err != nil || !hostJSONEqual(raw, want.Load().(string)) {
					t.Errorf("unexpected image request method=%s path=%s", q.Method, q.URL.Path)
					w.WriteHeader(400)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.reply(ref))
			}))
			t.Cleanup(up.Close)
			trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				wrong.Add(1)
				w.WriteHeader(500)
			}))
			t.Cleanup(trap.Close)
			r := tc.setup(t, up.URL)
			addVendorTarget(t, r, "foreign", "openai", trap.URL, "img-test", 10000)
			base := tc.gateway(t, r)
			form, ct := hostImageEdit(t)
			for _, test := range []struct {
				path, typ string
				body      []byte
			}{
				{standardGenerate, "application/json", []byte(hostedGenerate)},
				{standardEdit, "application/json", []byte(hostedEdit)},
				{standardEdit, ct, form},
			} {
				want.Store(tc.wire(test.path == standardEdit, 1))
				before := hostLedger(t, r)
				code, _ := hostSend(t, base, "POST", test.path, "", test.typ, test.body)
				if code != 401 || hostLedger(t, r) != before {
					t.Fatal("missing key did not stop before dispatch")
				}
				code, data := hostSend(t, base, "POST", test.path, r.key, test.typ, test.body)
				obj, ok := hostObject(data)
				if code != 200 || !ok || obj["created"] == nil || len(obj) != 2 ||
					!bytes.Contains(data, []byte(`"data":[{"url":"`+ref+`"}]`)) {
					t.Fatalf("invalid standard image response %s HTTP=%d wrong-provider=%d", test.path, code, wrong.Load())
				}
				after := hostLedger(t, r)
				if after.Captures != before.Captures+1 || after.Releases != before.Releases || int(calls.Load()) != after.Captures || wrong.Load() != 0 {
					t.Fatalf("wrong settlement %+v or dispatch=%d/%d", after, calls.Load(), wrong.Load())
				}
			}
			assertAliSyncCharges(t, r, 3, 1, "0.04")
		})
	}
}

func TestE05HostedImageInput(t *testing.T) {
	for _, tc := range imageHostCases {
		t.Run(tc.vendor, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(400)
			}))
			t.Cleanup(up.Close)
			r := tc.setup(t, up.URL)
			base := tc.gateway(t, r)
			before := hostLedger(t, r)
			for _, field := range []string{
				`"mask":"` + hostedPNG + `"`, `"stream":true`, `"n":7`, `"n":null`, `"n":1.0000000000000001`, `"n":1,"n":1`, `"quality":"high"`,
				`"size":"99999x99999"`, `"response_format":"webp"`, `"prompt":"repeated"`, `"input":{"messages":[]}`, `"parameters":{"n":1}`,
				`"callback_url":"https://example.invalid"`, `"provider":"openai"`, `"output_format":"webp"`, `"sequential_image_generation":"auto"`,
			} {
				body := strings.TrimSuffix(hostedEdit, "}") + "," + field + "}"
				aliHTTP(t, base, "POST", standardEdit, r.key, body, nil, 400)
			}
			aliHTTP(t, base, "POST", standardGenerate, r.key, strings.TrimSuffix(hostedGenerate, "}")+`,"n":2}`, nil, 400)
			for _, ref := range []string{"http://127.0.0.1/frame.png", "http://169.254.169.254/", "http://localhost/file", "https://user@cdn.invalid/a", fixtureImageBase64} {
				aliHTTP(t, base, "POST", standardEdit, r.key, strings.Replace(hostedEdit, hostedPNG, ref, 1), nil, 400)
			}
			form, ct := hostImageEdit(t)
			for _, extra := range []string{"prompt", "mask", "unknown"} {
				insert := bytes.Index(form, []byte("\r\n--"))
				boundary := strings.Split(ct, "boundary=")[1]
				add := "\r\n--" + boundary + "\r\nContent-Disposition: form-data; name=\"" + extra + "\"\r\n\r\nfixture"
				aliHTTP(t, base, "POST", standardEdit, r.key, string(form[:insert])+add+string(form[insert:]), map[string]string{"Content-Type": ct}, 400)
			}
			if calls.Load() != 0 || hostLedger(t, r) != before {
				t.Fatalf("rejected image got through: %d", calls.Load())
			}
		})
	}
}

func TestE05HostedImageScope(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, hostImageResult)
	}))
	t.Cleanup(up.Close)
	tc := imageHostCases[0]
	r := tc.setup(t, up.URL)
	before := hostLedger(t, r)
	for _, bad := range []struct{ column, value string }{
		{"provider", "openai"}, {"model_mapping", `{"img-test":"qwen-image-edit-plus"}`},
		{"target_type", "dashscope_image"}, {"auth_type", "x-api-key"}, {"path", "/api/v3/images/edits"},
	} {
		// A fresh gateway sees the new configuration before any hold.
		if bad.column == "provider" || bad.column == "model_mapping" {
			mediaSQL(t, r.db, "UPDATE channels SET "+bad.column+"=? WHERE name='img-mock'", bad.value)
		} else {
			rule := `{"target_type":"volcengine_image","auth_type":"bearer","path_rewrite":{"old":"/v1/images/edits","new":"/api/v3/images/generations"}}`
			replace := map[string]string{"target_type": "volcengine_image", "auth_type": "bearer", "path": tc.path}
			mediaSQL(t, r.db, "UPDATE forward_rules SET config_json=? WHERE eid='photo'", strings.Replace(rule, replace[bad.column], bad.value, 1))
		}
		aliHTTP(t, tc.gateway(t, r), "POST", standardEdit, r.key, hostedEdit, nil, 400)
		mediaSQL(t, r.db, `UPDATE channels SET provider=?,model_mapping=? WHERE name='img-mock'`, tc.provider, fmt.Sprintf(`{"img-test":%q}`, tc.edit))
	}
	if calls.Load() != 0 || before != hostLedger(t, r) {
		t.Fatalf("invalid target dispatched or charged, calls=%d", calls.Load())
	}
	mediaSQL(t, r.db, `UPDATE channels SET provider='openai',default_forward_rule_id=0,model_mapping='{}' WHERE name='img-mock'`)
	// An enabled generation binding must leave the unbound edit untouched.
	app := mediaServer(t, r.peer, "gateway")
	enableHostMedia(t, app, `[{"model":"img-test","vendor":"doubao","operations":["image_generate"]}]`)
	server := httptest.NewServer(app.engine)
	t.Cleanup(server.Close)
	result := aliHTTP(t, server.URL, "POST", standardEdit, r.key, hostedEdit, nil, 200)
	if calls.Load() != 1 || !hostJSONEqual(result, hostImageResult) {
		t.Fatal("unbound operation changed")
	}
}

func TestE05HostedImageDelivery(t *testing.T) {
	for _, tc := range imageHostCases {
		t.Run(tc.vendor, func(t *testing.T) {
			var replies atomic.Value
			var accepted atomic.Bool
			var draws, gets atomic.Int32
			frame := fixtureImageBytes(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.Method == "GET" {
					gets.Add(1)
					if q.URL.RequestURI() != "/frame.png?sig=private-signature" || q.Header.Get("Authorization") != "" || q.Header.Get("Cookie") != "" {
						t.Error("unexpected artifact authority")
					}
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(frame)
					return
				}
				draws.Add(1)
				raw, err := io.ReadAll(q.Body)
				want := 1
				if tc.vendor == "alibaba" {
					want = 3
				}
				if err != nil || !hostJSONEqual(raw, tc.wire(true, want)) {
					t.Error("count or response selector changed on the wire")
				}
				w.Header().Set("Content-Type", "application/json")
				if accepted.Load() {
					w.WriteHeader(http.StatusAccepted)
				}
				fmt.Fprint(w, replies.Load().(string))
			}))
			t.Cleanup(up.Close)
			r := tc.setup(t, up.URL)
			mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
			base := tc.gateway(t, r)
			body := strings.TrimSuffix(hostedEdit, "}") + `,"response_format":"b64_json"`
			if tc.vendor == "alibaba" {
				body += `,"n":3`
			}
			body += "}"
			replies.Store(tc.reply(up.URL + "/frame.png?sig=private-signature"))
			result := aliHTTP(t, base, "POST", standardEdit, r.key, body, nil, 200)
			if gets.Load() != 1 || !bytes.Contains(result, []byte(`"b64_json":"`+fixtureImageBase64+`"`)) || bytes.Contains(result, []byte(`"url"`)) {
				t.Fatal("expected the validated image bytes")
			}
			assertAliSyncCharges(t, r, 1, 1, "0.04")
			var captured bool
			want, delivery := "0.04", "delivered"
			if tc.vendor == "alibaba" {
				want, delivery = "0.12", "partial"
			}
			// Attempt rows and invocation costs flush on independent queues.
			waitFor(t, func() bool {
				var attempts int
				if err := r.peer.Raw(`SELECT count(*) FROM invocation_attempts WHERE org_id=? AND terminal='completed' AND delivery=? AND output_tokens=1 AND committed`, r.org, delivery).Scan(&attempts).Error; err != nil {
					t.Fatal(err)
				}
				return attempts == 1
			}, true)
			if err := r.peer.Raw(`SELECT amount=? AND captured_amount=0.04 FROM ledger_holds WHERE ref_id='img-test'`, want).Scan(&captured).Error; err != nil || !captured {
				t.Fatalf("wrong reservation or capture %v", err)
			}
			for _, reply := range []string{
				`{"output":{"task_status":"PENDING","task_id":"private-pending"}}`,
				`{"error":{"message":"private-failure"}}`,
				tc.reply("http://169.254.169.254/frame.png"),
				tc.reply("https://name:pass@cdn.invalid/frame.png"),
			} {
				replies.Store(reply)
				before, n := hostLedger(t, r), draws.Load()
				aliHTTP(t, tc.gateway(t, r), "POST", standardEdit, r.key, body, nil, 502)
				after := hostLedger(t, r)
				if draws.Load() != n+1 || gets.Load() != 1 || after.Captures != before.Captures || after.Releases != before.Releases+1 {
					t.Fatal("invalid receipt charged, fetched or resubmitted")
				}
			}
			accepted.Store(true)
			replies.Store(tc.reply(up.URL + "/frame.png?sig=private-signature"))
			before := hostLedger(t, r)
			aliHTTP(t, tc.gateway(t, r), "POST", standardEdit, r.key, body, nil, 502)
			if after := hostLedger(t, r); gets.Load() != 1 || after.Captures != before.Captures || after.Releases != before.Releases+1 {
				t.Fatal("an acknowledgement was treated as delivery")
			}
			assertAliAccount(t, r)
		})
	}
}

func TestE05HostedImagePricing(t *testing.T) {
	tc := imageHostCases[0]
	// Two occurrences of the same submitted reference are still two
	// inputs. Both hold and capture must use the effective 2K preset.
	refs := fmt.Sprintf(`[%q,%q]`, hostedPNG, hostedPNG)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, err := io.ReadAll(req.Body)
		want := strings.Replace(tc.wire(true, 1), `"`+hostedPNG+`"`, refs, 1)
		if err != nil || !hostJSONEqual(raw, want) || req.URL.Path != tc.path {
			t.Error("wrong native size or reference count")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, tc.reply("https://cdn.invalid/out.png"))
	}))
	t.Cleanup(up.Close)
	r := tc.setup(t, up.URL+"/api/v3")
	rule := createTestBillingRule(t, r.app, "image resolution and inputs", 0, 0)
	mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='requests',billing_rule='image_resolution_io',fixed_rate=0.01,
	pricing_tiers='[{"resolution":"1k","rate":0.05,"input_rate":0.01},{"resolution":"2k","rate":0.12,"input_rate":0.02}]' WHERE id=?`, rule)
	mediaSQL(t, r.db, `INSERT INTO model_rule_bindings(model,billing_rule_id) VALUES ('img-test',?)`, rule)
	mediaSQL(t, r.db, `UPDATE channels SET default_forward_rule_id=0 WHERE name='img-mock'`)
	body := strings.Replace(hostedEdit, `"`+hostedPNG+`"`, refs, 1)
	aliHTTP(t, tc.gateway(t, r), "POST", standardEdit, r.key, body, nil, 200)
	var correct bool
	if err := r.peer.Raw(`SELECT amount=0.16 AND captured_amount=0.16 FROM ledger_holds WHERE ref_id='img-test'`).Scan(&correct).Error; err != nil || !correct {
		t.Fatalf("native default resolution or input count missing from price: %v", err)
	}
	assertAliSyncCharges(t, r, 1, 1, "0.16")
}
