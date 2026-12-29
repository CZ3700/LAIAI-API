package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
)

const (
	aliImage     = aliBase + "image-generation/generation"
	aliTextImage = aliBase + "text2image/image-synthesis"
	aliEditImage = aliBase + "image2image/image-synthesis"
	aliMulti     = aliBase + "multimodal-generation/generation"
	aliMessages  = `{"messages":[{"role":"user","content":[{"text":"draw"},{"image":"https://example.invalid/input.png"}]}]}`
	aliImageBody = `{"model":"seedance-test","input":` + aliMessages + `,"parameters":{"n":4,"seed":123,"negative_prompt":"blue","size":"1024*1024","prompt_extend":true},"fixture":{"id":9007199254740993}}`
)

type aliImageOp struct {
	path, upstream, input string
}

func aliImages() []aliImageOp {
	return []aliImageOp{
		{aliImage, aliImage, aliMessages},
		{aliTextImage, aliTextImage, `{"prompt":"paint"}`},
		{aliEditImage, aliEditImage, `{"function":"description_edit_with_mask","base_image_url":"https://example.invalid/1","mask_image_url":"https://example.invalid/mask","prompt":"paint"}`},
		{aliMulti, aliImage, aliMessages},
	}
}

func (op aliImageOp) request() (string, map[string]string) {
	headers := map[string]string{}
	if op.path == aliMulti {
		headers["X-DashScope-Async"] = "enable"
	}
	return strings.Replace(aliImageBody, aliMessages, op.input, 1), headers
}

func assertAliAccount(t *testing.T, r *mediaRig) {
	t.Helper()
	var settled bool
	if err := r.peer.Raw(`SELECT a.held_amount=0 AND 5000-a.posted_balance=k.used_amount AND k.used_amount=COALESCE((SELECT sum(cost_usd) FROM logs l WHERE l.org_id=k.org_id AND l.api_key_id=k.id),0)
		FROM ledger_accounts a JOIN api_keys k ON a.org_id=k.org_id WHERE a.type='user_credit' AND a.org_id=? AND k.key_hash=?`, r.org, identity.KeyHash(r.key)).Scan(&settled).Error; err != nil || !settled {
		t.Fatalf("ledger, hold, key and invocation total disagree: %v", err)
	}
}

func checkAliImageResult(t *testing.T, b []byte, id string, op aliImageOp) {
	t.Helper()
	same, out := aliOutput(t, b, "SUCCEEDED")
	if same != id || out["video_url"] != nil || !strings.Contains(string(b), `"image_count":2`) {
		t.Fatal("wrong public image receipt")
	}
	for _, n := range []int{1, 2} {
		path := fmt.Sprintf("/v1/tasks/%s/artifacts/%d/content", id, n)
		if !strings.Contains(string(b), path) {
			t.Fatal("missing scoped image path")
		}
	}
	if op.upstream == aliImage {
		if out["choices"] == nil || !strings.Contains(string(b), `"text":"Step 1"`) || !strings.Contains(string(b), `"text":"Step 2"`) || strings.Index(string(b), "Step 1") > strings.Index(string(b), "artifacts/1") || strings.Index(string(b), "Step 2") < strings.Index(string(b), "artifacts/1") {
			t.Fatal("interleaved choice order lost")
		}
	} else if out["results"] == nil || !strings.Contains(string(b), `"url":`) {
		t.Fatal("legacy image results missing")
	}
}

func TestE05VendorAlibabaImageTasks(t *testing.T) {
	var posts, polls, downloads atomic.Int32
	var fixture atomic.Value
	var up *httptest.Server
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		op := fixture.Load().(aliImageOp)
		if strings.HasPrefix(req.URL.Path, "/file/") {
			downloads.Add(1)
			if req.Header.Get("Authorization") != "" || req.URL.Query().Get("sig") != "private-download" {
				t.Error("wrong download authority")
			}
			w.Header().Set("Content-Type", "image/png")
			fmt.Fprint(w, req.URL.Path)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Header.Get("Authorization") != "Bearer sk-upstream-secret" || req.URL.RawQuery != "" {
			t.Error("bad DashScope auth or forwarded query")
		}
		if req.Method == "POST" {
			n := posts.Add(1)
			raw, _ := io.ReadAll(req.Body)
			var reqBody struct {
				Model string
				Input json.RawMessage
			}
			if json.Unmarshal(raw, &reqBody) != nil || req.URL.Path != op.upstream || req.Header.Get("X-DashScope-Async") != "enable" || reqBody.Model != "mapped-image" || !strings.Contains(string(raw), `"id":9007199254740993`) || !strings.Contains(string(raw), `"negative_prompt":"blue"`) || !strings.Contains(string(raw), `"n":4`) {
				t.Error("async image route, alias, fields or headers changed")
			}
			var src map[string]any
			_ = json.Unmarshal([]byte(op.input), &src)
			canonical, _ := json.Marshal(src)
			if string(reqBody.Input) != string(canonical) {
				t.Error("input changed")
			}
			fmt.Fprintf(w, `{"request_id":"private-receipt","output":{"task_id":"private-img-%d","task_status":"PENDING"}}`, n)
			return
		}
		n := polls.Add(1)
		id := fmt.Sprintf("private-img-%d", n)
		if req.Method != "GET" || req.URL.Path != aliQuery+id || req.Header.Get("X-DashScope-Async") != "" {
			t.Error("wrong query URL")
		}
		modern := `"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":[{"text":"Step 1"},{"image":"$cdn/file/1?sig=private-download"},{"text":"Step 2"},{"image":"$cdn/file/2?sig=private-download"}]}}]`
		legacy := `"results":[{"url":"$cdn/file/1?sig=private-download"},{"code":"DataInspectionFailed","message":"private-filter"},{"url":"$cdn/file/2?sig=private-download"}]`
		items := modern
		if op.upstream != aliImage {
			items = legacy
		}
		fmt.Fprintf(w, `{"request_id":"private-job","output":{"task_id":%q,"task_status":"SUCCEEDED",%s},"usage":{"image_count":2}}`, id, strings.ReplaceAll(items, "$cdn", up.URL))
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"seedance-test":"mapped-image"}' WHERE name='ark'`)
	mediaSQL(t, r.db, `UPDATE organizations SET feature_video=FALSE,feature_images=TRUE WHERE id=?`, r.org)
	app := alibabaApp(t, r)
	other := issueControlledKey(t, r.app, r.token, nil)
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes {
			for _, op := range aliImages() {
				t.Run(prefix+op.path, func(t *testing.T) {
					fixture.Store(op)
					before := posts.Load()
					path := prefix + op.path
					body, headers := op.request()
					headers["Idempotency-Key"] = fmt.Sprintf("ali-images-%d", before)
					aliHTTP(t, base, "POST", path, "", body, headers, 401)
					if posts.Load() != before {
						t.Fatal("unauthenticated submit reached upstream")
					}
					created := aliHTTP(t, base, "POST", path+"?ignored=1", r.key, body, headers, 200)
					id, _ := aliOutput(t, created, "PENDING")
					var version struct{ Protocol, Trace string }
					if err := r.peer.Raw(`SELECT t.request_meta_json::jsonb->>'adapter_version' AS protocol,
                        s.trace_adapter_version AS trace FROM tasks t JOIN task_steps s USING(task_id)
                        WHERE t.task_id=?`, id).Scan(&version).Error; err != nil || version.Protocol != "dashscope-image-v1" || version.Trace != version.Protocol {
						t.Fatalf("image version metadata=%q step=%q err=%v", version.Protocol, version.Trace, err)
					}
					var held bool
					if err := r.db.Raw(`SELECT t.modality='image' AND t.est_tokens=4 AND t.hold_amount_usd=0.14 AND h.amount=0.14 AND a.held_amount=0.14 FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id JOIN ledger_accounts a ON a.id=h.account_id WHERE t.task_id=?`, id).Scan(&held).Error; err != nil || !held {
						t.Fatalf("wrong image reservation: %v", err)
					}
					aliHTTP(t, base, "GET", prefix+aliQuery+id, other, "", nil, 404)
					if op.path == aliImage {
						aliHTTP(t, base, "POST", "/ali"+aliTextImage, r.key, body, headers, 409)
					}
					r.other.srv.taskService.PollOnce(t.Context())
					assertTerminal(t, r, id, "succeeded")
					assertAliCost(t, r, id, "image", "0.14", "0.07", 2)
					assertMediaCharge(t, r, id, "0.07000000", 2)
					var captures int
					if err := r.db.Raw(`SELECT count(*) FROM ledger_journal j JOIN tasks t ON t.hold_id=j.hold_id WHERE t.task_id=? AND j.kind='capture' AND j.delta=-0.07`, id).Scan(&captures).Error; err != nil || captures != 1 {
						t.Fatalf("capture count=%d err=%v", captures, err)
					}
					checkAliImageResult(t, aliHTTP(t, base, "GET", prefix+aliQuery+id, r.key, "", nil, 200), id, op)
					checkAliImageResult(t, aliHTTP(t, base, "POST", "/alibaba"+op.path, r.key, body, headers, 200), id, op)
					paths := mediaArtifacts(t, r, id, "image", "image")
					aliHTTP(t, base, "GET", paths[1], other, "", nil, 404)
					if data := aliHTTP(t, base, "GET", paths[1], r.key, "", nil, 200); string(data) != "/file/2" {
						t.Error("wrong second image")
					}
					if posts.Load() != before+1 || polls.Load() != before+1 || downloads.Load() != before+1 {
						t.Fatal("generation or download replayed")
					}
					assertAliAccount(t, r)
				})
			}
		}
	})
}

func TestE05VendorAlibabaImageGuards(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		w.WriteHeader(400)
		fmt.Fprint(w, `{"code":"InvalidParameter","request_id":"private-req","message":"private-image-error?sig=private"}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	for _, op := range aliImages() {
		if op.path == aliMulti {
			continue
		}
		if w, _ := mediaReq(r.app, "POST", op.path, r.key, aliImageBody, nil); w.Code != 404 {
			t.Fatal("async route active by default")
		}
	}
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
		for _, op := range aliImages() {
			body, headers := op.request()
			for _, prefix := range aliPrefixes {
				aliHTTP(t, base, "POST", prefix+op.path, r.key, body, headers, 400)
			}
		}
		if hits.Load() != 0 {
			t.Fatal("wrong provider received an image task")
		}
	})
	setupMediaProvider(t, r, "wan")
	app := alibabaApp(t, r)
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, op := range aliImages() {
			body, headers := op.request()
			for _, prefix := range aliPrefixes {
				before := hits.Load()
				for _, bad := range []string{`"n":-1`, `"n":1.5`, `"n":null`, `"n":"2"`, `"n":999`, `"n":1,"n":2`, `"n":2,"max_images":5`, `"stream":true`} {
					aliHTTP(t, base, "POST", prefix+op.path, r.key, strings.Replace(body, `"n":4`, bad, 1), headers, 400)
				}
				if hits.Load() != before {
					t.Fatal("invalid count reached upstream")
				}
				aliHTTP(t, base, "POST", prefix+op.path, r.key, body, headers, 400)
				if hits.Load() != before+1 {
					t.Fatal("wrong rejection count")
				}
			}
		}
		assertAliAccount(t, r)
	})
	mediaSQL(t, r.db, `UPDATE organizations SET feature_images=FALSE WHERE id=?`, r.org)
	if w, _ := mediaReq(app, "POST", aliImage, r.key, aliImageBody, nil); w.Code != 403 {
		t.Fatalf("images disabled status=%d", w.Code)
	}
	mediaSQL(t, r.db, `UPDATE organizations SET feature_images=TRUE WHERE id=?`, r.org)
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0 WHERE model='seedance-test'`)
	before := hits.Load()
	if w, _ := mediaReq(alibabaApp(t, r), "POST", aliImage, r.key, aliImageBody, nil); w.Code != 400 || before != hits.Load() {
		t.Fatalf("video-only price used for images: status=%d", w.Code)
	}
}

func TestE05VendorAlibabaImageRule(t *testing.T) {
	var posts atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "POST" || req.URL.Path != aliImage {
			t.Error("unexpected dispatch")
		}
		fmt.Fprintf(w, `{"output":{"task_id":"private-job-%d","task_status":"PENDING"}}`, posts.Add(1))
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 20)
	setupMediaProvider(t, r, "ali")
	rule := mediaBillingRule(t, r)
	if w, _ := mediaReq(alibabaApp(t, r), "POST", aliImage, r.key, aliImageBody, nil); w.Code != 400 || posts.Load() != 0 {
		t.Fatalf("token rule authorized image: %d", w.Code)
	}
	// Feature and tariff snapshots are taken together. 0.05 * 2 * 1.5 * (0.5 * 0.8) = 0.06 per image.
	mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='requests',billing_rule='per_image',fixed_rate=0.05,extended_config='{"image_ref_multiplier":1.5,"prompt_extend_multiplier":2}' WHERE id=?`, rule)
	fwd, _ := createTestForwardRule(t, r.app, "ali image", "aliyun", "图片", map[string]any{
		"target_type": "dashscope_image", "auth_type": "bearer", "path_passthrough": []string{aliImage}, "poll_path": "/api/v1/tasks/${task_id}",
	})
	mediaSQL(t, r.db, `UPDATE channels SET default_forward_rule_id=? WHERE name='ark'`, fwd)
	app := alibabaApp(t, r)
	w, _ := mediaReq(app, "POST", "/ali"+aliImage, r.key, aliImageBody, nil)
	if w.Code != 200 || posts.Load() != 1 {
		t.Fatalf("native image rule not used: %d", w.Code)
	}
	id, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
	mediaSQL(t, r.db, `UPDATE billing_rules SET fixed_rate=55 WHERE id=?`, rule)
	mediaSQL(t, r.db, `UPDATE model_rule_bindings SET site_discount_enabled=0 WHERE model='seedance-test'`)
	path, _ := signedMediaEvent(t, r, id)
	payload := `{"output":{"task_id":"private-job-1","task_status":"SUCCEEDED","choices":[{"message":{"role":"assistant","content":[{"image":"https://cdn.invalid/1"},{"image":"https://cdn.invalid/2"}]}}]},"usage":{"image_count":1}}`
	for range 2 {
		w, _ := mediaReq(r.other, "POST", path, "", payload, nil)
		if w.Code != 200 {
			t.Fatalf("callback %d", w.Code)
		}
	}
	assertTerminal(t, r, id, "succeeded")
	assertAliCost(t, r, id, "image", "0.24", "0.12", 2)
	assertAliAccount(t, r)
	bad, _ := createTestForwardRule(t, r.app, "other vendor", "volcengine", "图片", map[string]any{
		"target_type": "volcengine_image", "auth_type": "bearer", "path_passthrough": []string{aliImage},
	})
	mediaSQL(t, r.db, "UPDATE channels SET default_forward_rule_id=? WHERE name='ark'", bad)
	w, _ = mediaReq(alibabaApp(t, r), "POST", aliImage, r.key, aliImageBody, nil)
	if w.Code < 400 || posts.Load() != 1 {
		t.Error("non-native forward target accepted")
	}
}

func TestE05VendorAlibabaImageDefaults(t *testing.T) {
	var posts, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if r.URL.Path != "/bridge"+aliImage {
				t.Error("wrong image operation under default DashScope API root")
			}
			fmt.Fprintf(w, `{"output":{"task_id":"private-img-%d","task_status":"PENDING"}}`, posts.Add(1))
			return
		}
		i := polls.Add(1)
		if r.URL.Path != fmt.Sprintf("/bridge%sprivate-img-%d", aliQuery, i) {
			t.Error("poll used a different DashScope API root")
		}
		fmt.Fprintf(w, `{"output":{"task_id":"private-img-%d","task_status":"SUCCEEDED","choices":[{"message":{"content":[{"text":"go"},{"image":"https://cdn.invalid/1"},{"text":"and"},{"image":"https://cdn.invalid/2"}]}}]}}`, i)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL+"/bridge/compatible-mode/v1/", 20)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	app := alibabaApp(t, r)
	for _, row := range []struct{ params, hold string }{
		{`"enable_interleave":true`, "0.175"},
		{`"enable_interleave":true,"max_images":3`, "0.105"},
		{`"enable_sequential":true,"n":12`, "0.42"},
		{`"watermark":true`, "0.14"},
	} {
		body := strings.Replace(aliImageBody, `"n":4`, row.params, 1)
		w, _ := mediaReq(app, "POST", "/ali"+aliImage, r.key, body, nil)
		if w.Code != 200 {
			t.Fatalf("defaults rejected %s (%d)", row.params, w.Code)
		}
		id, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
		mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=1 WHERE model='seedance-test'`)
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, "succeeded")
		assertAliCost(t, r, id, "image", row.hold, "0.07", 2)
		mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	}
	for _, bad := range []string{`"enable_interleave":true,"Max_Images":3`, `"Enable_Interleave":true`, `"enable_sequential":true,"enable_interleave":true`, `"size":false`, `"n":3,"prompt_EXTEND":false`} {
		body := strings.Replace(aliImageBody, `"n":4`, bad, 1)
		w, _ := mediaReq(app, "POST", "/ali"+aliImage, r.key, body, nil)
		if w.Code != 400 {
			t.Errorf("ambiguous billing option accepted %q (%d)", bad, w.Code)
		}
	}
	if posts.Load() != 4 || polls.Load() != 4 {
		t.Errorf("unexpected dispatch count %d/%d", posts.Load(), polls.Load())
	}
	assertAliAccount(t, r)
}

func TestE05VendorAlibabaImageProfile(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), `"model":"wan2.7-image"`) || strings.Contains(string(raw), `"n":`) {
				t.Error("default count or model changed on the wire")
			}
			calls.Add(1)
			if r.URL.Path == aliImage {
				fmt.Fprint(w, `{"output":{"task_id":"private-model-job","task_status":"PENDING"}}`)
				return
			}
		}
		fmt.Fprint(w, `{"request_id":"private-model-result","output":{"task_id":"private-model-job","task_status":"SUCCEEDED","choices":[{"message":{"content":[{"image":"https://cdn.invalid/ok"}]}}]},"usage":{"output_image_count":2,"output_image_type":"2K","size":"1280*1280","input_image_count":1,"total_tokens":321,"secret":"private-info"}}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 100)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"seedance-test":"wan2.7-image"}' WHERE name='ark'`)
	app := alibabaApp(t, r)
	body := strings.Replace(aliImageBody, `"n":4,`, "", 1)
	check := func(t *testing.T, b string) {
		t.Helper()
		for _, key := range []string{`"input_image_count":1`, `"output_image_count":1`, `"image_count":1`, `"total_tokens":321`, `"size":"1280*1280"`, `"output_image_type":"2K"`} {
			if !strings.Contains(b, key) {
				t.Errorf("missing normalized usage %s", key)
			}
		}
		if strings.Contains(b, "private-") || strings.Count(b, `"usage":`) != 1 {
			t.Error("invalid usage projection")
		}
	}
	w, _ := mediaReq(app, "POST", "/ali"+aliImage, r.key, body, nil)
	id, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
	r.other.srv.taskService.PollOnce(t.Context())
	w, _ = mediaReq(app, "GET", aliQuery+id, r.key, "", nil)
	check(t, w.Body.String())
	w, _ = mediaReq(app, "POST", "/ali"+aliMulti, r.key, body, nil)
	check(t, w.Body.String())
	assertAliCost(t, r, id, "image", "0.035", "0.035", 1)
	var held int
	if err := r.db.Raw(`SELECT count(*) FROM ledger_holds WHERE amount=0.035 AND captured_amount=0.035`).Scan(&held).Error; err != nil || held != 2 || calls.Load() != 2 {
		t.Errorf("default count hold rows=%d err=%v", held, err)
	}
}

func TestE05VendorAlibabaFailedQuery(t *testing.T) {
	var posts, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "POST" {
			fmt.Fprintf(w, `{"output":{"task_id":"private-failed-%d","task_status":"PENDING"}}`, posts.Add(1))
			return
		}
		n := polls.Add(1)
		fmt.Fprintf(w, `{"output":{"task_id":"private-failed-%d","task_status":"FAILED","code":"Blocked","message":"private-error https://cdn.invalid/out?sig=private"}}`, n)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 100)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	app := alibabaApp(t, r)
	other := issueControlledKey(t, r.app, r.token, nil)
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes {
			t.Run(prefix+aliQuery+":task_id", func(t *testing.T) {
				before := posts.Load()
				created := aliHTTP(t, base, "POST", prefix+aliImage, r.key, aliImageBody, nil, 200)
				id, _ := aliOutput(t, created, "PENDING")
				path := prefix + aliQuery + id
				aliHTTP(t, base, "GET", path, "", "", nil, 401)
				aliHTTP(t, base, "GET", path, other, "", nil, 404)
				r.other.srv.taskService.PollOnce(t.Context())
				assertTerminal(t, r, id, "failed")
				assertAliCost(t, r, id, "image", "0.14", "0", 0)
				_, out := aliOutput(t, aliHTTP(t, base, "GET", path, r.key, "", nil, 200), "FAILED")
				if out["message"] != "DashScope task failed" || posts.Load() != before+1 || polls.Load() != before+1 {
					t.Error("wrong failure notice or excessive provider requests")
				}
				assertAliAccount(t, r)
			})
		}
	})
}
