package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/task"
)

type observedVideoRequest struct {
	Path       string
	Parts      []string
	FileDigest [32]byte
	FileSize   int
	Fields     map[string]string
}

func mediaMultipart(t *testing.T, file []byte, duplicate bool) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	if err := form.WriteField("prompt", "blank frame"); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("model", "seedance-test"); err != nil {
		t.Fatal(err)
	}
	p, err := form.CreateFormFile("input_reference", "frame.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write(file); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("size", "1280x720"); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("seconds", "4"); err != nil {
		t.Fatal(err)
	}
	if duplicate {
		if err := form.WriteField("Model", "seedance-test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String(), form.FormDataContentType()
}

func TestM09Actions(t *testing.T) {
	const blank = "blank source binary"
	var posts, downloads atomic.Int64
	var seen sync.Map
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
			t.Error("wrong source credential")
		}
		if req.Method == "GET" {
			if strings.HasSuffix(req.URL.Path, "/content") {
				downloads.Add(1)
				io.WriteString(w, blank)
				return
			}
			id := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
			fmt.Fprintf(w, `{"id":%q,"status":"completed","seconds":"4","size":"1280x720"}`, id)
			return
		}
		body := observedVideoRequest{Path: req.URL.Path, Fields: map[string]string{}}
		if strings.HasPrefix(req.Header.Get("Content-Type"), "multipart/form-data") {
			reader, err := req.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			for {
				p, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				raw, err := io.ReadAll(p)
				if err != nil {
					t.Error(err)
					return
				}
				body.Parts = append(body.Parts, p.FormName())
				if p.FileName() != "" {
					body.FileDigest = sha256.Sum256(raw)
					body.FileSize = len(raw)
				} else {
					body.Fields[p.FormName()] = string(raw)
				}
			}
		} else {
			var fields map[string]any
			if err := json.NewDecoder(req.Body).Decode(&fields); err != nil {
				t.Error(err)
				return
			}
			for k, v := range fields {
				body.Fields[k] = fmt.Sprint(v)
			}
		}
		n := posts.Add(1)
		seen.Store(n, body)
		fmt.Fprintf(w, `{"id":"remote-%d","status":"queued"}`, n)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 500)
	setupMediaProvider(t, r, "sora")
	var channelID uint64
	if err := r.db.Raw("SELECT id FROM channels WHERE name='ark'").Scan(&channelID).Error; err != nil || channelID == 0 {
		t.Fatal(err)
	}
	allow := func(action, input, output, ref string) map[string]any {
		return map[string]any{"provider": "sora", "model": "seedance-test", "channel_id": channelID, "channel_config_id": 0, "adapter_version": "sora-v1", "action": action, "input": input, "output": output, "reference": ref}
	}
	capabilities := []map[string]any{
		allow("generate", "multipart", "multipart", "file"),
		allow("remix", "json", "json", "parent_id"),
		allow("edit", "json", "json", "url"),
		allow("extend", "json", "multipart", "parent_file"),
	}
	r.policy["capabilities"] = capabilities
	r.configure(t)
	post := func(t *testing.T, path, key, body string, headers map[string]string, want int) string {
		t.Helper()
		before := posts.Load()
		w, obj := mediaReq(r.app, "POST", path, key, body, headers)
		if w.Code != want || want >= 400 && posts.Load() != before {
			t.Fatalf("%s returned %d want %d delta=%d %s", path, w.Code, want, posts.Load()-before, w.Body.String())
		}
		id, _ := obj["id"].(string)
		if want == 202 && id == "" {
			t.Fatal("missing platform ID")
		}
		return id
	}
	t.Run("unambiguous encodings and duplicate files", func(t *testing.T) {
		post(t, mediaPath, r.key, mediaBody+"{}", nil, 400)
		post(t, mediaArkPath, r.key, mediaBody+"{}", nil, 400)
		post(t, mediaPath, r.key, `{"model":"other","model":"seedance-test","prompt":"hi"}`, nil, 400)
		for _, duplicate := range []bool{true, false} {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			_ = writer.WriteField("model", "seedance-test")
			if duplicate {
				for range 2 {
					file, _ := writer.CreateFormFile("input_reference", "frame.bin")
					_, _ = file.Write([]byte{1, 2})
				}
			} else {
				_ = writer.WriteField("prompt", strings.Repeat("a", (256<<10)+1))
			}
			_ = writer.Close()
			status := 400
			if !duplicate {
				status = 413
			}
			post(t, mediaPath, r.key, body.String(), map[string]string{"Content-Type": writer.FormDataContentType()}, status)
		}
	})
	t.Run("file boundary order and idempotency", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		tiny := []byte{0, 255, 13, 10, 0, 4, 1}
		body, ct := mediaMultipart(t, tiny, false)
		headers := map[string]string{"Content-Type": ct, "Idempotency-Key": "multipart-one"}
		before := posts.Load()
		id := post(t, mediaPath, r.key, body, headers, 202)
		item, _ := seen.Load(posts.Load())
		got := item.(observedVideoRequest)
		if !reflect.DeepEqual(got.Parts, []string{"prompt", "model", "input_reference", "size", "seconds"}) || got.FileDigest != sha256.Sum256(tiny) || got.Fields["model"] != "seedance-test" || got.Fields["prompt"] != "blank frame" || got.Fields["size"] != "1280x720" || got.Fields["seconds"] != "4" {
			t.Fatalf("multipart mismatch %+v", got)
		}
		body, headers["Content-Type"] = mediaMultipart(t, tiny, false)
		if retry := post(t, mediaPath, r.key, body, headers, 202); retry != id || posts.Load() != before+1 {
			t.Fatal("random MIME boundary changed identity")
		}
		body, headers["Content-Type"] = mediaMultipart(t, append(tiny, 3), false)
		post(t, mediaPath, r.key, body, headers, 409)
		empty, _ := mediaMultipart(t, nil, false)
		large := bytes.Repeat([]byte{0x4f}, relay.MaxRequestBodySize-len(empty))
		body, ct = mediaMultipart(t, large, false)
		if len(body) != 10<<20 {
			t.Fatalf("bad boundary fixture %d", len(body))
		}
		post(t, mediaPath, r.key, body, map[string]string{"Content-Type": ct}, 202)
		item, _ = seen.Load(posts.Load())
		if doc := item.(observedVideoRequest); doc.FileSize != len(large) || doc.FileDigest != sha256.Sum256(large) {
			t.Fatal("boundary upload corrupted")
		}
		body, ct = mediaMultipart(t, append(large, 1), false)
		post(t, mediaPath, r.key, body, map[string]string{"Content-Type": ct}, 413)
		body, ct = mediaMultipart(t, tiny, true)
		post(t, mediaPath, r.key, body, map[string]string{"Content-Type": ct}, 400)
		body, ct = mediaMultipart(t, tiny, false)
		post(t, mediaPath, r.key, body[:len(body)-22], map[string]string{"Content-Type": ct}, 400)
		if files, err := os.ReadDir(tmp); err != nil || len(files) > 0 {
			t.Fatalf("temporary uploads left behind %v %v", files, err)
		}
	})
	t.Run("provider id remix inherits model", func(t *testing.T) {
		id := post(t, mediaPath, r.key, mediaBody, nil, 202)
		remote := fmt.Sprintf("remote-%d", posts.Load())
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusSucceeded)
		post(t, mediaPath+"/"+id+"/remix", r.key, `{"prompt":"remix without a redundant model"}`, nil, 202)
		v, _ := seen.Load(posts.Load())
		if doc := v.(observedVideoRequest); doc.Path != "/videos/"+remote+"/remix" || doc.Fields["model"] != "seedance-test" {
			t.Fatalf("inherited remix %+v", doc)
		}
	})
	t.Run("extension preserves fields", func(t *testing.T) {
		id := post(t, mediaPath, r.key, mediaBody, nil, 202)
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusSucceeded)
		body := fmt.Sprintf(`{"model":"seedance-test","parent_id":%q,"content":[{"type":"text","text":"longer"}],"seconds":3,"size":"1280x720","seed":431,"callback_url":%q}`, id, up.URL+"/customer")
		before := downloads.Load()
		post(t, mediaPath+"/extensions", r.key, strings.TrimSuffix(body, "}")+`,"motion_profile":"unknown"}`, nil, 422)
		if downloads.Load() != before {
			t.Fatal("unsupported extension downloaded the parent")
		}
		newID := post(t, mediaPath+"/extensions", r.key, body, nil, 202)
		v, _ := seen.Load(posts.Load())
		if doc := v.(observedVideoRequest); doc.FileDigest != sha256.Sum256([]byte(blank)) || doc.Fields["prompt"] != "longer" || doc.Fields["seed"] != "431" || doc.Fields["seconds"] != "3" || doc.Fields["size"] != "1280x720" || !strings.Contains(doc.Fields["callback_url"], "/vendor-callback/"+newID+"?dispatch=") {
			t.Fatalf("extension fields %v", doc.Parts)
		}
	})
	t.Run("json parent pin edit and extension", func(t *testing.T) {
		id := post(t, mediaPath, r.key, mediaBody, nil, 202)
		remote := fmt.Sprintf("remote-%d", posts.Load())
		remix := mediaPath + "/" + id + "/remix"
		post(t, remix, r.key, mediaBody, nil, 409)
		other, _ := seedUserWithCredit(t, r.app, "action-outsider@example.com", "50")
		post(t, remix, other, mediaBody, nil, 404)
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusSucceeded)
		child := post(t, remix, r.key, `{"model":"seedance-test","prompt":"remix"}`, nil, 202)
		v, _ := seen.Load(posts.Load())
		if child == id || v.(observedVideoRequest).Path != "/videos/"+remote+"/remix" {
			t.Fatalf("remix pin %+v", v)
		}
		var n int
		if err := r.db.Raw("SELECT count(*) FROM task_runs WHERE parent_id=? AND action='remix' AND task_id=?", id, child).Scan(&n).Error; err != nil || n != 1 {
			t.Fatalf("missing parent %v", err)
		}
		post(t, mediaPath+"/edits", r.key, `{"model":"seedance-test","prompt":"edit","video_url":"https://example.invalid/in.mp4"}`, nil, 202)
		v, _ = seen.Load(posts.Load())
		if doc := v.(observedVideoRequest); doc.Path != "/videos/edits" || doc.Fields["video_url"] != "https://example.invalid/in.mp4" {
			t.Fatalf("edit %+v", doc)
		}
		priorDownloads := downloads.Load()
		extend := fmt.Sprintf(`{"model":"seedance-test","parent_id":%q,"prompt":"extend"}`, id)
		post(t, mediaPath+"/extensions", other, extend, nil, 404)
		if downloads.Load() != priorDownloads {
			t.Fatal("unauthorized parent fetched")
		}
		post(t, mediaPath+"/extensions", r.key, extend, nil, 202)
		v, _ = seen.Load(posts.Load())
		if doc := v.(observedVideoRequest); doc.Path != "/videos/extensions" || doc.FileDigest != sha256.Sum256([]byte(blank)) || doc.Fields["parent_id"] != "" || downloads.Load() != priorDownloads+1 {
			t.Fatalf("extension %+v gets=%d", doc, downloads.Load())
		}
		post(t, mediaPath+"/edits", r.key, `{"model":"seedance-test","prompt":"edit","video_url":"http://user:pass@example.invalid/file"}`, nil, 400)
		r.policy["capabilities"] = []map[string]any{}
		r.configure(t)
		post(t, remix, r.key, mediaBody, nil, 422)
		post(t, mediaPath+"/edits", r.key, `{"model":"seedance-test","prompt":"edit","video_url":"https://example.invalid/in.mp4"}`, nil, 422)
		post(t, mediaPath, r.key, mediaBody, nil, 202)
		path := mediaArtifacts(t, r, id, "video")[0]
		w, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
		if w.Code != 200 || w.Body.String() != blank {
			t.Error("rollback disabled prior artifact")
		}
	})
	t.Run("Gin and Caddy dispatch", func(t *testing.T) {
		caddy, err := os.ReadFile(filepath.Join("..", "..", "..", "infra", "Caddyfile"))
		if err != nil {
			t.Fatal(err)
		}
		_, tail, ok := strings.Cut(string(caddy), "@gateway_plane {")
		if !ok {
			t.Fatal("missing gateway matcher")
		}
		matcher, _, ok := strings.Cut(tail, "}")
		if !ok || !strings.Contains(tail, "handle @gateway_plane {") || !strings.Contains(tail, "import gateway_proxy") {
			t.Fatal("missing gateway dispatch")
		}
		gateway := mediaServer(t, r.db, "gateway")
		for _, path := range []string{mediaPath + "/sample/remix", mediaPath + "/edits", mediaPath + "/extensions"} {
			hit := false
			for _, glob := range strings.Fields(matcher) {
				if strings.HasSuffix(glob, "/*") && strings.HasPrefix(path, strings.TrimSuffix(glob, "*")) {
					hit = true
					break
				}
			}
			w, _ := mediaReq(gateway, "POST", path, "", mediaBody, nil)
			if !hit || w.Code != 401 {
				t.Errorf("gateway dispatch %s caddy=%t gin=%d", path, hit, w.Code)
			}
		}
	})
}
