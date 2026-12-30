package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func assertAliSyncCharges(t *testing.T, r *mediaRig, n int, images int, cost string) {
	t.Helper()
	var ok bool
	waitFor(t, func() bool {
		err := r.peer.Raw(`SELECT count(*)=? AND NOT EXISTS(SELECT 1 FROM tasks) FROM logs WHERE org_id=? AND modality='image' AND cost_usd=? AND completion_tokens=?`, n, r.org, cost, images).Scan(&ok).Error
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}, true)
	assertAliAccount(t, r)
}

// Opening the new family never narrows the old unprefixed synchronous
// endpoint. Existing OpenAI-style inputs and raw responses keep their route.
func TestE05VendorAlibabaSyncLegacy(t *testing.T) {
	var posts atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		posts.Add(1)
		if !strings.HasSuffix(req.URL.Path, "/images/generations") || req.Header.Get("X-DashScope-Async") != "" {
			t.Error("legacy image route changed")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"url":"https://cdn.invalid/image"}],"legacy":true}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 200)
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	body := `{"model":"seedance-test","prompt":"train","n":1}`
	for _, enabled := range []bool{false, true} {
		app := vendorServer(t, r.peer, "gateway", VendorIngress{"alibaba": enabled})
		exerciseVendorIngress(t, app, func(t *testing.T, base string) {
			headers := map[string]string{"X-DashScope-Async": "enable"}
			if enabled {
				headers["X-DashScope-Async"] = "false"
				for _, prefix := range aliPrefixes[1:] {
					aliHTTP(t, base, "POST", prefix+aliMulti, r.key, aliImageBody, nil, 400)
				}
			} else {
				for _, prefix := range aliPrefixes[1:] {
					aliHTTP(t, base, "POST", prefix+aliMulti, r.key, aliImageBody, nil, 404)
				}
			}
			before := posts.Load()
			for _, h := range []map[string]string{nil, headers} {
				got := aliHTTP(t, base, "POST", aliMulti+"?async=enable", r.key, body, h, 200)
				if !strings.Contains(string(got), `"legacy":true`) {
					t.Error("legacy response lost")
				}
			}
			if posts.Load() != before+2 {
				t.Fatal("wrong dispatch count")
			}
			assertAliSyncCharges(t, r, int(posts.Load()), 1, "0.035")
		})
	}
}

func TestE05VendorAlibabaSyncNative(t *testing.T) {
	var posts, downloads atomic.Int32
	var up *httptest.Server
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/signed" {
			downloads.Add(1)
			if req.URL.Query().Get("sig") != "private-download" || req.Header.Get("Authorization") != "" {
				t.Error("incorrect asset authority")
			}
			w.Header().Set("Content-Type", "image/png")
			b, _ := base64.StdEncoding.DecodeString(fixtureImageBase64)
			w.Write(b)
			return
		}
		posts.Add(1)
		raw, _ := io.ReadAll(req.Body)
		if req.Method != "POST" || req.URL.Path != aliMulti || req.URL.RawQuery != "" || req.Header.Get("X-DashScope-Async") != "" || req.Header.Get("X-DashScope-Sse") != "" || req.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
			t.Error("wrong sync request path, auth or headers")
		}
		if !strings.Contains(string(raw), `"model":"mapped-image"`) || !strings.Contains(string(raw), `"id":9007199254740993`) || !strings.Contains(string(raw), `"seed":123`) {
			t.Error("native body changed")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"request_id":"private-sync","output":{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":[{"type":"text","text":"A"},{"type":"image","image":"%s/signed?sig=private-download"}]}},{"message":{"role":"assistant","content":[{"image":"https://cdn.invalid/public.png"}]}}]},"usage":{"image_count":1}}`, up.URL)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL+"/compatible-mode/v1", 200)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"seedance-test":"mapped-image"}' WHERE name='ark'`)
	mediaSQL(t, r.db, `UPDATE organizations SET feature_video=FALSE WHERE id=?`, r.org)
	exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes[1:] {
			path := prefix + aliMulti
			before := posts.Load()
			aliHTTP(t, base, "POST", path, "", aliImageBody, nil, 401)
			for _, bad := range []string{`"n":0`, `"n":2,"n":3`, `"enable_interleave":true,"max_images":6`, `"stream":true`} {
				aliHTTP(t, base, "POST", path, r.key, strings.Replace(aliImageBody, `"n":4`, bad, 1), nil, 400)
			}
			if posts.Load() != before {
				t.Error("invalid or unauthorized request dispatched")
			}
			for _, params := range []string{`"n":4`, `"enable_interleave":true,"max_images":2,"stream":true`} {
				body := strings.Replace(aliImageBody, `"n":4`, params, 1)
				got := aliHTTP(t, base, "POST", path+"?async=true", r.key, body, nil, 200)
				var out struct {
					RequestID string `json:"request_id"`
					Output    struct{ Choices []any }
				}
				if json.Unmarshal(got, &out) != nil || len(out.Output.Choices) != 2 || out.RequestID == "" || !strings.Contains(string(got), `"text":"A"`) || !strings.Contains(string(got), `"image":"data:image/png;base64,`+fixtureImageBase64) || !strings.Contains(string(got), `"image":"https://cdn.invalid/public.png"`) || !strings.Contains(string(got), `"image_count":2`) {
					t.Error("incorrect native image projection")
				}
			}
			if posts.Load() != before+2 || posts.Load() != downloads.Load() {
				t.Fatal("incorrect dispatch or download count")
			}
			assertAliSyncCharges(t, r, int(posts.Load()), 2, "0.07")
		}
	})
}

func TestE05VendorAlibabaSyncGuards(t *testing.T) {
	var hits atomic.Int32
	var mode atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load() {
		case 0:
			w.WriteHeader(400)
			fmt.Fprint(w, `{"code":"InvalidParameter","message":"private-rejection"}`)
		case 1:
			fmt.Fprint(w, `{"request_id":"private-receipt","output":{"task_id":"private-job","task_status":"PENDING"}}`)
		case 2:
			fmt.Fprint(w, `{"output":{"code":"DataInspectionFailed","message":"private-filter"}}`)
		case 3:
			fmt.Fprint(w, `{"output":{"choices":[{"message":{"content":[{"image":"https://cdn.invalid/1"},{"image":"https://cdn.invalid/2"}]}}]}}`)
		}
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 200)
	setupMediaProvider(t, r, "wan")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	// Give each case a fresh gateway. Repeated invalid receipts would
	// otherwise open its circuit breaker before the next assertion.
	for i, code := range []int{400, 502, 502, 502} {
		mode.Store(int32(i))
		exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
			for _, prefix := range aliPrefixes[1:] {
				before := hits.Load()
				body := strings.Replace(aliImageBody, `"n":4`, `"n":1`, 1)
				aliHTTP(t, base, "POST", prefix+aliMulti, r.key, body, nil, code)
				if hits.Load() != before+1 {
					t.Fatal("unexpected failed dispatch count")
				}
			}
			assertAliAccount(t, r)
		})
	}
}

func TestE05VendorAlibabaSyncConfigured(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.URL.Path != aliMulti || req.Header.Get("X-DashScope-Async") != "" {
			t.Error("explicit image forward changed")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"request_id":"private-request","output":{"choices":[{"message":{"role":"assistant","content":[{"image":"https://cdn.invalid/ok.png"}]}}]},"usage":{"image_count":1}}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 100)
	setupMediaProvider(t, r, "dashscope")
	rule := mediaBillingRule(t, r)
	fid, _ := createTestForwardRule(t, r.app, "native sync", "aliyun", "图片", map[string]any{
		"target_type": "dashscope_image", "auth_type": "bearer", "path_passthrough": []string{aliMulti},
	})
	mediaSQL(t, r.db, "UPDATE channels SET default_forward_rule_id=? WHERE name='ark'", fid)
	if w, _ := mediaReq(alibabaApp(t, r), "POST", "/ali"+aliMulti, r.key, aliImageBody, nil); w.Code != 400 || calls.Load() != 0 {
		t.Fatalf("unpriced sync route status=%d calls=%d", w.Code, calls.Load())
	}
	mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='requests',billing_rule='per_image',fixed_rate=0.05,extended_config='{"image_ref_multiplier":1.5,"prompt_extend_multiplier":2}' WHERE id=?`, rule)
	exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes {
			got := aliHTTP(t, base, "POST", prefix+aliMulti, r.key, aliImageBody, nil, 200)
			if !strings.Contains(string(got), `"image":"https://cdn.invalid/ok.png"`) {
				t.Error("missing native choice")
			}
		}
		assertAliSyncCharges(t, r, int(calls.Load()), 1, "0.06")
	})
	bad, _ := createTestForwardRule(t, r.app, "foreign sync", "volcengine", "图片", map[string]any{
		"target_type": "volcengine_image", "auth_type": "bearer", "path_passthrough": []string{aliMulti},
	})
	mediaSQL(t, r.db, "UPDATE channels SET default_forward_rule_id=? WHERE name='ark'", bad)
	before := calls.Load()
	if w, _ := mediaReq(alibabaApp(t, r), "POST", "/ali"+aliMulti, r.key, aliImageBody, nil); w.Code != 400 || calls.Load() != before {
		t.Fatal("non-DashScope image route reached upstream")
	}
}
