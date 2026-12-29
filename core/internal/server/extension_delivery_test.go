package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Cross-check protocol governance with a signed, versioned mapping. Neither an
// absent counter nor EOF carrying an unfinished delta can masquerade as success.
func TestE02MappedDelivery(t *testing.T) {
	var mode atomic.Int32
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch mode.Load() {
		case 0:
			fmt.Fprint(w, "event: delta\r\ndata: {\"result\":{\"text\":\"one\",\r\ndata: \"stop\":\"stop\",\"in\":0,\"out\":0}}\r\n\r\ndata: [DONE]\r\n\r\n")
		case 1:
			fmt.Fprint(w, "data: {\"result\":{\"text\":\"partial\",\"stop\":\"\",\"in\":1,\"out\":2}}\n\n")
		case 2:
			fmt.Fprint(w, "event: error\ndata: {\"result\":{\"text\":\"untrusted\",\"stop\":\"stop\",\"in\":1,\"out\":2}}\n\n")
		}
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	pkg := f.pkg(t, "1.0.0", "mapping", "", true)
	var manifest map[string]any
	if err := json.Unmarshal(pkg.Manifest, &manifest); err != nil {
		t.Fatal(err)
	}
	output := manifest["output"].(map[string]any)
	output["prompt_tokens"] = "result.in"
	output["completion_tokens"] = "result.out"
	pkg.Manifest, _ = json.Marshal(manifest)
	digest := f.publish(t, f.sign(t, pkg), "")
	f.switchVersion(t, digest, "activate", 0, 200)
	req := textInput()
	req["stream"] = true
	for i := int32(0); i < 3; i++ {
		mode.Store(i)
		w := f.chat(t, "", req)
		body := w.Body.String()
		if i == 0 {
			if w.Code != 200 || !strings.Contains(body, `"prompt_tokens":0`) || !strings.Contains(body, `"completion_tokens":0`) || strings.Count(body, "[DONE]") != 1 {
				t.Errorf("missing explicit zero or terminal: %d %.200s", w.Code, body)
			}
		} else if strings.Contains(body, "[DONE]") || !strings.Contains(body, `"error"`) || strings.Contains(body, "untrusted") {
			t.Errorf("failure %d was not isolated: %d %.200s", i, w.Code, body)
		}
		if calls.Load() != i+1 {
			t.Fatalf("unexpected redispatch: %d", calls.Load())
		}
	}
}

// Run a signed asynchronous driver through a different gateway for each
// step. A workflow v2 download has no plaintext result_ref on the task.
func TestE03MaterializedVersionPin(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := json.Marshal(map[string]ed25519.PublicKey{"release": pub})
	t.Setenv("LAIAI_ADAPTER_PUBLIC_KEYS", string(keys))
	var posts, polls, gets atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upstream-key-1" {
			t.Errorf("wrong upstream identity")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/jobs":
			posts.Add(1)
			fmt.Fprint(w, `{"id":"remote-1"}`)
		case "GET /v1/jobs/remote-1":
			polls.Add(1)
			fmt.Fprint(w, `{"id":"remote-1","phase":"succeeded","artifact":"opaque-1","tokens":7}`)
		case "GET /v1/jobs/opaque-1/content":
			gets.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "signed-artifact")
		default:
			t.Errorf("unbound dispatch %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 12)
	rig.policy["models"] = map[string]any{"fx-model": map[string]any{"create_rpm": 12}}
	rig.configure(t)
	mediaSQL(t, rig.db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	w, obj := rig.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "fx-task", "provider": "fixture", "base_url": up.URL, "api_key": "upstream-key-1", "models": []string{"fx-model"}})
	if w.Code != 201 {
		t.Fatalf("channel %d %v", w.Code, obj)
	}
	f := extensionFixture{srv: rig.app, apiKey: rig.key, private: priv, db: rig.db, org: rig.org, channel: uint64(obj["id"].(float64))}
	w, _ = rig.app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{"model": "fx-model", "input_usd_per_1m": "0", "output_usd_per_1m": "1"})
	if w.Code != 200 {
		t.Fatalf("price %d", w.Code)
	}
	pkg := f.taskPkg(t, "1.0.0")
	var m map[string]any
	if err := json.Unmarshal(pkg.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	m["driver"] = "mapping"
	pkg.Manifest, _ = json.Marshal(m)
	pkg.Script = ""
	digest := f.publish(t, f.sign(t, pkg), "")
	f.switchVersion(t, digest, "activate", 0, 200)
	body := `{"model":"fx-model","content":[{"type":"text","text":"synthetic"}]}`
	submit := func(app *gin999) string {
		w, obj := mediaReq(app, "POST", "/v1/video/generations", rig.key, body, map[string]string{"Idempotency-Key": "signed-task-example"})
		if w.Code != 202 {
			t.Fatalf("submit %d %.256s", w.Code, w.Body.String())
		}
		return obj["id"].(string)
	}
	id := submit(rig.app)
	if submit(rig.other) != id || posts.Load() != 1 {
		t.Fatal("cross-node duplicate")
	}
	f.switchVersion(t, digest, "rollback", 1, 200)
	if task, err := rig.other.srv.taskService.SyncTask(t.Context(), rig.org, id, false); err != nil || task == nil || task.Status != "succeeded" || task.WorkflowVersion != 2 {
		if task != nil {
			t.Logf("status %s version %d", task.Status, task.WorkflowVersion)
		}
		t.Fatalf("pinned poll failed %v; polls=%d", err, polls.Load())
	}
	path := mediaArtifacts(t, rig, id, "video")[0]
	var count int64
	if err := rig.db.Raw(`SELECT count(*) FROM tasks WHERE task_id=? AND coalesce(result_ref,'')=''`, id).Scan(&count).Error; err != nil || count != 1 {
		t.Fatalf("plaintext reference persisted: %d %v", count, err)
	}
	w, _ = mediaReq(rig.app, "GET", path, rig.key, "", nil)
	if w.Code != 200 || w.Body.String() != "signed-artifact" || gets.Load() != 1 || polls.Load() != 1 {
		t.Fatalf("download %d %.160s, calls %d %d", w.Code, w.Body.String(), gets.Load(), polls.Load())
	}
	mediaSQL(t, rig.db, "UPDATE channels SET provider='sora' WHERE id=?", f.channel)
	w, _ = mediaReq(rig.other, "GET", path, rig.key, "", nil)
	if w.Code < 400 || gets.Load() != 1 {
		t.Fatalf("target drift allowed: %d", w.Code)
	}
}
