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
)

// Synthetic JSON only. Neither the proxy nor the test retrieves any of the
// provider addresses in the upload response.
const mjUpload = `{"base64Array":["` + mjMarker + `","` + mjMarker + `"]}`

func TestE05MJUpload(t *testing.T) {
	var sends atomic.Int32
	var outcome, lastPath atomic.Value
	outcome.Store("ok")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		lastPath.Store(r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/mj/submit/upload-discord-images") || r.Header.Get("mj-api-secret") != "synthetic-auth" || r.Header.Get("Authorization") != "" || string(raw) != mjUpload {
			t.Errorf("wrong upload path, method, body or credentials %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch outcome.Load() {
		case "ok":
			fmt.Fprint(w, `{"code":1,"result":["https://example.invalid/private-one","https://example.invalid/private-two"]}`)
		case "reject":
			fmt.Fprint(w, `{"code":4,"description":"private-rejection"}`)
		case "missing":
			fmt.Fprint(w, `{"code":1,"result":["https://example.invalid/private-one"]}`)
		case "invalid":
			fmt.Fprint(w, `{"code":1,"result":["http://127.0.0.1/private","https://example.invalid/private-two"]}`)
		case "scalar":
			fmt.Fprint(w, `{"code":1,"result":"private-task-id"}`)
		case "oversized":
			fmt.Fprintf(w, `{"code":1,"result":[],"message":"%s"}`, strings.Repeat("x", 1<<20))
		case "unclear":
			w.WriteHeader(502)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	app := creativeApp(t, r, "midjourney")
	const path = "/mj/submit/upload-discord-images"
	if w, out := mediaReq(app, "POST", path, r.key, mjUpload, nil); w.Code != 200 || out["code"] != float64(4) || sends.Load() != 0 {
		t.Fatalf("upload without model %d %v", w.Code, out)
	}
	enableCreative(t, r, up.URL, "midjourney", "mj_upload")
	app = creativeApp(t, r, "midjourney")
	other := issueControlledKey(t, r.app, r.token, nil)
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, mode := range mjModePaths {
			before := sends.Load()
			for _, raw := range []string{`{"base64Array":[]}`, `{"base64Array":["http://example.invalid/"]}`, `{"base64Array":["!!!!"]}`, `{"base64Array":["` + mjMarker + `"],"notifyHook":"https://example.invalid/"}`} {
				res := creativeJSON(t, vendorHTTP(t, base, "POST", mode+path, r.key, raw, 200))
				if res["code"] != float64(4) {
					t.Fatalf("malformed attachment accepted %v", res)
				}
			}
			if sends.Load() != before {
				t.Fatal("malformed upload reached provider")
			}
			out := creativeJSON(t, vendorHTTP(t, base, "POST", mode+path, r.key, mjUpload, 200))
			id, _ := out["taskId"].(string)
			items, _ := out["result"].([]any)
			if id == "" || out["code"] != float64(1) || len(items) != 2 || items[0] != "/v1/tasks/"+id+"/artifacts/1/content" || items[1] != "/v1/tasks/"+id+"/artifacts/2/content" || lastPath.Load() != mode+path {
				t.Fatalf("wrong upload output %s %v", mode, out)
			}
			vendorHTTP(t, base, "GET", mode+"/mj/task/"+id+"/fetch", other, "", 404)
			done := creativeJSON(t, vendorHTTP(t, base, "GET", mode+"/mj/task/"+id+"/fetch", r.key, "", 200))
			if done["status"] != "SUCCESS" || done["id"] != id {
				t.Fatalf("missing result %v", done)
			}
			creativeCharge(t, r, id, "mjproxy-v1")
			outcome.Store("reject")
			refusal := creativeJSON(t, vendorHTTP(t, base, "POST", mode+path, r.key, mjUpload, 200))
			if refusal["code"] != float64(4) {
				t.Fatalf("upload refusal %v", refusal)
			}
			outcome.Store("ok")
			if sends.Load() != before+2 {
				t.Fatal("unexpected upload count", sends.Load())
			}
		}
	})
	before := sends.Load()
	for _, kind := range []string{"ok", "missing", "invalid", "unclear", "scalar", "oversized"} {
		outcome.Store(kind)
		if kind == "scalar" {
			// Three ambiguous attempts still count against the channel.
			w, blocked := mediaReq(app, "POST", path, r.key, mjUpload, nil)
			if w.Code != 200 || blocked["code"] != float64(23) || sends.Load() != before+4 {
				t.Fatalf("pending attempts not fenced %d %v", w.Code, blocked)
			}
			mediaSQL(t, r.db, "UPDATE channels SET max_concurrent_tasks=5 WHERE provider='midjourney'")
		}
		var prev string
		for i := 0; i < 2; i++ {
			w, _ := mediaReq(app, "POST", path, r.key, mjUpload, map[string]string{"Idempotency-Key": "upload-" + kind})
			out := creativeJSON(t, w.Body.Bytes())
			var id string
			if kind == "ok" {
				id, _ = out["taskId"].(string)
				if w.Code != 200 || out["code"] != float64(1) {
					t.Fatalf("replay %v", out)
				}
				creativeCharge(t, r, id, "mjproxy-v1")
			} else {
				id, _ = out["result"].(string)
				if w.Code != 202 || out["code"] == float64(1) || out["phase"] != "confirming" {
					t.Fatalf("unsafe acknowledgement %s %d %v", kind, w.Code, out)
				}
			}
			if id == "" || i > 0 && prev != id {
				t.Fatal("invalid replay")
			}
			prev = id
		}
	}
	r.other.srv.taskService.PollOnce(t.Context())
	if sends.Load() != before+6 {
		t.Fatalf("upload was repeated or polled %d", sends.Load()-before)
	}
	var totals struct{ Paid, Released, Pending, Remote int }
	if err := r.peer.Raw(`SELECT count(*) FILTER (WHERE t.status='succeeded' AND h.status=1 AND h.captured_amount=0.03123456) paid,
		count(*) FILTER (WHERE t.status='failed' AND h.status=2 AND coalesce(t.cost_usd,0)=0) released,
		count(*) FILTER (WHERE h.status=0 AND r.phase='confirming') pending,
		count(*) FILTER (WHERE t.upstream_task_id<>'' OR t.request_meta_json LIKE '%private-%' OR t.result_url LIKE '%private-%') remote
		FROM tasks t JOIN task_runs r USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id`).Scan(&totals).Error; err != nil || totals.Paid != int(before/2)+1 || totals.Released != int(before/2) || totals.Pending != 5 || totals.Remote != 0 {
		t.Fatalf("upload effects %+v %v", totals, err)
	}
}

func TestE05MJDownloadLimit(t *testing.T) {
	var chunked atomic.Bool
	var readCount atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			fmt.Fprint(w, `{"code":1,"result":"test-job"}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/fetch") {
			json.NewEncoder(w).Encode(map[string]string{"id": "test-job", "status": "SUCCESS", "imageUrl": "http://" + r.Host + "/marker"})
			return
		}
		if r.URL.Path != "/marker" || r.Header.Get("mj-api-secret") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected download target")
			return
		}
		readCount.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		if !chunked.Load() {
			w.Header().Set("Content-Length", "16777217")
			w.WriteHeader(200)
			return
		}
		w.(http.Flusher).Flush()
		block := strings.Repeat("x", 64<<10)
		for i := 0; i < 257; i++ {
			if _, err := io.WriteString(w, block); err != nil {
				return
			}
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	enableCreative(t, r, up.URL, "midjourney", "mj_imagine")
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	app := creativeApp(t, r, "midjourney")
	w, out := mediaReq(app, "POST", "/relax/mj/submit/imagine", r.key, mjInput, nil)
	id, _ := out["result"].(string)
	if w.Code != 200 || id == "" {
		t.Fatalf("no task %d %v", w.Code, out)
	}
	r.other.srv.taskService.PollOnce(t.Context())
	creativeCharge(t, r, id, "mjproxy-v1")
	for _, path := range []string{"/relax/mj/image/" + id, "/v1/tasks/" + id + "/artifacts/1/content"} {
		for _, unknown := range []bool{false, true} {
			chunked.Store(unknown)
			if w, _ := mediaReq(app, "GET", path, r.key, "", nil); w.Code != 502 || w.Body.Len() > 1024 {
				t.Errorf("oversized result %s status=%d size=%d", path, w.Code, w.Body.Len())
			}
		}
	}
	if readCount.Load() != 4 {
		t.Fatalf("unexpected repeats %d", readCount.Load())
	}
}
