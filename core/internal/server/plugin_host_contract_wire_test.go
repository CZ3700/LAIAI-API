package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const hostPrompt = "a sunset"
const hostFrame = "data:image/png;base64," + fixtureImageBase64

// The 1x1 PNG from the channel probe differs from the edit upload.
const pluginEditedPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="

type pluginHostVector struct {
	ID, Plugin, Protocol, Model, Provider, Operation, Method, Path, Variant, Target string
}

func hostHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// The mandatory vendor fields are checked even when a provider accepts
// additional defaults. The separate digest also detects any default drift.
func validPluginSubmit(v pluginHostVector, raw []byte) bool {
	doc, ok := hostObject(raw)
	if !ok || doc["input"] == hostPrompt || doc["messages"] != nil {
		return false
	}
	if v.Protocol == "openai_image" {
		if doc["model"] != v.Model {
			return false
		}
		if v.Plugin == "alibaba" {
			content := []any{wireMap{"text": hostPrompt}}
			if v.Operation == "edit" {
				content = append([]any{wireMap{"image": hostFrame}}, content...)
			}
			return reflect.DeepEqual(doc["input"], wireMap{"messages": []any{wireMap{"role": "user", "content": content}}})
		}
		single := doc["image"] == hostFrame || reflect.DeepEqual(doc["image"], []any{hostFrame})
		return v.Plugin == "doubao" && doc["prompt"] == hostPrompt &&
			(v.Operation == "edit" && single || v.Operation == "generate" && doc["image"] == nil)
	}
	switch v.Plugin {
	case "alibaba":
		return doc["model"] == v.Model && reflect.DeepEqual(doc["input"], wireMap{"prompt": hostPrompt})
	case "doubao":
		return doc["model"] == v.Model && reflect.DeepEqual(doc["content"], []any{wireMap{"type": "text", "text": hostPrompt}})
	case "google", "vertex-ai":
		return strings.Contains(v.Target, "/models/"+v.Model+":") && reflect.DeepEqual(doc["instances"], []any{wireMap{"prompt": hostPrompt}})
	case "kling":
		return doc["model_name"] == v.Model && (doc["model"] == nil || doc["model"] == v.Model) && doc["prompt"] == hostPrompt
	case "jimeng":
		return doc["req_key"] == v.Model && doc["prompt"] == hostPrompt
	case "sunoapi":
		return v.Model == "suno_lyrics" && doc["prompt"] == hostPrompt && doc["make_instrumental"] == false
	case "sora", "hailuo", "xai", "vidu":
		return doc["model"] == v.Model && doc["prompt"] == hostPrompt
	}
	return false
}

type pluginImageFetch struct {
	Headers []string `json:"headers"`
	Bytes   int      `json:"bytes"`
	SHA     string   `json:"sha"`
}

// A server-side fetch is independent of both client and channel credentials.
// Permit only the standard transport's headers. Never archive header values.
func anonymousPluginImageFetch(r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.RequestURI() != "/frame.png" ||
		r.ContentLength != 0 || r.URL.User != nil || len(r.TransferEncoding) != 0 {
		return false
	}
	for name, values := range r.Header {
		if len(values) != 1 {
			return false
		}
		switch name {
		case "Accept-Encoding":
			if values[0] != "gzip" {
				return false
			}
		case "User-Agent":
			if values[0] != "Go-http-client/1.1" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Never log bodies, customer keys or provider URLs. Only canonicalized
// hashes and sanitized, fixture-local action paths leave the HTTP peer.
type pluginHostOrigin struct {
	imageFetch            *pluginImageFetch
	secondClip            []byte
	mu                    sync.Mutex
	t                     *testing.T
	clip                  []byte
	v                     pluginHostVector
	seq                   int
	actions               []string
	remote, wire, refusal string
	rawSHA                string
	origin                string
	poll                  []proofVideoExchange
	enabled               bool
	shape                 any
}

func (o *pluginHostOrigin) begin(v pluginHostVector) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.v, o.actions, o.wire, o.refusal = v, []string{}, "", ""
	o.shape, o.rawSHA, o.imageFetch = nil, "", nil
}

func (o *pluginHostOrigin) dispatch(cdn string) string {
	o.seq++
	o.remote = fmt.Sprintf("private-job-%d", o.seq)
	id, v := o.remote, o.v
	switch v.Plugin {
	case "alibaba":
		o.poll = []proofVideoExchange{{method: "GET", target: aliQuery + id, reply: fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":%q},"usage":{"duration":5,"SR":1080}}`, id, cdn+"/"+id+"/1")}}
		return fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"PENDING"}}`, id)
	case "google", "vertex-ai":
		resource := strings.TrimSuffix(strings.TrimPrefix(v.Target, "/v1beta/"), ":predictLongRunning")
		if v.Plugin == "vertex-ai" {
			resource = strings.TrimPrefix(resource, "/v1/")
		}
		name := resource + "/operations/" + id
		resultURL := cdn + "/" + id + "/1"
		if o.enabled {
			resultURL = cdn + "/v1beta/files/" + id + ":download?alt=media"
		}
		poll := proofVideoExchange{method: "GET", target: "/v1beta/" + name, reply: fmt.Sprintf(`{"name":%q,"done":true,"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":%q}}]}}}`, name, resultURL)}
		if v.Plugin == "vertex-ai" {
			poll = proofVideoExchange{method: "POST", target: "/v1/" + resource + ":fetchPredictOperation", body: fmt.Sprintf(`{"operationName":%q}`, name),
				reply: fmt.Sprintf(`{"name":%q,"done":true,"response":{"videos":[{"mimeType":"video/mp4","bytesBase64Encoded":%q}]}}`, name, base64.StdEncoding.EncodeToString(o.clip))}
		}
		o.poll = []proofVideoExchange{poll}
		return fmt.Sprintf(`{"name":%q}`, name)
	case "sora":
		o.poll = []proofVideoExchange{{method: "GET", target: mediaPath + "/" + id, reply: fmt.Sprintf(`{"id":%q,"status":"completed","seconds":"4","size":"720x1280"}`, id)}}
		return fmt.Sprintf(`{"id":%q,"status":"queued"}`, id)
	case "sunoapi":
		o.poll = []proofVideoExchange{{method: "POST", target: "/suno/fetch", body: fmt.Sprintf(`{"ids":[%q]}`, id), reply: fmt.Sprintf(`{"code":"success","data":[{"task_id":%q,"status":"SUCCESS","data":{"text":"test-marker","title":"synthetic"}}]}`, id)}}
		return fmt.Sprintf(`{"code":"success","message":"ok","data":%q}`, id)
	default:
		query := map[string]string{"vidu": "/ent/v2/tasks/:task_id/creations", "kling": "/v1/videos/text2video/:task_id", "hailuo": "/v1/query/video_generation"}
		op := proofVideoOp{provider: v.Provider, model: v.Model, endpoint: v.Target, query: query[v.Plugin]}
		o.poll = op.poll(id, cdn, false)
		return op.submit(id).reply
	}
}

func (o *pluginHostOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	v := o.v
	path := r.URL.RequestURI()
	if r.Header.Get("Cookie") != "" || r.Header.Get("X-API-Key") != "" || r.URL.Query().Has("key") {
		o.t.Error("unexpected client credential in upstream request")
		w.WriteHeader(400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	action := r.Method + " " + path
	if o.remote != "" {
		action = strings.ReplaceAll(action, o.remote, "@id")
	}
	o.actions = append(o.actions, action)
	fail := func(reason string) {
		o.refusal = reason
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":"invalid_argument","message":"invalid input"}}`)
	}
	if path == "/frame.png" {
		if r.Method != "GET" || v.Protocol != "openai_image" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Goog-Api-Key") != "" {
			o.t.Error("unexpected image identity")
			w.WriteHeader(400)
			return
		}
		if o.enabled && (o.imageFetch != nil || o.wire == "" || len(o.actions) != 2 ||
			o.actions[0] != "POST "+v.Target || !anonymousPluginImageFetch(r)) {
			o.t.Error("unexpected image fetch, headers or dispatch order")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		raw := fixtureImageBytes(o.t)
		if o.enabled && v.Operation == "edit" {
			edited, err := base64.StdEncoding.Strict().DecodeString(pluginEditedPNG)
			if err != nil || !validPluginPNG(edited) || bytes.Equal(raw, edited) {
				o.t.Error("invalid edit fixture")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			raw = edited
		}
		w.Header().Set("Content-Type", "image/png")
		n, err := w.Write(raw)
		if err != nil || n != len(raw) {
			o.t.Error("incomplete fixture image download")
			return
		}
		if o.enabled {
			o.imageFetch = &pluginImageFetch{Headers: slices.Sorted(maps.Keys(r.Header)), Bytes: n, SHA: hostHash(raw)}
		}
		return
	}
	if path == "/token" {
		if v.Plugin != "vertex-ai" || r.Method != "POST" || r.FormValue("assertion") == "" || r.Header.Get("Authorization") != "" {
			o.t.Error("unexpected token exchange")
		}
		fmt.Fprint(w, `{"access_token":"synthetic-channel-token","expires_in":3600}`)
		return
	}
	filePath := "/" + o.remote + "/1"
	if v.Plugin == "sora" {
		filePath = mediaPath + "/" + o.remote + "/content"
	}
	if o.enabled && v.Plugin == "google" {
		filePath = "/v1beta/files/" + o.remote + ":download?alt=media"
	}
	clip := o.clip
	if o.enabled && v.Plugin == "vidu" && path == "/"+o.remote+"/2" && v.Protocol == "openai_responses" {
		filePath, clip = path, o.secondClip
	}
	file := o.remote != "" && filePath == path && (r.Method == "GET" || r.Method == "HEAD")
	auth, key := "Bearer synthetic-auth", ""
	switch {
	case v.Plugin == "google":
		auth, key = "", "synthetic-auth"
	case v.Plugin == "vertex-ai":
		auth = "Bearer synthetic-channel-token"
	case file && v.Plugin != "sora":
		auth = ""
	case v.Plugin == "vidu":
		auth = "Token synthetic-auth"
	case v.Plugin == "xai":
		auth = "Bearer sk-fake-xai"
	}
	if r.Header.Get("Authorization") != auth || r.Header.Get("X-Goog-Api-Key") != key ||
		(v.Plugin == "vertex-ai" && r.Header.Get("X-Goog-User-Project") != "lab-vertex") {
		fail("wrong_authority")
		return
	}
	if file {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", strconv.Itoa(len(clip)))
		if r.Method == "GET" {
			_, _ = w.Write(clip)
		}
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") && v.Plugin == "sora" && r.Method == "POST" && path == v.Target {
		if r.ParseMultipartForm(1<<20) != nil || r.FormValue("model") != v.Model || r.FormValue("prompt") != hostPrompt || len(r.MultipartForm.File) != 0 || len(r.MultipartForm.Value) != 2 {
			fail("wrong_payload")
			return
		}
		o.wire = "multipart"
		fmt.Fprint(w, o.dispatch("http://"+r.Host))
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		o.t.Error("reading fixture request")
		fail("unreadable")
		return
	}
	if len(o.poll) > 0 && o.poll[0].target == path && o.poll[0].method == r.Method {
		exchange := o.poll[0]
		if !proofVideoBody(raw, exchange.body) {
			o.t.Error("poll body mismatch")
			fail("wrong_poll")
			return
		}
		if v.Plugin != "vertex-ai" {
			o.poll = o.poll[1:]
		}
		fmt.Fprint(w, exchange.reply)
		return
	}
	if path != v.Target || r.Method != "POST" || v.Target == "" {
		fail("wrong_target")
		return
	}
	if !validPluginSubmit(v, raw) || v.Plugin == "alibaba" && v.Protocol != "openai_image" && r.Header.Get("X-DashScope-Async") != "enable" {
		fail("wrong_payload")
		return
	}
	doc, _ := hostObject(raw)
	delete(doc, "safety_identifier")
	canonical, err := json.Marshal(doc)
	if err != nil || bytes.Contains(canonical, []byte("private-")) {
		o.t.Error("unexpected fixture wire")
		return
	}
	o.wire = hostHash(canonical)
	if o.enabled {
		var ok bool
		o.rawSHA = hostHash(raw)
		o.shape, ok = pluginWireShape(v, doc)
		if !ok {
			o.t.Errorf("%s uncharacterized upstream payload", v.ID)
			fail("unknown_payload")
			return
		}
	}
	if v.Protocol == "openai_image" {
		if v.Plugin == "alibaba" {
			fmt.Fprintf(w, `{"output":{"choices":[{"message":{"role":"assistant","content":[{"image":%q}]},"finish_reason":"stop"}]},"usage":{"image_count":1}}`, o.origin+"/frame.png")
		} else {
			fmt.Fprintf(w, `{"created":1700000000,"data":[{"url":%q}]}`, o.origin+"/frame.png")
		}
		return
	}
	fmt.Fprint(w, o.dispatch("http://"+r.Host))
}

// Preserve the observed JSON structure for the configured comparison. Only
// constants and fixture placeholders leave the loopback peer. A separate
// digest over the unmodified values lets the reader verify the projection.
var pluginSetting = regexp.MustCompile(`^[0-9]{1,7}([pPkK]|[x*][0-9]{1,7})?$`)

func pluginWireShape(v pluginHostVector, value any) (any, bool) {
	switch x := value.(type) {
	case wireMap:
		out := make(wireMap, len(x))
		for key, item := range x {
			switch key {
			case "model", "model_name", "req_key", "prompt", "input", "messages", "role",
				"content", "text", "type", "image", "instances", "parameters", "duration",
				"durationSeconds", "resolution", "size", "execution_expires_after", "frames",
				"mode", "make_instrumental", "sampleCount", "numberOfVideos", "seconds",
				"n", "prompt_extend", "response_format", "watermark", "stream":
			default:
				return nil, false
			}
			safe, ok := pluginWireShape(v, item)
			if !ok {
				return nil, false
			}
			out[key] = safe
		}
		return out, true
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			var ok bool
			out[i], ok = pluginWireShape(v, item)
			if !ok {
				return nil, false
			}
		}
		return out, true
	case json.Number, bool:
		return x, true
	case string:
		switch x {
		case hostPrompt:
			return "@text", true
		case hostFrame:
			return "@png", true
		case v.Model:
			return "@model", true
		case "text", "user", "std", "url", "b64_json":
			return x, true
		}
		if pluginSetting.MatchString(x) {
			return x, true
		}
	}
	return nil, false
}
