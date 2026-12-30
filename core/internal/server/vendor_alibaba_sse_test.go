package server

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const aliStreamBody = `{"model":"seedance-test","input":` + aliMessages + `,"parameters":{"enable_interleave":true,"stream":true,"max_images":3}}`

func aliStreamEvent(part, reason string) string {
	return fmt.Sprintf("id:private-attempt\nevent:result\n:HTTP_STATUS/200\ndata:"+`{"request_id":"private-result","output":{"finished":true,"choices":[{"finish_reason":%q,"message":{"role":"assistant","content":[%s]}}]},"usage":{"image_count":3}}`+"\n\n", reason, part)
}

func TestE05VendorAlibabaSSE(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != aliMulti || r.Header.Get("X-DashScope-Sse") != "enable" || r.Header.Get("X-DashScope-Async") != "" || !strings.Contains(string(b), `"stream":true`) {
			t.Error("upstream SSE dialect changed")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		fmt.Fprint(w, aliStreamEvent(`{"type":"text","text":"first"}`, "null"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		case <-time.After(3 * time.Second):
			t.Error("first frame buffered until EOF")
			return
		}
		fmt.Fprint(w, aliStreamEvent(`{"type":"image","image":"https://cdn.invalid/1"}`, "null"))
		fmt.Fprint(w, aliStreamEvent(`{"text":"second"}`, "null"))
		fmt.Fprint(w, aliStreamEvent(`{"image":"https://cdn.invalid/2"}`, "null"))
		fmt.Fprint(w, aliStreamEvent(`{"text":"done"}`, "stop"))
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 100)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	fid, _ := createTestForwardRule(t, r.app, "native stream", "aliyun", "图片", map[string]any{"target_type": "dashscope_image", "auth_type": "bearer", "path_passthrough": []string{aliMulti}})
	mediaSQL(t, r.db, "UPDATE channels SET default_forward_rule_id=? WHERE name='ark'", fid)
	exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes {
			t.Run("stream"+prefix, func(t *testing.T) {
				path := prefix + aliMulti
				before := hits.Load()
				aliHTTP(t, base, "POST", path, r.key, aliStreamBody, map[string]string{"X-DashScope-Sse": "enable", "X-DashScope-Async": "enable"}, 400)
				req, _ := http.NewRequestWithContext(t.Context(), "POST", base+path, strings.NewReader(aliStreamBody))
				req.Header.Set("Authorization", "Bearer "+r.key)
				req.Header.Set("X-DashScope-Sse", "enable")
				req.Header.Set("Content-Type", "application/json")
				client := http.Client{Timeout: 8 * time.Second}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
					t.Fatalf("stream response status=%d type=%s", resp.StatusCode, resp.Header.Get("Content-Type"))
				}
				buf := bufio.NewReader(resp.Body)
				var first strings.Builder
				for {
					line, err := buf.ReadString('\n')
					if err != nil {
						t.Fatal(err)
					}
					first.WriteString(line)
					if strings.TrimSpace(line) == "" {
						break
					}
				}
				if !strings.Contains(first.String(), `"text":"first"`) {
					t.Fatal("first delta lost")
				}
				select {
				case release <- struct{}{}:
				case <-time.After(2 * time.Second):
					t.Fatal("upstream not waiting")
				}
				tail, err := io.ReadAll(buf)
				raw := first.String() + string(tail)
				if err != nil || strings.Contains(raw, "private-") || strings.Count(raw, "event:result") != 5 || strings.Contains(raw, "event:error") || strings.Contains(raw, `"image_count":3`) || !strings.Contains(raw, `"image_count":2`) || !strings.Contains(raw, `"finish_reason":"stop"`) || strings.Index(raw, "/1") > strings.Index(raw, "second") || strings.Index(raw, "/2") < strings.Index(raw, "second") {
					t.Fatal("wrong interleaved stream, terminal marker or count")
				}
				if hits.Load() != before+1 {
					t.Error("stream re-dispatched")
				}
				assertAliSyncCharges(t, r, int(hits.Load()), 2, "0.07")
			})
		}
	})
}

func TestE05VendorAlibabaSSEOutcomes(t *testing.T) {
	var hits, mode atomic.Int32
	frame := aliStreamEvent(`{"image":"https://cdn.invalid/1"}`, "null")
	end := "event:error\ndata:" + `{"request_id":"private-id","code":"DataInspectionFailed","message":"private-error https://cdn.invalid/1?sig=private"}` + "\n\n"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if mode.Load() == 4 {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"request_id":"private-json","output":{"choices":[{"message":{"content":[{"image":"https://cdn.invalid/fallback"}]}}]}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch mode.Load() {
		case 0:
			fmt.Fprint(w, end)
		case 1:
			fmt.Fprint(w, frame, end)
		case 2:
			fmt.Fprint(w, frame)
		case 3:
			fmt.Fprint(w, frame, aliStreamEvent(`{"image":"https://cdn.invalid/2"}`, "stop"))
		}
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 100)
	setupMediaProvider(t, r, "ali")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'`)
	billed := 0
	for i := range 5 {
		mode.Store(int32(i))
		exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
			before := hits.Load()
			body := strings.Replace(aliStreamBody, `"max_images":3`, `"max_images":1`, 1)
			raw := string(aliHTTP(t, base, "POST", "/ali"+aliMulti, r.key, body, map[string]string{"X-DashScope-Sse": "enable"}, 200))
			if i == 4 {
				if !strings.Contains(raw, "/fallback") || !strings.Contains(raw, `"image_count":1`) {
					t.Error("JSON fallback lost")
				}
			} else if strings.Count(raw, "event:error") != 1 || strings.Contains(raw, `"finish_reason":"stop"`) || strings.Contains(raw, "/2") || i > 0 && !strings.Contains(raw, "/1") {
				t.Error("unsafe stream error or invalid terminal")
			}
			if hits.Load() != before+1 {
				t.Fatal("stream repeated")
			}
			if i > 0 {
				billed++
			}
			assertAliSyncCharges(t, r, billed, 1, "0.035")
		})
	}
}
