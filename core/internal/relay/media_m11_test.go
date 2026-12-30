package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
)

func tinyPNG(shade uint8) []byte {
	var b bytes.Buffer
	pic := image.NewGray(image.Rect(0, 0, 1, 1))
	pic.SetGray(0, 0, color.Gray{Y: shade})
	if err := png.Encode(&b, pic); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func imageEditForm(t *testing.T, mask bool) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, f := range [][2]string{{"model", "alias"}, {"prompt", "mix"}, {"size", "1024x1024"}, {"quality", "high"}, {"n", "2"}} {
		if err := w.WriteField(f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{"image[]", "image[]"}
	if mask {
		names = append(names, "mask")
	}
	for i, k := range names {
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {"image/png"}, "Content-Disposition": {fmt.Sprintf(`form-data; name="%s"; filename="%d.png"`, k, i)}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = p.Write(tinyPNG(byte(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), w.FormDataContentType()
}

func verifyImageForm(t *testing.T, req *http.Request, mask bool) {
	t.Helper()
	mr, err := req.MultipartReader()
	if err != nil {
		t.Error(err)
		return
	}
	files := []string{}
	fields := map[string]string{}
	for {
		p, e := mr.NextRawPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Error(e)
			return
		}
		data, e := io.ReadAll(p)
		if e != nil {
			t.Error(e)
			return
		}
		if p.FileName() == "" {
			fields[p.FormName()] = string(data)
			continue
		}
		ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if ct != "image/png" || !bytes.Equal(data, tinyPNG(byte(len(files)))) || p.FileName() != fmt.Sprintf("%d.png", len(files)) {
			t.Error("file order, content, name or MIME changed")
		}
		files = append(files, p.FormName())
	}
	want := []string{"image[]", "image[]"}
	if mask {
		want = append(want, "mask")
	}
	if !slices.Equal(files, want) || fields["model"] != "fixture-image" || fields["n"] != "2" || fields["size"] != "1024x1024" || fields["quality"] != "high" || fields["prompt"] != "mix" {
		t.Error("multipart references, mask or arguments changed")
	}
}

func TestM11Images(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(tinyPNG(7))
	img := `{"b64_json":"` + b64 + `"}`
	url := `{"url":"https://assets.invalid/ok.png"}`
	type result struct {
		name, raw     string
		status, count int
		label         string
	}
	matrix := []result{
		{"complete", `{"data":[` + url + "," + img + `]}`, 200, 2, "complete"},
		{"partial", `{"data":[{"b64_json":"bm90IGFuIGltYWdl"},` + url + `]}`, 200, 1, "partial"},
		{"empty", `{"data":[]}`, 502, 0, "image_invalid"},
		{"business", `{"error":{"message":"private"},"data":[` + url + `]}`, 502, 0, "image_invalid"},
		{"broken", `{"data":[`, 502, 0, "image_invalid"},
		{"text-only", `{"candidates":[{"content":{"parts":[{"text":"private"}]}}]}`, 502, 0, "image_invalid"},
	}
	for _, action := range []string{"generations", "edits", "variations", "json-edits"} {
		t.Run(action, func(t *testing.T) {
			path := "/v1/images/" + strings.TrimPrefix(action, "json-")
			jsonBody := action == "generations" || action == "json-edits"
			body := []byte(`{"model":"alias","prompt":"mix","quality":"high","size":"1024x1024","n":2,"image":["https://a.invalid/2","https://a.invalid/1"],"mask":"https://a.invalid/m"}`)
			ct := "application/json"
			if !jsonBody {
				body, ct = imageEditForm(t, action == "edits")
			}
			cases := matrix
			if action == "generations" {
				cases = append(slices.Clone(matrix), []result{
					{"inline", `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + b64 + `"}},{"text":"private"},{"inline_data":{"mime_type":"image/png","data":"` + b64 + `"}}]}}]}`, 200, 2, "complete"},
					{"mime-mismatch", `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/jpeg","data":"` + b64 + `"}}]}}]}`, 502, 0, "image_invalid"},
					{"truncated", `{"data":[{"b64_json":"iVBORw0KGgo="}]}`, 502, 0, "image_invalid"},
					{"bad-url", `{"data":[{"url":"https://user:private@cdn.invalid"}]}`, 502, 0, "image_invalid"},
					{"task", `{"output":{"task_id":"pending-2","task_status":"PENDING"}}`, 202, 0, "image_pending"},
					{"refusal", `{"promptFeedback":{"blockReason":"SAFETY","details":"private"}}`, 400, 0, "image_refused"},
					{"invalid-task", `{"output":{"task_id":"../bad","task_status":"PENDING"}}`, 502, 0, "image_invalid"},
					{"failed-task", `{"output":{"task_id":"failed-2","task_status":"FAILED"}}`, 502, 0, "image_invalid"},
					{"over-delivery", `{"data":[` + url + "," + img + "," + img + `]}`, 200, 2, "complete"},
					{"mixed", `{"output":{"results":[{"url":"not a url"},` + url + `]}}`, 200, 1, "partial"},
				}...)
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					var calls atomic.Int32
					g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						if r.URL.Path != strings.TrimPrefix(path, "/v1") {
							t.Errorf("path = %s", r.URL.Path)
						}
						if jsonBody {
							var v struct {
								Image                              []string
								Mask, Model, Prompt, Quality, Size string
								N                                  int
							}
							if json.NewDecoder(r.Body).Decode(&v) != nil || v.Size != "1024x1024" || v.Model != "fixture-image" || v.Quality != "high" || v.Prompt != "mix" || v.N != 2 || !slices.Equal(v.Image, []string{"https://a.invalid/2", "https://a.invalid/1"}) || v.Mask != "https://a.invalid/m" {
								t.Error("JSON alias, options, references or mask changed")
							}
						} else {
							verifyImageForm(t, r, action == "edits")
						}
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, tc.raw)
					})
					resp := g.post(t, t.Context(), path, ct, body)
					raw, e := io.ReadAll(resp.Body)
					if e != nil || calls.Load() != 1 || resp.StatusCode != tc.status || bytes.Contains(raw, []byte("private")) {
						t.Fatalf("status=%d want=%d err=%v calls=%d", resp.StatusCode, tc.status, e, calls.Load())
					}
					var got struct {
						Data     []map[string]string
						ID, Code string
						Error    struct{ Code string }
					}
					if json.Unmarshal(raw, &got) != nil || len(got.Data) != tc.count {
						t.Fatalf("valid count=%d, want=%d", len(got.Data), tc.count)
					}
					if tc.count > 0 {
						if resp.Header.Get("X-LAIAI-Delivery") != tc.label {
							t.Errorf("delivery label=%q", resp.Header.Get("X-LAIAI-Delivery"))
						}
						if tc.name == "inline" {
							if got.Data[0]["b64_json"] != b64 || got.Data[1]["b64_json"] != b64 || resp.Header.Get("X-LAIAI-Image-References") != "0" {
								t.Fatal("inline bytes missing")
							}
						} else if got.Data[0]["url"] != "https://assets.invalid/ok.png" || resp.Header.Get("X-LAIAI-Image-References") != "1" {
							t.Error("reference order or reference delivery changed")
						}
						if jsonBody {
							t.Logf("valid_images=%d reference_order=2,1 mask=json-field media_type=application/json", len(got.Data))
						} else {
							t.Logf("valid_images=%d reference_order=0,1 mask_last=%t media_type=image/png", len(got.Data), action == "edits")
						}
					} else if tc.status == 202 {
						if got.Code != tc.label || got.ID != "pending-2" {
							t.Error("lost async identity")
						}
					} else if got.Error.Code != tc.label {
						t.Errorf("error code=%q want=%s", got.Error.Code, tc.label)
					}
					g.checkCost(t, []string{"0", "0.04", "0.08"}[tc.count])
				})
			}
		})
	}
	t.Run("native-integrity", testM11NativeIntegrity)
	t.Run("native-refusal", func(t *testing.T) {
		const reply = `{"output":{"finish_reason":"content_filter"}}`
		g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, reply)
		})
		resp := g.post(t, t.Context(), "/api/v1/services/aigc/multimodal-generation/generation", "application/json", []byte(`{"model":"alias","input":{"prompt":"x"}}`))
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || string(body) != reply || resp.Header.Get("X-LAIAI-Delivery") != "refused" {
			t.Fatalf("native refusal lost, status=%d", resp.StatusCode)
		}
		g.checkCost(t, "0")
	})

	t.Run("native-count", func(t *testing.T) {
		var calls atomic.Int32
		g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"output":{"results":[`+url+","+img+`]}}`)
		})
		const path = "/api/v1/services/aigc/multimodal-generation/generation"
		resp := g.post(t, t.Context(), path, "application/json", []byte(`{"model":"alias","input":{"prompt":"x"},"parameters":{"n":2}}`))
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || !bytes.Contains(raw, []byte("results")) || !bytes.Contains(raw, []byte("b64_json")) {
			t.Error("native count or format lost")
		}
		for _, bad := range []string{`"parameters":{"n":1.1}`, `"n":2,"parameters":{"n":3}`, `"sequential_image_generation_options":{"max_images":-1}`} {
			resp = g.post(t, t.Context(), path, "application/json", []byte(`{"model":"alias","input":{"prompt":"x"},`+bad+"}"))
			if resp.StatusCode != 400 || calls.Load() != 1 {
				t.Errorf("invalid count sent, status=%d calls=%d", resp.StatusCode, calls.Load())
			}
		}
		g.checkCost(t, "0.08")
	})
	t.Run("input-contract", func(t *testing.T) {
		cfg := `{"media_capabilities":[{"org_id":1,"provider":"openai","model":"fixture-image","config_id":0,"adapter":"images-v1","action":"variations","input":"json-url","output":"url","enabled":true}]}`
		for _, tc := range []struct {
			name, cfg, action, raw string
			want                   int
		}{
			{"default-off", "{}", "variations", `{"model":"alias","image":"https://a.invalid/1"}`, 400},
			{"wrong-org", strings.Replace(cfg, `"org_id":1`, `"org_id":2`, 1), "variations", `{"model":"alias","image":"https://a.invalid/1"}`, 400},
			{"wrong-config", strings.Replace(cfg, `"config_id":0`, `"config_id":9`, 1), "variations", `{"model":"alias","image":"https://a.invalid/1"}`, 400},
			{"verified", cfg, "variations", `{"model":"alias","image":"https://a.invalid/1","n":2}`, 200},
			{"invalid-count", "{}", "edits", `{"model":"alias","image":"https://a.invalid/1","n":1.5}`, 400},
			{"invalid-url", "{}", "edits", `{"model":"alias","image":"file:///x.png"}`, 400},
			{"nested-url", "{}", "edits", `{"model":"alias","images":[{"image_url":"https://a.invalid/1"}]}`, 200},
			{"invalid-mask", "{}", "edits", `{"model":"alias","image":"https://a.invalid/1","mask":"data:image/png;base64,AAAA"}`, 400},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var calls atomic.Int32
				g := newMediaGateway(t, "openai", "fixture-image", tc.cfg, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"data":[`+url+`]}`)
				})
				resp := g.post(t, t.Context(), "/v1/images/"+tc.action, "application/json", []byte(tc.raw))
				if resp.StatusCode != tc.want || (tc.want != 200 && calls.Load() != 0) {
					t.Errorf("status=%d want=%d calls=%d", resp.StatusCode, tc.want, calls.Load())
				}
			})
		}
	})
	t.Run("replicate", testM11Replicate)
}

func testM11Replicate(t *testing.T) {
	old := replicatePollInterval
	replicatePollInterval = time.Millisecond
	t.Cleanup(func() { replicatePollInterval = old })
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("prediction replayed")
		}
		switch r.URL.Path {
		case "/v1/predictions/existing":
			polls.Add(1)
			_, _ = fmt.Fprintf(w, `{"id":"existing","status":"succeeded","output":["http://%s/ok","http://%s/bad"]}`, r.Host, r.Host)
		case "/v1/predictions/swap":
			_, _ = io.WriteString(w, `{"id":"wrong","status":"succeeded","output":["https://a.invalid/1"]}`)
		case "/ok":
			w.Header().Set("Content-Type", "image/png")
			w.(http.Flusher).Flush()
			_, _ = w.Write(tinyPNG(3))
		case "/wrong-length":
			w.Header().Set("Content-Length", "1024")
			_, _ = w.Write(tinyPNG(3))
		case "/empty":
		case "/no-type":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(tinyPNG(3))
		case "/limit", "/over":
			w.Header().Set("Content-Type", "image/png")
			w.(http.Flusher).Flush()
			// Exact 32 MiB valid PNG with one ancillary chunk. No file on disk.
			p := tinyPNG(4)
			size := (32 << 20) - len(p) - 12
			_, _ = w.Write(p[:len(p)-12])
			_ = binary.Write(w, binary.BigEndian, uint32(size))
			crc := crc32.NewIEEE()
			dst := io.MultiWriter(w, crc)
			_, _ = io.WriteString(dst, "raNd")
			block := make([]byte, 32<<10)
			for size > 0 {
				n := min(size, len(block))
				if _, err := dst.Write(block[:n]); err != nil {
					return
				}
				size -= n
			}
			_ = binary.Write(w, binary.BigEndian, crc.Sum32())
			_, _ = w.Write(p[len(p)-12:])
			if r.URL.Path == "/over" {
				_, _ = w.Write([]byte{0})
			}
		default:
			_, _ = w.Write([]byte("bad"))
		}
	}))
	defer srv.Close()
	for _, path := range []string{"/ok", "/bad", "/empty", "/wrong-length", "/limit", "/over", "/no-type"} {
		t.Run(path[1:], func(t *testing.T) {
			got, err := replicateDownloadB64(t.Context(), srv.Client(), srv.URL+path)
			ok := path == "/ok" || path == "/limit"
			if (err == nil) != ok || (ok && got == "") {
				t.Errorf("encoded=%d err=%v", len(got), err)
			}
		})
	}
	got, err := replicateFinalizeImages(t.Context(), srv.Client(), srv.Client(), srv.URL, "test", []byte(`{"id":"existing","status":"processing"}`), true, 2, time.Now)
	if err != nil || polls.Load() != 1 || bytes.Count(got, []byte("b64_json")) != 1 {
		t.Errorf("recovery or partial delivery failed: %v", err)
	}
	if _, err = replicateFinalizeImages(t.Context(), srv.Client(), srv.Client(), srv.URL, "test", []byte(`{"id":"swap","status":"processing"}`), false, 2, time.Now); err == nil {
		t.Error("different prediction accepted")
	}
}
func testM11NativeIntegrity(t *testing.T) {
	const native = "/api/v1/services/aigc/multimodal-generation/generation"
	const req = `{"model":"alias","prompt":"x","n":2}`
	const denied = `{"output":{"task_status":"FAILED","finish_reason":"content_filter","message":"private-policy"}}`
	for _, tc := range []struct {
		name, path string
		status     int
	}{
		{"native_failed_refusal", native, 200},
		{"compat_failed_refusal", "/v1/images/generations", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, denied)
			})
			resp := g.post(t, t.Context(), tc.path, "application/json", []byte(req))
			data, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.status || resp.Header.Get("X-LAIAI-Delivery") != "refused" {
				t.Fatalf("refusal classified as %d %s", resp.StatusCode, data)
			}
			if tc.path == native && string(data) != denied || tc.path != native && (!bytes.Contains(data, []byte("image_refused")) || bytes.Contains(data, []byte("private-"))) {
				t.Fatal("wrong refusal dialect")
			}
			g.checkCost(t, "0")
		})
	}
	t.Run("filter_native_candidates_before_commit", func(t *testing.T) {
		imagePart := func(v uint8) string {
			return `{"inlineData":{"mimeType":"image/png","data":"` + base64.StdEncoding.EncodeToString(tinyPNG(v)) + `"}}`
		}
		payload := `{"meta":{"id":17},"candidates":[{"content":{"role":"model","parts":[{"text":"caption"},{"inlineData":{"data":"bad"}},` + imagePart(1) + `]}},{"content":{"parts":[` + imagePart(2) + "," + imagePart(3) + `]},"finishReason":"STOP"}]}`
		g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, payload)
		})
		resp := g.post(t, t.Context(), native, "application/json", []byte(req))
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || bytes.Count(data, []byte("inlineData")) != 2 || bytes.Contains(data, []byte("bad")) || !bytes.Contains(data, []byte("caption")) || !bytes.Contains(data, []byte("STOP")) || !bytes.Contains(data, []byte(`"id":17`)) {
			t.Fatalf("native candidate count or metadata invalid: %.190s", data)
		}
		for i := uint8(1); i <= 2; i++ {
			if !bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString(tinyPNG(i)))) {
				t.Errorf("missing valid image %d", i)
			}
		}
		g.checkCost(t, "0.08")
	})
}

func TestM11EquivalentImageCharges(t *testing.T) {
	const native = "/api/v1/services/aigc/multimodal-generation/generation"
	const edit = "/v1/images/edits"
	for _, form := range []string{"json", "multipart", "native", "message"} {
		t.Run(form, func(t *testing.T) {
			g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"data":[{"url":"https://fixture.invalid/1"},{"url":"https://fixture.invalid/2"}]}`)
			})
			const sql = `CREATE TABLE model_rule_bindings(model TEXT,billing_rule_id INTEGER,forward_rule_ids TEXT,is_active INTEGER);
            INSERT INTO model_rule_bindings VALUES('alias',1,'[]',1);
            CREATE TABLE billing_rules(id INTEGER PRIMARY KEY,pid TEXT,billing_type TEXT,billing_rule TEXT,pricing_tiers TEXT,is_active INTEGER);
            INSERT INTO billing_rules VALUES(1,'00001','requests','image_size_pixel','[{"size":"1024x1024","quality_pricing":true,"rate_low":"0.1","rate_medium":"0.2","rate_high":"0.4","image_ref_multiplier":"1.5"}]',1);`
			if err := g.DB.Exec(sql).Error; err != nil {
				t.Fatal(err)
			}
			path, ct := edit, "application/json"
			body := []byte(`{"model":"alias","image":["https://fixture.invalid/1","https://fixture.invalid/2"],"mask":"https://fixture.invalid/mask","size":"1024x1024","quality":"high","n":2}`)
			switch form {
			case "multipart":
				body, ct = imageEditForm(t, true)
			case "native", "message":
				path = native
				input := `{"prompt":"mix","images":["https://fixture.invalid/1","https://fixture.invalid/2"]}`
				if form == "message" {
					input = `{"messages":[{"role":"user","content":[{"image":"https://fixture.invalid/1"},{"image":"https://fixture.invalid/2"},{"text":"mix"}]}]}`
				}
				body = []byte(`{"model":"alias","input":` + input + `,"parameters":{"n":2,"quality":"high","size":"1024*1024"}}`)
			}
			resp := g.post(t, t.Context(), path, ct, body)
			_, _ = io.Copy(io.Discard, resp.Body)
			if resp.StatusCode != 200 {
				t.Fatalf("status=%d", resp.StatusCode)
			}
			g.checkCost(t, "1.2")
			var hold struct{ Amount, CapturedAmount string }
			if err := g.DB.Table("ledger_holds").First(&hold).Error; err != nil || hold.Amount != "1.2" || hold.CapturedAmount != "1.2" {
				t.Fatalf("hold and capture differ: %+v err=%v", hold, err)
			}
			if form == "multipart" {
				fields, _, _ := parseImageForm(body, ct)
				if countImageRefs(fields) != 2 {
					t.Fatal("multipart references omitted or mask counted")
				}
			}
		})
	}
}

func TestM11PreserveInputsAndEncoding(t *testing.T) {
	const native = "/api/v1/services/aigc/multimodal-generation/generation"
	const edit = "/v1/images/edits"
	const gen = "/v1/images/generations"
	const in = `{"model":"alias","image":["https://fixture.invalid/2","https://fixture.invalid/1"],"mask":"https://fixture.invalid/mask","prompt":"mix"}`
	const bad = `{"model":"alias","input":{"prompt":"mix","images":["not-a-url"]}}`
	for _, tc := range []struct {
		name, path, target, body string
		want                     int
	}{
		{"gpt_mask", gen, "gpt", in, 200},
		{"kling_mask", gen, "kling", in, 400},
		{"dashscope_mask", gen, "dashscope_image", in, 400},
		{"dashscope_native_mask", gen, "dashscope_image", `{"model":"alias","input":{"prompt":"mix","images":["https://fixture.invalid/1"],"mask":"https://fixture.invalid/mask"}}`, 200},
		{"gemini_native_mask", gen, "gemini_image", `{"model":"alias","prompt":"mix","contents":[{"parts":[{"text":"mix"}]}],"mask":"https://fixture.invalid/mask"}`, 200},
		{"equivalent_pixel_size", gen, "", `{"model":"alias","prompt":"mix","size":"1K","parameters":{"size":"1024*1024"}}`, 200},
		{"different_pixel_size", gen, "", `{"model":"alias","prompt":"mix","size":"2K","parameters":{"size":"1024*1024"}}`, 400},
		{"different_quality", native, "", `{"model":"alias","input":{"prompt":"mix"},"quality":"high","parameters":{"quality":"low"}}`, 400},
		{"different_resolution", edit, "", `{"model":"alias","image":"https://fixture.invalid/1","resolution":"2K","parameters":{"resolution":"1k"}}`, 400},
		{"different_encoding", edit, "", `{"model":"alias","image":"https://fixture.invalid/1","response_format":"b64_json","parameters":{"response_format":"url"}}`, 400},
		{"invalid_nested_native", native, "", bad, 400}, {"invalid_nested_edit", edit, "", bad, 400},
		{"invalid_message", native, "", `{"model":"alias","input":{"messages":[{"content":[{"image":"bad"}]}]}}`, 400},
		{"edit_requires_bytes", edit, "", strings.TrimSuffix(in, "}") + `,"response_format":"b64_json"}`, 502},
		{"generation_requires_bytes", gen, "", strings.TrimSuffix(in, "}") + `,"response_format":"b64_json"}`, 502},
		{"partial_encoding", gen, "", strings.TrimSuffix(in, "}") + `,"n":2,"response_format":"b64_json"}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw, _ := io.ReadAll(r.Body)
				if tc.target != "" && !bytes.Contains(raw, []byte("https://fixture.invalid/mask")) {
					t.Error("mask silently dropped")
				}
				w.Header().Set("Content-Type", "application/json")
				reply := `{"data":[{"url":"https://fixture.invalid/asset"}]}`
				if tc.name == "partial_encoding" {
					reply = strings.Replace(reply, "]}", `,{"b64_json":"`+base64.StdEncoding.EncodeToString(tinyPNG(1))+`"}]}`, 1)
				}
				_, _ = io.WriteString(w, reply)
			})
			if tc.target != "" {
				g.imageRule(t, tc.target)
			}
			resp := g.post(t, t.Context(), tc.path, "application/json", []byte(tc.body))
			data, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.want || tc.want == 400 && calls.Load() != 0 {
				t.Fatalf("status=%d calls=%d", resp.StatusCode, calls.Load())
			}
			if tc.want != 200 {
				g.checkCost(t, "0")
			}
			if tc.name == "partial_encoding" {
				if resp.Header.Get("X-LAIAI-Delivery") != "partial" || bytes.Contains(data, []byte("asset")) || !bytes.Contains(data, []byte("b64_json")) {
					t.Fatalf("wrong encoding counted: %s", data)
				}
				g.checkCost(t, "0.04")
			}
		})
	}
}

func TestM11PollAndSelection(t *testing.T) {
	got, err := replicateFinalizeImages(t.Context(), nil, nil, "", "", []byte(`{"id":"ref","status":"succeeded","output":["bad-url","https://fixture.invalid/1","https://fixture.invalid/2","https://fixture.invalid/3"]}`), false, 2, time.Now)
	if err != nil || bytes.Count(got, []byte(`"url"`)) != 2 || bytes.Contains(got, []byte("invalid/3")) {
		t.Errorf("invalid output displaced valid one: %s err=%v", got, err)
	}
	old := replicatePollInterval
	replicatePollInterval = time.Millisecond
	t.Cleanup(func() { replicatePollInterval = old })
	for _, limit := range []int{1, 2} {
		t.Run(fmt.Sprintf("rpm_%d", limit), func(t *testing.T) {
			var posts, gets atomic.Int32
			g := newMediaGateway(t, "replicate", "mock/image", "{}", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "POST" {
					posts.Add(1)
					_, _ = io.WriteString(w, `{"id":"pred-1","status":"processing"}`)
				} else {
					gets.Add(1)
					_, _ = io.WriteString(w, `{"id":"pred-1","status":"succeeded","output":"https://fixture.invalid/1"}`)
				}
			})
			g.windows.Now = func() time.Time { return time.Unix(1800000000, 0) }
			g.ConfigureRates(admission.RatePolicy{ProviderRPM: map[string]int{"replicate": limit}}, nil)
			resp := g.post(t, t.Context(), "/v1/images/generations", "application/json", []byte(`{"model":"alias","prompt":"hello"}`))
			body, _ := io.ReadAll(resp.Body)
			if posts.Load() != 1 || int(gets.Load()) != limit-1 {
				t.Fatalf("post=%d get=%d", posts.Load(), gets.Load())
			}
			if limit == 1 {
				if resp.StatusCode != 202 || !bytes.Contains(body, []byte("pred-1")) {
					t.Fatal("lost pending prediction")
				}
				g.checkCost(t, "0")
			} else if resp.StatusCode != 200 {
				t.Fatalf("status=%d", resp.StatusCode)
			}
		})
	}
}

func (g *mediaGateway) imageRule(t *testing.T, target string) {
	t.Helper()
	q := `CREATE TABLE model_rule_bindings(model TEXT,forward_rule_ids TEXT,is_active INTEGER);
                INSERT INTO model_rule_bindings VALUES('alias','[1]',1);
                CREATE TABLE forward_rules(id INTEGER PRIMARY KEY,eid TEXT,category TEXT,config_json TEXT,is_active INTEGER,sort_order INTEGER);
                INSERT INTO forward_rules VALUES(1,'00001','图片','{"target_type":"` + target + `","path_rewrite":{"old":"/v1/images/generations","new":"/images/generations"},"auth_type":"bearer"}',1,0);`
	if err := g.DB.Exec(q).Error; err != nil {
		t.Fatal(err)
	}
}

func TestM11OutboundAliases(t *testing.T) {
	const refs = `["https://fixture.invalid/2","https://fixture.invalid/1"]`
	png := base64.StdEncoding.EncodeToString(tinyPNG(1))
	for _, tc := range []struct {
		name, target, props string
		want                []string
	}{
		{"mapped_kling", "kling", `"model_name":"alias","image":"https://fixture.invalid/1"`, []string{`"model_name":"fixture-image"`, "https://fixture.invalid/1"}},
		{"conflicting_kling", "kling", `"model_name":"alternate"`, nil},
		{"dash_brackets", "dashscope_image", `"image[]":` + refs, []string{"https://fixture.invalid/2", "https://fixture.invalid/1"}},
		{"dash_img_url", "dashscope_image", `"img_url":"https://fixture.invalid/2"`, []string{"https://fixture.invalid/2"}},
		{"dash_parameters", "dashscope_image", `"parameters":{"size":"1024x1024","quality":"high","seed":743,"n":2}`, []string{`"size":"1024*1024"`, `"quality":"high"`, `"seed":743`, `"n":2`}},
		{"gemini_object", "gemini_image", `"image":{"image_url":"data:image/png;base64,` + png + `"}`, []string{png, `"mime_type":"image/png"`}},
		{"gemini_remote", "gemini_image", `"image":"https://fixture.invalid/1"`, nil},
		{"volc_brackets", "volcengine_image", `"image[]":` + refs, []string{`"image":` + refs}},
		{"gpt_img_url", "gpt", `"img_url":"https://fixture.invalid/2"`, []string{`"images":[{"image_url":"https://fixture.invalid/2"}]`}},
		{"kling_brackets", "kling", `"image[]":` + refs, []string{"https://fixture.invalid/2", "https://fixture.invalid/1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				b, _ := io.ReadAll(r.Body)
				for _, value := range tc.want {
					if !bytes.Contains(b, []byte(value)) {
						t.Errorf("missing %s in %s", value, b)
					}
				}
				if bytes.Contains(b, []byte("/1")) && bytes.Contains(b, []byte("/2")) && bytes.Index(b, []byte("/2")) > bytes.Index(b, []byte("/1")) {
					t.Error("reference order changed")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"data":[{"url":"https://fixture.invalid/out"}]}`)
			})
			g.imageRule(t, tc.target)
			resp := g.post(t, t.Context(), "/v1/images/generations", "application/json", []byte(`{"model":"alias","prompt":"mix",`+tc.props+"}"))
			_, _ = io.Copy(io.Discard, resp.Body)
			if tc.want == nil {
				if resp.StatusCode != 400 || calls.Load() != 0 {
					t.Errorf("lossy request status=%d calls=%d", resp.StatusCode, calls.Load())
				}
				g.checkCost(t, "0")
			} else {
				if resp.StatusCode != 200 || calls.Load() != 1 {
					t.Errorf("status=%d calls=%d", resp.StatusCode, calls.Load())
				}
				g.checkCost(t, "0.04")
			}
		})
	}
}

func TestM11GeminiRequests(t *testing.T) {
	png := base64.StdEncoding.EncodeToString(tinyPNG(3))
	inline := "data:image/png;base64," + png
	candidate := fmt.Sprintf(`{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"image/png","data":%q}}]}}`, png)
	const native = `"prompt":"mix","contents":[{"parts":[{"text":"mix"}]}],`
	for _, tc := range []struct {
		name, opts string
		want       []string
	}{
		{"native_supplement", native + `"n":2,"generationConfig":{"seed":175}`, []string{`"candidateCount":2`, `"seed":175`}},
		{"native", native + `"generationConfig":{"responseModalities":["IMAGE"],"candidateCount":2}`, []string{`"candidateCount":2`}},
		{"native_snake", native + `"generation_config":{"candidate_count":2}`, []string{`"candidate_count":2`}},
		{"nested", fmt.Sprintf(`"n":2,"input":{"prompt":"mix","images":[%q]}`, inline), []string{png, `"candidateCount":2`}},
		{"ratio", `"n":2,"prompt":"mix","size":"2K","aspect_ratio":"3:2"`, []string{`"imageSize":"2K"`, `"aspectRatio":"3:2"`}},
		{"quality", `"n":2,"prompt":"mix","size":"1536x1024","quality":"high"`, nil},
		{"pixel", `"n":2,"prompt":"mix","size":"1536x1024"`, nil},
		{"conflict", native + `"n":1,"generationConfig":{"candidateCount":2}`, nil},
		{"limit", native + `"generationConfig":{"candidateCount":11}`, nil},
		{"ambiguous", native + `"generationConfig":{"candidateCount":2},"generation_config":{"candidate_count":2}`, nil},
		{"text_conflict", `"n":2,"prompt":"mix","input":{"prompt":"other"}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-image", "{}", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw, _ := io.ReadAll(r.Body)
				for _, s := range append(tc.want, `"text":"mix"`) {
					if !bytes.Contains(raw, []byte(s)) {
						t.Errorf("missing option %s", s)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"candidates":[%s,%s]}`, candidate, candidate)
			})
			g.imageRule(t, "gemini_image")
			resp := g.post(t, t.Context(), "/v1/images/generations", "application/json", []byte(`{"model":"alias",`+tc.opts+"}"))
			b, _ := io.ReadAll(resp.Body)
			if tc.want == nil {
				checkNoMediaDispatch(t, g, resp.StatusCode, calls.Load())
				return
			}
			if resp.StatusCode != 200 || calls.Load() != 1 || bytes.Count(b, []byte(png)) != 2 {
				t.Fatalf("status=%d calls=%d delivered=%d", resp.StatusCode, calls.Load(), bytes.Count(b, []byte(png)))
			}
			g.checkCost(t, "0.08")
		})
	}
}

func checkNoMediaDispatch(t *testing.T, g *mediaGateway, code int, calls int32) {
	t.Helper()
	var holds int64
	if err := g.DB.Table("ledger_holds").Count(&holds).Error; err != nil {
		t.Fatal(err)
	}
	if code != 400 || calls != 0 || holds != 0 {
		t.Fatalf("status=%d calls=%d holds=%d", code, calls, holds)
	}
	g.checkCost(t, "0")
}
