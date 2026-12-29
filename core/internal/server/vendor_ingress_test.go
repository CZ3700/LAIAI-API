package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestE05VendorConfig(t *testing.T) {
	for _, bad := range []string{"all", "vidu,typo", "vidu,", "kling,,vidu", "*,doubao"} {
		if _, err := ParseVendorIngress(bad); err == nil {
			t.Errorf("invalid gate accepted %q", bad)
		}
	}
	inactive, err := ParseVendorIngress("  ")
	if err != nil || len(inactive) != 0 {
		t.Fatal(inactive, err)
	}
	active, err := ParseVendorIngress("vidu, doubao,vidu")
	if err != nil || !active["vidu"] || !active["doubao"] || len(active) != 2 {
		t.Fatal(active, err)
	}
}

func TestE05VendorIsolation(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "POST" || r.URL.Path != "/contents/generations/tasks" {
			t.Errorf("unexpected out %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"provider-ark-private","status":"queued"}`)
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 300)
	vendors, err := ParseVendorIngress("doubao,vidu,alibaba,hailuo,kling")
	if err != nil {
		t.Fatal(err)
	}
	app := vendorServer(t, rig.peer, "gateway", vendors)
	control := vendorServer(t, rig.peer, "admin", vendors)
	const ark = "/doubao/api/v3/contents/generations/tasks"
	for _, test := range []struct {
		app       *gin999
		path, key string
		status    int
	}{
		{rig.app, ark, rig.key, 404}, {control, ark, rig.key, 404}, {app, ark, "", 401},
		{app, "/vidu/ent/v2/text2video", "", 401},
		{app, "/kling/text-to-video/kling-4.0", "", 401},
		{app, "/hailuo/v2/video_generation", "", 401},
		{app, "/ali/api/v1/services/aigc/video-generation/video-synthesis", "", 401},
		{app, "/alibaba/api/v1/services/aigc/video-generation/video-synthesis", "", 401},
		{app, "/doubao/api/v3/images/generations", "", 401},
	} {
		w, _ := mediaReq(test.app, "POST", test.path, test.key, mediaBody, nil)
		if w.Code != test.status {
			t.Errorf("POST %s status=%d expected %d", test.path, w.Code, test.status)
		}
	}
	w, _ := mediaReq(app, "POST", "/vidu/ent/v2/text2video", rig.key, `{"model":"seedance-test","prompt":"a sunset"}`, nil)
	if w.Code < 400 || hits.Load() != 0 {
		t.Fatalf("wrong provider dispatch=%d status=%d", hits.Load(), w.Code)
	}
	headers := map[string]string{"Idempotency-Key": "vendor-ark-01"}
	w, _ = mediaReq(app, "POST", ark, rig.key, mediaBody, headers)
	var out struct {
		ID string `json:"id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID == "" || out.ID == "provider-ark-private" {
		t.Fatalf("create=%d %s", w.Code, w.Body.String())
	}
	w, _ = mediaReq(app, "POST", ark, rig.key, mediaBody, headers)
	if w.Code != 200 || hits.Load() != 1 {
		t.Fatalf("replay=%d %s hits=%d", w.Code, w.Body.String(), hits.Load())
	}
	for path, want := range map[string]int{
		ark + "/" + out.ID: 200,
		"/vidu/ent/v2/tasks/" + out.ID + "/creations": 404,
		"/alibaba/api/v1/tasks/" + out.ID:             404,
		"/ali/api/v1/tasks/" + out.ID:                 404,
		"/hailuo/v2/query/video_generation/" + out.ID: 404,
	} {
		w, _ = mediaReq(app, "GET", path, rig.key, "", nil)
		if w.Code != want {
			t.Errorf("GET %s=%d %s", path, w.Code, w.Body.String())
		}
	}
	if hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
}

// Exercise exactly the same HTTP contract via the gateway and the deployment
// proxy. A control server receiving any request is a test failure.
func exerciseVendorIngress(t *testing.T, app *gin999, fn func(*testing.T, string)) {
	t.Helper()
	gw := httptest.NewServer(app.engine)
	defer gw.Close()
	t.Run("gateway", func(t *testing.T) { fn(t, gw.URL) })
	if os.Getenv("LAIAI_TEST_CADDY") != "1" {
		return
	}
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(200)
			return
		}
		t.Errorf("control plane received %s %s", r.Method, r.URL.Path)
		http.Error(w, "wrong plane", 418)
	}))
	defer control.Close()
	proxy, _ := testCaddyPlanes(t, gw.URL, gw.URL, control.URL)
	t.Run("caddy", func(t *testing.T) { fn(t, proxy) })
}

func vendorHTTP(t *testing.T, target, method, path, key, body string, want int) []byte {
	t.Helper()
	req, err := http.NewRequest(method, target+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s=%d want=%d err=%v body=%.256s", method, path, resp.StatusCode, want, err, b)
	}
	return b
}

func TestE05VendorProxies(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"ark-private-%d","status":"queued"}`, n)
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 300)
	vendors, _ := ParseVendorIngress("doubao,vidu,alibaba,hailuo,kling")
	app := vendorServer(t, rig.peer, "gateway", vendors)
	exerciseVendorIngress(t, app, func(t *testing.T, target string) {
		before := hits.Load()
		for _, rt := range app.engine.(*gin.Engine).Routes() {
			if !strings.HasPrefix(rt.Path, "/doubao/") && !strings.HasPrefix(rt.Path, "/vidu/") && !strings.HasPrefix(rt.Path, "/kling/") && !strings.HasPrefix(rt.Path, "/hailuo/") && !strings.HasPrefix(rt.Path, "/alibaba/") && !strings.HasPrefix(rt.Path, "/ali/") {
				continue
			}
			path := strings.NewReplacer(":model_id", "kling-4.0", ":id", "someid").Replace(rt.Path)
			vendorHTTP(t, target, rt.Method, path, "", "", 401)
		}
		if hits.Load() != before {
			t.Fatal("unauthorized traffic reached upstream")
		}
		const ark = "/doubao/api/v3/contents/generations/tasks"
		b := vendorHTTP(t, target, "POST", ark, rig.key, mediaBody, 200)
		var out struct{ ID string }
		if json.Unmarshal(b, &out) != nil || out.ID == "" || strings.Contains(string(b), "ark-private-") {
			t.Fatalf("bad task %s", b)
		}
		vendorHTTP(t, target, "GET", ark+"/"+out.ID, rig.key, "", 200)
		vendorHTTP(t, target, "GET", "/vidu/ent/v2/tasks/"+out.ID+"/creations", rig.key, "", 404)
		if hits.Load() != before+1 {
			t.Fatalf("dispatches=%d", hits.Load()-before)
		}
	})
}
