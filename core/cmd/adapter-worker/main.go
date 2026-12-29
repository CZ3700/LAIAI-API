// adapter-worker is deliberately a separate executable. It accepts one
// script for its lifetime and creates a new JS realm for every transform.
package main

import (
	"bufio"
	"encoding/json"
	"os"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
)

func main() {
	if len(os.Environ()) != 0 {
		return
	}
	runtime.GOMAXPROCS(1)
	debug.SetMemoryLimit(48 << 20)
	debug.SetMaxThreads(16)
	if !isolate() {
		return
	}
	if _, err := os.Stdout.WriteString("adapter-sandbox-v1\n"); err != nil {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 8192), wire.MaxFrame)
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	var program *goja.Program
	var digest, stream string
	var sequence uint64
	for {
		// Build a pristine JS realm while waiting for the next frame. No user
		// script runs here, and no mutable VM survives across transformations.
		realm := newRealm()
		if !scanner.Scan() {
			return
		}
		var in wire.Request
		if json.Unmarshal(scanner.Bytes(), &in) != nil || len(in.Digest) != 64 || in.Stream == "" || len(in.Input) > wire.MaxInput || len(in.State) > wire.MaxState {
			return
		}
		reply := wire.Reply{Digest: in.Digest, Stream: in.Stream, Sequence: in.Sequence}
		if program == nil {
			if in.Method != "describe" || in.Sequence != 0 || len(in.Script) == 0 || len(in.Script) > wire.MaxScript {
				return
			}
			stream, digest = in.Stream, in.Digest
			parsed, err := goja.Parse("adapter", "("+in.Script+"\n)", parser.WithDisableSourceMaps)
			if err != nil {
				reply.Failure = "script"
				_ = enc.Encode(&reply)
				return
			}
			program, err = goja.CompileAST(parsed, true)
			if err != nil {
				reply.Failure = "script"
				_ = enc.Encode(&reply)
				return
			}
		} else {
			if in.Stream != stream || in.Digest != digest || in.Script != "" {
				return
			}
			switch in.Method {
			case "encode", "decode", "decodeTask":
				if in.Sequence != 0 {
					return
				}
			case "decodeEvent":
				if in.Sequence == 0 || in.Sequence != sequence+1 {
					return
				}
				sequence = in.Sequence
			default:
				return
			}
		}
		reply.Output, reply.Failure = realm.run(program, &in)
		if enc.Encode(&reply) != nil || reply.Failure != "" {
			return
		}
	}
}

type realm struct {
	vm               *goja.Runtime
	parse, stringify goja.Callable
}

func newRealm() realm {
	vm := goja.New()
	vm.SetMaxCallStackSize(256)
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	vm.SetTimeSource(func() time.Time { return time.Unix(0, 0).UTC() })
	vm.SetRandSource(func() float64 { return 0 })
	jsonObject := vm.Get("JSON").ToObject(vm)
	parse, _ := goja.AssertFunction(jsonObject.Get("parse"))
	stringify, _ := goja.AssertFunction(jsonObject.Get("stringify"))
	return realm{vm, parse, stringify}
}

// Only JSON primitives enter or leave JS. In particular, we never expose a Go
// map, function, Reader, environment variable, or module loader to the script.
func (r realm) run(program *goja.Program, in *wire.Request) (out json.RawMessage, failure string) {
	defer func() {
		if recover() != nil {
			out = nil
			failure = "script"
		}
	}()
	vm, parse, stringify := r.vm, r.parse, r.stringify
	input, err := parse(goja.Undefined(), vm.ToValue(string(in.Input)))
	if err != nil {
		return nil, "invalid"
	}
	state, err := parse(goja.Undefined(), vm.ToValue(string(in.State)))
	if err != nil {
		return nil, "invalid"
	}
	adapter, err := vm.RunProgram(program)
	if err != nil {
		return nil, "script"
	}
	obj := adapter.ToObject(vm)
	fn, ok := goja.AssertFunction(obj.Get(in.Method))
	if !ok {
		return nil, "invalid"
	}
	result, err := fn(obj, input, state)
	if err != nil {
		return nil, "script"
	}
	encoded, err := stringify(goja.Undefined(), result)
	if err != nil || goja.IsUndefined(encoded) {
		return nil, "invalid"
	}
	raw := []byte(encoded.String())
	if len(raw) == 0 || raw[0] != '{' || len(raw) > wire.MaxInput || !json.Valid(raw) {
		return nil, "invalid"
	}
	// Bound stream state before it enters a pipe. The gateway independently
	// repeats this validation because it cannot trust the worker.
	if in.Method == "decodeEvent" {
		var event struct {
			State  json.RawMessage `json:"state"`
			Output json.RawMessage `json:"output"`
		}
		if json.Unmarshal(raw, &event) != nil || len(event.State) == 0 || len(event.State) > wire.MaxState || event.State[0] != '{' ||
			len(event.Output) == 0 || event.Output[0] != '{' {
			return nil, "invalid"
		}
	}
	return raw, ""
}
