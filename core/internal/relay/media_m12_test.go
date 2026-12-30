package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	mediaSpeechPath  = "/v1/audio/speech"
	mediaSpeechBody  = `{"model":"alias","input":"你好","voice":"a"}`
	nativeSpeechPath = "/api/v3/tts/unidirectional/sse"
)

func speechGrant(output string) string {
	return `{"media_capabilities":[{"org_id":1,"provider":"openai","model":"fixture-tts","config_id":0,"adapter":"audio-v1","action":"speech","input":"json","output":"` + output + `","enabled":true}]}`
}

// Real MPEG-1 Layer III frames. The zero side information encodes silence.
func silentFrames(n int) []byte {
	return bytes.Repeat(append([]byte{0xff, 0xfb, 0x90, 0xc0}, make([]byte, 413)...), n)
}

func sampleWAV() []byte {
	wav := append([]byte("RIFF....WAVEfmt "), make([]byte, 20)...)
	wav = append(wav, []byte("data....")...)
	wav = append(wav, make([]byte, 48)...)
	for at, n := range map[int]int{4: len(wav) - 8, 16: 16, 20: 65537, 24: 24000, 28: 48000, 32: 16<<16 | 2, 40: len(wav) - 44} {
		binary.LittleEndian.PutUint32(wav[at:], uint32(n))
	}
	return wav
}

func (g *mediaGateway) audioRule(t *testing.T, target string) {
	t.Helper()
	for _, q := range []string{
		`CREATE TABLE model_rule_bindings(model TEXT, forward_rule_ids TEXT, is_active INTEGER)`,
		`INSERT INTO model_rule_bindings VALUES('alias','[1]',1)`,
		`CREATE TABLE forward_rules(id INTEGER PRIMARY KEY, eid TEXT,category TEXT,config_json TEXT,is_active INTEGER,sort_order INTEGER)`,
		`INSERT INTO forward_rules VALUES(1,'00001','音频','{"target_type":"` + target + `","path_rewrite":{"old":"/v1/audio/speech","new":"/api/v3/tts/unidirectional/sse"},"auth_type":"bearer"}',1,0)`,
	} {
		if err := g.DB.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestM12Audio(t *testing.T) {
	for _, kind := range []string{"binary", "events", "native"} {
		t.Run(kind, func(t *testing.T) { testM12Chunks(t, kind) })
	}
	for _, kind := range []string{"cancel", "first-timeout", "idle-timeout", "truncated", "upstream-error", "oversized-event"} {
		t.Run(kind, func(t *testing.T) { testM12Abort(t, kind) })
	}

	t.Run("input-limits", testM12Limits)
	t.Run("payloads", testM12Payloads)
	t.Run("preserve-utf8", func(t *testing.T) {
		b, _ := buildVolcengineTTSBody(map[string]any{"input": " 你好 \n"}, nil)
		var result struct {
			Params struct {
				Text string `json:"text"`
			} `json:"req_params"`
		}
		if json.Unmarshal(b, &result) != nil || result.Params.Text != " 你好 \n" {
			t.Error("adapter trimmed input")
		}
		for _, v := range []map[string]any{
			{"input": strings.Repeat("字", 10001)},
			{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("字", 10001)}}},
		} {
			if _, _, _, _, err := buildVolcArkAudio15Body(v, "fixture", true, nil); err == nil {
				t.Error("adapter silently accepted text above limit")
			}
		}
	})
	t.Run("event-parser", func(t *testing.T) {
		for _, broken := range []string{"data: {\"data\":\"AQI=\"}\n\n", "data: {\"data\":\"A\"}\n\ndata: [DONE]\n\n", "data: {broken}\n\ndata: [DONE]\n\n", "data: [DONE]\n\n"} {
			if _, err := decodeVolcengineTTSSSE([]byte(broken)); err == nil {
				t.Error("accepted missing terminal, malformed or empty audio")
			}
		}
		got, err := decodeVolcengineTTSSSE([]byte("data: {\"data\":\"AQ\"}\n\ndata: {\"data\":\"I=\"}\n\ndata: {\"data\":\"Aw==\"}\n\ndata: [DONE]\n\n"))
		if err != nil || !bytes.Equal(got, []byte{1, 2, 3}) {
			t.Error("base64 chunks not joined")
		}
	})

	t.Run("response-forms", testM12Forms)
	t.Run("compatibility", func(t *testing.T) {
		for _, tc := range []struct {
			name, target, input, ct, reply string
			want                           int
		}{
			{"masked-text", "volcengine_audio_gen", `{"model":"alias","input":"x","text_prompt":"` + strings.Repeat("文", 3001) + `"}`, "application/json", `{"url":"wrong"}`, 400},
			{"masked-error", "volcengine_ark_audio", mediaSpeechBody, "application/json", `{"error":"private","content":{"audios":[{"url":"https://a.invalid/x"},{"url":"https://a.invalid/y"}]}}`, 502},
			{"compat-sse", "volcengine_tts", mediaSpeechBody, "text/plain", "data: {\"data\":\"" + base64.StdEncoding.EncodeToString(silentFrames(2)) + "\"}\n\ndata: [DONE]\n\n", 200},
		} {
			var hits atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-tts", "{}", func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", tc.ct)
				_, _ = io.WriteString(w, tc.reply)
			})
			g.audioRule(t, tc.target)
			resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(tc.input))
			got, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.want || tc.want == 400 && hits.Load() != 0 || tc.want == 200 && !bytes.Equal(got, silentFrames(2)) || bytes.Contains(got, []byte("private")) {
				t.Errorf("%s: code=%d calls=%d", tc.name, resp.StatusCode, hits.Load())
			}
		}
	})
	t.Run("transcription-translation", testM12STT)
}

func testM12Chunks(t *testing.T, kind string) {
	t.Helper()
	source := silentFrames(3)
	enc := base64.StdEncoding.EncodeToString(source)
	parts := []string{string(source[:417]), string(source[417:834]), string(source[834:])}
	upstreamCT, downstreamCT, path, grant := "audio/mpeg", "audio/mpeg", mediaSpeechPath, "mp3"
	terminal := ""
	if kind != "binary" {
		upstreamCT = "text/event-stream; charset=utf-8"
		for i, s := range []string{enc[:558], enc[558:1113], enc[1113:]} {
			parts[i] = fmt.Sprintf("event: audio\r\ndata: {\"message\":\"事件%d\",\r\ndata: \"code\":0,\"data\":%q}\r\n\r\n", i, s)
		}
		terminal = "data: [DONE]\r\n\r\n"
	}
	want := source
	first := source[:417]
	if kind == "native" {
		path = nativeSpeechPath
		grant = "sse"
		downstreamCT = upstreamCT
		want = []byte(strings.Join(parts, "") + terminal)
		first = []byte(parts[0])
	}
	gate := make(chan struct{})
	released := make(chan struct{})
	g := newMediaGateway(t, "openai", "fixture-tts", speechGrant(grant), func(w http.ResponseWriter, r *http.Request) {
		defer close(released)
		start := time.Now()
		w.Header().Set("Content-Type", upstreamCT)
		for i, delay := range []time.Duration{0, 100 * time.Millisecond, 300 * time.Millisecond} {
			select {
			case <-time.After(time.Until(start.Add(delay))):
			case <-r.Context().Done():
				return
			}
			cut := 2
			if kind != "binary" {
				cut = strings.Index(parts[i], "事") + 1
			}
			_, _ = io.WriteString(w, parts[i][:cut])
			w.(http.Flusher).Flush()
			_, _ = io.WriteString(w, parts[i][cut:])
			w.(http.Flusher).Flush()
		}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		case <-time.After(1200 * time.Millisecond):
			t.Error("gateway waited for upstream EOF before emitting the first frame")
			return
		}
		select {
		case <-time.After(time.Until(start.Add(time.Second))):
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, terminal)
	})
	if kind != "binary" {
		g.audioRule(t, "volcengine_tts")
	}
	start := time.Now()
	resp := g.post(t, t.Context(), path, "application/json", []byte(mediaSpeechBody))
	buf := make([]byte, len(first))
	_, err := io.ReadFull(resp.Body, buf)
	elapsed := time.Since(start)
	close(gate)
	if err != nil || resp.StatusCode != 200 || !bytes.Equal(first, buf) || resp.Header.Get("Content-Type") != downstreamCT {
		t.Fatalf("first frame lost: status=%d ct=%q err=%v", resp.StatusCode, resp.Header.Get("Content-Type"), err)
	}
	select {
	case <-released:
		t.Error("upstream already closed at first frame")
	default:
	}
	remaining, err := io.ReadAll(resp.Body)
	actual := sha256.Sum256(append(buf, remaining...))
	if err != nil || actual != sha256.Sum256(want) {
		t.Fatalf("bytes/order changed: %x %v", actual, err)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("upstream connection retained")
	}
	t.Logf("first=%v total=%v sha256=%x", elapsed, time.Since(start), actual)
	g.checkCost(t, "0.00003")
}

func testM12Abort(t *testing.T, mode string) {
	var calls atomic.Int32
	done := make(chan struct{})
	g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("mp3"), func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		defer close(done)
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(data string) { _, _ = io.WriteString(w, "data: "+data+"\n\n"); w.(http.Flusher).Flush() }
		switch mode {
		case "first-timeout":
			write(`{"message":"not audio"}`)
		case "oversized-event":
			write(strings.Repeat("x", sseMaxLineBytes+1))
			return
		default:
			for range 2 {
				write(`{"data":"` + base64.StdEncoding.EncodeToString(silentFrames(1)) + `"}`)
			}
			if mode == "truncated" {
				return
			}
			if mode == "upstream-error" {
				write(`{"code":1234,"message":"private"}`)
				return
			}
		}
		select {
		case <-r.Context().Done():
		case <-time.After(1100 * time.Millisecond):
			t.Error("upstream read remained blocked")
		}
	})
	g.audioRule(t, "volcengine_tts")
	if mode == "first-timeout" || mode == "idle-timeout" {
		g.ConfigureTimeouts(2*time.Second, 180*time.Millisecond, 200*time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	resp := g.post(t, ctx, mediaSpeechPath, "application/json", []byte(mediaSpeechBody))
	if mode == "cancel" {
		chunk := make([]byte, 417)
		if _, err := io.ReadFull(resp.Body, chunk); err != nil || !bytes.Equal(chunk, silentFrames(1)) {
			t.Fatal("no playable audio before cancellation")
		}
		cancel()
		resp.Body.Close()
	} else {
		data, _ := io.ReadAll(resp.Body)
		switch mode {
		case "first-timeout":
			if resp.StatusCode != 504 {
				t.Fatalf("timeout status=%d", resp.StatusCode)
			}
		case "oversized-event":
			if resp.StatusCode != 502 {
				t.Fatalf("oversized event status=%d", resp.StatusCode)
			}
		default:
			if resp.StatusCode != 200 || !bytes.Equal(data, silentFrames(2)) || resp.Trailer.Get("X-LAIAI-Audio-Status") != "incomplete" {
				t.Fatalf("truncated audio altered or presented as complete: status=%d size=%d trailer=%q", resp.StatusCode, len(data), resp.Trailer.Get("X-LAIAI-Audio-Status"))
			}
		}
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("upstream connection leaked")
	}
	if calls.Load() != 1 {
		t.Fatalf("replayed audio %d times", calls.Load())
	}
}

func testM12Limits(t *testing.T) {
	for _, v := range []struct {
		target string
		limit  int
	}{{"volcengine_ark_audio", 10000}, {"volcengine_audio_gen", 3000}, {"volcengine_tts", 3000}} {
		t.Run(v.target, func(t *testing.T) {
			var calls atomic.Int32
			cfg := "{}"
			if v.target == "volcengine_tts" {
				// This resource has its own verified limit. Other TTS resources do
				// not inherit the 1.0 audio generation model's character cap.
				cfg = strings.Replace(speechGrant("mp3"), `"enabled":true`, `"enabled":true,"max_chars":3000`, 1)
			}
			g := newMediaGateway(t, "openai", "fixture-tts", cfg, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, _ := io.ReadAll(r.Body)
				if !bytes.Contains(body, []byte(strings.Repeat("字", v.limit))) {
					t.Error("text silently truncated")
				}
				w.Header().Set("Content-Type", "application/json")
				if v.target == "volcengine_tts" {
					_, _ = fmt.Fprintf(w, `{"code":0,"data":"%s"}`, base64.StdEncoding.EncodeToString(silentFrames(2)))
					return
				}
				_, _ = fmt.Fprintf(w, `{"content":{"audios":[{"url":"https://assets.invalid/1"},{"url":"https://assets.invalid/2"}]}}`)
			})
			g.audioRule(t, v.target)
			for _, n := range []int{0, v.limit + 1, v.limit} {
				raw, _ := json.Marshal(map[string]any{"model": "alias", "input": strings.Repeat("字", n), "voice": "test"})
				resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", raw)
				b, _ := io.ReadAll(resp.Body)
				if n != v.limit {
					if resp.StatusCode != 400 || calls.Load() != 0 || n > 0 && !bytes.Contains(b, []byte(fmt.Sprint(v.limit))) {
						t.Errorf("invalid input n=%d status=%d calls=%d", n, resp.StatusCode, calls.Load())
					}
				} else if resp.StatusCode != 200 || calls.Load() != 1 {
					t.Errorf("exact limit n=%d status=%d calls=%d", n, resp.StatusCode, calls.Load())
				}
			}
		})
	}
}

func testM12Forms(t *testing.T) {
	for _, kind := range []string{"broken-media", "json-error", "bad-download", "wav", "wrong-codec", "empty-audio", "passthrough-disabled", "sse-json-error"} {
		t.Run(kind, func(t *testing.T) {
			var hit atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-tts", "{}", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					hit.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"error":"private"}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch kind {
				case "broken-media":
					_, _ = io.WriteString(w, `{"url":"wrong"}`)
				case "bad-download":
					_, _ = fmt.Fprintf(w, `{"url":"http://%s/file"}`, r.Host)
				case "json-error":
					_, _ = io.WriteString(w, `{"error":{"message":"private"}}`)
				case "wav", "wrong-codec":
					w.Header().Set("Content-Type", "audio/wav")
					_, _ = w.Write(sampleWAV())
				case "empty-audio":
					w.Header().Set("Content-Type", "audio/mpeg")
				case "passthrough-disabled":
					w.Header().Set("Content-Type", "audio/mpeg")
					_, _ = w.Write(silentFrames(2))
				case "sse-json-error":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"code\":999,\"message\":\"private\"}\n\n")
				}
			})
			if kind == "broken-media" || kind == "json-error" || kind == "bad-download" {
				g.audioRule(t, "volcengine_ark_audio")
				if err := g.DB.Exec("INSERT INTO ext_settings VALUES('advanced_custom_allow_private','true')").Error; err != nil {
					t.Fatal(err)
				}
			} else if kind == "sse-json-error" {
				g.audioRule(t, "volcengine_tts")
			}
			body := mediaSpeechBody
			if kind == "wav" {
				body = `{"model":"alias","input":"你好","response_format":"wav"}`
			}
			resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(body))
			data, _ := io.ReadAll(resp.Body)
			switch kind {
			case "wav", "passthrough-disabled":
				want := silentFrames(2)
				if kind == "wav" {
					want = sampleWAV()
				}
				if resp.StatusCode != 200 || !bytes.Equal(want, data) {
					t.Error("synchronous audio changed")
				}
			default:
				if resp.StatusCode != 502 || bytes.Contains(data, []byte("private")) {
					t.Fatalf("failed media mislabeled as audio or leaked details: status=%d", resp.StatusCode)
				}
				g.checkCost(t, "0")
			}
			if kind == "bad-download" && hit.Load() != 1 {
				t.Error("wrong download count")
			}
		})
	}
}

func testM12STT(t *testing.T) {
	for _, action := range []string{"transcriptions", "translations"} {
		for _, tc := range []struct {
			format, ct, reply, model string
			want                     int
		}{
			{"text", "text/plain; charset=utf-8", "传入文字", "whisper-1", 200},
			{"text", "text/plain", "123", "whisper-1", 200},
			{"json", "application/json", `{"text":"hello","extension":1}`, "whisper-1", 200},
			{"verbose_json", "application/json", `{"text":"hello","segments":[],"duration":1}`, "whisper-1", 200},
			{"srt", "application/x-subrip", "1\n00:00:00,000 --> 00:00:01,000\nhello\n", "whisper-1", 200},
			{"vtt", "text/vtt", "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nhello\n", "whisper-1", 200},
			{"srt", "application/json", `{"text":"hello"}`, "whisper-1", 502},
			{"json", "application/json", `{"error":"private"}`, "whisper-1", 502},
			{"text", "application/json", `{"error":"private"}`, "whisper-1", 502},
			{"verbose_json", "application/json", `{"text":"hello"}`, "whisper-1", 502},
			{"invalid", "text/plain", "bad", "whisper-1", 400},
			{"vtt", "text/vtt", "bad", "gpt-4o-transcribe", 400},
		} {
			t.Run(action+"-"+tc.format, func(t *testing.T) {
				var calls atomic.Int32
				wav := sampleWAV()
				g := newMediaGateway(t, "openai", tc.model, "{}", func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.URL.Path != "/audio/"+action || r.ParseMultipartForm(1<<20) != nil {
						t.Error("request not preserved")
						return
					}
					file, h, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						return
					}
					defer file.Close()
					got, _ := io.ReadAll(file)
					if !bytes.Equal(got, wav) || h.Filename != "原始.wav" || h.Header.Get("Content-Type") != "audio/wav" || r.FormValue("model") != tc.model || !slices.Equal(r.MultipartForm.Value["timestamp_granularities[]"], []string{"word", "segment"}) || r.FormValue("response_format") != tc.format || r.FormValue("language") != "zh" {
						t.Error("changed file, form fields or model alias")
					}
					w.Header().Set("Content-Type", tc.ct)
					_, _ = io.WriteString(w, tc.reply)
				})
				var b bytes.Buffer
				mw := multipart.NewWriter(&b)
				_ = mw.WriteField("model", "alias")
				_ = mw.WriteField("timestamp_granularities[]", "word")
				part, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"audio/wav"}, "Content-Disposition": {`form-data; name="file"; filename="原始.wav"`}})
				_, _ = part.Write(wav)
				_ = mw.WriteField("response_format", tc.format)
				_ = mw.WriteField("timestamp_granularities[]", "segment")
				_ = mw.WriteField("language", "zh")
				_ = mw.Close()
				resp := g.post(t, t.Context(), "/v1/audio/"+action, mw.FormDataContentType(), b.Bytes())
				data, _ := io.ReadAll(resp.Body)
				if resp.StatusCode != tc.want || tc.want == 400 && calls.Load() != 0 || bytes.Contains(data, []byte("private")) {
					t.Fatalf("status=%d want=%d calls=%d", resp.StatusCode, tc.want, calls.Load())
				}
				if tc.want == 200 {
					if string(data) != tc.reply || resp.Header.Get("Content-Type") != tc.ct {
						t.Fatal("response format, bytes or content-type changed")
					}
					g.checkCost(t, "0.006")
				} else {
					g.checkCost(t, "0")
				}
			})
		}
	}
}

// PCM has no magic bytes. An even-sized JSON error or a mismatched MIME
// declaration must never be sent as samples or charged as successful speech.
func testM12Payloads(t *testing.T) {
	for _, tc := range []struct {
		name, format, ct string
		data             []byte
		status           int
	}{
		{"declared_json", "pcm", "application/json", []byte(`{"error":"private!"}`), 502},
		{"mismatched_audio_type", "mp3", "audio/wav", silentFrames(1), 502},
		{"untyped_json", "pcm", "application/octet-stream", []byte(`{"error":"private!"}`), 502},
		{"mislabelled_json", "pcm", "audio/pcm", []byte(`{"error":"private!"}`), 502},
		{"binary_pcm", "pcm", "application/octet-stream", []byte{0x7b, 0, 0, 0, 1, 0}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, cfg := range []string{"{}", speechGrant(tc.format)} {
				g := newMediaGateway(t, "openai", "fixture-tts", cfg, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", tc.ct)
					_, _ = w.Write(tc.data[:1])
					w.(http.Flusher).Flush()
					_, _ = w.Write(tc.data[1:])
				})
				in := fmt.Sprintf(`{"model":"alias","input":"hello","response_format":%q}`, tc.format)
				resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(in))
				got, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != tc.status || bytes.Contains(got, []byte("private!")) {
					t.Fatalf("status=%d want %d error=%v", resp.StatusCode, tc.status, err)
				}
				if tc.status == 200 {
					if !bytes.Equal(got, tc.data) || resp.Header.Get("Content-Type") != "audio/pcm" {
						t.Fatal("binary PCM altered")
					}
				} else {
					g.checkCost(t, "0")
				}
			}
		})
	}
	t.Run("split_mp3_footer", func(t *testing.T) {
		footer := append([]byte("TAG"), make([]byte, 125)...)
		release := make(chan struct{})
		g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("mp3"), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(silentFrames(1))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-time.After(time.Second):
				return
			}
			_, _ = w.Write(footer[:8])
			w.(http.Flusher).Flush()
			_, _ = w.Write(footer[8:])
		})
		resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(mediaSpeechBody))
		close(release)
		got, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 || !bytes.Equal(got, append(silentFrames(1), footer...)) || resp.Trailer.Get(speechTrailer) != "complete" {
			t.Fatalf("footer truncated: %d err=%v", len(got), err)
		}
	})
	t.Run("drip_bytes_are_not_playable_progress", func(t *testing.T) {
		g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("mp3"), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "audio/mpeg")
			for _, b := range silentFrames(1)[:6] {
				_, _ = w.Write([]byte{b})
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
			_, _ = w.Write(silentFrames(1)[6:])
		})
		g.ConfigureTimeouts(2*time.Second, 150*time.Millisecond, 500*time.Millisecond)
		resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(mediaSpeechBody))
		if resp.StatusCode != 504 {
			t.Fatalf("expected pre-commit timeout, got %d", resp.StatusCode)
		}
		g.checkCost(t, "0")
	})
}

func TestM12SpeechTextMatchesCharge(t *testing.T) {
	for _, tc := range []struct{ name, fields, want string }{
		{"nested", `"req_params":{"text":" 你好 x"}`, " 你好 x"},
		{"alias", `"prompt":" 你好 x"`, " 你好 x"},
		{"speaker", `"input":" 你好 x","req_params":{"speaker":"demo"}`, " 你好 x"},
		{"same", `"input":" 你好 x","req_params":{"text":" 你好 x"}`, " 你好 x"},
		{"conflict", `"input":"x","req_params":{"text":" 你好 x"}`, ""},
		{"conflicting_aliases", `"prompt":"y","input":"x"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-tts", "{}", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var req struct {
					Params struct{ Text, Speaker string } `json:"req_params"`
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Params.Text != tc.want || tc.name == "speaker" && req.Params.Speaker != "demo" {
					t.Error("outbound text or speaker changed")
				}
				w.Header().Set("Content-Type", "audio/mpeg")
				_, _ = w.Write(silentFrames(1))
			})
			g.audioRule(t, "volcengine_tts")
			resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(`{"model":"alias",`+tc.fields+"}"))
			_, _ = io.Copy(io.Discard, resp.Body)
			if tc.want == "" {
				if resp.StatusCode != 400 || calls.Load() != 0 {
					t.Fatalf("ambiguous text status=%d calls=%d", resp.StatusCode, calls.Load())
				}
				g.checkCost(t, "0")
			} else {
				if resp.StatusCode != 200 || calls.Load() != 1 {
					t.Fatalf("known text status=%d calls=%d", resp.StatusCode, calls.Load())
				}
				g.checkCost(t, "0.000075")
			}
		})
	}
}

func TestM12InvalidSpeechMedia(t *testing.T) {
	for _, tc := range []struct{ name, path, ct, body string }{
		{"json", mediaSpeechPath, "application/json", `{"success":false,"code":0,"data":"%s"}`},
		{"events", mediaSpeechPath, "text/event-stream", "data: {\"success\":false,\"data\":\"%s\"}\n\ndata: [DONE]\n\n"},
		{"cancelled", mediaSpeechPath, "text/event-stream", "data: {\"status\":\"cancelled\",\"data\":\"%s\"}\n\ndata: [DONE]\n\n"},
		{"native-junk", nativeSpeechPath, "text/event-stream", "data: {\"data\":\"%s\"}\n\ndata: [DONE]\n\n"},
		{"native-buffered", nativeSpeechPath, "application/json", `{"code":0,"data":"%s"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			media := silentFrames(1)
			if tc.path == nativeSpeechPath {
				media = []byte("not a valid frame")
			}
			g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("sse"), func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.ct)
				_, _ = fmt.Fprintf(w, tc.body, base64.StdEncoding.EncodeToString(media))
			})
			g.audioRule(t, "volcengine_tts")
			resp := g.post(t, t.Context(), tc.path, "application/json", []byte(mediaSpeechBody))
			got, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != 502 || bytes.Contains(got, []byte("[DONE]")) {
				t.Errorf("invalid media escaped status=%d", resp.StatusCode)
			}
			g.checkCost(t, "0")
		})
	}
}

func TestM12WAVChunks(t *testing.T) {
	for _, name := range []string{"ancillary", "truncated", "no-data", "no-fmt", "zero-align", "missing-padding"} {
		t.Run(name, func(t *testing.T) {
			media := sampleWAV()
			switch name {
			case "ancillary", "missing-padding":
				junk := []byte("JUNK\x01\x00\x00\x00z\x00")
				if name == "missing-padding" {
					junk = junk[:9]
				}
				media = append(media[:36:36], append(junk, media[36:]...)...)
				binary.LittleEndian.PutUint32(media[4:], uint32(len(media)-8))
			case "truncated":
				binary.LittleEndian.PutUint32(media[40:], 192)
			case "no-data":
				copy(media[36:], "JUNK")
			case "no-fmt":
				copy(media[12:], "JUNK")
			case "zero-align":
				binary.LittleEndian.PutUint16(media[32:], 0)
			}
			g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("wav"), func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "audio/wav")
				_, _ = w.Write(media)
			})
			resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(`{"model":"alias","input":"ok","response_format":"wav"}`))
			got, _ := io.ReadAll(resp.Body)
			if name == "ancillary" {
				if resp.StatusCode != 200 || !bytes.Equal(got, media) {
					t.Error("valid padded ancillary chunk lost")
				}
				g.checkCost(t, "0.00003")
				return
			}
			if resp.StatusCode != 502 {
				t.Errorf("invalid audio status=%d", resp.StatusCode)
			}
			g.checkCost(t, "0")
		})
	}
}

func TestM12NativeCodec(t *testing.T) {
	split := base64.StdEncoding.EncodeToString(sampleWAV())
	reply := fmt.Sprintf("data: {\"data\":%q}\n\ndata: {\"data\":%q}\n\ndata: [DONE]\n\n", split[:11], split[11:])
	g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("sse"), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, reply)
	})
	resp := g.post(t, t.Context(), nativeSpeechPath, "application/json", []byte(`{"model":"alias","req_params":{"text":"ok","audio_params":{"format":"wav"}}}`))
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(got) != reply {
		t.Fatalf("native WAV not preserved status=%d", resp.StatusCode)
	}
	g.checkCost(t, "0.00003")
}

func postSpeechJSON(t *testing.T, g *mediaGateway, path, body, selector string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, g.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+mediaTestKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if selector != "" {
		req.Header.Set("X-Api-Resource-Id", selector)
	}
	resp, err := g.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

func TestM12MappedResource(t *testing.T) {
	for _, tc := range []struct {
		name, path, input, selector string
		status                      int
	}{
		{"body", mediaSpeechPath, mediaSpeechBody, "", 200},
		{"header_alias", mediaSpeechPath, mediaSpeechBody, "alias", 200},
		{"native_header", nativeSpeechPath, `{"req_params":{"text":"你好","speaker":"a"}}`, "alias", 200},
		{"conflict", mediaSpeechPath, mediaSpeechBody, "other", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("sse"), func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("X-Api-Resource-Id") != "fixture-tts" {
					t.Error("mapped resource missing")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"data\":%q}\n\ndata: [DONE]\n\n", base64.StdEncoding.EncodeToString(silentFrames(1)))
			})
			g.audioRule(t, "volcengine_tts")
			if tc.path == nativeSpeechPath {
				if err := g.DB.Exec(`UPDATE forward_rules SET config_json=replace(config_json,'/v1/audio/speech','/api/v3/tts/unidirectional/sse')`).Error; err != nil {
					t.Fatal(err)
				}
			}
			resp, _ := postSpeechJSON(t, g, tc.path, tc.input, tc.selector)
			expected, cost := int32(1), "0.00003"
			if tc.status == 400 {
				expected, cost = 0, "0"
			}
			if resp.StatusCode != tc.status || calls.Load() != expected {
				t.Fatalf("status=%d calls=%d", resp.StatusCode, calls.Load())
			}
			g.checkCost(t, cost)
		})
	}
}

func TestM12EffectiveGeneration(t *testing.T) {
	const (
		gen10     = "volcengine_audio_gen"
		gen15     = "volcengine_ark_audio"
		ok        = `{"id":"fixture","content":{"audios":[{"url":"https://fixture.invalid/a"}]}}`
		failed    = `{"id":"fixture","content":{"status":"failed","audios":[{"url":"https://fixture.invalid/a"}]}}`
		failedRow = `{"id":"fixture","content":{"audios":[{"status":"failed","url":"https://fixture.invalid/a"}]}}`
	)
	for _, tc := range []struct {
		name, target, fields, reply, wire string
		status                            int
	}{
		{"native_10", gen10, `"text_prompt":"abcdefghij"`, ok, `"text_prompt":"abcdefghij"`, 200},
		{"native_format_10", gen10, `"text_prompt":"abcdefghij","audio_config":{"format":"flac"}`, ok, `"format":"flac"`, 200},
		{"text_parts_10", gen10, `"content":[{"type":"text","text":"abcdefghij"}]`, ok, `"text_prompt":"abcdefghij"`, 200},
		{"signed_speed_10", gen10, `"input":"abcdefghij","speech_rate":-20`, ok, `"speech_rate":-20`, 200},
		{"explicit_config_10", gen10, `"input":"abcdefghij","loudness_rate":12,"audio_config":{"loudness_rate":-5}`, ok, `"loudness_rate":-5`, 200},
		{"pitch_limit_10", gen10, `"input":"abcdefghij","pitch_rate":20`, ok, `"pitch_rate":12`, 200},
		{"conflict_10", gen10, `"text_prompt":"abcdefghij","input":"x"`, ok, "", 400},
		{"agree_10", gen10, `"text_prompt":"abcdefghij","input":"abcdefghij","response_format":"wav"`, ok, `"format":"wav"`, 200},
		{"single_15", gen15, `"input":"abcdefghij"`, ok, `"text":"abcdefghij"`, 200},
		{"multiple_15", gen15, `"content":[{"type":"text","text":" abc "},{"type":"text","text":"中文def"}]`, ok, `"text":" abc "`, 200},
		{"conflict_15", gen15, `"input":"x","content":[{"type":"text","text":"abcdefghij"}]`, ok, "", 400},
		{"extra_image", gen15, `"input":"abcdefghij","references":[{"image_url":"https://fixture.invalid/2"},{"image_url":"https://fixture.invalid/1"}]`, ok, "", 400},
		{"extra_audio", gen15, `"input":"abcdefghij","audio_urls":["a","b","c","d","e","f","g"]`, ok, "", 400},
		{"extra_video", gen15, `"input":"abcdefghij","video_urls":["a","b"]`, ok, "", 400},
		{"lost_ref", gen15, `"input":"abcdefghij","references":[{"invalid":true}]`, ok, "", 400},
		{"valid_refs", gen15, `"input":"abcdefghij","references":[{"audio_url":"https://fixture.invalid/2"},{"audio_url":"https://fixture.invalid/1"}]`, ok, `"url":"https://fixture.invalid/2"`, 200},
		{"unsupported_format", gen15, `"input":"abcdefghij","response_format":"flac"`, ok, "", 400},
		{"format_conflict", gen15, `"input":"abcdefghij","response_format":"wav","audio_config":{"format":"mp3"}`, ok, "", 400},
		{"content_pending", gen15, `"input":"abcdefghij"`, strings.Replace(failed, "failed", "pending", 1), "", 502},
		{"content_failure", gen15, `"input":"abcdefghij"`, failed, "", 502},
		{"audio_failure", gen15, `"input":"abcdefghij"`, failedRow, "", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-tts", "{}", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				b, _ := io.ReadAll(r.Body)
				if !bytes.Contains(b, []byte(tc.wire)) {
					t.Error("mapped generation input missing")
				}
				if tc.name == "valid_refs" && bytes.Index(b, []byte(tc.wire)) >= bytes.Index(b, []byte(`"url":"https://fixture.invalid/1"`)) {
					t.Error("references reordered or lost")
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.reply)
			})
			g.audioRule(t, tc.target)
			if err := g.DB.Exec(`UPDATE forward_rules SET config_json=replace(config_json,'/api/v3/tts/unidirectional/sse','/api/v3/contents/generations')`).Error; err != nil {
				t.Fatal(err)
			}
			resp, _ := postSpeechJSON(t, g, mediaSpeechPath, `{"model":"alias",`+tc.fields+`}`, "")
			expected := int32(1)
			if tc.status == 400 {
				expected = 0
			}
			if resp.StatusCode != tc.status || calls.Load() != expected {
				t.Fatalf("status=%d calls=%d", resp.StatusCode, calls.Load())
			}
			if tc.status != 200 {
				g.checkCost(t, "0")
				return
			}
			g.checkCost(t, "0.00015")
			var h struct{ Amount, CapturedAmount string }
			if err := g.DB.Table("ledger_holds").First(&h).Error; err != nil || h.Amount != "0.00015" || h.CapturedAmount != h.Amount {
				t.Fatalf("hold=%+v err=%v", h, err)
			}
		})
	}
}

func TestM12NoImplicitSSETerminal(t *testing.T) {
	prefix := fmt.Sprintf("data: {\"data\":%q}\n\n", base64.StdEncoding.EncodeToString(silentFrames(1)))
	g := newMediaGateway(t, "openai", "fixture-tts", speechGrant("sse"), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, prefix)
		w.(http.Flusher).Flush()
		io.WriteString(w, "data: [DONE]\n")
	})
	resp := g.post(t, t.Context(), nativeSpeechPath, "application/json", []byte(mediaSpeechBody))
	got, _ := io.ReadAll(resp.Body)
	if string(got) != prefix || resp.Trailer.Get(speechTrailer) != "incomplete" {
		t.Fatalf("implicit terminal delivered: %q", resp.Trailer.Get(speechTrailer))
	}
	g.checkCost(t, "0")
}

// Offline silence, two FLAC frames and five Opus packets. The prefixes
// through the metadata are real streams stopped before the first sample.
func TestM12ContainerDelivery(t *testing.T) {
	for _, tc := range []struct {
		format   string
		metadata int
		encoded  string
	}{
		{"flac", 92, "ZkxhQwAAACIEgASAAAALAAAMA+gA8AAABQCjcUkvFsCUBQdDWQlgPv6IhAAALg0AAABMYXZmNjIuMTIuMTAxAQAAABUAAABlbmNvZGVyPUxhdmY2Mi4xMi4xMDH/+DUIAAMAAABqRP/4ZQgBf5oAAABgGw=="},
		{"opus", 137, "T2dnUwACAAAAAAAAAADQ0KAcAAAAAMjpTg0BE09wdXNIZWFkAQE4AYA+AAAAAABPZ2dTAAAAAAAAAAAAANDQoBwBAAAAFCL6MQE+T3B1c1RhZ3MNAAAATGF2ZjYyLjEyLjEwMQEAAAAdAAAAZW5jb2Rlcj1MYXZjNjIuMjguMTAxIGxpYm9wdXNPZ2dTAAQ4EAAAAAAAANDQoBwCAAAAUhYiNgUDAwMDA7j//rj//rj//rj//rj//g=="},
	} {
		valid, err := base64.StdEncoding.DecodeString(tc.encoded)
		if err != nil {
			t.Fatal(err)
		}
		corrupt := bytes.Clone(valid)
		corrupt[len(corrupt)-3] ^= 1
		for _, v := range []struct {
			name   string
			body   []byte
			status int
		}{
			{"complete", valid, 200},
			{"metadata", valid[:tc.metadata], 502},
			{"truncated", valid[:len(valid)-1], 502},
			{"damaged", corrupt, 502},
			{"junk", append(bytes.Clone(valid), 1), 502},
		} {
			t.Run(tc.format+"_"+v.name, func(t *testing.T) {
				g := newMediaGateway(t, "openai", "fixture-tts", speechGrant(tc.format), func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", audioMIMEType(tc.format))
					_, _ = w.Write(v.body)
				})
				in := fmt.Sprintf(`{"model":"alias","input":"hello","response_format":%q}`, tc.format)
				resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(in))
				b, _ := io.ReadAll(resp.Body)
				if resp.StatusCode != v.status {
					t.Fatalf("status=%d, want %d", resp.StatusCode, v.status)
				}
				if v.status == 200 {
					if !bytes.Equal(b, v.body) || resp.Trailer.Get(speechTrailer) != "complete" {
						t.Fatal("complete media changed")
					}
					g.checkCost(t, "0.000075")
				} else {
					g.checkCost(t, "0")
				}
			})
		}
	}
}

func TestM12SpeechFormats(t *testing.T) {
	for _, tc := range []struct {
		name, params, format string
		status               int
	}{
		{"partial", `"response_format":"wav","req_params":{"speaker":"test"}`, "wav", 200},
		{"preserve", `"output_format":"wav","req_params":{"audio_params":{"sample_rate":16000}}`, "wav", 200},
		{"conflict", `"response_format":"wav","req_params":{"audio_params":{"format":"mp3"}}`, "wav", 400},
		{"top_conflict", `"response_format":"wav","output_format":"mp3"`, "wav", 400},
		{"malformed", `"response_format":"wav","req_params":{"audio_params":"mp3"}`, "wav", 400},
		{"missing_events", `"stream_format":"sse"`, "sse", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "fixture-tts", speechGrant(tc.format), func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				b, _ := io.ReadAll(r.Body)
				if tc.status == 200 && (!bytes.Contains(b, []byte(`"format":"wav"`)) || !bytes.Contains(b, []byte(`"speaker":"test"`)) || tc.name == "preserve" && !bytes.Contains(b, []byte(`"sample_rate":16000`))) {
					t.Error("missing native parameters")
				}
				audio := sampleWAV()
				if tc.format == "sse" {
					audio = silentFrames(1)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"code":0,"data":%q}`, base64.StdEncoding.EncodeToString(audio))
			})
			g.audioRule(t, "volcengine_tts")
			resp := g.post(t, t.Context(), mediaSpeechPath, "application/json", []byte(`{"model":"alias","input":"hello","voice":"test",`+tc.params+"}"))
			b, _ := io.ReadAll(resp.Body)
			if tc.status == 400 {
				checkNoMediaDispatch(t, g, resp.StatusCode, calls.Load())
				return
			}
			if calls.Load() != 1 || resp.StatusCode != tc.status {
				t.Fatalf("status=%d calls=%d", resp.StatusCode, calls.Load())
			}
			if tc.status == 502 {
				g.checkCost(t, "0")
				return
			}
			if !bytes.Equal(b, sampleWAV()) {
				t.Fatal("audio altered")
			}
			g.checkCost(t, "0.000075")
		})
	}
}

func TestM12MediaRouteOptions(t *testing.T) {
	for _, action := range []string{"variations", "translations"} {
		for _, layout := range []string{"mixed", "unsupported_only"} {
			t.Run(action+"/"+layout, func(t *testing.T) {
				grant := `{"media_capabilities":[{"org_id":1,"provider":"openai","model":"supported","config_id":0,"adapter":"images-v1","action":"variations","input":"json-url","output":"url","enabled":true}]}`
				url, ct, price := "/v1/images/variations", "application/json", "0.04"
				body := []byte(`{"model":"alias","image":"https://assets.invalid/input"}`)
				if action == "translations" {
					grant = `{"media_capabilities":[{"org_id":1,"provider":"openai","model":"supported","config_id":0,"adapter":"stt-v1","action":"translations","input":"multipart","output":"vtt","enabled":true}]}`
					url, price = "/v1/audio/translations", "0.006"
					var buf bytes.Buffer
					w := multipart.NewWriter(&buf)
					if w.WriteField("model", "alias") != nil || w.WriteField("response_format", "vtt") != nil {
						t.Fatal("multipart fields")
					}
					p, err := w.CreateFormFile("file", "source.wav")
					if err != nil {
						t.Fatal(err)
					}
					if _, err = p.Write(sampleWAV()); err != nil {
						t.Fatal(err)
					}
					if err = w.Close(); err != nil {
						t.Fatal(err)
					}
					ct, body = w.FormDataContentType(), buf.Bytes()
				}
				var n atomic.Int32
				g := newMediaGateway(t, "openai", "plain", "{}", func(w http.ResponseWriter, r *http.Request) {
					n.Add(1)
					if action == "translations" {
						if r.FormValue("model") != "supported" || r.FormValue("response_format") != "vtt" {
							t.Error("wrong transcription route")
						}
						w.Header().Set("Content-Type", "text/vtt")
						io.WriteString(w, "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nHi\n")
						return
					}
					var req struct{ Model string }
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "supported" {
						t.Error("wrong image route")
					}
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"data":[{"url":"https://assets.invalid/output"}]}`)
				})
				if layout != "unsupported_only" {
					enc, err := g.Keyring.Encrypt("synthetic-second")
					if err != nil {
						t.Fatal(err)
					}
					if err = g.DB.Exec(`INSERT INTO channels(id,name,provider,base_url,credential_enc,models,priority,model_mapping,config_json) SELECT 2,'capable',provider,base_url,?,models,-1,'{"alias":"supported"}',? FROM channels WHERE id=1`, enc, grant).Error; err != nil {
						t.Fatal(err)
					}
				}
				resp := g.post(t, t.Context(), url, ct, body)
				_, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				if layout == "unsupported_only" {
					checkNoMediaDispatch(t, g, resp.StatusCode, n.Load())
					return
				}
				if resp.StatusCode != 200 || n.Load() != 1 {
					t.Fatalf("status=%d requests=%d", resp.StatusCode, n.Load())
				}
				g.checkCost(t, price)
			})
		}
	}
}
