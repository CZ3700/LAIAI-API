package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// These wire formats are separate probes. They do not add observations to
// the host matrix or imply that every image or video provider accepts them.
func TestE05ImageEditsJSON(t *testing.T) {
	const path = "/v1/images/edits"
	const body = `{"model":"img-test","image":["https://image.invalid/a.png","https://image.invalid/b.png"],"mask":"https://image.invalid/mask.png","prompt":"merge","response_format":"b64_json"}`
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		raw, err := io.ReadAll(req.Body)
		if err != nil || req.Method != "POST" || req.URL.RequestURI() != path || req.Header.Get("Authorization") != "Bearer sk-upstream-secret" ||
			req.Header.Get("Cookie") != "" || req.Header.Get("Content-Type") != "application/json" || !hostJSONEqual(raw, body) {
			t.Error("JSON image edit changed in transit")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, hostImageResult)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	setupImagesChannel(t, r.app, up.URL+"/v1")
	exerciseVendorIngress(t, mediaServer(t, r.peer, "gateway"), func(t *testing.T, target string) {
		before, state := calls.Load(), hostLedger(t, r)
		code, raw := hostSend(t, target, "POST", path, r.key, "application/json", []byte(`{"model":"img-test","prompt":"merge"}`))
		if code != 400 || !hostError(raw) || calls.Load() != before || hostLedger(t, r) != state {
			t.Fatalf("missing source image should fail before dispatch, HTTP %d", code)
		}
		code, raw = hostSend(t, target, "POST", path, r.key, "application/json", []byte(body))
		after := hostLedger(t, r)
		if code != 200 || !hostJSONEqual(raw, hostImageResult) || calls.Load()-before != 1 || after.Captures-state.Captures != 1 || after.Releases != state.Releases {
			t.Fatalf("JSON image edit delivery or settlement failed, HTTP %d", code)
		}
	})
}

func TestE05VideoCreateMultipart(t *testing.T) {
	file := fixtureImageBytes(t)
	body, mime := mediaMultipart(t, file, false)
	var submits, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer sk-upstream-secret" || req.Header.Get("Cookie") != "" {
			t.Error("unexpected video credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "GET" {
			polls.Add(1)
			id := fmt.Sprintf("private-job-%d", submits.Load())
			if req.URL.RequestURI() != mediaPath+"/"+id {
				t.Error("poll did not use the submitted job")
			}
			fmt.Fprintf(w, `{"id":%q,"status":"completed","seconds":"4","size":"1280x720"}`, id)
			return
		}
		n := submits.Add(1)
		reader, err := req.MultipartReader()
		if req.Method != "POST" || req.URL.RequestURI() != mediaPath || err != nil {
			t.Error("expected multipart video submission")
			w.WriteHeader(400)
			return
		}
		for _, want := range []struct{ field, name, value string }{
			{"prompt", "", "blank frame"}, {"model", "", "seedance-test"}, {"input_reference", "frame.bin", string(file)},
			{"size", "", "1280x720"}, {"seconds", "", "4"},
		} {
			part, err := reader.NextRawPart()
			if err != nil || part.FormName() != want.field || part.FileName() != want.name {
				t.Errorf("wrong multipart field %s", want.field)
				w.WriteHeader(400)
				return
			}
			data, err := io.ReadAll(part)
			if err != nil || !bytes.Equal(data, []byte(want.value)) {
				t.Errorf("corrupt multipart field %s", want.field)
			}
		}
		if _, err := reader.NextRawPart(); err != io.EOF {
			t.Error("unexpected trailing multipart data")
		}
		fmt.Fprintf(w, `{"id":"private-job-%d","status":"queued"}`, n)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL+"/v1", 300)
	setupMediaProvider(t, r, "sora")
	var channelID uint64
	if err := r.db.Raw("SELECT id FROM channels WHERE name='ark'").Scan(&channelID).Error; err != nil || channelID == 0 {
		t.Fatalf("missing test channel: %v", err)
	}
	for _, scenario := range []string{"no-capability", "granted"} {
		t.Run(scenario, func(t *testing.T) {
			if scenario == "granted" {
				r.policy["capabilities"] = []map[string]any{{
					"provider": "sora", "model": "seedance-test", "channel_id": channelID, "channel_config_id": 0,
					"adapter_version": "sora-v1", "action": "generate", "input": "multipart", "output": "multipart", "reference": "file",
				}}
				r.configure(t)
			}
			exerciseVendorIngress(t, mediaServer(t, r.peer, "gateway"), func(t *testing.T, target string) {
				state, posts, reads := hostLedger(t, r), submits.Load(), polls.Load()
				code, raw := hostSend(t, target, "POST", mediaPath, r.key, mime, []byte(body))
				doc := hostVideoDecode(t, raw)
				if scenario == "no-capability" {
					if code != 422 || !hostError(raw) || submits.Load() != posts || polls.Load() != reads || hostLedger(t, r) != state {
						t.Fatalf("ungranted multipart request should fail before dispatch, HTTP %d", code)
					}
					return
				}
				id, _ := doc["id"].(string)
				if code != 202 || !hostVideoMatches(doc, id, "queued") {
					t.Fatalf("wrong local video receipt, HTTP %d", code)
				}
				r.other.srv.taskService.PollOnce(t.Context())
				code, raw = hostSend(t, target, "GET", mediaPath+"/"+id, r.key, "", nil)
				doc = hostVideoDecode(t, raw)
				after := hostLedger(t, r)
				if code != 200 || !hostVideoMatches(doc, id, "succeeded") || submits.Load()-posts != 1 || polls.Load()-reads != 1 ||
					after.Captures-state.Captures != 1 || after.Releases != state.Releases {
					t.Fatalf("multipart video did not settle once, HTTP %d", code)
				}
			})
		})
	}
}
