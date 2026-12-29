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

const jimengSubmit = "/api/common/v3/submit_task_v2"
const jimengQuery = "/api/common/v3/get_result_v2"
const jmModel = "jimeng_t2v_v30_1080p"

func TestE05JimengPinnedKey(t *testing.T) {
	var count atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var b map[string]any
		if json.NewDecoder(req.Body).Decode(&b) != nil || b["req_key"] != jmModel {
			t.Errorf("incorrect key %v", b["req_key"])
		}
		count.Add(1)
		if req.URL.Query().Get("Action") == "CVSync2AsyncSubmitTask" {
			fmt.Fprint(w, `{"code":10000,"data":{"task_id":"remote-job"}}`)
		} else {
			if b["task_id"] != "remote-job" {
				t.Error("wrong remote id")
			}
			fmt.Fprint(w, `{"code":10000,"data":{"task_id":"remote-job","status":"done","video_url":"https://example.org/private.mp4"}}`)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 100)
	replaceMediaAccount(t, r, "ark", "fake-access:fake-secret")
	mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"seedance-test":"jimeng_t2v_v30_1080p"}' WHERE name='ark'`)
	setupMediaProvider(t, r, "jimeng_video")
	w, _ := mediaReq(r.app, "POST", mediaPath, r.key, mediaBody, nil)
	if w.Code != 200 && w.Code != 201 && w.Code != 202 {
		t.Fatalf("generic create %d %.150s", w.Code, w.Body.String())
	}
	var remote string
	if err := r.peer.Raw("select upstream_task_id from tasks").Scan(&remote).Error; err != nil || remote != jmModel+":remote-job" {
		t.Errorf("pinned key %q %v", remote, err)
	}
	mediaServer(t, r.peer, "worker").srv.taskService.PollOnce(t.Context())
	if count.Load() != 2 {
		t.Fatalf("requests=%d", count.Load())
	}
}

func TestE05Jimeng(t *testing.T) {
	for _, provider := range []string{"jimeng_video", "jimeng_gateway"} {
		t.Run(provider, func(t *testing.T) {
			var creates, polls atomic.Int32
			var decline atomic.Bool
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var b map[string]any
				if json.NewDecoder(req.Body).Decode(&b) != nil || b["req_key"] != jmModel || req.Method != "POST" {
					t.Errorf("bad upstream request %s %v", req.URL, b)
				}
				post := b["task_id"] == nil
				if provider == "jimeng_video" {
					action := "CVSync2AsyncGetResult"
					if post {
						action = "CVSync2AsyncSubmitTask"
					}
					if req.URL.Path != "/" || req.URL.Query().Get("Action") != action || req.URL.Query().Get("Version") != "2022-08-31" || !strings.HasPrefix(req.Header.Get("Authorization"), "HMAC-SHA256 ") {
						t.Errorf("incorrect signed request %s", req.URL)
					}
				} else {
					path := jimengQuery
					if post {
						path = jimengSubmit
					}
					if req.URL.Path != "/jimeng"+path || req.URL.RawQuery != "" || req.Header.Get("Authorization") != "Bearer sk-upstream-secret" || !post && b["req_json"] != nil {
						t.Errorf("incorrect gateway request %s", req.URL)
					}
				}
				if post {
					n := creates.Add(1)
					if b["frames"] != float64(241) || b["duration"] != nil || b["resolution"] != nil || b["prompt"] != "sea" || b["aspect_ratio"] != "16:9" || b["seed"] != float64(17) {
						t.Errorf("changed input %+v", b)
					}
					if decline.Load() {
						fmt.Fprint(w, `{"code":50400,"message":"invalid parameters"}`)
						return
					}
					fmt.Fprintf(w, `{"code":10000,"message":"Success","data":{"task_id":"remote-%d"}}`, n)
				} else {
					polls.Add(1)
					fmt.Fprintf(w, `{"code":10000,"data":{"task_id":%q,"status":"done","video_url":"https://example.org/private.mp4"}}`, b["task_id"])
				}
			}))
			defer up.Close()
			r := newMediaRig(t, up.URL, 300)
			gate, err := ParseVendorIngress("jimeng")
			if err != nil {
				t.Fatal(err)
			}
			body := `{"req_key":"seedance-test","prompt":"sea","aspect_ratio":"16:9","seed":17,"frames":241}`
			w, _ := mediaReq(r.app, "POST", jimengSubmit, r.key, body, nil)
			if w.Code != 404 {
				t.Fatal("not gated", w.Code)
			}
			noVendor := vendorServer(t, r.db, "gateway", gate)
			w, _ = mediaReq(noVendor, "POST", jimengSubmit, r.key, body, nil)
			if w.Code != 400 || creates.Load() != 0 {
				t.Fatalf("unsupported %d %s", w.Code, w.Body.String())
			}
			if provider == "jimeng_video" {
				replaceMediaAccount(t, r, "ark", "fake-access:fake-secret")
			}
			mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"seedance-test":"jimeng_t2v_v30_1080p"}' WHERE name='ark'`)
			setupMediaProvider(t, r, provider)
			app := vendorServer(t, r.db, "gateway", gate)
			exerciseVendorIngress(t, app, func(t *testing.T, base string) {
				for _, prefix := range []string{"", "/jimeng"} {
					n := creates.Load()
					vendorHTTP(t, base, "POST", prefix+jimengSubmit, "", body, 401)
					vendorHTTP(t, base, "POST", prefix+jimengQuery, "", body, 401)
					vendorHTTP(t, base, "POST", prefix+jimengSubmit, r.key, strings.Replace(body, "241", "240", 1), 422)
					vendorHTTP(t, base, "POST", prefix+jimengSubmit, r.key, strings.TrimSuffix(body, "}")+`,"callback_url":"https://example.invalid/"}`, 422)
					if creates.Load() != n {
						t.Error("rejected create reached provider")
					}
					raw := vendorHTTP(t, base, "POST", prefix+jimengSubmit, r.key, body, 200)
					var reply struct {
						Code int
						Data struct {
							ID string `json:"task_id"`
						}
					}
					if json.Unmarshal(raw, &reply) != nil || reply.Code != 10000 || reply.Data.ID == "" || strings.Contains(string(raw), "remote-") {
						t.Fatalf("create %s", raw)
					}
					id := reply.Data.ID
					query := fmt.Sprintf(`{"req_key":"seedance-test","task_id":%q}`, id)
					vendorHTTP(t, base, "POST", prefix+jimengQuery, r.key, strings.Replace(query, "seedance-test", "other", 1), 404)
					vendorHTTP(t, base, "POST", prefix+jimengQuery, r.key, strings.TrimSuffix(query, "}")+`,"req_json":"{}"}`, 422)
					raw = vendorHTTP(t, base, "POST", prefix+jimengQuery, r.key, query, 200)
					if !strings.Contains(string(raw), `"in_queue"`) {
						t.Fatalf("queued=%s", raw)
					}
					mediaServer(t, r.peer, "worker").srv.taskService.PollOnce(t.Context())
					assertTerminal(t, r, id, "succeeded")
					raw = vendorHTTP(t, base, "POST", prefix+jimengQuery, r.key, query, 200)
					if !strings.Contains(string(raw), `"done"`) || !strings.Contains(string(raw), `"video_url":"/v1/`) || !strings.Contains(string(raw), id) || strings.Contains(string(raw), "remote-") || strings.Contains(string(raw), "private") {
						t.Fatalf("done=%s", raw)
					}
					decline.Store(true)
					vendorHTTP(t, base, "POST", prefix+jimengSubmit, r.key, body, 400)
					decline.Store(false)
					if creates.Load() != n+2 || polls.Load() != creates.Load()/2 {
						t.Errorf("sent=%d polls=%d", creates.Load(), polls.Load())
					}
				}
			})
		})
	}
}
