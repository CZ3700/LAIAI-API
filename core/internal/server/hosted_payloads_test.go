package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// The fixture price is $10 per million billing units. Wan does not report
// resolution in its receipt, so both the hold and capture must use the exact
// tier on the submitted request.
func TestE05HostedWanBilling(t *testing.T) {
	type parameters struct {
		Duration   int
		Resolution string
	}
	var sent atomic.Int32
	wire := make(chan parameters, 8)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			var body struct{ Parameters parameters }
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			wire <- body.Parameters
			fmt.Fprintf(w, `{"output":{"task_id":"wan-%d","task_status":"PENDING"}}`, sent.Add(1))
			return
		}
		id := strings.TrimPrefix(req.URL.Path, "/api/v1/tasks/")
		fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"http://%s/clip.mp4"},"usage":{"duration":5}}`, id, req.Host)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 30)
	setupMediaProvider(t, r, "wan")
	host := strings.Replace(hostMediaMap, "doubao", "alibaba", 1)
	enableHostMedia(t, r.app, host)
	cases := []struct{ extra, tier, usd string }{
		{"", "720P", "20"},
		{`,"resolution":"720P"`, "720P", "20"},
		{`,"size":"1080P"`, "1080P", "50"},
		{`,"resolution":" 1080p "`, "1080P", "50"},
		{`,"resolution":"1080P","seconds":"5"`, "1080P", "50"},
		{`,"size":" 480p ","duration":5.0`, "480P", "10"},
	}
	for _, tc := range cases {
		w, out := mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","prompt":"clouds"`+tc.extra+"}", nil)
		id, _ := out["id"].(string)
		if w.Code != 200 || id == "" || len(wire) != 1 {
			t.Fatalf("extra=%q create=%d pending requests=%d", tc.extra, w.Code, len(wire))
		}
		if got := <-wire; got != (parameters{5, tc.tier}) {
			t.Errorf("extra=%q upstream=%+v", tc.extra, got)
		}
		mediaSQL(t, r.peer, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
		r.other.srv.taskService.PollOnce(t.Context())
		assertAliCost(t, r, id, "video", tc.usd, tc.usd, 0)
		assertMediaCharge(t, r, id, tc.usd+".00000000", 2)
	}

	// Exercise the shared Responses conversion under a duration rule. The
	// receipt determines the actual seconds, while the tier stays pinned.
	rule := mediaBillingRule(t, r)
	mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='duration',billing_rule='video_resolution',duration_rate=0.1,
		pricing_tiers='[{"resolution":"720p","rate":0.25},{"resolution":"1080p","rate":0.5}]' WHERE id=?`, rule)
	enableHostMedia(t, r.app, host)
	headers := map[string]string{"Idempotency-Key": "wan-alias"}
	const prefix = `{"model":"seedance-test","background":true,"input":"clouds",`
	w, first := mediaReq(r.app, "POST", "/v1/responses", r.key, prefix+`"size":" 1080P ","duration":8}`, headers)
	responseID, _ := first["id"].(string)
	if w.Code != 200 || !strings.HasPrefix(responseID, "resp_media_") || len(wire) != 1 {
		t.Fatalf("background create %d, submissions=%d", w.Code, len(wire))
	}
	if got := <-wire; got != (parameters{8, "1080P"}) {
		t.Errorf("wire=%+v", got)
	}
	w, replay := mediaReq(r.app, "POST", "/v1/responses", r.key, prefix+`"resolution":"1080p","seconds":"8"}`, headers)
	if w.Code != 200 || replay["id"] != responseID {
		t.Fatalf("normalized replay status=%d id match=%v", w.Code, replay["id"] == responseID)
	}
	w, _ = mediaReq(r.app, "POST", "/v1/responses", r.key, prefix+`"resolution":"720p","seconds":"8"}`, headers)
	if w.Code != 409 {
		t.Errorf("new tier with old identity: %d", w.Code)
	}
	id := "tsk_" + strings.TrimPrefix(responseID, "resp_media_")
	mediaSQL(t, r.peer, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
	r.other.srv.taskService.PollOnce(t.Context())
	assertAliCost(t, r, id, "video", "1.60", "1.00", 0)
	assertMediaCharge(t, r, id, "1.00000000", 2)
	if ledger := hostLedger(t, r); ledger.Captures != len(cases)+1 || ledger.Releases != 0 || int(sent.Load()) != len(cases)+1 {
		t.Fatalf("unexpected dispatch or settlement: %d %+v", sent.Load(), ledger)
	}
}

func TestE05HostedRejectedBeforeDispatch(t *testing.T) {
	for _, tc := range []struct{ vendor, provider, disabled, extra string }{
		{"hailuo", "hailuo", "hailuo/generation/hailuo-v1", ""},
		{"kling", "kling", "kling/text2video/kling-v1", ""},
		{"sora", "sora", "sora/generate/sora-v1", ""},
		{"vidu", "vidu", "", `,"aspect_ratio":"nonsense"`},
		{"alibaba", "wan", "", `,"size":"480P","resolution":"1080P"`},
		{"doubao", "volcengine", "", `,"duration":1.00000000000000001`},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			var sent atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				sent.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer up.Close()
			r := newMediaRig(t, up.URL, 30)
			setupMediaProvider(t, r, tc.provider)
			enableHostMedia(t, r.app, strings.Replace(hostMediaMap, "doubao", tc.vendor, 1))
			if tc.disabled != "" {
				r.policy["disabled_adapters"] = []string{tc.disabled}
				r.configure(t)
			}
			for path, fields := range map[string]string{mediaPath: `"prompt":"clouds"`, "/v1/responses": `"input":"clouds","background":true`} {
				body := `{"model":"seedance-test",` + fields + tc.extra + "}"
				w, _ := mediaReq(r.app, "POST", path, r.key, body, nil)
				if w.Code != 400 && w.Code != 422 {
					t.Errorf("%s status=%d", path, w.Code)
				}
			}
			var rows int64
			if err := r.peer.Raw("SELECT (SELECT COUNT(*) FROM ledger_holds) + (SELECT COUNT(*) FROM tasks)").Scan(&rows).Error; err != nil {
				t.Fatal(err)
			}
			if sent.Load() != 0 || rows != 0 {
				t.Errorf("rejected request sent=%d tasks and holds=%d", sent.Load(), rows)
			}
		})
	}
}

func TestE05HostedWanPriceIsolation(t *testing.T) {
	var sent atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 10)
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.03,output_usd_per_1m=0 WHERE model='seedance-test'`)
	setupMediaProvider(t, r, "dashscope")
	for _, mode := range []string{"image_price", "image_rule"} {
		if mode == "image_rule" {
			rule := mediaBillingRule(t, r)
			mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='requests',billing_rule='per_image',fixed_rate=0.05 WHERE id=?`, rule)
		}
		enableHostMedia(t, r.app, strings.Replace(hostMediaMap, "doubao", "alibaba", 1))
		w, _ := mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","prompt":"go"}`, nil)
		if w.Code != http.StatusBadRequest || sent.Load() != 0 {
			t.Errorf("price %s status=%d sent=%d", mode, w.Code, sent.Load())
		}
	}
	if state := hostLedger(t, r); state.Captures != 0 || state.Releases != 0 {
		t.Fatalf("invalid price affected ledger: %+v", state)
	}
}
