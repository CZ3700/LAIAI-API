package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type Result struct {
	Ref        string  `json:"ref"`
	Started    bool    `json:"started"`
	Written    int     `json:"written"`
	LagNS      int64   `json:"lag_ns"`
	ReadyNS    int64   `json:"ready_ns"`
	WakeNS     int64   `json:"wake_ns"`
	WorkerNS   int64   `json:"worker_ns"`
	Status     int     `json:"status"`
	HeadersNS  int64   `json:"headers_ns"`
	ByteNS     int64   `json:"first_byte_ns"`
	FirstNS    int64   `json:"first_ns"`
	TerminalNS int64   `json:"terminal_ns"`
	LastNS     int64   `json:"last_byte_ns"`
	GapsNS     []int64 `json:"gaps_ns,omitempty"`
	ElapsedNS  int64   `json:"elapsed_ns"`
	CanceledNS int64   `json:"canceled_ns,omitempty"`
	Error      string  `json:"error,omitempty"`
	VerifiedNS int64   `json:"verified_ns"`
	Claimed    bool    `json:"claimed"`
	Valid      bool    `json:"valid"`
	InWindow   bool    `json:"in_window"`
}

type usage struct {
	Prompt int `json:"prompt_tokens"`
	Output int `json:"completion_tokens"`
	Total  int `json:"total_tokens"`
}

func (u *usage) correct(j Job) bool {
	if u == nil {
		return false
	}
	want := usage{256, 1024, 1280}
	if j.Scene == "embeddings" {
		want = usage{256, 0, 256}
	}
	if j.Scene == "long" {
		want = usage{32768, 1024, 33792}
	}
	return *u == want
}

type tool struct {
	Index    *int
	ID, Type string
	Function struct{ Name, Arguments string }
}
type message struct {
	Role, Content string
	Calls         []tool `json:"tool_calls"`
}
type choice struct {
	Index          *int
	Message, Delta message
	Finish         string `json:"finish_reason"`
}
type vectorValues []float64

func (v *vectorValues) UnmarshalJSON(b []byte) error {
	// encoding/json would silently map null in []float64 to zero.
	if bytes.Contains(b, []byte("null")) {
		return errors.New("null vector element")
	}
	return json.Unmarshal(b, (*[]float64)(v))
}

type response struct {
	ID, Model, Object string
	Usage             *usage
	Choices           []choice
	Error             json.RawMessage
	Data              []struct {
		Index     *int
		Object    string
		Embedding vectorValues
	}
}

func (j Job) verifyJSON(data []byte) bool {
	var p response
	if !utf8.Valid(data) || json.Unmarshal(data, &p) != nil || p.Model != j.model() || p.Error != nil || !p.Usage.correct(j) {
		return false
	}
	if j.Scene == "embeddings" {
		if p.Object != "list" || len(p.Data) != 32 || len(p.Choices) != 0 {
			return false
		}
		for i, vec := range p.Data {
			if vec.Index == nil || *vec.Index != i || vec.Object != "embedding" || !slices.Equal(vec.Embedding, j.vector(i)) {
				return false
			}
		}
		return true
	}
	if p.ID != "chatcmpl-"+j.Ref || p.Object != "chat.completion" || len(p.Choices) != 1 {
		return false
	}
	c := p.Choices[0]
	return c.Index != nil && *c.Index == 0 && c.Message.Role == "assistant" && c.Message.Content == j.text() && len(c.Message.Calls) == 0 && c.Finish == "stop"
}

type sequence struct {
	Job
	role, finished, usage, done bool
	output                      strings.Builder
	arguments                   [2]strings.Builder
	fragments                   [2]int
	parts                       int
}

func (s *sequence) accept(data []byte) (content, valid bool) {
	if s.done {
		return false, false
	}
	if bytes.Equal(data, []byte("[DONE]")) {
		s.done = true
		return false, s.finished && s.usage
	}
	var p response
	if !utf8.Valid(data) || json.Unmarshal(data, &p) != nil || p.Error != nil || p.Model != s.model() || p.ID != "chatcmpl-"+s.Ref || p.Object != "chat.completion.chunk" {
		return false, false
	}
	if len(p.Choices) == 0 {
		if !s.finished || s.usage || !p.Usage.correct(s.Job) {
			return false, false
		}
		s.usage = true
		return false, true
	}
	if len(p.Choices) != 1 || s.finished || p.Usage != nil {
		return false, false
	}
	c := p.Choices[0]
	if c.Index == nil || *c.Index != 0 {
		return false, false
	}
	d := c.Delta
	if d.Role != "" {
		if s.role || d.Role != "assistant" {
			return false, false
		}
		s.role = true
	}
	if !s.role {
		return false, false
	}
	if s.Scene == "tools" {
		if d.Content != "" {
			return false, false
		}
		for _, call := range d.Calls {
			if call.Index == nil || *call.Index < 0 || *call.Index >= 2 {
				return false, false
			}
			i := *call.Index
			if s.fragments[i] == 0 {
				if call.ID != s.toolID(i) || call.Type != "function" || call.Function.Name != s.toolName(i) {
					return false, false
				}
			} else if call.ID != "" || call.Function.Name != "" || call.Type != "" && call.Type != "function" {
				return false, false
			}
			if call.Function.Arguments == "" {
				return false, false
			}
			s.arguments[i].WriteString(call.Function.Arguments)
			s.fragments[i]++
			content = true
		}
	} else {
		if len(d.Calls) > 0 {
			return false, false
		}
		if d.Content != "" {
			s.output.WriteString(d.Content)
			s.parts++
			content = true
		}
	}
	if c.Finish != "" {
		if s.Scene == "tools" {
			if c.Finish != "tool_calls" {
				return false, false
			}
			for i := range 2 {
				if s.fragments[i] != 30 || s.arguments[i].String() != s.args(i) {
					return false, false
				}
			}
		} else if c.Finish != "stop" || s.output.String() != s.text() || s.parts != len(s.text())/64 {
			return false, false
		}
		s.finished = true
	}
	return content, true
}

func (r *Result) decode(j Job, body io.Reader, start time.Time) {
	defer func() { r.VerifiedNS = time.Since(start).Nanoseconds() }()
	r.Error = "invalid_json"
	if !j.stream() {
		b, err := io.ReadAll(io.LimitReader(body, 2<<20))
		// Compare arrival of the first semantically valid unit in every mode.
		// A non-stream response needs the entire body. Keep verifier CPU time
		// out of that timestamp, but never count a body that fails validation.
		arrived := time.Since(start).Nanoseconds()
		if err != nil {
			return
		}
		if j.verifyJSON(b) {
			r.Valid, r.Claimed = true, true
			r.FirstNS, r.TerminalNS = arrived, arrived
			r.Error = ""
		} else {
			var envelope struct{ Choices, Data, Error json.RawMessage }
			if json.Unmarshal(b, &envelope) == nil {
				r.Claimed = envelope.Choices != nil || envelope.Data != nil
				if !r.Claimed && envelope.Error != nil && !bytes.Equal(envelope.Error, []byte("null")) {
					r.Error = "explicit_error"
				}
			}
		}
		return
	}
	r.Error = "truncated"
	s := sequence{Job: j}
	input := &io.LimitedReader{R: body, N: 2 << 20}
	scan := bufio.NewScanner(input)
	scan.Buffer(make([]byte, 4096), 1<<20)
	var event []byte
	var last int64
	for scan.Scan() {
		line := scan.Bytes()
		if bytes.HasPrefix(line, []byte("data:")) {
			value := bytes.TrimPrefix(line[5:], []byte(" "))
			if event != nil {
				event = append(event, '\n')
			}
			event = append(event, value...)
			continue
		}
		if len(line) > 0 || event == nil {
			continue
		}
		at := time.Since(start).Nanoseconds()
		if bytes.Equal(event, []byte("[DONE]")) {
			r.Claimed = true
			r.TerminalNS = at
		}
		// Keep reading after a bad frame. A later [DONE] remains an
		// independent success claim even though delivery already failed.
		if r.Error == "invalid_frame" {
			event = nil
			continue
		}
		legal, ok := s.accept(event)
		if !ok {
			r.Error = "invalid_frame"
			event = nil
			continue
		}
		if legal {
			if r.FirstNS == 0 {
				r.FirstNS = at
			}
			if last != 0 {
				r.GapsNS = append(r.GapsNS, at-last)
			}
			last = at
		}
		event = nil
	}
	if input.N > 0 && r.Error != "invalid_frame" && scan.Err() == nil && event == nil && s.done && r.FirstNS > 0 {
		r.Valid = true
		r.Error = ""
	}
}
