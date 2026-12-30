package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// The synthetic upstream is switched to business fixtures only after the
// real admin endpoint has finished enrollment. It receives no capability
// names or private proof input from the gateway.
type enrollmentFixture struct {
	downstream http.Handler
	business   atomic.Bool
	fault      atomic.Value
	seen       sync.Map
	turn       atomic.Int64
	auth       string
}

func (f *enrollmentFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.business.Load() {
		f.downstream.ServeHTTP(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/messages/count_tokens") && r.Header.Get("X-Api-Key") == f.auth && (r.Header.Get("Anthropic-Version") == "2023-06-01" || r.Header.Get("Anthropic-Version") == "2026-10-21") {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"input_tokens":14}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.auth || r.Header.Get("X-Admin-Token") != "" {
		w.WriteHeader(401)
		return
	}
	if websocket.IsWebSocketUpgrade(r) {
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		var previous string
		for {
			var req wireMap
			if conn.ReadJSON(&req) != nil || req["type"] != "response.create" || req["stream"] != nil {
				return
			}
			answer := f.answer(req, "ws", previous)
			if s, _ := req["input"].(string); s != "" {
				previous = s
			}
			if conn.WriteJSON(wireMap{"type": "response.completed", "response": answer, "stream_id": req["stream_id"]}) != nil {
				return
			}
		}
	}
	var req wireMap
	if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil {
		w.WriteHeader(400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/responses/compact") {
		f.seen.Store("compact", true)
		f.turn.Add(1)
		fmt.Fprint(w, `{"id":"cmp_test","object":"response.compaction","output":`+compactWindow+`,"usage":{"input_tokens":10,"output_tokens":4}}`)
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/responses") {
		w.WriteHeader(404)
		return
	}
	answer := f.answer(req, "http", "")
	if req["stream"] == true {
		w.Header().Set("Content-Type", "text/event-stream")
		delta := wireMap{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "item_id": "msg_" + answer["id"].(string), "delta": req["input"]}
		if opts, ok := req["stream_options"].(wireMap); ok && opts["include_obfuscation"] == true {
			delta["obfuscation"] = "simulated"
		}
		if f.fault.Load() == "stream_options" {
			delta["obfuscation"] = "unexpected"
		}
		for _, ev := range []wireMap{delta, {"type": "response.completed", "response": answer}} {
			raw, _ := json.Marshal(ev)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		return
	}
	_ = json.NewEncoder(w).Encode(answer)
}

// Decode the synthetic visual challenge using only the actual wire image.
func readImageProof(uri string) string {
	data, ok := strings.CutPrefix(uri, "data:image/png;base64,")
	if !ok {
		return ""
	}
	img, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if err != nil {
		return ""
	}
	var bits strings.Builder
	for row := range 4 {
		for column := range 8 {
			r, _, _, _ := img.At((2*column+1)*img.Bounds().Dx()/16, (2*row+1)*img.Bounds().Dy()/8).RGBA()
			if r < 32768 {
				bits.WriteByte('1')
			} else {
				bits.WriteByte('0')
			}
		}
	}
	return bits.String()
}

func (f *enrollmentFixture) answer(req wireMap, transport, previous string) wireMap {
	fault, _ := f.fault.Load().(string)
	mark := func(field string) bool { f.seen.Store(transport+"."+field, true); return field != fault }
	challenge, _ := req["input"].(string)
	id := fmt.Sprintf("resp_probe_%d", f.turn.Add(1))
	if req["previous_response_id"] != nil && mark("previous_response_id") {
		challenge = previous
	}
	input, _ := req["input"].([]any)
	var window []any
	_ = json.Unmarshal([]byte(compactWindow), &window)
	if reflect.DeepEqual(window, input) || reflect.DeepEqual(input, []any{wireMap{"type": "compaction", "id": "cmp_proof", "encrypted_content": "opaque_proof"}}) {
		if !mark("compaction") {
			return wireMap{"id": id, "object": "response", "status": "failed", "output": []any{}}
		}
		challenge = "accepted"
		instructions, _ := req["instructions"].(string)
		if token, ok := strings.CutPrefix(instructions, "Confirm this window by returning only "); ok && fault != "compaction_nonce" {
			challenge = token
		}
	}
	trigger := false
	for _, v := range input {
		item, _ := v.(wireMap)
		switch item["type"] {
		case "function_call_output":
			parts, _ := item["output"].([]any)
			if len(parts) == 1 && mark("tool_output_parts") {
				challenge, _ = parts[0].(wireMap)["text"].(string)
			}
		case "compaction_trigger":
			trigger = mark("item.compaction_trigger")
		default:
			parts, _ := item["content"].([]any)
			for _, v := range parts {
				p, _ := v.(wireMap)
				if p["type"] == "input_image" {
					field := "image"
					if p["detail"] == "high" {
						field = "image_detail"
					}
					if mark(field) {
						uri, _ := p["image_url"].(string)
						challenge = readImageProof(uri)
					}
				}
			}
		}
	}
	if opts, ok := req["stream_options"].(wireMap); ok && req["stream"] == true && opts["include_obfuscation"] == false {
		mark("stream_options")
	}
	ans := probeResponse(id, challenge)
	if req["generate"] == false && mark("prewarm") {
		ans["output"] = []any{}
		ans["usage"] = responseTokens(0, 0)
	}
	if req["reasoning"] != nil && mark("reasoning") {
		ans["reasoning"] = req["reasoning"]
	}
	if req["client_metadata"] != nil && mark("ext.client_metadata") {
		ans["client_metadata"] = req["client_metadata"]
	}
	if req["prompt_cache_key"] != nil && mark("prompt_cache_key") {
		ans["prompt_cache_key"] = req["prompt_cache_key"]
	}
	if tx, ok := req["text"].(wireMap); ok {
		if tx["verbosity"] == "low" && mark("text.verbosity") {
			ans["text"] = tx
		}
		if fm, ok := tx["format"].(wireMap); ok && fm["type"] == "json_schema" && mark("json_schema") {
			ans = probeResponse(id, fmt.Sprintf(`{"challenge":%q}`, challenge))
		}
	}
	if include, ok := req["include"].([]any); ok && slices.Contains(include, any("reasoning.encrypted_content")) && mark("include") {
		ans["output"] = append(ans["output"].([]any), wireMap{"type": "reasoning", "id": "r_proof", "encrypted_content": "opaque_proof"})
	}
	if settings, ok := req["context_management"].([]any); ok && len(settings) == 1 {
		c, _ := settings[0].(wireMap)
		field := "context_management"
		if c["compact_threshold"] != nil {
			field = "compact_threshold"
		}
		if c["type"] == "compaction" && mark(field) {
			ans["context_management"] = settings
			trigger = true
		}
	}
	if trigger {
		items := []any{wireMap{"type": "compaction", "id": "cmp_proof", "encrypted_content": "opaque_proof"}}
		if challenge != "" {
			items = append(items, ans["output"].([]any)...)
		}
		ans["output"] = items
	}
	if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
		tool, _ := tools[0].(wireMap)
		kind, _ := tool["type"].(string)
		call := func(index int) wireMap {
			if fault == "duplicate_calls" {
				index = 0
			}
			item := wireMap{"type": "function_call", "id": fmt.Sprint("fc_", index), "call_id": fmt.Sprint("c_", index), "name": "protocol_check", "arguments": fmt.Sprintf(`{"challenge":%q}`, challenge)}
			if (kind == "custom" && mark("tools.custom")) || (kind == "function" && fault == "ordinary_as_custom") {
				item["type"] = "custom_tool_call"
				delete(item, "arguments")
				item["input"] = challenge
			}
			if kind == "namespace" && mark("tools.namespace") {
				item["namespace"] = tool["name"]
			}
			if fault == "no_item_id" {
				delete(item, "id")
			}
			if fault == "no_call_id" {
				delete(item, "call_id")
			}
			return item
		}
		if kind == "function" {
			mark("tools")
		}
		ans["output"] = []any{call(0)}
		if req["parallel_tool_calls"] == true && mark("parallel_tool_calls") {
			ans["parallel_tool_calls"] = true
			ans["output"] = []any{call(0), call(1)}
		}
	}
	return ans
}

func enrollClientModel(t *testing.T, s *gin999, channelID uint64, p wireMap) {
	t.Helper()
	w, out := s.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/protocols/probe", channelID), wireMap{"model": p["model"], "profile": p})
	if w.Code != 200 || out["verified"] != true || out["evidence_date"] == "" {
		t.Fatalf("enroll %s status=%d result=%v", p["operation"], w.Code, out)
	}
}

func TestP01ProbeSpecificToolKind(t *testing.T) {
	for _, tc := range []struct {
		fault    string
		features []string
	}{
		{"tools.custom", []string{"tools", "tools.custom"}},
		{"ordinary_as_custom", []string{"tools"}},
		{"tools.namespace", []string{"tools", "tools.namespace"}},
		{"no_item_id", []string{"tools", "tools.custom"}},
		{"no_call_id", []string{"tools"}},
		{"duplicate_calls", []string{"tools", "parallel_tool_calls"}},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			s, _ := setupRelayServer(t)
			f := &enrollmentFixture{auth: "sk-upstream-secret"}
			f.fault.Store(tc.fault)
			up := httptest.NewServer(f)
			defer up.Close()
			setupResponsesChannel(t, s, up.URL)
			s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
			p := responsesProfile("responses", tc.features...)
			w, out := s.doAdmin(t, "POST", "/api/admin/channels/1/protocols/probe", wireMap{"model": "test-model", "profile": p})
			if w.Code != 502 || f.turn.Load() == 0 {
				t.Errorf("mismatched tool evidence status=%d calls=%d reply=%v", w.Code, f.turn.Load(), out)
			}
			f.fault.Store("")
			enrollClientModel(t, s, 1, p)
		})
	}
}

func TestP05AdminEnrollmentAndWindow(t *testing.T) {
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "proof-window@example.com", "40")
	f := &enrollmentFixture{auth: "sk-upstream-secret"}
	up := httptest.NewServer(f)
	defer up.Close()
	setupResponsesChannel(t, s, up.URL)
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	enrollClientModel(t, s, 1, responsesProfile("responses.compact", "compaction"))
	features := []string{"image", "image_detail", "include", "tools", "tools.custom", "tools.namespace", "tool_output_parts", "text.verbosity", "prompt_cache_key", "stream", "stream_options", "context_management", "compact_threshold", "compaction", "item.compaction_trigger", "ext.client_metadata"}
	for _, feature := range features {
		if feature == "stream" || strings.HasPrefix(feature, "tools") {
			continue
		}
		extra := []string{feature}
		switch feature {
		case "compact_threshold":
			extra = append(extra, "context_management")
		case "image_detail":
			extra = append(extra, "image")
		case "item.compaction_trigger":
			extra = append(extra, "compaction")
		case "tool_output_parts":
			extra = append(extra, "tools")
		}
		before := f.turn.Load()
		f.fault.Store(feature)
		p := responsesProfile("responses", extra...)
		w, out := s.doAdmin(t, "POST", "/api/admin/channels/1/protocols/probe", wireMap{"model": "test-model", "profile": p})
		if w.Code != 502 || f.turn.Load() <= before {
			t.Errorf("%s ignored by stub status=%d probes=%d reply=%v", feature, w.Code, f.turn.Load()-before, out)
		}
	}
	f.fault.Store("")
	enrollClientModel(t, s, 1, responsesProfile("responses", features...))
	for _, feature := range features {
		if feature != "stream" {
			if _, ok := f.seen.Load("http." + feature); !ok {
				t.Errorf("never exercised %s", feature)
			}
		}
		w, dir := s.do(t, "GET", "/v1/capabilities?model=test-model&operation=responses&requires="+feature, key, nil)
		if w.Code != 200 || dir["verified"] != true || dir["support"] != "native" {
			t.Errorf("%s not published %d %v", feature, w.Code, dir)
		}
	}
	var sent atomic.Int32
	f.downstream = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/responses/compact" {
			fmt.Fprint(w, `{"id":"cmp_live","object":"response.compaction","output":`+compactWindow+`,"usage":{"input_tokens":9,"output_tokens":3}}`)
			return
		}
		var req wireMap
		var want []any
		_ = json.Unmarshal([]byte(compactWindow), &want)
		if json.NewDecoder(r.Body).Decode(&req) != nil || r.URL.Path != "/responses" || !reflect.DeepEqual(req["input"], want) {
			t.Error("compacted window changed")
		}
		fmt.Fprint(w, protocolResponseOK)
	})
	f.business.Store(true)
	w, out := s.do(t, "POST", "/v1/responses/compact", key, wireMap{"model": "test-model", "input": "go"})
	if w.Code != 200 {
		t.Fatalf("compact=%d %v", w.Code, out)
	}
	w, out = s.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": out["output"]})
	if w.Code != 200 || sent.Load() != 2 {
		t.Errorf("replay=%d sent=%d %v", w.Code, sent.Load(), out)
	}
}

func TestP13ClientProvenProfiles(t *testing.T) {
	s, _ := setupRelayServer(t)
	f := &enrollmentFixture{auth: "synthetic-upstream"}
	up := httptest.NewServer(f)
	defer up.Close()
	clientChannel(t, s, "openai-responses", "gpt-4o-mini", up.URL+"/v1")
	for _, transport := range []string{"http", "ws"} {
		for _, feature := range []string{"tools", "tools.namespace", "compaction", "item.compaction_trigger", "include", "prompt_cache_key", "ext.client_metadata", "reasoning", "parallel_tool_calls", "tool_output_parts"} {
			if _, ok := f.seen.Load(transport + "." + feature); !ok {
				t.Errorf("missing proof %s.%s", transport, feature)
			}
		}
	}
	for _, name := range []string{"ws.prewarm", "ws.previous_response_id", "http.json_schema", "compact"} {
		if _, ok := f.seen.Load(name); !ok {
			t.Errorf("missing proof %s", name)
		}
	}
}

func TestP05InlineCompactionProofWithoutStandaloneEndpoint(t *testing.T) {
	for _, op := range []string{"responses", "responses.ws"} {
		for _, source := range []string{"item.compaction_trigger", "compact_threshold"} {
			t.Run(op+"/"+source, func(t *testing.T) {
				s, _ := setupRelayServer(t)
				f := &enrollmentFixture{auth: "sk-upstream-secret"}
				up := httptest.NewServer(f)
				defer up.Close()
				setupResponsesChannel(t, s, up.URL)
				s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
				features := []string{"compaction", source}
				if source == "compact_threshold" {
					features = append(features, "context_management")
				}
				p := responsesProfile(op, features...)
				for _, fault := range []string{source, "compaction", "compaction_nonce"} {
					f.fault.Store(fault)
					before := f.turn.Load()
					w, _ := s.doAdmin(t, "POST", "/api/admin/channels/1/protocols/probe", wireMap{"model": "test-model", "profile": p})
					if w.Code != 502 || f.turn.Load() <= before {
						t.Errorf("unproven %s enrollment status=%d probes=%d", fault, w.Code, f.turn.Load()-before)
					}
				}
				f.fault.Store("")
				enrollClientModel(t, s, 1, p)
				if _, ok := f.seen.Load("compact"); ok {
					t.Error("crossed into an unregistered standalone compact endpoint")
				}
				transport := "http"
				if op == "responses.ws" {
					transport = "ws"
				}
				if _, ok := f.seen.Load(transport + ".compaction"); !ok {
					t.Error("opaque replay not exercised")
				}
			})
		}
	}
}
