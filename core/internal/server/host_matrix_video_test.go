package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const hostVideoBytes = "synthetic-video"

type hostVideoPeer struct {
	calls, submits, polls, reads atomic.Int32
	reject, failJob, expired     atomic.Bool
}

// Keep the API key on the job host. The artifact endpoint accepts only its
// opaque signed path, never credentials from the gateway or from the client.
func (p *hostVideoPeer) serve(t *testing.T, w http.ResponseWriter, q *http.Request) {
	t.Helper()
	p.calls.Add(1)
	if q.Header.Get("Cookie") != "" {
		t.Error("forwarded cookie")
	}
	if q.URL.Path == "/bytes" {
		p.reads.Add(1)
		if q.Header.Get("Authorization") != "" || q.URL.RawQuery != "sig=private" {
			t.Error("wrong content identity")
		}
		if p.expired.Load() {
			http.Error(w, "upstream-private", 503)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", strconv.Itoa(len(hostVideoBytes)))
		if q.Method != "HEAD" {
			io.WriteString(w, hostVideoBytes)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if q.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
		t.Error("wrong video dispatch identity")
	}
	if q.Method == "POST" {
		n := p.submits.Add(1)
		var m wireMap
		if q.URL.Path != mediaArkPath || json.NewDecoder(q.Body).Decode(&m) != nil || m["model"] != "seedance-test" || m["content"] == nil {
			t.Errorf("wrong task envelope %s", q.URL.Path)
		}
		if p.reject.Load() {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"code":"invalid_input","message":"upstream-private"}}`)
			return
		}
		fmt.Fprintf(w, `{"id":"private-job-%d"}`, n)
		return
	}
	p.polls.Add(1)
	id := strings.TrimPrefix(q.URL.Path, mediaArkPath+"/")
	if q.Method != "GET" || id != fmt.Sprintf("private-job-%d", p.submits.Load()) {
		t.Errorf("wrong poll %s", q.URL.Path)
	}
	if p.failJob.Load() {
		fmt.Fprintf(w, `{"id":%q,"status":"failed","error":{"message":"upstream-private"}}`, id)
		return
	}
	fmt.Fprintf(w, `{"id":%q,"status":"succeeded","content":{"video_url":"http://%s/bytes?sig=private"},"usage":{"completion_tokens":100000,"total_tokens":100000}}`, id, q.Host)
}

func hostVideoDecode(t *testing.T, raw []byte) wireMap {
	t.Helper()
	var m wireMap
	if json.Unmarshal(raw, &m) != nil || bytes.Contains(raw, []byte("private")) {
		t.Fatal("invalid local task envelope")
	}
	return m
}

func hostVideoFetch(t *testing.T, target, path, key, method string) (int, []byte) {
	t.Helper()
	q, err := http.NewRequestWithContext(t.Context(), method, target+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		q.Header.Set("Authorization", "Bearer "+key)
	}
	q.Header.Set("Cookie", "value=client")
	res, err := (&http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil || !strings.HasPrefix(res.Header.Get("X-Request-ID"), "log_") || res.Header.Get("Location") != "" || bytes.Contains(raw, []byte("private")) || (method == "HEAD" && len(raw) != 0) {
		t.Fatal("invalid content response")
	}
	if res.StatusCode == 200 && (res.Header.Get("Content-Type") != "video/mp4" || res.ContentLength != int64(len(hostVideoBytes)) || (method == "GET" && string(raw) != hostVideoBytes)) {
		t.Fatalf("incorrect %s payload len=%d declared=%d type=%s", method, len(raw), res.ContentLength, res.Header.Get("Content-Type"))
	}
	return res.StatusCode, raw
}

func TestE05HostVideo(t *testing.T) {
	hostProofOptIn(t)
	p := &hostVideoPeer{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { p.serve(t, w, q) }))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL+"/api/v3", 300)
	setupMediaProvider(t, r, "volcengine")
	app := mediaServer(t, r.peer, "gateway")
	exerciseVendorIngress(t, app, func(t *testing.T, target string) {
		plane := hostPlane(t)
		submit := func(t *testing.T, scenario string) string {
			t.Helper()
			failed := scenario == "prepare_failed_job"
			p.reject.Store(scenario == "upstream_failure")
			p.failJob.Store(failed)
			key, body := r.key, mediaBody
			if scenario == "unauthorized" {
				key = ""
			}
			if scenario == "unsupported" {
				body = strings.Replace(body, "seedance-test", "unlisted-video", 1)
			}
			state, before, polls := hostLedger(t, r), p.calls.Load(), p.polls.Load()
			code, raw := hostSend(t, target, "POST", mediaPath, key, "application/json", []byte(body))
			m := hostVideoDecode(t, raw)
			id, _ := m["id"].(string)
			wantCode, calls, charged, returned, result := 401, 0, 0, 0, "no_dispatch"
			switch scenario {
			case "success", "prepare_failed_job":
				if code != 202 || id == "" || m["status"] != "queued" {
					t.Fatalf("wrong accept status=%d task=%v", code, m["status"])
				}
				r.other.srv.taskService.PollOnce(t.Context())
				if run := readRun(t, r.peer, id); run.Phase != "terminal" {
					t.Fatalf("poll state %+v reads=%d", run, p.reads.Load())
				}
				if p.polls.Load()-polls != 1 {
					t.Fatal("expected one poll")
				}
				wantCode, calls, charged, result = 202, 2, 1, "accepted_polled"
				if failed {
					charged, returned = 0, 1
				}
			case "unsupported":
				wantCode = 400
			case "upstream_failure":
				wantCode, calls, returned, result = 400, 1, 1, "rejected"
			}
			after := hostLedger(t, r)
			row := hostProof{plane, "POST", mediaPath, "create", scenario, code, result, int(p.calls.Load() - before), after.Captures - state.Captures, after.Releases - state.Releases}
			if code != wantCode || row.Calls != calls || row.Captures != charged || row.Releases != returned || (code != 202 && m["error"] == nil) {
				t.Fatalf("wrong video submit %+v", row)
			}
			if !failed {
				row.emit(t)
			}
			return id
		}
		id := submit(t, "success")
		failed := submit(t, "prepare_failed_job")
		for _, scenario := range []string{"success", "unauthorized", "unsupported", "upstream_failure"} {
			t.Run(scenario, func(t *testing.T) {
				if scenario != "success" {
					submit(t, scenario)
				}
				key, lookup := r.key, id
				if scenario == "unauthorized" {
					key = ""
				}
				if scenario == "unsupported" {
					lookup = "private-job-1"
				}
				for _, op := range []struct{ method, action string }{{"GET", "lookup"}, {"GET", "content"}, {"HEAD", "content"}} {
					t.Run(op.method+"-"+op.action, func(t *testing.T) {
						state, before, reads := hostLedger(t, r), p.calls.Load(), p.reads.Load()
						ref, path := mediaPath+"/:task_id", mediaPath+"/"+lookup
						content := op.action == "content"
						if content {
							ref += "/content"
							path += "/content"
						} else if scenario == "upstream_failure" {
							path = mediaPath + "/" + failed
						}
						p.expired.Store(scenario == "upstream_failure")
						code, raw := hostVideoFetchOrStatus(t, target, path, key, op.method, content)
						wantCode, calls, result := 401, 0, "no_dispatch"
						switch scenario {
						case "success", "upstream_failure":
							wantCode = 200
							if content {
								calls, result = 1, "media"
								if scenario == "upstream_failure" {
									wantCode, result = 502, "media_error"
								}
							} else {
								m := hostVideoDecode(t, raw)
								taskID, status := id, "succeeded"
								result = "task"
								if scenario == "upstream_failure" {
									taskID, status, result = failed, "failed", "failed_task"
									if m["fail_reason"] != "upstream reported failure" {
										t.Error("missing public failure category")
									}
								}
								if m["id"] != taskID || m["status"] != status {
									t.Fatalf("wrong terminal code=%d state=%v", code, m["status"])
								}
							}
						case "unsupported":
							wantCode = 404
						}
						after := hostLedger(t, r)
						row := hostProof{plane, op.method, ref, op.action, scenario, code, result, int(p.calls.Load() - before), after.Captures - state.Captures, after.Releases - state.Releases}
						if wantCode != code || row.Calls != calls || int(p.reads.Load()-reads) != calls || row.Captures != 0 || row.Releases != 0 {
							t.Fatalf("wrong video fetch %+v", row)
						}
						row.emit(t)
					})
				}
			})
		}
	})
}

func hostVideoFetchOrStatus(t *testing.T, target, path, key, method string, content bool) (int, []byte) {
	t.Helper()
	if content {
		return hostVideoFetch(t, target, path, key, method)
	}
	return hostSend(t, target, method, path, key, "application/json", nil)
}
