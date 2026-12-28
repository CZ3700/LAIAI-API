package adapterhost

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
)

type replyRepeater []byte

func (r replyRepeater) Read(b []byte) (int, error) { return copy(b, r), nil }

// Exercise a single event, including validation and the frame watcher. A
// repeating reply replaces the pipe and JS process. The timer targets a
// disposable child, as in BenchmarkSessionFrameWatch.
func BenchmarkE02EventHost(b *testing.B) {
	for _, size := range []int{64, 2048} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			cmd := exec.Command("sleep", "240")
			if err := cmd.Start(); err != nil {
				b.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
			s := &Session{cmd: cmd, digest: strings.Repeat("a", 64), stream: "x", state: json.RawMessage("{}")}
			state := json.RawMessage("{\"i\":1}")
			text := strings.Repeat("a", size)
			msg := json.RawMessage("{\"text\":\"" + text + "\"}")
			raw, err := json.Marshal(wire.Reply{Digest: s.digest, Stream: s.stream, Sequence: 1, Output: json.RawMessage("{\"output\":" + string(msg) + ",\"state\":" + string(state) + "}")})
			if err != nil {
				b.Fatal(err)
			}
			s.writer.dst = io.Discard
			s.encoder = json.NewEncoder(&s.writer)
			s.encoder.SetEscapeHTML(false)
			s.scanner = bufio.NewScanner(replyRepeater(append(raw, '\n')))
			s.watch = newFrameWatch(cmd.Process)
			defer s.watch.close()
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				out, err := s.invoke(ctx, "decodeEvent", 1, msg, "")
				if err != nil || !bytes.Equal(out, msg) || !bytes.Equal(s.state, state) {
					b.Fatal(err)
				}
			}
		})
	}
}
