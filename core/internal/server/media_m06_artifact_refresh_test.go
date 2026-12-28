package server

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestM06ViduArtifactIdentity(t *testing.T) {
	const a = `{"id":"private-a","duration":3,"resolution":"720p","url":"http://%[1]s/a","cover_url":"http://%[1]s/a-cover","last_frame_url":"http://%[1]s/a-frame"}`
	const b = `{"id":"private-b","duration":7,"resolution":"1080p","url":"http://%[1]s/b","cover_url":"http://%[1]s/b-cover","last_frame_url":"http://%[1]s/b-frame"}`
	var current atomic.Value
	var sends, reads, delivered atomic.Int32
	current.Store(strings.ReplaceAll(a, "s/a", "s/expired/a") + "," + b)
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == "POST":
			sends.Add(1)
			fmt.Fprint(w, `{"task_id":"pair","state":"created"}`)
		case strings.Contains(req.URL.Path, "creations"):
			reads.Add(1)
			fmt.Fprintf(w, `{"task_id":"pair","state":"success","creations":[`+current.Load().(string)+`]}`, req.Host)
		case strings.HasPrefix(req.URL.Path, "/expired/"):
			w.WriteHeader(403)
		default:
			delivered.Add(1)
			fmt.Fprint(w, strings.TrimPrefix(req.URL.Path, "/"))
		}
	})
	setupMediaProvider(t, r, "vidu")
	id := submitVideoTask(t, r.app, r.key)
	r.other.srv.taskService.PollOnce(t.Context())
	paths := mediaArtifacts(t, r, id, "video", "video", "cover", "cover", "last_frame", "last_frame")
	refs := func() string {
		t.Helper()
		var snapshot string
		if err := r.peer.Raw(`SELECT string_agg(reference_enc,'' ORDER BY ordinal) FROM task_artifacts WHERE task_id=? AND visibility='customer'`, id).Scan(&snapshot).Error; err != nil || snapshot == "" {
			t.Fatalf("missing artifacts: %v", err)
		}
		return snapshot
	}
	original := refs()
	for _, bad := range []string{
		strings.Replace(a, "private-a", "private-z", 1),
		strings.Replace(a, `"id":"private-a",`, "", 1),
		strings.Replace(a, "private-a", "private-b", 1),
		strings.Replace(a, `"duration":3`, `"duration":9`, 1),
		strings.Replace(a, "720p", "1080p", 1),
		strings.Replace(a, `"id":"private-a"`, `"id":false`, 1),
	} {
		current.Store(b + "," + bad)
		for _, i := range []int{0, 2} {
			w, _ := mediaReq(r.app, "GET", paths[i], r.key, "", nil)
			if w.Code == 200 || refs() != original || delivered.Load() != 0 {
				t.Fatalf("unverified replacement of item %d delivered or persisted, HTTP %d", i+1, w.Code)
			}
		}
	}
	current.Store(b + "," + a)
	fresh := mediaServer(t, r.peer, "all")
	for i, want := range []string{"a", "b", "a-cover", "b-cover", "a-frame", "b-frame"} {
		w, _ := mediaReq(fresh, "GET", paths[i], r.key, "", nil)
		if w.Code != 200 || w.Body.String() != want {
			t.Fatalf("item %d changed: HTTP %d body=%q", i+1, w.Code, w.Body.String())
		}
	}
	// A repaired direct reference remains usable without another status read.
	before := reads.Load()
	w, _ := mediaReq(r.app, "GET", paths[0], r.key, "", nil)
	if w.Code != 200 || w.Body.String() != "a" || reads.Load() != before || sends.Load() != 1 {
		t.Fatal("refresh was not durable or caused another submission")
	}
	var valid bool
	if err := r.db.Raw(`SELECT array_agg(primary_ordinal ORDER BY ordinal)=ARRAY[0,0,1,2,1,2]::integer[]
      AND min(duration_ms) FILTER(WHERE ordinal=1)=3000 AND max(duration_ms) FILTER(WHERE ordinal=2)=7000
      FROM task_artifacts WHERE task_id=?`, id).Scan(&valid).Error; err != nil || !valid {
		t.Fatalf("metadata changed after renewal: %v", err)
	}
}

func TestM06ViduRefreshEvidence(t *testing.T) {
	for _, mode := range []string{"large-integer", "unsigned-path", "changed-path-without-id", "query-only-identity", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			var reads atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Method == "POST":
					fmt.Fprint(w, `{"task_id":"pair","state":"created"}`)
				case strings.Contains(req.URL.Path, "creations"):
					old := reads.Add(1) == 1
					id1, id2 := "", ""
					a, b := "/a?", "/b?"
					switch mode {
					case "large-integer":
						id1, id2 = `"id":9007199254740992,`, `"id":9007199254740993,`
						if old {
							a, b = "/old-a?", "/old-b?"
						}
					case "changed-path-without-id":
						if old {
							a, b = "/old-a?", "/old-b?"
						}
					case "query-only-identity":
						a, b = "/item?asset=a&", "/item?asset=b&"
					case "ambiguous":
						a, b = "/item?", "/item?"
					}
					if old {
						a += "sig=expired"
						b += "sig=old"
					} else {
						a += "sig=a"
						b += "sig=b"
					}
					x := fmt.Sprintf(`{%s"url":"http://%s%s"}`, id1, req.Host, a)
					y := fmt.Sprintf(`{%s"url":"http://%s%s"}`, id2, req.Host, b)
					if !old {
						x, y = y, x
					}
					fmt.Fprintf(w, `{"task_id":"pair","state":"success","creations":[%s,%s]}`, x, y)
				case req.URL.Query().Get("sig") == "expired":
					w.WriteHeader(403)
				default:
					fmt.Fprint(w, req.URL.Query().Get("sig"))
				}
			})
			setupMediaProvider(t, r, "vidu")
			id := submitVideoTask(t, r.app, r.key)
			r.other.srv.taskService.PollOnce(t.Context())
			paths := mediaArtifacts(t, r, id, "video", "video")
			w, _ := mediaReq(r.app, "GET", paths[0], r.key, "", nil)
			if mode == "changed-path-without-id" || mode == "ambiguous" {
				if w.Code == 200 {
					t.Fatal("refreshed an item without unique evidence")
				}
			} else if w.Code != 200 || w.Body.String() != "a" {
				t.Fatalf("item identity drift: %d %q", w.Code, w.Body.String())
			}
		})
	}
}
