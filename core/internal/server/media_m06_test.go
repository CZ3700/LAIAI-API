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
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/task"
)

func setupMediaProvider(t *testing.T, r *mediaRig, provider string) {
	t.Helper()
	mediaSQL(t, r.db, "UPDATE channels SET provider=? WHERE name='ark'", provider)
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	r.app = mediaServer(t, r.db, "all")
}
func mediaArtifacts(t *testing.T, r *mediaRig, id string, expected ...string) []string {
	t.Helper()
	w, obj := mediaReq(r.app, "GET", "/v1/tasks/"+id+"/artifacts", r.key, "", nil)
	list, ok := obj["artifacts"].([]any)
	if !ok || w.Code != 200 || len(list) != len(expected) || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "http:") {
		t.Fatalf("artifact list %d %s want %v", w.Code, w.Body.String(), expected)
	}
	paths := make([]string, len(list))
	for i, row := range list {
		a := row.(map[string]any)
		want := fmt.Sprintf("/v1/tasks/%s/artifacts/%d/content", id, i+1)
		if a["ordinal"] != float64(i+1) || a["kind"] != expected[i] || a["url"] != want || a["state"] == nil {
			t.Fatalf("artifact %d: %+v", i, a)
		}
		paths[i] = want
	}
	return paths
}
func TestM06Artifacts(t *testing.T) {
	t.Run("vidu ordered range and ownership", func(t *testing.T) {
		content := bytes.Repeat([]byte("abcdefgh"), 128)
		var posters, reads, downloads atomic.Int64
		var expired atomic.Bool
		var upstream *httptest.Server
		upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch {
			case req.Method == "POST":
				posters.Add(1)
				io.WriteString(w, `{"task_id":"vidu-1","state":"created"}`)
			case strings.Contains(req.URL.Path, "creations"):
				n := reads.Add(1)
				fmt.Fprintf(w, `{"state":"success","creations":[{"url":"%s/a?sig=private%d","cover_url":"%s/cover"},{"url":"%s/b","last_frame_url":"%s/frame"}]}`, upstream.URL, n, upstream.URL, upstream.URL, upstream.URL)
			default:
				downloads.Add(1)
				if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("X-Api-Key") != "" {
					t.Error("customer credentials reached CDN")
				}
				if req.URL.Path == "/frame" {
					w.Header().Set("ETag", `"new"`)
					w.Header().Set("Content-Range", "bytes 0-99/1024")
					w.WriteHeader(206)
					_, _ = w.Write(content[:100])
					return
				}
				if req.URL.Path == "/b" {
					w.WriteHeader(200)
					_, _ = w.Write(content)
					return
				}
				if req.URL.Path == "/cover" {
					w.Header().Set("Content-Length", "1024")
					w.WriteHeader(200)
					_, _ = w.Write(content[:33])
					return
				}
				if expired.Load() && req.URL.Query().Get("sig") == "private1" {
					w.WriteHeader(403)
					return
				}
				w.Header().Set("ETag", `"demo"`)
				http.ServeContent(w, req, "video.mp4", time.Unix(100, 0), bytes.NewReader(content))
			}
		}))
		t.Cleanup(upstream.Close)
		r := newMediaRig(t, upstream.URL, 10)
		setupMediaProvider(t, r, "vidu")
		id := submitVideoTask(t, r.app, r.key)
		r.other.srv.taskService.PollOnce(t.Context())
		paths := mediaArtifacts(t, r, id, "video", "video", "cover", "last_frame")
		w, obj := mediaReq(r.app, "GET", mediaPath+"/"+id, r.key, "", nil)
		if w.Code != 200 || obj["result_url"] != paths[0] || strings.Contains(w.Body.String(), "private1") {
			t.Errorf("primary view %d %v", w.Code, obj)
		}
		var leaked int
		if err := r.db.Raw(`SELECT count(*) FROM tasks WHERE result_url LIKE '%sig=%' OR result_ref LIKE '%private%' OR request_meta_json LIKE '%private%'`).Scan(&leaked).Error; err != nil || leaked != 0 {
			t.Fatalf("private references escaped %d %v", leaked, err)
		}
		for _, path := range []string{paths[0], mediaPath + "/" + id + "/content", "/v1/video/generations/" + id + "/content"} {
			w, _ = mediaReq(r.app, "GET", path, r.key, "", map[string]string{"Range": "bytes=100-199", "Cookie": "private", "If-Range": `"demo"`})
			if w.Code != 206 || w.Header().Get("Content-Range") != "bytes 100-199/1024" || !bytes.Equal(w.Body.Bytes(), content[100:200]) || w.Header().Get("ETag") != `"demo"` {
				t.Errorf("range %s got %d %+v body=%d", path, w.Code, w.Header(), w.Body.Len())
			}
			w, _ = mediaReq(r.app, "HEAD", path, r.key, "", nil)
			if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "1024" {
				t.Errorf("head %s got %d %+v body=%d", path, w.Code, w.Header(), w.Body.Len())
			}
		}
		w, _ = mediaReq(r.app, "GET", paths[0], r.key, "", map[string]string{"Range": "bytes=1111-1200"})
		if w.Code != 416 || w.Header().Get("Content-Range") != "bytes */1024" {
			t.Errorf("out of range %d", w.Code)
		}
		w, _ = mediaReq(r.app, "GET", paths[1], r.key, "", map[string]string{"Range": "bytes=0-11"})
		if w.Code != 200 || w.Body.Len() != 1024 || w.Header().Get("Content-Range") != "" {
			t.Errorf("ignored range faked: %d %d", w.Code, w.Body.Len())
		}
		before := downloads.Load()
		w, _ = mediaReq(r.app, "GET", paths[2], r.key, "", nil)
		if w.Body.Len() != 33 || downloads.Load() != before+1 {
			t.Errorf("partial body replayed %d", w.Body.Len())
		}
		expired.Store(true)
		w, _ = mediaReq(r.app, "GET", paths[0], r.key, "", nil)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), content) || reads.Load() != 2 || posters.Load() != 1 {
			t.Errorf("refresh=%d reads=%d creates=%d", w.Code, reads.Load(), posters.Load())
		}
		for _, headers := range []map[string]string{
			{"Range": "bytes=100-199"},
			{"Range": "bytes=0-99", "If-Range": `"old"`},
			{"Range": "bytes=-100"},
		} {
			w, _ = mediaReq(r.app, "GET", paths[3], r.key, "", headers)
			if w.Code != 502 || w.Header().Get("Content-Range") != "" {
				t.Errorf("mismatched range accepted %d", w.Code)
			}
		}
		for _, test := range []struct {
			request string
			start   int
		}{{"bytes=-25", 999}, {"bytes=998-", 998}, {"bytes=997-1200", 997}} {
			w, _ = mediaReq(r.app, "GET", paths[0], r.key, "", map[string]string{"Range": test.request})
			if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), content[test.start:]) {
				t.Errorf("valid suffix/clipped %s status %d", test.request, w.Code)
			}
		}
		r.policy["disable_artifact_api"] = true
		r.configure(t)
		for _, path := range []string{paths[1], "/v1/tasks/" + id + "/artifacts"} {
			w, _ = mediaReq(r.app, "GET", path, r.key, "", nil)
			if w.Code != 404 {
				t.Errorf("artifact rollback exposed %s", path)
			}
		}
		w, obj = mediaReq(r.app, "GET", mediaPath+"/"+id, r.key, "", nil)
		if obj["result_url"] != mediaPath+"/"+id+"/content" || obj["artifacts"] != nil {
			t.Errorf("rollback view %s", w.Body.String())
		}
		w, _ = mediaReq(r.app, "GET", mediaPath+"/"+id+"/content", r.key, "", nil)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), content) {
			t.Error("primary compatibility path lost")
		}
		delete(r.policy, "disable_artifact_api")
		r.configure(t)
		other, _ := seedUserWithCredit(t, r.app, "outsider@example.com", "10")
		before = downloads.Load()
		for _, method := range []string{"GET", "HEAD"} {
			w, _ = mediaReq(r.app, method, paths[0], other, "", nil)
			if w.Code != 404 {
				t.Errorf("cross-tenant download %d", w.Code)
			}
		}
		mediaSQL(t, r.db, "UPDATE api_keys SET status=0 WHERE key_hash=?", identity.KeyHash(r.key))
		w, _ = mediaReq(r.app, "HEAD", paths[0], r.key, "", nil)
		if w.Code != 401 || downloads.Load() != before {
			t.Errorf("revoked HEAD %d contacts=%d", w.Code, downloads.Load()-before)
		}
	})
	t.Run("hailuo file retry and refresh", func(t *testing.T) {
		var creates, links atomic.Int64
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/result") {
				if req.Header.Get("Authorization") != "" {
					t.Error("credential sent to file URL")
				}
				if req.URL.Path == "/result2" {
					w.WriteHeader(403)
					return
				}
				io.WriteString(w, "file-bytes")
				return
			}
			if req.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
				t.Error("wrong pinned credential")
			}
			switch {
			case req.Method == "POST":
				creates.Add(1)
				io.WriteString(w, `{"task_id":"file-task"}`)
			case req.URL.Query().Get("file_id") == "sample":
				n := links.Add(1)
				if n == 1 {
					w.WriteHeader(503)
					return
				}
				fmt.Fprintf(w, `{"file":{"download_url":"http://%s/result%d"}}`, req.Host, n)
			default:
				io.WriteString(w, `{"status":"Success","file_id":"sample"}`)
			}
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		setupMediaProvider(t, r, "hailuo")
		id := submitVideoTask(t, r.app, r.key)
		r.other.srv.taskService.PollOnce(t.Context())
		if got := readRun(t, r.db, id); got.Phase != "materializing" {
			t.Fatalf("missing file became successful %+v", got)
		}
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
		r.app.srv.taskService.PollOnce(t.Context())
		path := mediaArtifacts(t, r, id, "video")[0]
		w, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
		if w.Code != 200 || w.Body.String() != "file-bytes" || links.Load() != 3 || creates.Load() != 1 {
			t.Fatalf("file %d %q links=%d creates=%d", w.Code, w.Body.String(), links.Load(), creates.Load())
		}
	})
	t.Run("mj text results and explicit duplicate", func(t *testing.T) {
		var describes atomic.Int64
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch {
			case req.Method == "POST" && strings.Contains(req.URL.Path, "describe"):
				code := 1
				if describes.Add(1) > 1 {
					code = 21
				}
				fmt.Fprintf(w, `{"code":%d,"result":"description"}`, code)
			case req.Method == "POST":
				io.WriteString(w, `{"code":1,"result":"picture"}`)
			default:
				io.WriteString(w, `{"status":"SUCCESS","properties":{"finalPrompt":"synthetic description"}}`)
			}
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		setupMJEnv(t, r.app, r.db, up.URL)
		r.policy["models"] = map[string]any{"mj_describe": map[string]any{}, "mj_imagine": map[string]any{}}
		r.configure(t)
		r.app = mediaServer(t, r.db, "all")
		submit := func(action, body string) string {
			w, obj := mediaReq(r.app, "POST", "/mj/submit/"+action, r.key, body, nil)
			if w.Code != 200 || obj["code"] != float64(1) {
				t.Fatalf("mj %d %v", w.Code, obj)
			}
			return obj["result"].(string)
		}
		id := submit("describe", `{"prompt":"input"}`)
		r.other.srv.taskService.PollOnce(t.Context())
		if other := submit("describe", `{"prompt":"input"}`); other != id {
			t.Error("code 21 did not reuse original")
		}
		path := mediaArtifacts(t, r, id, "text")[0]
		w, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
		if w.Code != 200 || w.Body.String() != "synthetic description" {
			t.Fatalf("mj text: %d %q", w.Code, w.Body.String())
		}
		w, _ = mediaReq(r.app, "POST", "/mj/submit/describe", r.key, `{"prompt":"different"}`, nil)
		if w.Code != 409 || strings.Contains(w.Body.String(), id) {
			t.Fatalf("unrelated duplicate=%d %s", w.Code, w.Body.String())
		}
		picture := submit("imagine", `{"prompt":"input"}`)
		r.other.srv.taskService.PollOnce(t.Context())
		if got := readRun(t, r.db, picture); got.Phase != "materializing" {
			t.Fatalf("image without output: %+v", got)
		}
		mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '2 minutes',deadline=clock_timestamp()-interval '1 minute' WHERE task_id=?", picture)
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, picture, task.StatusFailed)
		if readRun(t, r.db, picture).ReasonCode != "delivery_failed" {
			t.Error("missing delivery reason")
		}
	})
	t.Run("veo authenticated stream and redirect", func(t *testing.T) {
		var gets, creates atomic.Int64
		cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-Goog-Api-Key") != "" || req.Header.Get("Authorization") != "" {
				t.Error("credential leaked across origin")
			}
			io.WriteString(w, "private video")
		}))
		t.Cleanup(cdn.Close)
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-Goog-Api-Key") != "sk-upstream-secret" {
				t.Error("missing provider credential")
			}
			switch {
			case req.Method == "POST":
				creates.Add(1)
				io.WriteString(w, `{"name":"models/demo/operations/one"}`)
			case req.URL.Path == "/file":
				http.Redirect(w, req, cdn.URL+"/media", 302)
			case gets.Add(1) == 1:
				io.WriteString(w, `{"done":false}`)
			default:
				fmt.Fprintf(w, `{"done":true,"response":{"uri":"http://%s/file?key=private"}}`, req.Host)
			}
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		setupMediaProvider(t, r, "veo")
		if w, _ := createMedia(r, "", strings.TrimSuffix(mediaBody, "}")+`,"sampleCount":2}`); w.Code != 400 || creates.Load() != 0 {
			t.Errorf("uncertified multi-sample accepted: %d", w.Code)
		}
		id := submitVideoTask(t, r.app, r.key)
		r.other.srv.taskService.PollOnce(t.Context())
		if readRun(t, r.db, id).Phase != "running" {
			t.Fatal("unfinished operation completed")
		}
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
		r.other.srv.taskService.PollOnce(t.Context())
		path := mediaArtifacts(t, r, id, "video")[0]
		w, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
		if w.Code != 200 || w.Body.String() != "private video" {
			t.Fatalf("video proxy=%d %q", w.Code, w.Body.String())
		}
	})
	t.Run("suno synthetic metadata only", func(t *testing.T) {
		clips := `[{"audio_url":"https://example.invalid/silent-1","image_url":"https://example.invalid/cover"},{"audio_url":"https://example.invalid/silent-2"}]`
		item := `{"task_id":"parent","status":"success","data":` + clips + `}`
		for _, body := range []string{`{"data":[{"task_id":"different","status":"failed"},` + item + `]}`, `{"data":` + item + `}`, item, `{"data":[{"status":"success"},{"status":"success"}]}`} {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if strings.Contains(req.URL.Path, "/fetch") {
					io.WriteString(w, body)
					return
				}
				io.WriteString(w, `{"code":"success","data":"parent"}`)
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 10)
			setupMediaProvider(t, r, "suno")
			id := submitVideoTask(t, r.app, r.key)
			r.other.srv.taskService.PollOnce(t.Context())
			if !strings.Contains(body, "parent") {
				if got := readRun(t, r.db, id); got.Phase == "terminal" || got.ReasonCode != "query_unrecognized" {
					t.Fatalf("ambiguous batch should be rejected: %+v", got)
				}
				continue
			}
			mediaArtifacts(t, r, id, "audio", "audio", "cover")
		}
	})
}

func TestM06RejectNonMediaDownload(t *testing.T) {
	var creates, polls, gets atomic.Int32
	type reply struct{ contentType, body string }
	var next atomic.Value
	var up *httptest.Server
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/artifact":
			gets.Add(1)
			v := next.Load().(reply)
			w.Header().Set("Content-Type", v.contentType)
			w.Header().Set("ETag", `"provider-metadata"`)
			io.WriteString(w, v.body)
		case r.Method == "POST":
			creates.Add(1)
			io.WriteString(w, `{"task_id":"artifact-1","state":"created"}`)
		default:
			polls.Add(1)
			fmt.Fprintf(w, `{"state":"success","creations":[{"url":"%s/artifact"}]}`, up.URL)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 10)
	setupMediaProvider(t, r, "vidu")
	id := submitVideoTask(t, r.app, r.key)
	r.other.srv.taskService.PollOnce(t.Context())
	path := mediaArtifacts(t, r, id, "video")[0]
	state := func() string {
		t.Helper()
		var status string
		if err := r.db.Raw("SELECT state FROM task_artifacts WHERE task_id=?", id).Scan(&status).Error; err != nil {
			t.Fatal(err)
		}
		return status
	}
	cases := []reply{
		{"application/json", `{"error":"private-expired-link"}`},
		{"text/html; charset=UTF-8", "<html>private-expired-link</html>"},
		{"application/problem+json", `{"title":"private-expired-link"}`},
		{"image/jpeg", "private-wrong-kind"},
		{"application/octet-stream", " \n<Error>private-expired-link</Error>"},
		{"video/mp4", `{"error":"private-expired-link"}`},
		{"video/mp4", ""},
	}
	for _, v := range cases {
		next.Store(v)
		w, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
		if w.Code != 502 || state() == "downloaded" || strings.Contains(w.Body.String(), "private-") || w.Header().Get("ETag") != "" {
			t.Errorf("content-type=%q status=%d state=%s", v.contentType, w.Code, state())
		}
	}
	next.Store(reply{"application/octet-stream", "synthetic-video"})
	w, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
	if w.Code != 200 || w.Body.String() != "synthetic-video" || w.Header().Get("Content-Type") != "video/mp4" || state() != "downloaded" ||
		creates.Load() != 1 || polls.Load() != 1 || gets.Load() != int32(len(cases)+1) {
		t.Errorf("retry status=%d state=%s creates=%d polls=%d gets=%d", w.Code, state(), creates.Load(), polls.Load(), gets.Load())
	}
}
