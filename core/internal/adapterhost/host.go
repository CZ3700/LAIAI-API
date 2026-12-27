// Package adapterhost runs pure data transformations in a separate, attested
// process. No interpreter or executable script is loaded into the gateway.
package adapterhost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
	"github.com/laiai/laiai-next/core/internal/forward"
)

var (
	ErrIsolation   = errors.New("adapter: isolation unavailable")
	ErrTimeout     = errors.New("adapter: transform timeout")
	ErrUnavailable = errors.New("adapter: worker unavailable")
	ErrTransform   = errors.New("adapter: transform failed")
	ErrInvalid     = errors.New("adapter: invalid worker data")
	ErrSequence    = errors.New("adapter: nonsequential event")
	slots          = make(chan struct{}, 16)
)

const (
	encodeBudget = 50 * time.Millisecond
	eventBudget  = 10 * time.Millisecond
)

type Config struct {
	Worker string
	SHA256 string
}

type Session struct {
	mu               sync.Mutex
	cmd              *exec.Cmd
	input            io.WriteCloser
	writer           frameWriter
	watch            *frameWatch
	encoder          *json.Encoder
	scanner          *bufio.Scanner
	digest, stream   string
	seq              uint64
	state            json.RawMessage
	isolated, closed bool
}

// The encoder builds a complete JSON frame before its Write. Recheck the
// budget at that boundary so time spent encoding cannot admit a late send.
type frameWriter struct {
	dst      io.Writer
	ctx      context.Context
	deadline time.Time
}

func (w *frameWriter) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if !time.Now().Before(w.deadline) {
		return 0, ErrTimeout
	}
	return w.dst.Write(b)
}

// HasTrustedExecutable checks only the installed binary. Route planning can
// reject an unavailable driver without starting a process or running a script.
// Open repeats this check and still requires the live sandbox acknowledgement.
func (c Config) HasTrustedExecutable() bool {
	if !filepath.IsAbs(c.Worker) || len(c.SHA256) != 64 {
		return false
	}
	entry, err := os.Lstat(c.Worker)
	if err != nil || !entry.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(c.Worker)
	if err != nil {
		return false
	}
	defer file.Close()
	info, e := file.Stat()
	if e != nil || !os.SameFile(entry, info) || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Mode().Perm()&0111 == 0 || info.Size() > 128<<20 {
		return false
	}
	h := sha256.New()
	if _, e = io.Copy(h, file); e != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == c.SHA256
}

// Open starts a dedicated process per call/stream. Readiness is sent by the
// pinned worker only after setting OS limits and probing that the restrictions
// really took effect. No untrusted data is sent before that acknowledgement.
func Open(ctx context.Context, c Config, script, digest, operation string) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := hex.DecodeString(digest); err != nil || len(digest) != 64 || len(script) == 0 || len(script) > wire.MaxScript {
		return nil, ErrInvalid
	}
	select {
	case slots <- struct{}{}:
	default:
		return nil, ErrUnavailable
	}
	started := false
	defer func() {
		if !started {
			<-slots
		}
	}()
	if !c.HasTrustedExecutable() {
		return nil, ErrIsolation
	}
	cmd := exec.Command(c.Worker)
	cmd.Env = []string{}
	cmd.Dir = "/"
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, ErrIsolation
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, ErrIsolation
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, ErrIsolation
	}
	started = true
	s := &Session{cmd: cmd, input: input, scanner: bufio.NewScanner(output), digest: digest, stream: rand.Text(), state: json.RawMessage("{}")}
	s.writer.dst = input
	s.watch = newFrameWatch(cmd.Process)
	s.encoder = json.NewEncoder(&s.writer)
	s.encoder.SetEscapeHTML(false)
	s.scanner.Buffer(make([]byte, 8192), wire.MaxFrame)
	if s.exchange(ctx, nil, nil, 3*time.Second) != nil || !withinMemoryLimit(cmd.Process.Pid) {
		s.Close()
		return nil, ErrIsolation
	}
	s.isolated = true
	out, err := s.invoke(ctx, "describe", 0, json.RawMessage("{}"), script)
	var desc struct {
		Schema    int    `json:"schema"`
		Operation string `json:"operation"`
	}
	if err != nil || forward.DecodeAdapterJSON(out, &desc) != nil || desc.Schema != 1 || desc.Operation != operation {
		s.Close()
		if err != nil {
			return nil, err
		}
		return nil, ErrInvalid
	}
	return s, nil
}

func (s *Session) Close() { s.mu.Lock(); defer s.mu.Unlock(); s.stop() }

func (s *Session) stop() {
	if s.closed {
		return
	}
	s.closed = true
	s.watch.close()
	_ = s.cmd.Process.Kill()
	_ = s.input.Close()
	_ = s.cmd.Wait()
	s.state = nil
	<-slots
}

func (s *Session) exchangeFrame(in *wire.Request, out *wire.Reply) error {
	if in != nil && s.encoder.Encode(in) != nil {
		return ErrUnavailable
	}
	if !s.scanner.Scan() {
		return ErrUnavailable
	}
	if in == nil {
		if s.scanner.Text() != "adapter-sandbox-v1" {
			return ErrIsolation
		}
	} else if forward.DecodeAdapterJSON(s.scanner.Bytes(), out) != nil {
		return ErrInvalid
	}
	return nil
}

func (s *Session) exchange(ctx context.Context, in *wire.Request, out *wire.Reply, budget time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The caller is already running. Do not queue the frame behind another
	// goroutine when there may be only 10 ms for the entire exchange.
	deadline := time.Now().Add(budget)
	s.watch.start <- frameWindow{ctx, deadline}
	err := ctx.Err()
	if err == nil && time.Now().Before(deadline) {
		s.writer.ctx, s.writer.deadline = ctx, deadline
		err = s.exchangeFrame(in, out)
		s.writer.ctx = nil
	}
	at := time.Now()
	s.watch.finished <- struct{}{}
	// Wait for this frame's verdict before reusing the session.
	if interrupted := <-s.watch.result; interrupted != nil {
		return interrupted
	}
	if cancelled := ctx.Err(); cancelled != nil {
		return cancelled
	}
	if !at.Before(deadline) {
		return ErrTimeout
	}
	return err
}

// Call serializes by session. Only the host owns stream identity, next sequence
// and state. A corrupt output or a lost process closes this session permanently.
func (s *Session) Call(ctx context.Context, method string, seq uint64, input json.RawMessage) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrUnavailable
	}
	switch method {
	case "decodeEvent":
		if seq != s.seq+1 || seq == 0 {
			return nil, ErrSequence
		}
	case "encode", "decode", "decodeTask":
		if seq != 0 {
			return nil, ErrSequence
		}
	default:
		return nil, ErrInvalid
	}
	out, err := s.invoke(ctx, method, seq, input, "")
	if err != nil {
		s.stop()
		return nil, err
	}
	return out, nil
}

func (s *Session) invoke(ctx context.Context, method string, seq uint64, input json.RawMessage, script string) (json.RawMessage, error) {
	if forward.ValidateAdapterObject(input) != nil {
		return nil, ErrInvalid
	}
	in := wire.Request{Digest: s.digest, Stream: s.stream, Sequence: seq, Method: method, Input: input, Script: script, State: json.RawMessage("{}")}
	budget := encodeBudget
	if method == "decodeEvent" {
		budget = eventBudget
		in.State = s.state
	}
	var reply wire.Reply
	if err := s.exchange(ctx, &in, &reply, budget); err != nil {
		return nil, err
	}
	if reply.Digest != s.digest || reply.Stream != s.stream || reply.Sequence != seq {
		return nil, ErrInvalid
	}
	switch reply.Failure {
	case "":
	case "script":
		return nil, ErrTransform
	default:
		return nil, ErrInvalid
	}
	// exchangeFrame already validates the entire object tree for size, UTF-8,
	// nesting and duplicate keys. RawMessage preserves each validated value
	// without surrounding whitespace. Check the event schema and object shapes
	// here without walking the contents again or building unused maps.
	if method == "decodeEvent" {
		var result struct {
			Output json.RawMessage `json:"output"`
			State  json.RawMessage `json:"state"`
		}
		d := json.NewDecoder(bytes.NewReader(reply.Output))
		d.DisallowUnknownFields()
		if d.Decode(&result) != nil || len(result.State) > wire.MaxState || !replyObject(result.State) || !replyObject(result.Output) {
			return nil, ErrInvalid
		}
		s.seq, s.state = seq, result.State
		return result.Output, nil
	}
	if !replyObject(reply.Output) {
		return nil, ErrInvalid
	}
	return reply.Output, nil
}

func replyObject(raw json.RawMessage) bool { return len(raw) > 0 && raw[0] == '{' }
