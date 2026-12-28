package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// The E05 inventory records model identifiers, not grants. Run each listed
// model/service pair against an explicitly configured, offline-only channel.
func TestE05VendorAlibabaImageInventory(t *testing.T) {
	const wan = `wan2.7-image-pro wan2.7-image wan2.6-image wan2.6-t2i`
	const qwen = `qwen-image qwen-image-plus qwen-image-max qwen-image-2.0 qwen-image-2.0-pro
	qwen-image-3.0 qwen-image-3.0-pro qwen-image-edit qwen-image-edit-plus qwen-image-edit-max z-image-turbo
	qwen-image-plus-2026-01-09 qwen-image-max-2025-12-30 qwen-image-2.0-2026-03-03
	qwen-image-2.0-pro-2026-03-03 qwen-image-2.0-pro-2026-04-22 qwen-image-2.0-pro-2026-06-22
	qwen-image-edit-plus-2025-10-30 qwen-image-edit-plus-2025-12-15 qwen-image-edit-max-2026-01-16`
	const t2i = `wan2.5-t2i-preview wan2.2-t2i-flash wan2.2-t2i-plus wanx2.1-t2i-turbo wanx2.1-t2i-plus wanx2.0-t2i-turbo`
	const i2i = `wan2.5-i2i-preview wanx2.1-imageedit`
	type example struct{ path, model string }
	var examples []example
	for _, g := range []struct{ path, models string }{{aliMulti, wan + " " + qwen}, {aliImage, wan}, {aliTextImage, t2i}, {aliEditImage, i2i}} {
		for _, model := range strings.Fields(g.models) {
			examples = append(examples, example{g.path, model})
		}
	}
	models := strings.Fields(wan + " " + qwen + " " + t2i + " " + i2i)
	slices.Sort(models)
	if len(slices.Compact(models)) != 32 || len(examples) != 36 {
		t.Fatal("unexpected E05 inventory cardinality")
	}
	var current atomic.Value
	var posts, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tc := current.Load().(example)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "POST" {
			raw, _ := io.ReadAll(req.Body)
			var payload struct {
				Model string
				Input map[string]any
			}
			if json.Unmarshal(raw, &payload) != nil || payload.Model != tc.model || req.URL.Path != tc.path || !strings.Contains(string(raw), `"n":1`) {
				t.Error("native request changed")
			}
			if tc.model == "wan2.5-i2i-preview" && payload.Input["images"] == nil || tc.model == "wanx2.1-imageedit" && payload.Input["base_image_url"] == nil {
				t.Error("editing input missing")
			}
			n := posts.Add(1)
			if tc.path != aliMulti {
				if req.Header.Get("X-DashScope-Async") != "enable" {
					t.Error("missing asynchronous operation")
				}
				fmt.Fprintf(w, `{"output":{"task_id":"private-family-%d","task_status":"PENDING"}}`, n)
				return
			}
		} else {
			polls.Add(1)
			if req.URL.Path != fmt.Sprintf("%sprivate-family-%d", aliQuery, posts.Load()) {
				t.Error("wrong owner or polling operation")
			}
		}
		data := `"choices":[{"message":{"role":"assistant","content":[{"image":"https://cdn.invalid/output"}]}}]`
		if tc.path == aliTextImage || tc.path == aliEditImage {
			data = `"results":[{"url":"https://cdn.invalid/output"}]`
		}
		fmt.Fprintf(w, `{"request_id":"private-response","output":{"task_status":"SUCCEEDED",%s},"usage":{"image_count":1}}`, data)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	setupMediaProvider(t, r, "dashscope")
	active := map[string]map[string]int{}
	for _, name := range models {
		mediaSQL(t, r.db, `INSERT INTO model_prices(model,image_usd) VALUES(?,0.035) ON CONFLICT(model) DO UPDATE SET image_usd=excluded.image_usd`, name)
		active[name] = map[string]int{"create_rpm": 100}
	}
	r.policy["models"] = active
	r.configure(t)
	mediaSQL(t, r.db, "UPDATE channels SET models=? WHERE name='ark'", strings.Join(models, ","))
	exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
		initial, poll := posts.Load(), polls.Load()
		for _, tc := range examples {
			t.Run(strings.TrimPrefix(tc.path, aliBase)+"/"+tc.model, func(t *testing.T) {
				current.Store(tc)
				input := `{"messages":[{"role":"user","content":[{"text":"train"}]}]}`
				switch {
				case tc.path == aliTextImage:
					input = `{"prompt":"train"}`
				case tc.model == "wan2.5-i2i-preview":
					input = `{"prompt":"train","images":["https://cdn.invalid/1"]}`
				case tc.model == "wanx2.1-imageedit":
					input = `{"function":"description_edit","prompt":"train","base_image_url":"https://cdn.invalid/1"}`
				case tc.model == "wan2.6-image" || strings.Contains(tc.model, "-edit"):
					input = aliMessages
				}
				body := fmt.Sprintf(`{"model":%q,"input":%s,"parameters":{"n":1}}`, tc.model, input)
				got := aliHTTP(t, base, "POST", "/ali"+tc.path, r.key, body, nil, 200)
				if tc.path == aliMulti {
					if !strings.Contains(string(got), `"image":"https://cdn.invalid/output"`) {
						t.Fatal("missing sync image")
					}
					return
				}
				id, _ := aliOutput(t, got, "PENDING")
				r.other.srv.taskService.PollOnce(t.Context())
				final := aliHTTP(t, base, "GET", "/alibaba"+aliQuery+id, r.key, "", nil, 200)
				aliOutput(t, final, "SUCCEEDED")
				assertAliCost(t, r, id, "image", "0.035", "0.035", 1)
			})
		}
		if posts.Load()-initial != 36 || polls.Load()-poll != 12 {
			t.Error("unexpected model replay")
		}
		waitFor(t, func() bool {
			var count int
			return r.peer.Raw(`SELECT count(*) FROM logs WHERE org_id=? AND modality='image' AND cost_usd=0.035 AND completion_tokens=1`, r.org).Scan(&count).Error == nil && int32(count) == posts.Load()
		}, true)
		assertAliAccount(t, r)
	})
}
