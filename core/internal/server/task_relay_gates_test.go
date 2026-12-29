package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

// Verify that task admission is connected to the gateway, in addition to
// the durable task lease. No raw request is copied to the worker.
func TestMediaDispatchGates(t *testing.T) {
	t.Run("revoke after routing", func(t *testing.T) {
		ark := newMockArk(t)
		rig := newMediaRig(t, ark.srv.URL, 5)
		rig.app.srv.taskService.Dispatch = dispatchProbe(func(id string) {
			mediaSQL(t, rig.peer, "UPDATE api_keys SET status=0 WHERE org_id=?", rig.org)
		})
		w, _ := createMedia(rig, "revocation", mediaBody)
		if w.Code != 503 || ark.submits.Load() != 0 {
			t.Fatalf("revoke status %d calls %d %.180s", w.Code, ark.submits.Load(), w.Body.String())
		}
	})
	t.Run("shared permit and outbound rpm", func(t *testing.T) {
		ark := newMockArk(t)
		rig := newMediaRig(t, ark.srv.URL, 20)
		cli := testredis.Start(t)
		var provider string
		if err := rig.db.Raw("SELECT provider FROM channels ORDER BY id LIMIT 1").Scan(&provider).Error; err != nil || provider == "" {
			t.Fatalf("provider err=%v", err)
		}
		for _, app := range []*gin999{rig.app, rig.other} {
			app.srv.relay.ConfigureCapacity(admission.Policy{Shared: true, Total: 2, Media: 1, Org: 1}, cli)
			app.srv.relay.ConfigureRates(admission.RatePolicy{ProviderRPM: map[string]int{provider: 1}}, cli)
		}
		beginRateMinute(t)
		first, _ := createMedia(rig, "shared-a", mediaBody)
		if first.Code < 200 || first.Code >= 300 {
			t.Errorf("first %d %.180s", first.Code, first.Body.String())
		}
		rig.app = rig.other
		second, _ := createMedia(rig, "shared-b", mediaBody)
		if second.Code != 429 || ark.submits.Load() != 1 {
			t.Fatalf("second status=%d sent=%d %.180s", second.Code, ark.submits.Load(), second.Body.String())
		}
	})
}

func TestArtifactDispatchGate(t *testing.T) {
	var downloads atomic.Int32
	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == "POST":
			io.WriteString(w, `{"task_id":"vidu-1","state":"created"}`)
		case strings.Contains(req.URL.Path, "creations"):
			fmt.Fprintf(w, `{"state":"success","creations":[{"url":"%s/signed"}]}`, upstream.URL)
		default:
			downloads.Add(1)
			io.WriteString(w, "test video")
		}
	}))
	defer upstream.Close()
	r := newMediaRig(t, upstream.URL, 20)
	setupMediaProvider(t, r, "vidu")
	id := submitVideoTask(t, r.app, r.key)
	r.other.srv.taskService.PollOnce(t.Context())
	path := mediaArtifacts(t, r, id, "video")[0]
	cli := testredis.Start(t)
	for _, app := range []*gin999{r.app, r.other} {
		app.srv.relay.ConfigureRates(admission.RatePolicy{ProviderRPM: map[string]int{"vidu": 1}}, cli)
	}
	beginRateMinute(t)
	a, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
	b, _ := mediaReq(r.other, "GET", path, r.key, "", nil)
	if a.Code != 200 || b.Code != 429 || downloads.Load() != 1 {
		t.Fatalf("download %d / %d, calls=%d", a.Code, b.Code, downloads.Load())
	}
}
