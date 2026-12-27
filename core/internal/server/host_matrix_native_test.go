package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/testredis"
)

// A wildcard is a route, not an operation. Exercise both versions and each
// supported action with a real downstream decoder and a separate HTTP peer.
type hostNativeCase struct {
	action, ref, path, upstream, body, response, marker string
}

func hostNativeCases(transport string) []hostNativeCase {
	const answer = `{"type":"message","id":"msg_1","role":"assistant","model":"claude-a","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":18,"output_tokens":3}}`
	const compact = `{"id":"cmp_1","object":"response.compaction","output":` + compactWindow + `,"usage":{"input_tokens":200,"output_tokens":10}}`
	id := "resp_" + transport
	response := strings.Replace(protocolResponseOK, "resp_a", id, 1)
	cases := []hostNativeCase{
		{"messages", "/v1/messages", "/v1/messages", "/v1/messages", `{"model":"claude-a","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`, answer, `"text":"answer"`},
		{"responses", "/v1/responses", "/v1/responses", "/responses", `{"model":"test-model","input":"hello","store":true}`, response, `"call_id":"c1"`},
		{"retrieve", "/v1/responses/:response_id", "/v1/responses/" + id, "/responses/" + id, "", response, `"id":"` + id + `"`},
		{"compact", "/v1/responses/compact", "/v1/responses/compact", "/responses/compact", `{"model":"test-model","input":"summarize"}`, compact, `"type":"compaction"`},
	}
	for _, version := range []string{"v1", "v1beta"} {
		for _, action := range []string{"generateContent", "streamGenerateContent", "countTokens"} {
			path := "/" + version + "/models/g-model:" + action
			response, marker := gemOne, `"text":"ok"`
			switch action {
			case "streamGenerateContent":
				path += "?alt=sse"
			case "countTokens":
				response, marker = `{"totalTokens":197,"private":"upstream-private"}`, `"totalTokens":197`
			}
			cases = append(cases, hostNativeCase{action, "/" + version + "/models/*path", path, path, gemPlain, response, marker})
		}
	}
	return cases
}

type hostNativeExchange struct {
	tc        hostNativeCase
	method    string
	malformed bool
}

func (x hostNativeExchange) serve(t *testing.T, w http.ResponseWriter, req *http.Request) {
	t.Helper()
	tc := x.tc
	var in map[string]any
	if req.Method != x.method || req.URL.RequestURI() != tc.upstream || req.Header.Get("Cookie") != "" || (x.method == "POST" && json.NewDecoder(req.Body).Decode(&in) != nil) {
		t.Errorf("bad %s dispatch %s %s", tc.action, req.Method, req.URL.RequestURI())
	}
	auth := req.Header.Get("Authorization")
	switch tc.action {
	case "messages":
		if req.Header.Get("x-api-key") != "synthetic-upstream" || auth != "" || req.Header.Get("anthropic-version") != "2023-06-01" || in["model"] != "claude-a" || in["max_tokens"] != float64(64) {
			t.Error("messages envelope changed")
		}
	case "countTokens", "generateContent", "streamGenerateContent":
		if req.Header.Get("x-goog-api-key") != "synthetic-upstream" || auth != "" || in["contents"] == nil {
			t.Error("Gemini envelope changed")
		}
	default:
		if auth != "Bearer sk-upstream-secret" || (x.method == "POST" && (in["model"] != "test-model" || in["input"] == nil)) {
			t.Error("Responses envelope changed")
		}
	}
	payload := tc.response
	if x.malformed {
		payload = `{"error":{"type":"invalid_response","message":"upstream-private"}}`
	}
	if tc.action == "streamGenerateContent" {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", payload)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, payload)
}

func TestE05HostNative(t *testing.T) {
	hostProofOptIn(t)
	var expected atomic.Pointer[hostNativeExchange]
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		x := expected.Swap(nil)
		if x == nil {
			t.Error("unexpected transmission")
			w.WriteHeader(400)
			return
		}
		x.serve(t, w, q)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL+"/video", 300)
	setupResponsesChannel(t, r.app, up.URL)
	testProfile(t, r.app, up.URL, storedProfile(float64(r.org)), responsesProfile("responses.compact", "compaction"))
	vendorChannel(t, r.app, "anthropic", "claude-a", up.URL+"/v1")
	vendorChannel(t, r.app, "gemini", "g-model", up.URL+"/v1beta")
	testProfile(t, r.app, up.URL+"/v1beta", vendorProfile("gemini", "g-model", "gemini.count_tokens", "v1"), vendorProfile("gemini", "g-model", "gemini.count_tokens", "v1beta"))
	// Stored requests must be rejected before dispatch without a shared binding store.
	t.Run("no-binding-store", func(t *testing.T) {
		app := mediaServer(t, r.peer, "gateway")
		exerciseVendorIngress(t, app, func(t *testing.T, target string) {
			for _, tc := range hostNativeCases(hostPlane(t)) {
				if tc.action != "responses" {
					continue
				}
				code, raw := hostSend(t, target, "POST", tc.path, r.key, "application/json", []byte(tc.body))
				if code != 503 || calls.Load() != 0 || hostLedger(t, r).Captures != 0 || !json.Valid(raw) {
					t.Fatalf("unbound storage status=%d transmissions=%d", code, calls.Load())
				}
			}
		})
	})
	cache := testredis.Start(t)
	for _, enabled := range []bool{true, false} {
		if !enabled {
			mediaSQL(t, r.db, "UPDATE channels SET status=0")
		}
		app := mediaServer(t, r.peer, "gateway")
		app.srv.relay.UseRedisRateLimiter(cache)
		exerciseVendorIngress(t, app, func(t *testing.T, target string) {
			transport := hostPlane(t)
			scenarios := []string{"success", "unauthorized", "upstream_failure"}
			if !enabled {
				scenarios = []string{"unsupported"}
			}
			for _, tc := range hostNativeCases(transport) {
				for _, scenario := range scenarios {
					t.Run(tc.ref+"/"+tc.action+"/"+scenario, func(t *testing.T) {
						key, method := r.key, "POST"
						if tc.action == "retrieve" {
							method = "GET"
						}
						if scenario == "unauthorized" {
							key = ""
						}
						before, state := calls.Load(), hostLedger(t, r)
						if scenario == "success" || scenario == "upstream_failure" {
							expected.Store(&hostNativeExchange{tc, method, scenario == "upstream_failure"})
						}
						code, raw := hostSend(t, target, method, tc.path, key, "application/json", []byte(tc.body))
						after := hostLedger(t, r)
						row := hostProof{transport, method, tc.ref, tc.action, scenario, code, "", int(calls.Load() - before), after.Captures - state.Captures, after.Releases - state.Releases}
						if expected.Swap(nil) != nil || bytes.Contains(raw, []byte("upstream-private")) {
							t.Fatalf("unexpected upstream handling %+v", row)
						}
						var doc map[string]any
						if tc.action == "streamGenerateContent" && code == 200 {
							raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("data: ")))
						}
						if json.Unmarshal(raw, &doc) != nil {
							t.Fatalf("malformed envelope %+v", row)
						}
						wantCalls, wantCapture, wantRelease, wantCode := 0, 0, 0, 401
						bill := 1
						if tc.action == "retrieve" || tc.action == "countTokens" {
							bill = 0
						}
						switch scenario {
						case "success":
							row.Result = "decoded"
							wantCalls, wantCapture, wantCode = 1, bill, 200
							if !strings.Contains(string(raw), tc.marker) || doc["error"] != nil {
								t.Fatalf("invalid result %+v", row)
							}
						case "upstream_failure":
							row.Result = "invalid_upstream"
							wantCalls, wantRelease, wantCode = 1, bill, 502
						default:
							row.Result = "no_dispatch"
							if scenario == "unsupported" {
								switch tc.action {
								case "compact", "countTokens":
									wantCode = 400 // Neither operation has verified native support.
								case "retrieve":
									wantCode = 404
								default:
									wantCode, wantRelease = 503, 1
								}
							}
						}
						if (scenario != "success" && doc["error"] == nil) || row.Calls != wantCalls || row.Captures != wantCapture || row.Releases != wantRelease || code != wantCode {
							t.Fatalf("wrong host result %+v", row)
						}
						row.emit(t)
					})
				}
			}
		})
	}
}
