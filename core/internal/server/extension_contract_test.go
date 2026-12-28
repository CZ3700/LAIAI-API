package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func signedChatRig(t *testing.T) (*mediaRig, *extensionFixture, *atomic.Int32, string) {
	t.Helper()
	var count atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"text":"signed-ok","stop":"stop"}}`)
	}))
	t.Cleanup(mock.Close)
	rig, f := newPGAdapterRig(t, mock.URL)
	digest := f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), nil)
	return rig, f, &count, digest
}

func TestE03SessionCannotFollowReplacedAccount(t *testing.T) {
	rig, f, signed, _ := signedChatRig(t)
	if w := f.chat(t, "before", textInput()); w.Code != 200 {
		t.Fatal(w.Code)
	}
	var before, after relay.ChannelCredential
	load := func(c *relay.ChannelCredential) {
		if err := rig.db.Where("channel_id=?", f.channel).Take(c).Error; err != nil {
			t.Fatal(err)
		}
	}
	load(&before)
	w, _ := f.srv.doAdmin(t, "PUT", fmt.Sprintf("/api/admin/channels/%d", f.channel), map[string]any{"api_key": "other-synthetic-account"})
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	load(&after)
	if before.ID != after.ID || before.Fingerprint == after.Fingerprint {
		t.Fatal("expected in-place credential replacement")
	}
	peer := *f
	peer.srv = rig.other
	if w := peer.chat(t, "after", textInput()); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := peer.chat(t, "before", textInput()); w.Code < 400 || signed.Load() != 2 {
		t.Fatalf("old session moved, code=%d attempts=%d", w.Code, signed.Load())
	}
	mediaSQL(t, rig.db, "UPDATE adapter_references SET account_hash='' WHERE org_id=?", f.org)
	if w := peer.chat(t, "after", textInput()); w.Code < 400 || signed.Load() != 2 {
		t.Fatal("unproved historical account repinned")
	}
}

func TestE01FilterSignedFieldsBeforePriority(t *testing.T) {
	_, f, signed, _ := signedChatRig(t)
	var native atomic.Int32
	alt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		native.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, protocolChatOK)
	}))
	defer alt.Close()
	w, obj := f.srv.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "native", "provider": "openai", "base_url": alt.URL, "models": []string{"fx-model"}, "api_key": "synthetic"})
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
	mediaSQL(t, f.db, "UPDATE channels SET priority=CASE WHEN id=? THEN 300 ELSE 150 END WHERE id IN (?,?)", f.channel, f.channel, uint64(obj["id"].(float64)))
	f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	if w := f.chat(t, "pinned", textInput()); w.Code != 200 || signed.Load() != 1 {
		t.Fatal("signed route unavailable")
	}
	for k, v := range map[string]any{"seed": 123, "top_p": 0.7, "max_completion_tokens": 17, "messages": []any{map[string]string{"role": "user", "name": "sample", "content": "hi"}}} {
		in := textInput()
		in[k] = v
		before := native.Load()
		if w := f.chat(t, "pinned", in); w.Code < 400 || w.Code == 500 || native.Load() != before {
			t.Errorf("%s pinned status=%d", k, w.Code)
		}
		if w := f.chat(t, "new-"+k, in); w.Code != 200 || native.Load() != before+1 || signed.Load() != 1 {
			t.Errorf("%s fallback status=%d", k, w.Code)
		}
	}
}

func TestE02TrialRequiresIncrementalDecode(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", true)
	for i, fault := range []string{`if(x.finish_reason==="")throw Error("delta");`, `if(x.finish_reason==="")x.finish_reason="stop";`, `if(s.i && x.finish_reason==="stop")throw Error("state");`} {
		pkg := f.pkg(t, fmt.Sprintf("1.0.%d", i), "js", strings.Replace(extensionScript, "decodeEvent(x,s){", "decodeEvent(x,s){"+fault, 1), true)
		digest := f.post(t, "", "", pkg, 201)["digest"].(string)
		w, _ := f.srv.doAdmin(t, "POST", "/api/admin/extensions/"+digest+"/trial", map[string]any{})
		if w.Code < 400 || w.Code >= 500 {
			t.Errorf("trial fault %d, status=%d", i, w.Code)
		}
	}
}

func TestE03TrialReleaseDifference(t *testing.T) {
	_, f, _, baseline := signedChatRig(t)
	for i, kind := range []string{"version", "input", "output", "errors"} {
		p := f.pkg(t, fmt.Sprintf("1.0.%d", i+1), "mapping", "", false)
		var m map[string]any
		if err := json.Unmarshal(p.Manifest, &m); err != nil {
			t.Fatal(err)
		}
		switch kind {
		case "input":
			m["input"].(map[string]any)["temperature"].(map[string]any)["path"] = "temp_v2"
		case "output":
			m["output"].(map[string]any)["text"] = "new_result.text"
		case "errors":
			m["errors"] = map[string]string{"429": "rate_limit"}
		}
		p.Manifest, _ = json.Marshal(m)
		d := f.post(t, "", "", f.sign(t, p), 201)["digest"].(string)
		if trial := f.post(t, d, "trial", map[string]any{"against": baseline}, 200); trial["changed"] != (kind != "version") {
			t.Errorf("%s changed=%v", kind, trial["changed"])
		}
	}
}

func TestE03DirectoryAndRenewal(t *testing.T) {
	rig, f, sent, digest := signedChatRig(t)
	other, _ := seedUserWithCredit(t, rig.app, "other-directory@fixture.invalid", "10")
	f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	for _, path := range []string{"/v1/models", "/v1/models/fx-model", "/v1/capabilities?model=fx-model&operation=chat&requires=text"} {
		w, _ := f.srv.do(t, "GET", path, f.apiKey, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "fx-model") {
			t.Errorf("owner %s status=%d", path, w.Code)
		}
		w, _ = f.srv.do(t, "GET", path, other, nil)
		want := 404
		if path == "/v1/models" {
			want = 200
		}
		if w.Code != want || strings.Contains(w.Body.String(), "fx-model") {
			t.Errorf("unbound %s status=%d", path, w.Code)
		}
	}
	if sent.Load() != 0 {
		t.Fatal("directory dispatched")
	}
	revision := func() uint64 {
		var rev uint64
		if err := rig.peer.Raw("SELECT revision FROM route_generation WHERE singleton=1").Scan(&rev).Error; err != nil {
			t.Fatal(err)
		}
		return rev
	}
	mediaSQL(t, rig.db, "UPDATE adapter_versions SET approved_until=? WHERE digest=?", time.Now().Unix()-1, digest)
	before := revision()
	f.post(t, digest, "approve", map[string]any{"until": time.Now().Add(45 * time.Minute).Unix()}, 200)
	if revision() <= before {
		t.Fatal("renewal invisible to other gateways")
	}
}

func TestE03ColdRolloutUsesOnlySelectedRelease(t *testing.T) {
	_, f, sent, first := signedChatRig(t)
	second := f.publish(t, f.pkg(t, "2.0.0", "mapping", "", false), first)
	f.post(t, second, "activate", map[string]any{"org_id": f.org, "channel_id": f.channel, "model": "fx-model", "expected_revision": 1, "rollout_bps": 1}, 200)
	// The fixture tenant belongs to the previous cohort.
	for i, digest := range []string{"", second, first} {
		if digest != "" {
			mediaSQL(t, f.db, "UPDATE adapter_versions SET approved_until=? WHERE digest=?", time.Now().Unix()-1, digest)
		}
		f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
		w := f.chat(t, fmt.Sprintf("cold-%d", i), textInput())
		if (w.Code == 200) != (i < 2) || sent.Load() != min(int32(i+1), 2) {
			t.Fatalf("step %d code=%d calls=%d", i, w.Code, sent.Load())
		}
	}
}
