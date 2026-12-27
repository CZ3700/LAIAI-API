package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func (f *extensionFixture) mappedTaskPackage(t *testing.T, edit func(map[string]any)) relay.SignedAdapter {
	t.Helper()
	pkg := f.taskPkg(t, "1.0.0")
	var m map[string]any
	if err := json.Unmarshal(pkg.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	m["driver"], pkg.Script = "mapping", ""
	if edit != nil {
		edit(m["output"].(map[string]any))
	}
	var err error
	pkg.Manifest, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return f.sign(t, pkg)
}

func TestAdapterTaskDirectReferences(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", false)
	for field, source := range map[string]string{"task_id": "id", "result_ref": "artifact"} {
		pkg := f.mappedTaskPackage(t, func(out map[string]any) {
			out[field] = map[string]any{"path": source, "enum": map[string]string{"synthetic-1": "synthetic-1", "job-1": "job-2"}}
		})
		w, _ := f.srv.doAdmin(t, "POST", "/api/admin/extensions", pkg)
		if w.Code != http.StatusBadRequest {
			t.Errorf("identity mapping %s accepted (%d)", field, w.Code)
		}
	}
	// Status names may still be normalized while IDs are direct renames.
	pkg := f.mappedTaskPackage(t, func(out map[string]any) {
		out["status"] = map[string]any{"path": "phase", "optional": true, "enum": map[string]string{"done": "succeeded", "work": "running"}}
	})
	f.publish(t, pkg, "")
}

func TestAdapterTaskTargetContinuity(t *testing.T) {
	var requests atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" || r.URL.Path != "/v1/jobs" {
			t.Errorf("task escaped to a native driver: %s %s", r.Method, r.URL.Path)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["model_id"] != "vendor-deployment-1" {
			t.Error("task was not encoded using the single persisted upstream model")
		}
		fmt.Fprint(w, `{"id":"job-1"}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	if err := f.db.Exec("UPDATE channels SET model_mapping=? WHERE id=?", `{"fx-model":"vendor-deployment-1","vendor-deployment-1":"wrong-double-map"}`, f.channel).Error; err != nil {
		t.Fatal(err)
	}
	f.srv.srv.invalidateCache(relay.KindChannel, "")
	digest := f.publish(t, f.mappedTaskPackage(t, nil), "")
	f.switchVersion(t, digest, "activate", 0, 200)
	w, row := f.srv.do(t, "POST", "/v1/video/generations", f.apiKey, map[string]any{"model": "fx-model", "content": []any{map[string]string{"type": "text", "text": "synthetic"}}})
	if w.Code != http.StatusAccepted || requests.Load() != 1 {
		t.Fatalf("submission failed (%d)", w.Code)
	}
	taskID := row["id"].(string)
	if err := f.db.Exec("UPDATE channels SET provider='sora' WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	f.srv.srv.invalidateCache(relay.KindChannel, "")
	if _, err := f.srv.srv.taskService.SyncTask(t.Context(), f.org, taskID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("UPDATE tasks SET status='succeeded',result_ref='asset-1' WHERE task_id=?", taskID).Error; err != nil {
		t.Fatal(err)
	}
	f.srv.doRaw(t, "GET", "/v1/video/generations/"+taskID+"/content", f.apiKey)
	if err := f.db.Exec("UPDATE tasks SET result_ref='', result_url=? WHERE task_id=?", up.URL+"/untrusted", taskID).Error; err != nil {
		t.Fatal(err)
	}
	f.srv.doRaw(t, "GET", "/v1/video/generations/"+taskID+"/content", f.apiKey)
	if requests.Load() != 1 {
		t.Errorf("task escaped after provider drift, %d total dispatches", requests.Load())
	}
}

func TestExtensionTrialAllChatModes(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", true)
	tests := []struct{ name, from, to string }{
		{"missing nonstream decode", "decode(x){return x},", ""},
		{"failed nonstream encode", "encode(x){", "encode(x){if(!x.stream) throw Error('invalid')\n"},
		{"stream missing terminal", "return {output:x,state:{i:seq}}", "x.finish_reason='';return {output:x,state:{i:seq}}"},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			script := strings.Replace(extensionScript, tc.from, tc.to, 1)
			if script == extensionScript {
				t.Fatal("fixture was not modified")
			}
			pkg := f.pkg(t, fmt.Sprintf("%d.0.0", i+1), "js", script, true)
			row := f.post(t, "", "", pkg, 201)
			digest := row["digest"].(string)
			w, _ := f.srv.doAdmin(t, "POST", "/api/admin/extensions/"+digest+"/trial", map[string]any{})
			if w.Code == 200 {
				t.Error("missing runtime mode was certified")
			}
			f.post(t, digest, "approve", map[string]any{"until": pkg.ExpiresAt - 1}, 409)
		})
	}
}

func TestExtensionExplicitProbe(t *testing.T) {
	var sent atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"synthetic"}]}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	probe := func(provider string) int {
		w, _ := f.srv.doAdmin(t, "POST", "/api/admin/channels/probe", map[string]any{"provider": provider, "api_key": "synthetic", "base_url": up.URL})
		return w.Code
	}
	for _, provider := range []string{"fixture", "newapi"} {
		if probe(provider) != 400 || sent.Load() != 0 {
			t.Errorf("unknown explicit provider %q reached /models", provider)
		}
	}
	if out := f.srv.srv.relay.ProbeChannel(t.Context(), "synthetic", up.URL, "fixture", false); out.OK || sent.Load() != 0 {
		t.Fatal("unknown direct probe reached /models")
	}
	for _, provider := range []string{"", "openai_compatible", "openai"} {
		before := sent.Load()
		if probe(provider) != 200 || sent.Load() != before+1 {
			t.Errorf("compatibility lost for %q", provider)
		}
	}
}

func TestExtensionDeactivateWithoutPublisher(t *testing.T) {
	var sent atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	digest := f.publish(t, f.pkg(t, "1.0.0", "mapping", "", false), "")
	f.switchVersion(t, digest, "activate", 0, 200)
	if w := f.chat(t, "existing", textInput()); w.Code != 200 || sent.Load() != 1 {
		t.Fatal("could not pin initial session")
	}
	prior := f.srv.srv.extensions
	t.Setenv("LAIAI_ADAPTER_PUBLIC_KEYS", "")
	f.srv.srv.extensions = relay.NewExtensionStore(f.db)
	f.srv.srv.relay.Extensions = f.srv.srv.extensions
	f.switchVersion(t, digest, "deactivate", 0, 409)
	f.switchVersion(t, digest, "deactivate", 1, 200)
	f.switchVersion(t, digest, "deactivate", 2, 409)
	scope := relay.ExtensionScope{OrgID: f.org, ChannelID: f.channel, Model: "fx-model"}
	b, err := f.srv.srv.extensions.Binding(t.Context(), scope, "chat.text")
	if err != nil || b.Digest != "" || b.PreviousDigest != digest || b.Revision != 2 {
		t.Fatalf("deactivation did not preserve history (%+v %v)", b, err)
	}
	events, err := f.srv.srv.extensions.History(t.Context(), digest)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Action == "deactivate" && e.PreviousDigest == digest && e.Revision == 2 && e.Actor != "" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("expected a single committed deactivation, got %d", n)
	}
	if w := f.chat(t, "existing", textInput()); w.Code == 200 || sent.Load() != 1 {
		t.Fatal("removed key still permitted execution")
	}
	f.srv.srv.extensions = prior
	f.srv.srv.relay.Extensions = prior
	if w := f.chat(t, "new", textInput()); w.Code == 200 || sent.Load() != 1 {
		t.Fatal("deactivation accepted a new session")
	}
	if w := f.chat(t, "existing", textInput()); w.Code != 200 || sent.Load() != 2 {
		t.Fatal("deactivation destroyed an existing trusted session")
	}
}

func TestCredentialTaskContinuationRejectsTargetDrift(t *testing.T) {
	var requests atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"job-1","status":"queued"}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	if err := f.db.Exec("UPDATE channels SET provider='sora' WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("INSERT INTO tasks(task_id,org_id,api_key_id,model,channel_id,channel_config_id,provider,status,hold_id,upstream_task_id,result_ref) VALUES('task-target',?,1,'m',?,0,'sora','queued',7,'job-1','job-1')", f.org, f.channel).Error; err != nil {
		t.Fatal(err)
	}
	poll := func() {
		t.Helper()
		if _, err := f.srv.srv.taskService.SyncTask(t.Context(), f.org, "task-target", false); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	if requests.Load() != 1 {
		t.Fatal("native continuation was not exercised")
	}
	for _, tc := range []struct {
		provider string
		config   uint64
	}{{"veo", 0}, {"sora", 777}} {
		if err := f.db.Exec("UPDATE tasks SET status='queued',provider=?,channel_config_id=? WHERE task_id='task-target'", tc.provider, tc.config).Error; err != nil {
			t.Fatal(err)
		}
		poll()
		if err := f.db.Exec("UPDATE tasks SET status='succeeded' WHERE task_id='task-target'").Error; err != nil {
			t.Fatal(err)
		}
		f.srv.doRaw(t, "GET", "/v1/video/generations/task-target/content", f.apiKey)
		if requests.Load() != 1 {
			t.Fatalf("target drift sent requests through parent (%+v, count=%d)", tc, requests.Load())
		}
	}
}
