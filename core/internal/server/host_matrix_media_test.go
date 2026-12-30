package server

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// The image is a one-pixel test fixture. The audio has silent test frames.
func hostImageEdit(t *testing.T) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if err := w.WriteField("model", "img-test"); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteField("prompt", "fixture"); err != nil {
		t.Fatal(err)
	}
	f, err := w.CreateFormFile("image", "sample.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(fixtureImageBytes(t)); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), w.FormDataContentType()
}

type hostMediaRequest struct {
	path, model, contentType, field string
	raw, file                       []byte
	fail                            bool
}

const hostImageResult = `{"created":1700000000,"data":[{"b64_json":"` + fixtureImageBase64 + `"}]}`
const hostTranscript = `{"text":"verified"}`

func (tc hostMediaRequest) matches(raw []byte) bool {
	switch {
	case tc.path == "/v1/audio/speech":
		return bytes.Equal(raw, fixtureMP3())
	case strings.HasPrefix(tc.path, "/v1/images/"):
		return hostJSONEqual(raw, hostImageResult)
	default:
		return hostJSONEqual(raw, hostTranscript)
	}
}

func TestE05HostMedia(t *testing.T) {
	hostProofOptIn(t)
	var pending atomic.Pointer[hostMediaRequest]
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		tc := pending.Swap(nil)
		if tc == nil || q.Method != "POST" || q.URL.RequestURI() != tc.path || q.Header.Get("Authorization") != "Bearer sk-upstream-secret" || q.Header.Get("Cookie") != "" {
			t.Errorf("unexpected transmission %s %s", q.Method, q.URL.Path)
			w.WriteHeader(400)
			return
		}
		if tc.field != "" {
			f, file, err := q.FormFile(tc.field)
			if err != nil {
				t.Error("lost media file")
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			blob, err := io.ReadAll(f)
			fields := map[string][]string{"model": {tc.model}}
			name := "audio.mp3"
			if tc.field == "image" {
				name = "sample.png"
				fields["prompt"] = []string{"fixture"}
			}
			if err != nil || !bytes.Equal(blob, tc.file) || file.Filename != name || !reflect.DeepEqual(q.MultipartForm.Value, fields) ||
				len(q.MultipartForm.File) != 1 || len(q.MultipartForm.File[tc.field]) != 1 {
				t.Error("changed multipart payload")
			}
		} else {
			body, err := io.ReadAll(q.Body)
			if err != nil || !hostJSONEqual(body, string(tc.raw)) {
				t.Error("changed JSON payload")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if tc.fail {
			fmt.Fprint(w, `{"error":{"message":"private-error"}}`)
			return
		}
		switch {
		case tc.path == "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(fixtureMP3())
		case strings.HasPrefix(tc.path, "/v1/images/"):
			fmt.Fprint(w, hostImageResult)
		default:
			fmt.Fprint(w, hostTranscript)
		}
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	setupImagesChannel(t, r.app, up.URL+"/v1")
	mediaSQL(t, r.db, `UPDATE channels SET models='img-test,whisper-1,tts-1' WHERE name='img-mock'`)
	mediaSQL(t, r.db, `INSERT INTO model_prices(model,input_usd_per_1m,output_usd_per_1m,tts_usd_per_1k_chars,transcription_usd_per_call)
        VALUES('tts-1',0,0,0.015,0),('whisper-1',0,0,0,0.006)`)
	edit, editType := hostImageEdit(t)
	speech, speechType := buildMultipart(t, "whisper-1")
	paths := []hostMediaRequest{
		{"/v1/images/generations", "img-test", "application/json", "", []byte(`{"model":"img-test","prompt":"fixture"}`), nil, false},
		{"/v1/images/edits", "img-test", editType, "image", edit, fixtureImageBytes(t), false},
		{"/v1/audio/speech", "tts-1", "application/json", "", []byte(`{"model":"tts-1","input":"fixture"}`), nil, false},
		{"/v1/audio/transcriptions", "whisper-1", speechType, "file", speech, fixtureMP3(), false},
		{"/v1/audio/translations", "whisper-1", speechType, "file", speech, fixtureMP3(), false},
	}
	for _, available := range []bool{true, false} {
		scenarios := []string{"success", "unauthorized", "upstream_failure"}
		if !available {
			scenarios = []string{"unsupported"}
			mediaSQL(t, r.db, "UPDATE channels SET status=0")
		}
		app := mediaServer(t, r.peer, "gateway")
		exerciseVendorIngress(t, app, func(t *testing.T, target string) {
			transport := hostPlane(t)
			for _, tc := range paths {
				for _, scenario := range scenarios {
					t.Run(tc.path+"/"+scenario, func(t *testing.T) {
						before, state := calls.Load(), hostLedger(t, r)
						key := r.key
						expectedCode, posts, charges, releases := 200, 1, 1, 0
						result := "decoded"
						switch scenario {
						case "unauthorized":
							key = ""
							expectedCode, posts, charges, result = 401, 0, 0, "no_dispatch"
						case "unsupported":
							expectedCode, posts, charges, result = 503, 0, 0, "no_dispatch"
						case "upstream_failure":
							expectedCode, charges, releases, result = 502, 0, 1, "invalid_upstream"
						}
						if posts != 0 {
							wire := tc
							wire.fail = scenario == "upstream_failure"
							pending.Store(&wire)
						}
						code, raw := hostSend(t, target, "POST", tc.path, key, tc.contentType, tc.raw)
						after := hostLedger(t, r)
						row := hostProof{transport, "POST", tc.path, "media", scenario, code, result, int(calls.Load() - before), after.Captures - state.Captures, after.Releases - state.Releases}
						if pending.Swap(nil) != nil || code != expectedCode || row.Calls != posts || row.Captures != charges || row.Releases != releases {
							t.Fatalf("transport/settlement %+v", row)
						}
						if code == 200 && !tc.matches(raw) || code != 200 && !hostError(raw) {
							t.Fatalf("invalid media response for %s", tc.path)
						}
						row.emit(t)
					})
				}
			}
		})
	}
}
