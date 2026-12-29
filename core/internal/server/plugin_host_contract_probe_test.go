package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/testredis"
)

type pluginHostRecord struct {
	ImageFetch *pluginImageFetch `json:"image_fetch,omitempty"`
	RawSHA     string            `json:"raw_sha,omitempty"`
	ID         string            `json:"id"`
	Case       string            `json:"case"`
	HTTP       int               `json:"http"`
	Result     string            `json:"result"`
	Actions    []string          `json:"actions"`
	Wire       string            `json:"wire"`
	Refusal    string            `json:"refusal"`
	Captured   int               `json:"captured"`
	Released   int               `json:"released"`
	Task       string            `json:"task"`
	SHA        string            `json:"sha"`
	Length     int64             `json:"length"`
	MIME       string            `json:"mime"`
	Shape      any               `json:"shape,omitempty"`
	Reply      *pluginReply      `json:"reply,omitempty"`
	responseID string
}

func pluginHostSetup(t *testing.T, r *mediaRig, base string, vectors []pluginHostVector, rules json.RawMessage) *gin999 {
	t.Helper()
	// Each plugin owns its schema and physical channel. Google and Vertex
	// deliberately use the same model name with different credentials.
	var v pluginHostVector
	var images []string
	for _, item := range vectors {
		if item.Protocol == "openai_responses" {
			v = item
		}
		if item.Protocol == "openai_image" && !slices.Contains(images, item.Model) {
			images = append(images, item.Model)
		}
	}
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	if v.Plugin == "xai" {
		addXAIVideo(t, r, base)
		allowXAIVideo(t, r)
	} else {
		suffix := map[string]string{"doubao": "/api/v3", "google": "/v1beta", "vertex-ai": "/v1", "sora": "/v1"}[v.Plugin]
		enableCreative(t, r, base+suffix, v.Provider, v.Model)
		if v.Plugin == "vertex-ai" {
			replaceMediaAccount(t, r, v.Provider, cloudServiceAccount(t, base+"/token"))
		}
		if v.Plugin == "sora" {
			var id uint64
			if err := r.db.Raw("SELECT id FROM channels WHERE name=?", v.Provider).Scan(&id).Error; err != nil || id == 0 {
				t.Fatal("missing sora channel")
			}
			r.policy["capabilities"] = []map[string]any{{
				"provider": "sora", "model": v.Model, "channel_id": id, "channel_config_id": 0,
				"adapter_version": "sora-v1", "action": "generate", "input": "multipart", "output": "multipart", "reference": "none",
			}}
			r.configure(t)
		}
	}
	if len(images) > 0 {
		setupImagesChannel(t, r.app, base)
		mediaSQL(t, r.db, `UPDATE channels SET provider=?,models=? WHERE name='img-mock'`, v.Provider, strings.Join(images, ","))
		replaceMediaAccount(t, r, "img-mock", "synthetic-auth")
		target, path := "dashscope_image", aliMulti
		if v.Plugin == "doubao" {
			target, path = "volcengine_image", "/api/v3/images/generations"
		}
		cfg := fmt.Sprintf(`{"target_type":%q,"auth_type":"bearer","path_rewrites":[{"old":"/v1/images/generations","new":%q},{"old":"/v1/images/edits","new":%q}]}`, target, path, path)
		mediaSQL(t, r.db, `INSERT INTO forward_rules(eid,name,category,config_json) VALUES ('plugin-image','plugin-image','图片',?)`, cfg)
		mediaSQL(t, r.db, `UPDATE channels SET default_forward_rule_id=(SELECT id FROM forward_rules WHERE eid='plugin-image') WHERE name='img-mock'`)
		for _, m := range images {
			mediaSQL(t, r.db, `INSERT INTO model_prices(model,input_usd_per_1m,output_usd_per_1m,image_usd) VALUES(?,0,0,0.04)`, m)
		}
	}
	app := vendorServer(t, r.peer, "gateway", VendorIngress{v.Plugin: true})
	app.srv.relay.UseRedisRateLimiter(testredis.Start(t))
	if rules != nil {
		enableHostMedia(t, app, string(rules))
	}
	return app
}

// A native receipt is a separate control for GET/HEAD when standard create
// failed. Never let it replace the standard create or a Responses receipt.
func (o *pluginHostOrigin) nativeReceipt(t *testing.T, r *mediaRig, base string, v pluginHostVector) string {
	t.Helper()
	before := hostLedger(t, r)
	o.begin(v)
	v.Path = "/xai/v1/videos/generations"
	rt := googleRoute{family: "vertex-ai", prefix: "/vertex-ai", version: "v1", model: v.Model, project: "-", location: "global"}
	if v.Plugin == "vertex-ai" {
		v.Path = rt.submit()
	}
	row, data := pluginRequest(t, base, v, r.key, "", nil)
	if row.HTTP != 200 {
		t.Fatalf("%s native control status=%d", v.ID, row.HTTP)
	}
	var id string
	if v.Plugin == "vertex-ai" {
		id = googleStatus(t, rt, data, "pending")
	} else {
		m, _ := hostObject(data)
		id, _ = m["request_id"].(string)
	}
	if !strings.HasPrefix(id, "tsk_") {
		t.Fatal("no native receipt")
	}
	r.other.srv.taskService.PollOnce(t.Context())
	assertPluginTask(t, r, v, id)
	row.Case, row.Result, row.Task = "native_setup", "native_receipt", "succeeded"
	o.finish(t, r, before, row)
	return id
}

func pluginInput(t *testing.T, v pluginHostVector) ([]byte, string) {
	t.Helper()
	if v.Method != "POST" {
		return nil, ""
	}
	if strings.HasPrefix(v.Path, "/vertex-ai/") {
		return []byte(`{"instances":[{"prompt":"a sunset"}],"parameters":{"sampleCount":1}}`), "application/json"
	}
	if v.Variant == "multipart" {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		if w.WriteField("model", v.Model) != nil || w.WriteField("prompt", hostPrompt) != nil {
			t.Fatal("writing multipart")
		}
		if v.Operation == "edit" {
			file, err := w.CreateFormFile("image", "frame.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = file.Write(fixtureImageBytes(t)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes(), w.FormDataContentType()
	}
	m := wireMap{"model": v.Model, "prompt": hostPrompt}
	if v.Operation == "edit" {
		m["image"] = hostFrame
	}
	if v.Protocol == "openai_responses" {
		delete(m, "prompt")
		m["input"] = hostPrompt
		if v.Variant != "sync" {
			m[v.Variant] = true
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data, "application/json"
}

func pluginRequest(t *testing.T, base string, v pluginHostVector, key, id string, worker *mediaRig) (pluginHostRecord, []byte) {
	t.Helper()
	body, mime := pluginInput(t, v)
	path := strings.NewReplacer(":task_id", id, ":response_id", id).Replace(v.Path)
	req, err := http.NewRequestWithContext(t.Context(), v.Method, base+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	req.Header.Set("Cookie", "private-client")
	res, data := pluginExchange(t, req, worker, v)
	if res.Header.Get("X-Request-ID") == "" || res.Header.Get("Location") != "" || (v.Method == "HEAD" && len(data) != 0) {
		t.Fatal("malformed or untraceable client reply")
	}
	for _, secret := range []string{"private-", "synthetic-auth", "sk-fake-xai", "synthetic-channel-token", key} {
		if secret != "" && bytes.Contains(data, []byte(secret)) {
			t.Fatal("private data in client reply")
		}
	}
	typ, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	return pluginHostRecord{ID: v.ID, HTTP: res.StatusCode, MIME: typ, Length: res.ContentLength, responseID: res.Header.Get("X-LAIAI-Response-Id")}, data
}

func assertPluginTask(t *testing.T, r *mediaRig, v pluginHostVector, id string) {
	t.Helper()
	assertTerminal(t, r, id, "succeeded")
	kind := "video"
	if v.Plugin == "sunoapi" {
		kind = "text"
	}
	var n int
	if err := r.peer.Raw(`SELECT count(*) FROM tasks t JOIN task_steps s USING(task_id)
        WHERE t.task_id=? AND t.org_id=? AND t.model=? AND t.provider=? AND t.workflow_version=2
        AND s.confirmation='accepted' AND s.trace_status_code=200 AND EXISTS
        (SELECT 1 FROM task_artifacts a WHERE a.task_id=t.task_id AND a.ordinal=1 AND a.kind=?)`, id, r.org, v.Model, v.Provider, kind).Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("%s missing task/dispatch/first artifact evidence count=%d err=%v", v.ID, n, err)
	}
}

func pluginTaskReceipt(t *testing.T, r *mediaRig, v pluginHostVector, rec *pluginHostRecord, data []byte, id string) string {
	t.Helper()
	doc, ok := hostObject(data)
	if !ok || doc["model"] != v.Model || doc["error"] != nil {
		t.Fatal("wrong video response identity")
	}
	status, phase := "succeeded", "completed"
	if v.Operation == "create" {
		id, _ = doc["id"].(string)
		status, phase = "queued", "queued"
		if !strings.HasPrefix(id, "tsk_") {
			t.Fatal("missing public task id")
		}
		r.other.srv.taskService.PollOnce(t.Context())
	}
	assertPluginTask(t, r, v, id)
	if v.Plugin == "xai" && v.Operation == "retrieve" && doc["status"] == "done" {
		video, _ := doc["video"].(wireMap)
		if video["url"] != "/v1/tasks/"+id+"/artifacts/1/content" {
			t.Fatal("wrong xai retrieval URL")
		}
		rec.Result, rec.Task = "xai_video", "succeeded"
		return id
	}
	if id == "" || doc["id"] != id {
		t.Fatal("video receipt mismatch")
	}
	rec.Task = "succeeded"
	switch {
	case doc["object"] == "video.generation" && doc["task_id"] == id && doc["status"] == status:
		rec.Result = "legacy_video"
		if v.Operation == "retrieve" && doc["result_url"] != "/v1/tasks/"+id+"/artifacts/1/content" {
			t.Fatal("missing bound delivery URL")
		}
	case doc["object"] == "video" && doc["status"] == phase:
		_, internal := doc["task_id"]
		if internal || !pluginVideoID.MatchString(id) || pluginTime(doc, "created_at") <= 0 {
			t.Fatalf("%s invalid standard video identity", v.ID)
		}
		if v.Operation == "create" {
			if doc["progress"] != json.Number("0") || doc["completed_at"] != nil || doc["result_url"] != nil {
				t.Fatal("premature completion of standard video")
			}
		} else if doc["progress"] != json.Number("100") ||
			pluginTime(doc, "completed_at") < pluginTime(doc, "created_at") ||
			doc["result_url"] != "/v1/videos/"+id+"/content" {
			t.Fatal("missing completed content URL or progress")
		}
		rec.Result = "video"
		rec.Reply = &pluginReply{Object: doc["object"].(string), Status: doc["status"].(string), RootFields: pluginFields(doc)}
	default:
		t.Fatal("invalid video status or shape")
	}
	return id
}

func (o *pluginHostOrigin) finish(t *testing.T, r *mediaRig, before hostTotals, rec pluginHostRecord) {
	t.Helper()
	after := hostLedger(t, r)
	rec.Captured, rec.Released = after.Captures-before.Captures, after.Releases-before.Releases
	o.mu.Lock()
	defer o.mu.Unlock()
	rec.Actions, rec.Wire, rec.Refusal = o.actions, o.wire, o.refusal
	rec.Shape, rec.RawSHA, rec.ImageFetch = o.shape, o.rawSHA, o.imageFetch
	if o.enabled && rec.Result == "image" && (rec.ImageFetch == nil || rec.ImageFetch.SHA != rec.SHA) {
		t.Fatal("missing gateway download or image differs from the downloaded bytes")
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("PLUGIN_HOST %s", raw)
}

func validPluginPNG(raw []byte) bool {
	frame, err := png.Decode(bytes.NewReader(raw))
	return err == nil && frame.Bounds().Dx() == 1 && frame.Bounds().Dy() == 1
}

func pluginInlineImage(entry wireMap, operation string) ([]byte, bool) {
	// A present URL, including a null value, would fail the single-field
	// requirement. Strict decoding alone still accepts embedded newlines.
	expected := fixtureImageBase64
	if operation == "edit" {
		expected = pluginEditedPNG
	}
	encoded, ok := entry["b64_json"].(string)
	if !ok || len(entry) != 1 || encoded != expected {
		return nil, false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	return raw, err == nil && validPluginPNG(raw)
}

// Hosted gateways fetch private origins themselves. Only the legacy profile
// lets this test client follow the fixture's exact loopback URL.
func (o *pluginHostOrigin) checkImage(t *testing.T, data []byte, rec *pluginHostRecord, operation string) string {
	t.Helper()
	doc, ok := hostObject(data)
	items, _ := doc["data"].([]any)
	if !ok || len(items) != 1 || doc["created"] == nil {
		t.Fatal("expected exactly one generated image")
	}
	entry, _ := items[0].(wireMap)
	if o.enabled {
		raw, valid := pluginInlineImage(entry, operation)
		if !valid || len(doc) != 2 || pluginTime(doc, "created") <= 0 {
			t.Fatal("expected a single inline PNG with no private URL")
		}
		rec.Reply = &pluginReply{RootFields: pluginFields(doc), ItemFields: pluginFields(entry), Output: "image_b64_json", Artifacts: len(items)}
		return hostHash(raw)
	}
	ref := o.origin + "/frame.png"
	if entry["url"] != ref || entry["b64_json"] != nil {
		t.Fatal("wrong image identity")
	}
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(ref)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || !bytes.Equal(raw, fixtureImageBytes(t)) {
		t.Fatal("wrong image bytes")
	}
	if !validPluginPNG(raw) {
		t.Fatal("cannot decode image")
	}
	return hostHash(raw)
}

func (o *pluginHostOrigin) probe(t *testing.T, r *mediaRig, base string, v pluginHostVector, id string) string {
	t.Helper()
	lookup := id
	if lookup == "" {
		lookup = "resp_media_00000000000000000000000000"
	}
	if v.Protocol == "openai_video" && id == "" {
		lookup = "tsk_00000000000000000000000000"
	}
	before := hostLedger(t, r)
	o.begin(v)
	denied, data := pluginRequest(t, base, v, "", lookup, nil)
	if denied.HTTP != 401 || v.Method != "HEAD" && !hostError(data) {
		t.Fatalf("invalid unauthorized result %s HTTP %d", v.ID, denied.HTTP)
	}
	denied.Case, denied.Result = "unauthorized", "denied"
	o.finish(t, r, before, denied)
	if o.enabled && v.Protocol == "openai_responses" && v.Method == "GET" {
		o.begin(v)
		unrelated := issueControlledKey(t, r.app, r.token, nil)
		other, body := pluginRequest(t, base, v, unrelated, lookup, nil)
		if other.HTTP != 404 || !hostError(body) || lookup != id {
			t.Fatalf("%s receipt not isolated by key", v.ID)
		}
		other.Case, other.Result = "other_key", "denied"
		o.finish(t, r, before, other)
	}
	o.begin(v)
	var worker *mediaRig
	if o.enabled && v.Protocol == "openai_responses" && (v.Variant == "sync" || v.Variant == "stream") {
		worker = r
	}
	rec, data := pluginRequest(t, base, v, r.key, lookup, worker)
	rec.Case = "probe"
	switch {
	case rec.HTTP >= 400:
		if v.Method != "HEAD" && !hostError(data) {
			t.Fatalf("%s invalid error HTTP %d", v.ID, rec.HTTP)
		}
		rec.Result = "rejected"
		if v.Method != "POST" && id == "" {
			rec.Result = "no_receipt"
		}
	case v.Protocol == "openai_video" && v.Operation == "content":
		streamed := v.Plugin == "vertex-ai" || o.enabled && v.Plugin == "google"
		if id == "" || rec.MIME != "video/mp4" || rec.Length != int64(len(o.clip)) && !(streamed && rec.Length == -1) {
			t.Fatalf("%s incorrect media MIME %q or length %d", v.ID, rec.MIME, rec.Length)
		}
		rec.Task = "succeeded"
		rec.Result = "headers"
		if v.Method == "GET" {
			if !bytes.Equal(o.clip, data) {
				t.Fatal("damaged media")
			}
			rec.SHA, rec.Result = hostHash(data), "bytes"
		}
	case v.Protocol == "openai_video":
		id = pluginTaskReceipt(t, r, v, &rec, data, id)
	case o.enabled && v.Protocol == "openai_responses":
		var path string
		id, path = pluginResponseReceipt(t, r, v, &rec, data, id)
		if path != "" {
			for _, url := range strings.Split(path, "\n") {
				o.downloadResponse(t, r, base, v, url, &rec)
			}
		}
	case v.Protocol == "openai_image":
		rec.SHA, rec.Result = o.checkImage(t, data, &rec, v.Operation), "image"
	default:
		t.Fatalf("%s unexpected success requires a bound media response", v.ID)
	}
	o.finish(t, r, before, rec)
	return id
}

func pluginTestSocket(u *url.URL) bool {
	if u.Scheme != "postgres" || u.Host != "" || u.User.Username() == "" || u.Path != "/postgres" || u.Fragment != "" {
		return false
	}
	_, password := u.User.Password()
	q, err := url.ParseQuery(u.RawQuery)
	port, portErr := strconv.Atoi(q.Get("port"))
	return !password && err == nil && len(q) == 3 && len(q["host"]) == 1 && len(q["port"]) == 1 && len(q["sslmode"]) == 1 &&
		regexp.MustCompile(`^/tmp/laiai-relay-test\.[A-Za-z0-9]+$`).MatchString(q.Get("host")) &&
		portErr == nil && port > 0 && port <= 65535 && q.Get("sslmode") == "disable"
}

func TestE05PluginHostContracts(t *testing.T) {
	dir := os.Getenv("LAIAI_TEST_PLUGIN_HOSTS")
	if dir == "" {
		t.Skip("opt in with scripts/relay-conformance/plugin-hosts/run.py")
	}
	profile := os.Getenv("LAIAI_TEST_PLUGIN_PROFILE")
	if profile != "" && profile != "enabled" {
		t.Fatal("unknown host profile")
	}
	enabled := profile == "enabled"
	u, err := url.Parse(os.Getenv("LAIAI_PG_TEST_DSN"))
	if err != nil || !pluginTestSocket(u) {
		t.Fatal("dedicated local PostgreSQL test socket required")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "vectors.json"))
	var vectors []pluginHostVector
	if err != nil || json.Unmarshal(raw, &vectors) != nil || len(vectors) != 100 {
		t.Fatal("missing host vectors")
	}
	clip, err := os.ReadFile(filepath.Join(dir, "clip.mp4"))
	if err != nil || len(clip) < 200 || !bytes.Equal(clip[4:8], []byte("ftyp")) {
		t.Fatal("missing decoded clip")
	}
	groups := map[string][]pluginHostVector{}
	var names []string
	for _, v := range vectors {
		if groups[v.Plugin] == nil {
			names = append(names, v.Plugin)
		}
		groups[v.Plugin] = append(groups[v.Plugin], v)
	}
	if len(names) != 11 {
		t.Fatal("missing plugins")
	}
	var rules map[string]json.RawMessage
	var secondClip []byte
	if enabled {
		secondClip, err = os.ReadFile(filepath.Join(dir, "second.mp4"))
		if err != nil || len(secondClip) < 200 || !bytes.Equal(secondClip[4:8], []byte("ftyp")) || bytes.Equal(clip, secondClip) {
			t.Fatal("missing or duplicate second video")
		}
		data, err := os.ReadFile(filepath.Join(dir, "bindings.json"))
		if err != nil || json.Unmarshal(data, &rules) != nil || len(rules) != len(names) {
			t.Fatal("missing configured media bindings")
		}
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			o := &pluginHostOrigin{t: t, clip: clip, secondClip: secondClip, enabled: enabled}
			up := httptest.NewServer(o)
			o.origin = up.URL
			defer up.Close()
			r := newMediaRig(t, up.URL, 500)
			if enabled && rules[name] == nil {
				t.Fatal("missing plugin binding")
			}
			app := pluginHostSetup(t, r, up.URL, groups[name], rules[name])
			gw := httptest.NewServer(app.engine)
			defer gw.Close()
			ids := map[string]string{}
			// Read the configured background receipt before submitting another
			// operation to the same vendor. Preserve the original baseline order.
			cases := groups[name]
			slices.SortStableFunc(cases, func(a, b pluginHostVector) int {
				if enabled && a.Protocol != b.Protocol {
					return strings.Compare(a.Protocol, b.Protocol)
				}
				const methods = "POST GET HEAD"
				return strings.Index(methods, a.Method) - strings.Index(methods, b.Method)
			})
			for _, v := range cases {
				if !enabled && v.Method == "GET" && ids["openai_video"] == "" && (name == "xai" || name == "vertex-ai") {
					for _, setup := range cases {
						if setup.Protocol == "openai_video" && setup.Variant == "json" {
							ids[setup.Protocol] = o.nativeReceipt(t, r, gw.URL, setup)
						}
					}
				}
				ids[v.Protocol] = o.probe(t, r, gw.URL, v, ids[v.Protocol])
			}
		})
	}
}
