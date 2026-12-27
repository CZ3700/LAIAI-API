package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type hostProof struct {
	Transport string `json:"transport"`
	Method    string `json:"method"`
	Reference string `json:"reference"`
	Action    string `json:"action"`
	Scenario  string `json:"case"`
	HTTP      int    `json:"http"`
	Result    string `json:"result"`
	Calls     int    `json:"calls"`
	Captures  int    `json:"captured"`
	Releases  int    `json:"released"`
}

func (p hostProof) emit(t *testing.T) {
	t.Helper()
	if p.Transport == "gateway" {
		p.Transport = "gin"
	}
	if p.Transport != "gin" && p.Transport != "caddy" {
		t.Fatalf("unknown transport %s", p.Transport)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("HOST_CASE %s", raw)
}

func hostProofOptIn(t *testing.T) {
	t.Helper()
	if os.Getenv("LAIAI_TEST_HOST_MATRIX") != "1" {
		t.Skip("run scripts/relay-conformance/host/run.py")
	}
	if os.Getenv("LAIAI_TEST_CADDY") != "1" {
		t.Fatal("host evidence requires both transports")
	}
}

type hostTotals struct {
	Captures, Releases, Open int
	Balanced                 bool
}

func hostLedger(t *testing.T, r *mediaRig) hostTotals {
	t.Helper()
	return waitForHostLedger(t, r, 0, 0, 0)
}

// A socket may expose its terminal event immediately before the settlement
// commits. Observe the ledger from the second pool, without holding a lock.
func waitForHostLedger(t *testing.T, r *mediaRig, minCaptures, minReleases int, timeout time.Duration) hostTotals {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var s hostTotals
		err := r.peer.Raw(`SELECT
      (SELECT count(*) FROM ledger_journal WHERE kind='capture') AS captures,
      (SELECT count(*) FROM ledger_holds WHERE status=2) AS releases,
      (SELECT count(*) FROM ledger_holds WHERE status=0) AS open,
      NOT EXISTS (SELECT 1 FROM ledger_accounts WHERE held_amount<>0)
      AND (SELECT coalesce(sum(captured_amount),0) FROM ledger_holds)=
          (SELECT coalesce(sum(used_amount),0) FROM api_keys)
      AS balanced`).Scan(&s).Error
		if err == nil && s.Balanced && s.Open == 0 && s.Captures >= minCaptures && s.Releases >= minReleases {
			return s
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("unsettled ledger %+v err=%v", s, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func hostSend(t *testing.T, target, method, path, key, mime string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if path == "/v1/messages" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	req.Header.Set("Content-Type", mime)
	req.Header.Set("Cookie", "x=client-private")
	resp, err := (&http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	prefix := "log_"
	if strings.HasPrefix(path, "/v1/images/") || strings.HasPrefix(path, "/v1/audio/") || (method == "POST" && strings.HasPrefix(path, "/v1/videos")) {
		prefix = "tsk_"
	}
	if err != nil || !strings.HasPrefix(resp.Header.Get("X-Request-ID"), prefix) || bytes.Contains(raw, []byte("private-")) || bytes.Contains(raw, []byte("sk-upstream-secret")) {
		t.Fatalf("untraceable or malformed reply %s http=%d err=%v", path, resp.StatusCode, err)
	}
	return resp.StatusCode, raw
}

type hostJSONCase struct{ ref, path, upstream, body, response, invalid, marker string }

func standardJSONCases() []hostJSONCase {
	const embedding = `{"data":[{"index":0,"embedding":[0.5,0.25]}],"usage":{"prompt_tokens":2,"total_tokens":2}}`
	const emptyVector = `{"data":[{"index":0,"embedding":[]}]}`
	const bad = `{"error":{"message":"private-failure"}}`
	return []hostJSONCase{
		{"/v1/completions", "", "", legacyPrompt, legacyResult, `{"choices":[{"message":{"content":"wrong"},"index":0}]}`, `"text":"hello"`},
		{"/v1/edits", "", "", `{"model":"test-model","input":"hi","instruction":"edit"}`, `{"object":"edit","choices":[{"index":0,"text":"edited"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`, bad, `"text":"edited"`},
		{"/v1/moderations", "", "", `{"model":"test-model","input":["a","b"]}`, modResult, `{"results":[{"flagged":false}]}`, `"flagged":true`},
		{"/v1/alpha/search", "", "", `{"model":"test-model","commands":{"search_query":[{"q":"news"}]}}`, toolSearch, bad, `"future_field":9007199254740993`},
		{"/v1/tools/search", "", "", `{"query":"sample","type":"text"}`, toolSearch, bad, "https://source.invalid/z"},
		{"/v1/tools/fetch", "", "", `{"url":"https://never-dial.invalid/private","model":"bypass"}`, `{"title":"Test","content":"# Example","source":"https://source.invalid/z"}`, `{}`, "https://source.invalid/z"},
		{"/v1/embeddings", "", "", `{"model":"test-model","input":"example"}`, embedding, emptyVector, `[0.5,0.25]`},
		{"/v1/engines/:model/embeddings", "/v1/engines/test-model/embeddings", "/v1/embeddings", `{"input":"example"}`, embedding, emptyVector, `[0.5,0.25]`},
		{"/v1/rerank", "", "", `{"model":"test-model","query":"q","documents":["example"]}`, `{"results":[{"index":0,"relevance_score":0.7}],"usage":{"total_tokens":25}}`, `{"results":[{"index":1,"relevance_score":0.5}]}`, `"relevance_score":0.7`},
		{"/v1/chat/completions", "", "", `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`, `{"id":"chatcmpl-x","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22}}`, bad, `"content":"done"`},
	}
}

type hostJSONWire struct {
	target, response string
}

func TestE05HostJSON(t *testing.T) {
	hostProofOptIn(t)
	var expected atomic.Pointer[hostJSONWire]
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		fp := expected.Swap(nil)
		var payload map[string]any
		if fp == nil || q.Method != "POST" || fp.target != q.URL.Path || q.URL.RawQuery != "" || q.Header.Get("Authorization") != "Bearer sk-upstream-secret" || q.Header.Get("Cookie") != "" || json.NewDecoder(q.Body).Decode(&payload) != nil || len(payload) == 0 {
			t.Errorf("unexpected dispatch %s %s", q.Method, q.URL.Path)
			w.WriteHeader(400)
			return
		}
		if strings.Contains(q.URL.Path, "/tools/") && payload["model"] != nil {
			t.Error("tool model must not escape routing")
		}
		if q.URL.Path == "/v1/embeddings" && payload["model"] != "test-model" {
			t.Error("bad engine projection")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, fp.response)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	base := up.URL + "/v1"
	setupChannelAndPrice(t, r.app, base)
	configureInventory(t, r.app, r.org, base, true)
	for _, enabled := range []bool{true, false} {
		if !enabled {
			mediaSQL(t, r.db, "UPDATE channels SET status=0")
		}
		app := mediaServer(t, r.peer, "gateway")
		exerciseVendorIngress(t, app, func(t *testing.T, target string) {
			transport := hostPlane(t)
			scenarios := []string{"success", "unauthorized", "upstream_failure"}
			if !enabled {
				scenarios = []string{"unsupported"}
			}
			for _, tc := range standardJSONCases() {
				if tc.path == "" {
					tc.path = tc.ref
				}
				if tc.upstream == "" {
					tc.upstream = tc.path
				}
				for _, scenario := range scenarios {
					t.Run(tc.ref+"/"+scenario, func(t *testing.T) {
						before, total := calls.Load(), hostLedger(t, r)
						key := r.key
						if scenario == "unauthorized" {
							key = ""
						}
						if scenario == "success" || scenario == "upstream_failure" {
							reply := tc.response
							if scenario == "upstream_failure" {
								reply = tc.invalid
							}
							expected.Store(&hostJSONWire{tc.upstream, reply})
						}
						code, raw := hostSend(t, target, "POST", tc.path, key, "application/json", []byte(tc.body))
						after := hostLedger(t, r)
						row := hostProof{transport, "POST", tc.ref, "json", scenario, code, "", int(calls.Load() - before), after.Captures - total.Captures, after.Releases - total.Releases}
						var doc map[string]any
						if expected.Swap(nil) != nil || json.Unmarshal(raw, &doc) != nil {
							t.Fatalf("missing transmission or JSON, code %d", code)
						}
						switch scenario {
						case "success":
							if code != 200 || row.Calls != 1 || row.Captures != 1 || row.Releases != 0 || !bytes.Contains(raw, []byte(tc.marker)) || doc["error"] != nil {
								t.Fatalf("bad delivery %+v", row)
							}
							row.Result = "decoded"
						case "upstream_failure":
							if code != 502 || row.Calls != 1 || row.Captures != 0 || row.Releases != 1 || doc["error"] == nil {
								t.Fatalf("invalid upstream result not rejected %+v", row)
							}
							row.Result = "invalid_upstream"
						default:
							want, releases := 401, 0
							if scenario == "unsupported" {
								want = 503
								// Plain Chat preserves its billing order: it can reserve
								// once, then must release in full before returning.
								if tc.ref == "/v1/chat/completions" {
									releases = 1
								}
							}
							if code != want || row.Calls != 0 || row.Captures != 0 || row.Releases != releases || doc["error"] == nil {
								t.Fatalf("invalid denial %+v", row)
							}
							row.Result = "no_dispatch"
						}
						row.emit(t)
					})
				}
			}
		})
	}
}

func hostPlane(t *testing.T) string {
	name, _, _ := strings.Cut(t.Name()[strings.LastIndex(t.Name(), "/")+1:], "#")
	return name
}
