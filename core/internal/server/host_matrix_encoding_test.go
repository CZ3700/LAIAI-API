package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// These wire formats are separate probes. They do not add observations to
// the host matrix or imply that every image or video provider accepts them.
type hostEncoding struct {
	Transport  string `json:"transport"`
	Method     string `json:"method"`
	Reference  string `json:"reference"`
	Input      string `json:"input"`
	Scenario   string `json:"case"`
	HTTP       int    `json:"http"`
	Result     string `json:"result"`
	Submits    int32  `json:"submits"`
	Polls      int32  `json:"polls"`
	LookupHTTP int    `json:"lookup_http"`
	Captures   int    `json:"captured"`
	Releases   int    `json:"released"`
}

func (row hostEncoding) emit(t *testing.T, before, after hostTotals) {
	t.Helper()
	row.Transport = hostPlane(t)
	if row.Transport == "gateway" {
		row.Transport = "gin"
	}
	row.Captures = after.Captures - before.Captures
	row.Releases = after.Releases - before.Releases
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("HOST_ENCODING %s", raw)
}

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
		after := hostLedger(t, r)
		row := hostEncoding{Method: "POST", Reference: path, Input: "json", Scenario: "missing-image",
			HTTP: code, Result: "no_dispatch", Submits: calls.Load() - before}
		if code != 400 || !hostError(raw) || row.Submits != 0 || after != state {
			t.Fatalf("missing source image should fail before dispatch, HTTP %d", code)
		}
		row.emit(t, state, after)
		code, raw = hostSend(t, target, "POST", path, r.key, "application/json", []byte(body))
		after = hostLedger(t, r)
		row.Scenario, row.HTTP, row.Result, row.Submits = "success", code, "decoded", calls.Load()-before
		if code != 200 || !hostJSONEqual(raw, hostImageResult) || row.Submits != 1 || after.Captures-state.Captures != 1 || after.Releases != state.Releases {
			t.Fatalf("JSON image edit delivery or settlement failed, HTTP %d", code)
		}
		row.emit(t, state, after)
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
				row := hostEncoding{Method: "POST", Reference: mediaPath, Input: "multipart", Scenario: scenario, HTTP: code}
				if scenario == "no-capability" {
					after := hostLedger(t, r)
					row.Result, row.Submits, row.Polls = "no_dispatch", submits.Load()-posts, polls.Load()-reads
					if code != 422 || !hostError(raw) || row.Submits != 0 || row.Polls != 0 || after != state {
						t.Fatalf("ungranted multipart request should fail before dispatch, HTTP %d", code)
					}
					row.emit(t, state, after)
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
				row.Result, row.LookupHTTP = "succeeded", code
				row.Submits, row.Polls = submits.Load()-posts, polls.Load()-reads
				if code != 200 || !hostVideoMatches(doc, id, "succeeded") || row.Submits != 1 || row.Polls != 1 ||
					after.Captures-state.Captures != 1 || after.Releases != state.Releases {
					t.Fatalf("multipart video did not settle once, HTTP %d", code)
				}
				row.emit(t, state, after)
			})
		})
	}
}
