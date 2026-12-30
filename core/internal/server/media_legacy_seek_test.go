package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
)

func TestM06LegacyVideoSeek(t *testing.T) {
	app, db := setupRelayServer(t)
	const body = "0123456789"
	const etag = `"clip"`
	var submits, downloads atomic.Int32
	var behavior atomic.Value
	behavior.Store("")
	type access struct{ method, interval, validator, auth, extra string }
	var last atomic.Value
	serve := func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		last.Store(access{r.Method, r.Header.Get("Range"), r.Header.Get("If-Range"), r.Header.Get("Authorization"), r.Header.Get("Cookie") + r.Header.Get("Referer") + r.Header.Get("X-Test")})
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("ETag", etag)
		w.Header().Set("Set-Cookie", "upstream=private")
		switch behavior.Load().(string) {
		case "get-only":
			if r.Method == http.MethodHead {
				w.WriteHeader(405)
				return
			}
			http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader(body))
		case "denied":
			w.WriteHeader(403)
		case "chunked":
			w.Header().Set("Content-Range", "bytes 2-4/10")
			w.WriteHeader(206)
			w.(http.Flusher).Flush()
			fmt.Fprint(w, "234-EXTRA")
		case "wrong", "changed":
			w.Header().Set("Content-Range", "bytes 3-5/10")
			if behavior.Load() == "changed" {
				w.Header().Set("ETag", `"new"`)
				w.Header().Set("Content-Range", "bytes 2-4/10")
			}
			w.WriteHeader(206)
			fmt.Fprint(w, "345")
		default:
			http.ServeContent(w, r, "clip.mp4", time.Unix(1700000000, 0), strings.NewReader(body))
		}
	}
	cdn := httptest.NewServer(http.HandlerFunc(serve))
	defer cdn.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/videos"):
			submits.Add(1)
			fmt.Fprint(w, `{"id":"clip","status":"queued","seconds":"4","size":"720x1280"}`)
		case strings.HasSuffix(r.URL.Path, "/videos/clip/content"):
			if behavior.Load() == "redirect" {
				http.Redirect(w, r, cdn.URL+"/signed", 307)
				return
			}
			serve(w, r)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/videos/clip"):
			fmt.Fprint(w, `{"id":"clip","status":"completed","seconds":"4","size":"720x1280"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	svc := setupBatch2Env(t, app, db, "sora", up.URL, "sora-test-account", "sora-2")
	mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value='true'`)
	key, org := seedUserWithCredit(t, app, "seek@example.com", "50")
	other, _ := seedUserWithCredit(t, app, "other-seek@example.com", "50")
	w, job := mediaReq(app, "POST", "/v1/video/generations", key, `{"model":"sora-2","content":[{"type":"text","text":"a fox"}],"seconds":"4","size":"720x1280"}`, nil)
	if w.Code != 202 {
		t.Fatalf("submit: %d", w.Code)
	}
	id := job["id"].(string)
	svc.PollOnce(t.Context())
	path := "/v1/videos/" + id + "/content"
	alias := "/v1/video/generations/" + id + "/content"
	const account = "Bearer sora-test-account"
	for _, tc := range []struct {
		name, path, method, token, interval, validator, mode string
		code                                                 int
		content, auth                                        string
	}{
		{"ordinary", alias, "GET", key, "", "", "", 200, body, account},
		{"head", path, "HEAD", key, "", "", "", 200, "", account},
		{"head-fallback", path, "HEAD", key, "", "", "get-only", 200, "", account},
		{"head-denied", path, "HEAD", key, "", "", "denied", 502, "", account},
		{"chunked", path, "GET", key, "bytes=2-4", etag, "chunked", 206, "234", account},
		{"seek", alias, "GET", key, "bytes=2-4", etag, "", 206, "234", account},
		{"open", path, "GET", key, "bytes=8-", "", "", 206, "89", account},
		{"suffix", path, "GET", key, "bytes=-1", "", "", 206, "9", account},
		{"expired", path, "GET", key, "bytes=2-4", `"old"`, "", 200, body, account},
		{"not-modified", path, "GET", key, "", "", "", 304, "", account},
		{"precondition", path, "GET", key, "", "", "", 412, "", account},
		{"outside", path, "GET", key, "bytes=20-", "", "", 416, "", account},
		{"invalid", path, "GET", key, "bytes=3-1", "", "", 416, "", "-"},
		{"multi", path, "GET", key, "bytes=1-2,4-6", "", "", 416, "", "-"},
		{"foreign", path, "GET", other, "bytes=3-6", "", "", 404, "", "-"},
		{"anonymous", path, "HEAD", "", "", "", "", 401, "", "-"},
		{"wrong", path, "GET", key, "bytes=2-4", etag, "wrong", 502, "", account},
		{"changed", path, "GET", key, "bytes=2-4", etag, "changed", 502, "", account},
		{"redirect", path, "GET", key, "bytes=2-4", etag, "redirect", 206, "234", ""},
		{"direct", alias, "GET", key, "bytes=2-4", etag, "", 206, "234", ""},
		{"direct-head", alias, "HEAD", key, "", "", "", 200, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if strings.HasPrefix(tc.name, "direct") {
				mediaSQL(t, db, "UPDATE tasks SET result_ref='', result_url=? WHERE task_id=?", cdn.URL+"/signed", id)
			}
			behavior.Store(tc.mode)
			before := downloads.Load()
			h := map[string]string{"X-Test": "ignore", "Cookie": "user=private"}
			if tc.interval != "" {
				h["Range"] = tc.interval
			}
			if tc.validator != "" {
				h["If-Range"] = tc.validator
			}
			switch tc.name {
			case "not-modified":
				h["If-None-Match"] = etag
			case "precondition":
				h["If-Match"] = `"old"`
			}
			got, _ := mediaReq(app, tc.method, tc.path, tc.token, "", h)
			if got.Code != tc.code || got.Header().Get("Set-Cookie") != "" || strings.Contains(got.Body.String(), "345") && tc.code == 502 {
				t.Fatalf("HTTP %d, length=%d", got.Code, got.Body.Len())
			}
			if tc.code < 400 && got.Body.String() != tc.content || tc.code == 416 && got.Body.Len() != 0 {
				t.Errorf("unexpected body size %d", got.Body.Len())
			}
			if tc.code == 206 && (got.Header().Get("Content-Range") == "" || got.Header().Get("ETag") != etag || got.Header().Get("Content-Type") != "video/mp4") {
				t.Error("missing range metadata")
			}
			if tc.method == "HEAD" && tc.code == 200 && got.Header().Get("Content-Length") != "10" {
				t.Error("missing content length")
			}
			method, attempts := tc.method, int32(1)
			if tc.mode == "get-only" {
				method, attempts = "GET", 2
			}
			if tc.auth == "-" {
				if downloads.Load() != before {
					t.Error("unexpected origin download")
				}
			} else if downloads.Load() != before+attempts || last.Load() != (access{method, tc.interval, tc.validator, tc.auth, ""}) {
				t.Error("origin method, range, validator or credential mismatch")
			}
		})
	}
	var acc ledger.Account
	if err := db.Where("org_id = ? AND type = ?", uint64(org), ledger.AccountUserCredit).First(&acc).Error; err != nil || acc.PostedBalance.String() != "46" || submits.Load() != 1 {
		t.Fatal("download affected submission or accounting")
	}
}
