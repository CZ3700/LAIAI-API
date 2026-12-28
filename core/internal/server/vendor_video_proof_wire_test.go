package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// A case specifies the public input and the independent expected wire
// request. The query pattern is also used to check the delivered result.
type proofVideoOp struct {
	family, provider, model, version, action string
	create, query, endpoint, input, wire     string
	kinds                                    []string
}

func proofVideoOps() []proofVideoOp {
	var ops []proofVideoOp
	for _, v := range videoAliasCases() {
		op := proofVideoOp{family: v.family, provider: v.provider, version: v.version, action: v.action,
			create: v.create, endpoint: v.endpoint, query: strings.Replace(v.query, "%s", ":task_id", 1), kinds: v.kinds}
		switch v.provider {
		case "volcengine":
			op.model = "seedance-native"
		case "minimax_video":
			op.model = "MiniMax-H3"
		case "vidu":
			op.model = "viduq2"
			op.action = strings.TrimPrefix(v.create, "/ent/v2/")
		case "kling_video":
			op.model = "kling-4.0"
			op.create = strings.Replace(v.create, "seedance-test", op.model, 1)
			op.endpoint = op.create
			op.action = strings.Split(v.create, "/")[1]
			op.query = "/tasks"
		}
		fields := v.native + `,"fixture_extension":9007199254740993`
		if v.provider != "kling_video" {
			fields = fmt.Sprintf(`"model":%q,%s`, op.model, fields)
		}
		op.input = "{" + fields + "}"
		if op.provider == "volcengine" {
			op.wire = "{" + fields + `,"resolution":"480p","execution_expires_after":3600}`
		}
		ops = append(ops, op)
	}
	one := []string{"video"}
	ops = append(ops,
		proofVideoOp{"hailuo", "hailuo", "MiniMax-Hailuo-2.3", "hailuo-v1", "generation", "/v1/video_generation", "/v1/query/video_generation", "", `{"model":"MiniMax-Hailuo-2.3","prompt":"wind","duration":6,"resolution":"768P","prompt_optimizer":false}`, "", one},
		proofVideoOp{"kling", "kling", "kling-v1-6", "kling-v1", "text2video", "/v1/videos/text2video", "/v1/videos/text2video/:task_id", "", `{"model_name":"kling-v1-6","prompt":"wind","duration":"5","mode":"pro","negative_prompt":"noise"}`, "", one},
		proofVideoOp{"kling", "kling", "kling-v1-6", "kling-v1", "image2video", "/v1/videos/image2video", "/v1/videos/image2video/:task_id", "", `{"model_name":"kling-v1-6","prompt":"wind","image":"https://example.invalid/i","duration":"10","mode":"std"}`, "", one},
		proofVideoOp{"jimeng", "jimeng_gateway", jmModel, "jimeng-v3", "generation", jimengSubmit, jimengQuery, "/jimeng" + jimengSubmit, `{"req_key":"jimeng_t2v_v30_1080p","prompt":"sea","aspect_ratio":"16:9","frames":241,"seed":17}`, "", one},
	)
	for _, x := range []struct{ action, op, ref, extra, converted string }{
		{"generate", "generations", "image", `,"seconds":"5","resolution":"720p"`, `,"duration":5,"resolution":"720p"`},
		{"edit", "edits", "video", "", ""},
		{"extend", "extensions", "video", "", `,"duration":6`},
	} {
		body := fmt.Sprintf(`{"model":%q,"prompt":"storm",%q:{"url":"https://example.invalid/marker"}`, xaModel, x.ref)
		ops = append(ops, proofVideoOp{"xai", "xai_video", xaModel, "xai-v1", x.action, "/v1/videos/" + x.op, "/v1/videos/:request_id", "", body + x.extra + "}", body + x.converted + "}", one})
	}
	for i := range ops {
		if ops[i].endpoint == "" {
			ops[i].endpoint = ops[i].create
		}
		if ops[i].wire == "" {
			ops[i].wire = ops[i].input
		}
	}
	return ops
}

func (op proofVideoOp) auth() string {
	switch op.provider {
	case "vidu":
		return "Token synthetic-auth"
	case "xai_video":
		return "Bearer sk-fake-xai"
	default:
		return "Bearer synthetic-auth"
	}
}

type proofVideoExchange struct {
	kind, method, target, auth, body string
	status                           int
	reply, contentType               string
}

func (op proofVideoOp) submit(remote string) proofVideoExchange {
	ack := `{"task_id":%q,"base_resp":{"status_code":0}}`
	switch op.provider {
	case "volcengine":
		ack = `{"id":%q,"status":"queued"}`
	case "xai_video":
		ack = `{"request_id":%q}`
	case "kling", "kling_video":
		ack = `{"code":0,"data":{"task_id":%q,"task_status":"submitted"}}`
	case "jimeng_gateway":
		ack = `{"code":10000,"message":"Success","data":{"task_id":%q}}`
	case "vidu":
		ack = `{"task_id":%q,"state":"created"}`
	}
	x := proofVideoExchange{"submit", "POST", op.endpoint, op.auth(), op.wire, 200, fmt.Sprintf(ack, remote), "application/json"}
	if remote == "" {
		x.status = 400
		x.reply = `{"error":{"code":"invalid_argument","message":"invalid input private-diagnostic"}}`
	}
	return x
}

// Only the v1 Hailuo driver resolves a file ID in this fixture. No
// customer query is allowed to trigger that second network hop.
func (op proofVideoOp) poll(remote, cdn string, failed bool) []proofVideoExchange {
	x := proofVideoExchange{"poll", "GET", strings.Replace(op.query, ":task_id", remote, 1), op.auth(), "", 200, "", "application/json"}
	var ok, bad string
	switch op.provider {
	case "volcengine":
		x.target = op.endpoint + "/" + remote
		ok = `{"id":"$id","status":"succeeded","duration":8.5,"content":{"video_url":"$cdn/1","last_frame_url":"$cdn/2"}}`
		bad = `{"id":"$id","status":"failed","error":{"code":"InvalidParameter","message":"invalid input"}}`
	case "minimax_video":
		ok = `{"task":{"id":"$id","status":"succeeded","duration":8,"content":{"url":"$cdn/1"}},"base_resp":{"status_code":0}}`
		bad = `{"task":{"id":"$id","status":"failed","error":{"message":"invalid input"}},"base_resp":{"status_code":0}}`
	case "hailuo":
		x.target += "?task_id=" + remote
		ok = `{"task_id":"$id","status":"Success","file_id":"file-$id","base_resp":{"status_code":0}}`
		bad = `{"task_id":"$id","status":"Fail","base_resp":{"status_code":0}}`
	case "vidu":
		ok = `{"task_id":"$id","state":"success","creations":[{"url":"$cdn/1","cover_url":"$cdn/3","duration":8},{"url":"$cdn/2","last_frame_url":"$cdn/4","duration":8.5}]}`
		bad = `{"task_id":"$id","state":"failed","err_code":"invalid_input","creations":[]}`
	case "kling_video":
		x.target += "?task_ids=" + remote
		ok = `{"code":0,"data":[{"task_id":"$id","status":"succeeded","outputs":[{"url":"$cdn/1","duration":"8"},{"url":"$cdn/2","duration":"8.5"}]}]}`
		bad = `{"code":0,"data":[{"task_id":"$id","status":"failed","message":"invalid input"}]}`
	case "kling":
		ok = `{"code":0,"data":{"task_id":"$id","task_status":"succeed","task_result":{"videos":[{"url":"$cdn/1","duration":"5"}]}}}`
		bad = `{"code":0,"data":{"task_id":"$id","task_status":"failed","task_status_msg":"invalid input"}}`
	case "jimeng_gateway":
		x.method = "POST"
		x.target = "/jimeng" + jimengQuery
		x.body = fmt.Sprintf(`{"req_key":%q,"task_id":%q}`, op.model, remote)
		ok = `{"code":10000,"data":{"task_id":"$id","status":"done","video_url":"$cdn/1"}}`
		bad = `{"code":10000,"data":{"task_id":"$id","status":"failed"}}`
	case "xai_video":
		x.target = "/v1/videos/" + remote
		ok = `{"request_id":"$id","status":"done","video":{"respect_moderation":true,"url":"$cdn/1","duration":5.5},"usage":{"cost_in_usd_ticks":9007199254740993}}`
		bad = `{"request_id":"$id","status":"failed","error":{"message":"private-diagnostic"}}`
	}
	if failed {
		ok = bad
	}
	x.reply = strings.NewReplacer("$cdn", cdn+"/"+remote, "$id", remote).Replace(ok)
	result := []proofVideoExchange{x}
	if !failed && op.provider == "hailuo" {
		result = append(result, proofVideoExchange{"read", "GET", "/v1/files/retrieve?file_id=file-" + remote, op.auth(), "", 200,
			fmt.Sprintf(`{"file":{"file_id":"file-%s","download_url":"%s/%s/1"},"base_resp":{"status_code":0}}`, remote, cdn, remote), "application/json"})
	}
	return result
}

type proofVideoOrigin struct {
	t                     *testing.T
	mu                    sync.Mutex
	queue                 []proofVideoExchange
	submits, polls, reads int
}

func (o *proofVideoOrigin) expect(exchanges ...proofVideoExchange) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.queue) > 0 {
		o.t.Error("previous exchange missing")
	}
	o.queue = exchanges
}

func proofVideoBody(raw []byte, want string) bool {
	if want == "" {
		return len(raw) == 0
	}
	parse := func(s string) map[string]any {
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		var v map[string]any
		if !json.Valid([]byte(s)) || dec.Decode(&v) != nil {
			return nil
		}
		return v
	}
	got, expected := parse(string(raw)), parse(want)
	if identifier, ok := got["safety_identifier"]; ok {
		if expected["model"] != "seedance-native" || identifier == "" {
			return false
		}
		delete(got, "safety_identifier")
	}
	return expected != nil && reflect.DeepEqual(got, expected)
}

func (o *proofVideoOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.queue) == 0 {
		o.t.Errorf("unexpected upstream %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
		return
	}
	x := o.queue[0]
	o.queue = o.queue[1:]
	if r.Method != x.method || r.URL.RequestURI() != x.target || r.Header.Get("Authorization") != x.auth || r.Header.Get("Cookie") != "" || r.Header.Get("X-API-Key") != "" {
		o.t.Errorf("%s method/path or authorization mismatch on %s (wanted %s)", x.kind, r.URL.Path, x.target)
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil || !proofVideoBody(raw, x.body) {
		o.t.Errorf("wire fields differ on %s, rounded_extension=%v", x.target, strings.Contains(string(raw), `"fixture_extension":9007199254740992`))
	}
	switch x.kind {
	case "submit":
		o.submits++
	case "poll":
		o.polls++
	case "read":
		o.reads++
	default:
		o.t.Error("unknown exchange")
	}
	w.Header().Set("Content-Type", x.contentType)
	w.WriteHeader(x.status)
	fmt.Fprint(w, x.reply)
}
