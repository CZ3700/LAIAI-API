package adapterhost

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testScript = `({
 describe(){return {schema:1,operation:"chat.text"}},
 encode(x){if(typeof require!=="undefined"||typeof process!=="undefined"||typeof fetch!=="undefined")throw Error("API");return {value:x.value}},
 decode(x){return {text:x.text}},
 decodeEvent(x,s){const i=(s.i||0)+1;return {output:{text:x.value+i},state:{i}}},
 decodeTask(x){return {status:x.status}}
})`

func TestIsolatedWorker(t *testing.T) {
	ctx := t.Context()
	if _, err := Open(ctx, Config{}, testScript, strings.Repeat("a", 64), "chat.text"); !errors.Is(err, ErrIsolation) {
		t.Fatal("worker enabled without isolation")
	}
	path := filepath.Join(t.TempDir(), "adapter-worker")
	if output, err := exec.Command("go", "build", "-o", path, "../../cmd/adapter-worker").CombinedOutput(); err != nil {
		t.Fatalf("build: %v, %s", err, output)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	checkIsolatedWorker(t, Config{Worker: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
}

func checkIsolatedWorker(t *testing.T, config Config) {
	t.Helper()
	ctx := t.Context()
	wrong := Config{Worker: config.Worker, SHA256: strings.Repeat("0", 64)}
	if _, err := Open(ctx, wrong, testScript, strings.Repeat("a", 64), "chat.text"); !errors.Is(err, ErrIsolation) {
		t.Fatal("unchecked executable accepted")
	}
	open := func(script string) *Session {
		t.Helper()
		s, err := Open(ctx, config, script, strings.Repeat("b", 64), "chat.text")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	s := open(testScript)
	if !s.isolated {
		t.Fatal("no OS isolation acknowledgement")
	}
	if out, e := s.Call(ctx, "encode", 0, json.RawMessage(`{"value":0}`)); e != nil || string(out) != `{"value":0}` {
		t.Fatalf("encode: %s %v", out, e)
	}
	if out, e := s.Call(ctx, "decode", 0, json.RawMessage(`{"text":"OK"}`)); e != nil || string(out) != `{"text":"OK"}` {
		t.Fatal("decode failed")
	}
	if out, e := s.Call(ctx, "decodeEvent", 1, json.RawMessage(`{"value":"X"}`)); e != nil || string(out) != `{"text":"X1"}` {
		t.Fatalf("event: %s %v", out, e)
	}
	if _, e := s.Call(ctx, "decodeEvent", 1, json.RawMessage(`{"value":"X"}`)); !errors.Is(e, ErrSequence) {
		t.Fatal("duplicate event accepted")
	}
	if err := s.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Call(ctx, "decode", 0, json.RawMessage(`{}`)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("dead worker: %v", err)
	}
	for _, tc := range []struct {
		name   string
		script string
		want   error
	}{
		{"infinite loop", `while(true){}`, ErrTimeout},
		{"script error", `throw new Error("must-not-leak")`, ErrTransform},
		{"non-object output", `return "hello"`, ErrInvalid},
		{"oversized state", `return {state:{data:"X".repeat(65536)},output:{text:"x"}}`, ErrInvalid},
	} {
		session := open(strings.Replace(testScript, "const i=(s.i||0)+1;return {output:{text:x.value+i},state:{i}}", tc.script, 1))
		if _, err := session.Call(ctx, "decodeEvent", 1, json.RawMessage(`{}`)); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v want %v", tc.name, err, tc.want)
		}
		if _, err := session.Call(ctx, "decode", 0, json.RawMessage(`{}`)); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: worker not discarded", tc.name)
		}
	}
	clean := open(strings.Replace(testScript, "const i=(s.i||0)+1", "if(globalThis.seen || Array.prototype.seen) throw Error(); globalThis.seen=Array.prototype.seen=true; const i=(s.i||0)+1", 1))
	for i := 1; i <= 4; i++ {
		out, err := clean.Call(ctx, "decodeEvent", uint64(i), json.RawMessage(`{"value":"X"}`))
		if err != nil || string(out) != fmt.Sprintf(`{"text":"X%d"}`, i) {
			t.Fatalf("event %d leaked realm state or lost host state: %v", i, err)
		}
	}
	clean.Close()
	oversized := open(testScript)
	if _, err := oversized.Call(ctx, "encode", 0, json.RawMessage(`{"value":"`+strings.Repeat("x", 1<<20)+`"}`)); !errors.Is(err, ErrInvalid) {
		t.Fatal("metadata limit not enforced")
	}
	allocation := open(strings.Replace(testScript, "return {value:x.value}", "const a=[];for (;;) a.push(new Uint8Array(8192).fill(7))", 1))
	if _, err := allocation.Call(ctx, "encode", 0, json.RawMessage(`{}`)); !errors.Is(err, ErrUnavailable) && !errors.Is(err, ErrTimeout) {
		t.Fatal("runaway allocation not terminated")
	}
	if _, err := allocation.Call(ctx, "decode", 0, json.RawMessage(`{}`)); !errors.Is(err, ErrUnavailable) {
		t.Fatal("allocation failure left worker running")
	}
	repaired := open(testScript)
	if _, err := repaired.Call(ctx, "decode", 0, json.RawMessage(`{"text":"ok"}`)); err != nil {
		t.Error("rebuild failed")
	}
}
