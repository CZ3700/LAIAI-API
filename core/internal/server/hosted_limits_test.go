package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
)

const waitForMedia = `{"model":"seedance-test","input":"sunset","stream":true}`

func openMediaStream(t *testing.T, s *httptest.Server, ctx context.Context, key, idem string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, "POST", s.URL+"/v1/responses", strings.NewReader(waitForMedia))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Idempotency-Key", idem)
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestE05HostedCapacity(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 50)
	policy := admission.Policy{Total: 2, ReserveInteractive: 1, Media: 1, Long: 1}
	r.app.srv.relay.ConfigureCapacity(policy, nil)
	r.app.srv.relay.Entrance = admission.NewEntrance(2, policy)
	enableHostMedia(t, r.app, hostMediaMap)
	srv := httptest.NewServer(r.app.engine)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	one := openMediaStream(t, srv, ctx, r.key, "one")
	defer one.Body.Close()
	two := openMediaStream(t, srv, ctx, r.key, "two")
	defer two.Body.Close()
	w, _ := mediaReq(r.app, "POST", "/v1/responses", r.key, `{"model":"unlisted-text","input":"short"}`, nil)
	if one.StatusCode != 200 || two.StatusCode != 429 || two.Header.Get("Retry-After") == "" || ark.submits.Load() != 1 || w.Code == 429 {
		t.Fatalf("first=%d second=%d posts=%d interactive=%d", one.StatusCode, two.StatusCode, ark.submits.Load(), w.Code)
	}
}

func TestE05HostedWindow(t *testing.T) {
	var n atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
		fmt.Fprint(w, `{"id":"cgt-1"}`)
	}))
	defer upstream.Close()
	r := newMediaRig(t, upstream.URL, 50)
	r.app.srv.relay.ConfigureTimeouts(time.Second, 500*time.Millisecond, 250*time.Millisecond)
	enableHostMedia(t, r.app, hostMediaMap)
	srv := httptest.NewServer(r.app.engine)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	response := openMediaStream(t, srv, ctx, r.key, "receipt")
	defer response.Body.Close()
	id := response.Header.Get("X-LAIAI-Response-Id")
	if response.StatusCode != 504 || !strings.HasPrefix(id, "resp_media_") || response.Header.Get("Retry-After") == "" || n.Load() != 1 {
		t.Fatalf("first receipt = %d id=%s count=%d", response.StatusCode, id, n.Load())
	}
	var state struct {
		Phase, Confirmation string
		Held                bool
	}
	if err := r.peer.Raw(`SELECT phase,confirmation,h.status=0 held FROM task_runs r JOIN tasks t USING(task_id) JOIN task_steps s USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id WHERE t.task_id=?`, "tsk_"+strings.TrimPrefix(id, "resp_media_")).Scan(&state).Error; err != nil || state.Phase != "confirming" || state.Confirmation != "unknown" || !state.Held {
		t.Fatalf("lost intent %+v %v", state, err)
	}
	w, got := mediaReq(r.other, "GET", "/v1/responses/"+id, r.key, "", nil)
	if w.Code != 200 || w.Header().Get("Retry-After") == "" || got["id"] != id || n.Load() != 1 {
		t.Fatalf("retrieved %d %s", w.Code, w.Body.String())
	}
}

func TestE05HostedWaitDeadline(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 50)
	r.app.srv.relay.ConfigureTimeouts(1500*time.Millisecond, time.Second, 300*time.Millisecond)
	enableHostMedia(t, r.app, hostMediaMap)
	srv := httptest.NewServer(r.app.engine)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	response := openMediaStream(t, srv, ctx, r.key, "long")
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil || !bytes.Contains(data, []byte("event: response.incomplete")) || bytes.Contains(data, []byte("event: response.completed")) || !bytes.Contains(data, []byte(": pending")) {
		t.Fatalf("deadline = %v %.500s", err, data)
	}
	tid := deliverHostedTask(t, r, ark, false)
	if !strings.HasSuffix(response.Header.Get("X-LAIAI-Response-Id"), strings.TrimPrefix(tid, "tsk_")) || ark.submits.Load() != 1 {
		t.Fatal("lost or duplicated task")
	}
}

func TestE05HostedTerminalReceipts(t *testing.T) {
	for _, code := range []int{202, 204, 400} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var count atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "DELETE" {
					w.WriteHeader(code)
					return
				}
				count.Add(1)
				if code == 400 {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":{"code":"invalid_input","message":"private test marker"}}`)
					return
				}
				fmt.Fprint(w, `{"id":"cgt-1"}`)
			}))
			defer origin.Close()
			r := newMediaRig(t, origin.URL, 40)
			enableHostMedia(t, r.app, hostMediaMap)
			enableHostMedia(t, r.other, hostMediaMap)
			if code == 400 {
				prev := ""
				for _, app := range []*gin999{r.app, r.other} {
					w, obj := mediaReq(app, "POST", "/v1/responses", r.key, waitForMedia, map[string]string{"Idempotency-Key": "failed"})
					e, _ := obj["error"].(map[string]any)
					if w.Code != 400 || e["type"] != "invalid_request_error" || strings.Contains(w.Body.String(), "private test marker") || prev != "" && w.Body.String() != prev {
						t.Errorf("rejected %d %s", w.Code, w.Body.String())
					}
					prev = w.Body.String()
				}
				if totals := hostLedger(t, r); totals.Releases != 1 || totals.Captures != 0 || count.Load() != 1 {
					t.Fatalf("reject dispatched or billed twice %+v", totals)
				}
				var rows []struct {
					Modality   string
					StatusCode int
				}
				// A second ingress record can still be in a background
				// shard after the task log has committed.
				r.app.srv.taskService.Rec.Close()
				r.other.srv.taskService.Rec.Close()
				if err := r.peer.Raw("SELECT modality,status_code FROM logs WHERE model='seedance-test'").Scan(&rows).Error; err != nil {
					t.Fatal(err)
				}
				if len(rows) != 1 || rows[0].Modality != "video" || rows[0].StatusCode != 400 {
					t.Errorf("rejection logging %+v", rows)
				}
				return
			}
			w, got := mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","prompt":"abc"}`, nil)
			tid, _ := got["id"].(string)
			if w.Code != 200 || tid == "" {
				t.Fatal(w.Body.String())
			}
			w, got = mediaReq(r.other, "DELETE", mediaPath+"/"+tid, r.key, "", nil)
			if w.Code != 200 || got["id"] != tid || got["object"] != "video" || got["task_id"] != nil || got["phase"] != nil || got["safety_identifier"] != nil {
				t.Errorf("wrong object %d %s", w.Code, w.Body.String())
			}
			if code == 204 && got["status"] != "cancelled" || code == 202 && (got["status"] == "cancelled" || w.Header().Get("Retry-After") == "") {
				t.Errorf("unconfirmed cancellation %s", w.Body.String())
			}
		})
	}
}

func TestE05HostedVideoFile(t *testing.T) {
	var posts atomic.Int32
	file := []byte{0xff, 0, '\n', '\r', 9, 0x81}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		input, header, err := r.FormFile("input_reference")
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		defer input.Close()
		data, err := io.ReadAll(input)
		if err != nil || !bytes.Equal(data, file) || header.Filename != "frame.bin" || r.FormValue("seconds") != "4" || r.FormValue("duration") != "" || r.FormValue("size") != "1280x720" || r.FormValue("prompt") != "blank frame" {
			t.Error("multipart file or fields changed")
		}
		fmt.Fprint(w, `{"id":"remote-1","status":"queued"}`)
	}))
	defer origin.Close()
	r := newMediaRig(t, origin.URL, 50)
	setupMediaProvider(t, r, "sora")
	enableHostMedia(t, r.app, strings.ReplaceAll(hostMediaMap, "doubao", "sora"))
	var ch uint64
	if err := r.peer.Raw("SELECT id FROM channels WHERE name='ark'").Scan(&ch).Error; err != nil || ch == 0 {
		t.Fatal(err)
	}
	r.policy["capabilities"] = []map[string]any{{"provider": "sora", "channel_id": ch, "channel_config_id": 0, "model": "seedance-test", "adapter_version": "sora-v1", "action": "generate", "input": "multipart", "output": "multipart", "reference": "file"}}
	r.configure(t)
	body, kind := mediaMultipart(t, file, false)
	headers := map[string]string{"Content-Type": kind, "Idempotency-Key": "binary"}
	invalid := strings.Replace(body, `name="input_reference"`, `name="mask"`, 1)
	if w, _ := mediaReq(r.app, "POST", mediaPath, r.key, invalid, headers); w.Code != 422 || posts.Load() != 0 {
		t.Errorf("unsupported single file = %d", w.Code)
	}
	for _, v := range []string{body, strings.Replace(body, `name="seconds"`, `name="duration"`, 1)} {
		if w, obj := mediaReq(r.app, "POST", mediaPath, r.key, v, headers); w.Code != 200 || obj["object"] != "video" || posts.Load() != 1 {
			t.Errorf("file submit %d %s sends=%d", w.Code, w.Body.String(), posts.Load())
		}
	}
}
