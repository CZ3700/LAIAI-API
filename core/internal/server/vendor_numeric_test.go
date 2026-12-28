package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// One opaque integral extension value uses the same 53-bit boundary as the
// published native DashScope fixture. Retention and deduplication must agree.
func TestM01NativeNumericReplay(t *testing.T) {
	for _, tc := range []struct{ name, provider, route, body, receipt string }{
		{"ali-on-to-off", "ali", aliT2V, aliVideoBody, `{"output":{"task_id":"job-a","task_status":"PENDING"}}`},
		{"ali-off-to-on", "ali", aliT2V, aliVideoBody, `{"output":{"task_id":"job-a","task_status":"PENDING"}}`},
		{"ali-on", "ali", aliT2V, aliVideoBody, `{"output":{"task_id":"job-a","task_status":"PENDING"}}`},
		{"ark", "volcengine", "/doubao" + mediaArkPath, strings.TrimSuffix(mediaBody, "}") + `,"fixture":{"id":9007199254740993}}`, `{"id":"job-a"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var creates atomic.Int32
			var preserved atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				creates.Add(1)
				raw, _ := io.ReadAll(q.Body)
				preserved.Store(strings.Contains(string(raw), `"id":9007199254740993`))
				fmt.Fprint(w, tc.receipt)
			}))
			t.Cleanup(upstream.Close)
			r := newMediaRig(t, upstream.URL, 20)
			setupMediaProvider(t, r, tc.provider)
			enabled := vendorServer(t, r.peer, "gateway", VendorIngress{"doubao": true, "alibaba": true})
			before, after := enabled, enabled
			if tc.name == "ali-on-to-off" {
				after = r.app
			}
			if tc.name == "ali-off-to-on" {
				before = r.app
			}
			h := map[string]string{"Idempotency-Key": "exact-opaque-identifier"}
			w, _ := mediaReq(before, "POST", tc.route, r.key, tc.body, h)
			id := nativePlatformID.FindString(w.Body.String())
			if w.Code != 200 || id == "" || creates.Load() != 1 {
				t.Fatalf("initial status=%d posts=%d", w.Code, creates.Load())
			}
			replay, _ := mediaReq(after, "POST", tc.route, r.key, tc.body, h)
			changed, _ := mediaReq(after, "POST", tc.route, r.key, strings.Replace(tc.body, "9007199254740993", "9007199254740992", 1), h)
			t.Logf("wire_integer_preserved=%t same_payload=%d changed_payload=%d creates=%d", preserved.Load(), replay.Code, changed.Code, creates.Load())
			if !preserved.Load() {
				t.Error("native integer was altered in transit")
			}
			if replay.Code != 200 || !strings.Contains(replay.Body.String(), id) {
				t.Errorf("unchanged request could not resume its accepted task")
			}
			if changed.Code != 409 || strings.Contains(changed.Body.String(), id) {
				t.Errorf("one-unit identity change did not cause conflict")
			}
			var jobs int64
			if err := r.peer.Table("tasks").Count(&jobs).Error; err != nil {
				t.Fatal(err)
			}
			if creates.Load() != 1 || jobs != 1 {
				t.Errorf("additional generation or reservation")
			}
		})
	}
}
