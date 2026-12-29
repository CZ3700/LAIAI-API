package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
)

func TestE05ModelDeclarations(t *testing.T) {
	path := os.Getenv("LAIAI_TEST_MODEL_INVENTORY")
	if path == "" {
		t.Skip("opt in with scripts/relay-conformance/models/run.py")
	}
	dsn, err := url.Parse(os.Getenv("LAIAI_PG_TEST_DSN"))
	if err != nil || (dsn.Scheme != "postgres" && dsn.Scheme != "postgresql") || dsn.Fragment != "" {
		t.Fatal("disposable local PostgreSQL required")
	}
	params, err := url.ParseQuery(dsn.RawQuery)
	host := dsn.Hostname()
	if host == "" {
		host = params.Get("host")
	}
	if err != nil || len(params["host"]) > 1 || dsn.Hostname() != "" && params.Has("host") || strings.Contains(host, ",") ||
		params.Has("options") || params.Has("hostaddr") || params.Has("service") || params.Has("search_path") ||
		!strings.HasPrefix(host, "/") && !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, host) {
		t.Fatal("only an isolated local PostgreSQL without a preset schema is supported")
	}
	data, err := os.ReadFile(path)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	if err != nil || sum != "9f8b20db6c1040b148cb74d2141a056d49841a89bdb6da2cd785b747456ac256" {
		t.Fatal("unexpected inventory")
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.Comma = '\t'
	rows, err := reader.ReadAll()
	if err != nil || len(rows) != 122 {
		t.Fatal("incomplete inventory")
	}
	binding := map[string]string{
		"reference": "0143253591179419b6a1a374ee8e350018dd6c66", "inventory": sum,
		"candidate": os.Getenv("LAIAI_TEST_MODEL_REVISION"), "go": runtime.Version(),
	}
	marker, _ := json.Marshal(binding)
	t.Logf("BINDING %s", marker)
	var cases, regional, global []modelCase
	for _, row := range rows[1:] {
		c := exampleModel(t, row[0], row[1])
		if !slices.Contains(strings.Split(row[2], ","), c.provider) {
			t.Fatal("wrong upstream family for " + c.model)
		}
		cases = append(cases, c)
		if c.omni() {
			global = append(global, c)
		} else {
			regional = append(regional, c)
		}
	}
	if len(regional) != 118 || len(global) != 3 {
		t.Fatal("unclassified model")
	}
	origin := &modelOrigin{t: t}
	up := httptest.NewServer(origin)
	t.Cleanup(up.Close)
	m := newModelGateway(t, up.URL, regional)
	omni := newModelGateway(t, up.URL, global)
	for i, c := range cases {
		// Never carry a failed attempt or open hold into a new case.
		if !t.Run(c.family+"/"+c.model, func(t *testing.T) {
			target := m
			if c.omni() {
				target = omni
			}
			c.check(t, target, origin, fmt.Sprintf("private-model-%d", i+1))
		}) {
			return
		}
	}
}

func newModelGateway(t *testing.T, base string, cases []modelCase) *proofVideoMatrix {
	t.Helper()
	r := newMediaRig(t, base, 300)
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	groups := map[string][]string{}
	var hosted []map[string]any
	for _, c := range cases {
		groups[c.provider] = append(groups[c.provider], c.model)
		if c.omni() {
			hosted = append(hosted, map[string]any{"vendor": "vertex-ai", "model": c.model, "operations": []string{"video"}})
		}
	}
	for _, provider := range slices.Sorted(maps.Keys(groups)) {
		models := groups[provider]
		suffix := map[string]string{"volcengine": "/api/v3", "sora": "/v1", "xai_video": "/v1", "veo": "/v1beta", "vertex": "/v1"}[provider]
		enableCreative(t, r, base+suffix, provider, models...)
		key := "synthetic-" + provider
		if provider == "vertex" {
			key = cloudServiceAccount(t, base+"/token")
			if len(hosted) > 0 {
				key = strings.Replace(key, "us-east5|", "global|", 1)
			}
		}
		replaceMediaAccount(t, r, provider, key)
		if provider == "xai_video" {
			var id uint64
			if err := r.db.Raw("SELECT id FROM channels WHERE name=?", provider).Scan(&id).Error; err != nil || id == 0 {
				t.Fatal("missing xAI channel")
			}
			var grants []map[string]any
			for _, name := range models {
				grants = append(grants, map[string]any{
					"provider": provider, "channel_id": id, "channel_config_id": 0, "model": name,
					"action": "generate", "reference": "none", "adapter_version": "xai-v1", "input": "json", "output": "json",
				})
			}
			r.policy["capabilities"] = grants
		}
	}
	for _, c := range cases {
		if c.product == "image" {
			mediaSQL(t, r.db, `UPDATE model_prices SET per_call_usd=0,image_usd=0.035 WHERE model=?`, c.model)
		}
	}
	r.configure(t)
	gateway := creativeApp(t, r, "alibaba,doubao,google,hailuo,jimeng,kling,sunoapi,vertex-ai,vidu,xai")
	if len(hosted) > 0 {
		config, err := json.Marshal(hosted)
		if err != nil {
			t.Fatal(err)
		}
		enableHostMedia(t, gateway, string(config))
	}
	gw := httptest.NewServer(gateway.engine)
	t.Cleanup(gw.Close)
	foreign, _ := seedUserWithCredit(t, r.app, "model-proof@example.invalid", "1")
	return &proofVideoMatrix{mediaRig: r, gateway: gateway, base: gw.URL, cdn: base, otherKey: r.key, foreign: foreign,
		limited: issueControlledKey(t, r.app, r.token, map[string]any{"model_limits": []string{"seedance-test"}}),
		client:  &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c modelCase) check(t *testing.T, m *proofVideoMatrix, o *modelOrigin, remote string) {
	t.Helper()
	m.key = issueControlledKey(t, m.app, m.token, map[string]any{"model_limits": []string{c.model}})
	before := hostLedger(t, m.mediaRig)
	post := func(key string, status int) []byte {
		return m.json(t, "POST", c.publicPath(), key, c.input, "", status)
	}
	missing := post("", 401)
	denied := post(m.limited, 403)
	if !bytes.Contains(missing, []byte("missing api key")) || !bytes.Contains(denied, []byte("this api key is not allowed to use model "+c.model)) || hostLedger(t, m.mediaRig) != before {
		t.Fatal("admission failed or created a hold")
	}
	status := 200
	if c.family == "sora" {
		status = 202
	}
	o.expect(c, c.exchanges(t, remote, m.cdn)...)
	raw := post(m.key, status)
	var receipt modelReceipt
	if c.syncImage() {
		receipt = c.checkImage(t, m, raw)
	} else {
		id := c.accepted(t, raw)
		if id == "" || nativePlatformID.FindString(id) != id {
			t.Fatal("missing platform task ID")
		}
		m.other.srv.taskService.PollOnce(t.Context())
		receipt = c.checkBound(t, m, id)
		c.delivered(t, m, id)
	}
	after := hostLedger(t, m.mediaRig)
	if after.Captures-before.Captures != 1 || before.Releases != after.Releases {
		t.Fatal("expected one net settlement")
	}
	observation := o.observe(t, c)
	observation["attempts"], observation["delivery"] = receipt.Attempts, receipt.Delivery
	observation["http"], observation["missing"], observation["denied"], observation["captures"] = status, 401, 403, after.Captures-before.Captures
	payload, err := json.Marshal(observation)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("MODEL %s", payload)
}

func (c modelCase) accepted(t *testing.T, raw []byte) string {
	t.Helper()
	switch c.provider {
	case "dashscope":
		id, _ := aliOutput(t, raw, "PENDING")
		return id
	case "veo", "vertex":
		if c.omni() {
			obj := creativeJSON(t, raw)
			id, _ := obj["id"].(string)
			if obj["object"] != "video" || obj["model"] != c.model || obj["status"] != "queued" {
				t.Fatal("wrong Omni receipt")
			}
			return id
		}
		return googleStatus(t, c.google, raw, "pending")
	case "sora":
		obj := creativeJSON(t, raw)
		id, _ := obj["id"].(string)
		if obj["status"] != "queued" || obj["model"] != c.model {
			t.Fatal("invalid Sora acknowledgement")
		}
		return id
	case "suno":
		obj := creativeJSON(t, raw)
		id, _ := obj["data"].(string)
		if obj["code"] != "success" {
			t.Fatal("invalid Suno acknowledgement")
		}
		return id
	default:
		return c.receipt(t, raw)
	}
}

type modelReceipt struct {
	Attempts int
	Delivery string
}

func (c modelCase) checkBound(t *testing.T, m *proofVideoMatrix, id string) modelReceipt {
	t.Helper()
	assertTerminal(t, m.mediaRig, id, "succeeded")
	var rec modelReceipt
	res := m.peer.Raw(`SELECT l.attempts, a.delivery FROM tasks t JOIN task_runs r USING(task_id)
		JOIN logs l ON l.request_id=t.task_id AND l.org_id=t.org_id AND l.api_key_id=t.api_key_id AND l.model=t.model
		JOIN invocation_attempts a ON a.request_id=r.initial_request_id AND a.org_id=t.org_id AND a.channel_id=t.channel_id
		JOIN task_steps s ON s.task_id=t.task_id JOIN ledger_holds h ON h.id=t.hold_id
		JOIN api_keys k ON t.api_key_id=k.id JOIN channels ch ON ch.id=t.channel_id
		WHERE t.task_id=? AND t.org_id=? AND k.org_id=t.org_id AND k.key_hash=? AND k.model_limits=?
		AND t.provider=? AND t.model=? AND t.upstream_model=t.model AND ch.name=t.provider AND t.workflow_version=2
		AND r.org_id=t.org_id AND r.api_key_id=t.api_key_id AND r.origin_provider=t.provider
		AND a.terminal='completed' AND a.effect='accepted' AND a.status_code=200 AND a.adapter_version=s.trace_adapter_version
		AND a.operation='task_create' AND s.confirmation='accepted' AND s.trace_status_code=200 AND h.status=1 AND h.captured_amount=t.cost_usd AND t.cost_usd>0
		AND (SELECT count(*) FROM ledger_journal j WHERE j.hold_id=h.id AND j.kind='capture' AND j.delta=-t.cost_usd)=1
		AND EXISTS (SELECT 1 FROM task_artifacts f WHERE f.task_id=t.task_id AND f.org_id=t.org_id
			AND f.visibility='customer' AND f.ordinal=1 AND f.kind=? AND f.reference_enc<>'')`,
		id, m.org, identity.KeyHash(m.key), c.model, c.provider, c.model, c.product).Scan(&rec)
	if res.Error != nil || res.RowsAffected != 1 || rec.Attempts != 1 || rec.Delivery != "available" {
		t.Fatalf("task, dispatch, model, artifact or settlement binding mismatch rows=%d receipt=%+v err=%v", res.RowsAffected, rec, res.Error)
	}
	return rec
}

func (c modelCase) delivered(t *testing.T, m *proofVideoMatrix, id string) {
	t.Helper()
	list := "/v1/tasks/" + id + "/artifacts"
	for _, wrongKey := range []string{m.otherKey, m.foreign} {
		hidden := m.json(t, "GET", list, wrongKey, "", "", 404)
		if bytes.Contains(hidden, []byte(id)) || bytes.Contains(hidden, []byte("/artifacts/")) {
			t.Fatal("foreign artifact reference")
		}
	}
	path := list + "/1/content"
	switch c.provider {
	case "dashscope":
		raw := m.json(t, "GET", "/alibaba"+aliQuery+id, m.key, "", "", 200)
		got, out := aliOutput(t, raw, "SUCCEEDED")
		if got != id || c.product == "video" && out["video_url"] != path ||
			c.product == "image" && !bytes.Contains(raw, []byte(`"results":[{"url":"`+path+`"}]`)) {
			t.Fatal("wrong DashScope result")
		}
	case "veo", "vertex":
		if c.omni() {
			path := mediaPath + "/" + id
			obj := creativeJSON(t, m.json(t, "GET", path, m.key, "", "", 200))
			if obj["object"] != "video" || obj["status"] != "completed" || obj["id"] != id || obj["model"] != c.model || obj["result_url"] != path+"/content" {
				t.Fatal("wrong Omni result")
			}
			if got := m.request(t, "GET", path+"/content", m.key, "", "", 200, "video/mp4"); string(got) != string(omniVideoClip(t)) {
				t.Fatal("wrong Omni bytes")
			}
			break
		}
		method, route, body := c.google.read(id)
		if googleStatus(t, c.google, m.json(t, method, route, m.key, body, "", 200), "success") != id {
			t.Fatal("wrong cloud operation")
		}
	case "sora":
		obj := creativeJSON(t, m.json(t, "GET", mediaPath+"/"+id, m.key, "", "", 200))
		if obj["id"] != id || obj["model"] != c.model || obj["status"] != "succeeded" || obj["result_url"] != path {
			t.Fatal("wrong Sora delivery")
		}
	case "vidu":
		var view struct {
			ID, Type, Model, State string
			Creations              []struct{ URL string }
		}
		raw := m.json(t, "GET", "/vidu/ent/v2/tasks/"+id+"/creations", m.key, "", "", 200)
		if json.Unmarshal(raw, &view) != nil || view.ID != id || view.Type != c.action || view.Model != c.model || view.State != "success" ||
			len(view.Creations) != 1 || view.Creations[0].URL != path {
			t.Fatal("incorrect Vidu delivery")
		}
	case "suno":
		raw := m.json(t, "GET", creativeFetch("/suno/", id), m.key, "", "", 200)
		view := parseCreativeViews(t, raw, true, false)[0]
		view.check(t, true, id, "SUCCESS")
		if c.product == "text" {
			if len(view.Data) != 1 || view.Data[0].Text != "test-marker" || view.Data[0].Title != "marker-title" {
				t.Fatal("missing Suno text")
			}
		} else if len(view.Data) != 2 || view.Data[0].Audio != path || view.Data[1].Audio != list+"/2/content" || view.Data[0].Cover != list+"/3/content" {
			t.Fatal("incorrect clip order")
		}
	default:
		m.result(t, c.proofVideoOp, "/"+c.family+c.query, id, false)
	}
}

func (c modelCase) checkImage(t *testing.T, m *proofVideoMatrix, raw []byte) modelReceipt {
	t.Helper()
	const image = "https://cdn.invalid/output.png"
	var obj struct {
		Data   []struct{ URL string }
		Output struct {
			Choices []struct {
				Message struct{ Content []struct{ Image string } }
			}
		}
	}
	if json.Unmarshal(raw, &obj) != nil {
		t.Fatal("invalid image JSON")
	}
	choices := obj.Output.Choices
	if c.provider == "volcengine" {
		if len(obj.Data) != 1 || obj.Data[0].URL != image {
			t.Fatal("missing Seedream URL")
		}
	} else if len(choices) != 1 || len(choices[0].Message.Content) != 1 || choices[0].Message.Content[0].Image != image {
		t.Fatal("missing DashScope image")
	}
	var rec modelReceipt
	waitFor(t, func() bool {
		res := m.peer.Raw(`SELECT l.attempts,a.delivery FROM logs l JOIN api_keys k ON k.id=l.api_key_id JOIN channels ch ON ch.id=l.channel_id
			JOIN invocation_attempts a ON a.request_id=l.request_id AND a.org_id=l.org_id AND a.channel_id=ch.id
			WHERE l.org_id=? AND k.org_id=l.org_id AND k.key_hash=? AND k.model_limits=l.model AND ch.name=?
			AND a.terminal='completed' AND a.effect='accepted' AND a.status_code=200
			AND l.model=? AND l.modality='image' AND l.cost_usd=0.035`,
			m.org, identity.KeyHash(m.key), c.provider, c.model).Scan(&rec)
		if res.Error != nil || res.RowsAffected > 1 {
			t.Fatalf("image attempt count=%d err=%v", res.RowsAffected, res.Error)
		}
		return res.RowsAffected == 1
	}, true)
	if rec.Attempts != 1 || rec.Delivery != "delivered" {
		t.Fatalf("invalid image attempt %+v", rec)
	}
	return rec
}
