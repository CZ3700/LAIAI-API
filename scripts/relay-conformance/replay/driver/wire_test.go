package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSchedule(t *testing.T) {
	a := schedule("sse", "congested", 23, 3000, 120*time.Second)
	b := schedule("sse", "congested", 23, 3000, 120*time.Second)
	seen := map[string]bool{}
	rejects := 0
	for i, x := range a {
		if x != b[i] || seen[x.Ref] || x.AtNS != int64(i)*40_000_000 || x.Digest == "" {
			t.Fatal("not a reproducible external schedule")
		}
		seen[x.Ref] = true
		if x.Slow != (i >= 1000 && i < 2000) || x.Refuse && !x.Slow {
			t.Fatal("fault outside middle third")
		}
		if x.Refuse {
			rejects++
		}
	}
	if rejects != 50 || a[0].Ref == schedule("sse", "congested", 41, 3000, 120*time.Second)[0].Ref {
		t.Fatalf("rejections=%d or duplicate seed", rejects)
	}
	if schedule("json", "steady", 23, 1, time.Second)[0].Slow {
		t.Fatal("steady injected a fault")
	}
}

type fragmented struct{ io.Reader }

func (r fragmented) Read(p []byte) (int, error) { return r.Reader.Read(p[:min(len(p), 3)]) }

func TestWireContracts(t *testing.T) {
	for _, scene := range scenes {
		t.Run(scene, func(t *testing.T) {
			job := schedule(scene, "steady", 17, 1, time.Second)[0]
			req := job.request()
			if !job.accepts(req) || job.accepts(bytes.Replace(req, []byte(job.Ref), []byte("wrong"), 1)) {
				t.Fatal("upstream cannot verify request")
			}
			w := httptest.NewRecorder()
			job.respond(w)
			wire := w.Body.Bytes()
			read := func(b []byte) Result {
				var result Result
				result.decode(job, fragmented{bytes.NewReader(b)}, time.Now())
				return result
			}
			got := read(wire)
			if !got.Valid || !got.Claimed || got.FirstNS == 0 {
				t.Fatalf("invalid legal response: %+v", got)
			}
			if cut := read(wire[:len(wire)/2]); cut.Valid {
				t.Fatal("truncated response succeeded")
			}
			other := schedule(scene, "steady", 41, 1, time.Second)[0]
			fake := httptest.NewRecorder()
			other.respond(fake)
			if read(fake.Body.Bytes()).Valid {
				t.Fatal("foreign response succeeded")
			}
			if job.stream() {
				bad := bytes.Replace(wire, []byte("[DONE]"), []byte("null"), 1)
				if read(bad).Valid || read(append(wire, wire...)).Valid {
					t.Error("invalid stream terminal")
				}
				if read([]byte(": ping\n\ndata: [DONE]\n\n")).FirstNS != 0 {
					t.Fatal("heartbeat counted as content")
				}
				multi := bytes.Replace(wire, []byte(`,"created":`), []byte(",\ndata: \"created\":"), 1)
				if bytes.Equal(multi, wire) || !read(multi).Valid {
					t.Fatal("multi-line data failed")
				}
			}
			if scene == "tools" {
				for _, bad := range []string{`"index":7`, `"index":0`} {
					if read(bytes.ReplaceAll(wire, []byte(`"index":1`), []byte(bad))).Valid {
						t.Fatal("tool fragments misrouted")
					}
				}
			}
			if scene == "embeddings" {
				var payload struct {
					Data []struct{ Embedding []float64 }
				}
				if json.Unmarshal(wire, &payload) != nil || len(payload.Data) != 32 || len(payload.Data[0].Embedding) != 256 {
					t.Fatal("wrong vector shape")
				}
				if read(bytes.Replace(wire, []byte(`"index":1`), []byte(`"index":0`), 1)).Valid {
					t.Fatal("duplicate vector accepted")
				}
			}
		})
	}
}

func TestClosedUpstreamAndRejection(t *testing.T) {
	jobs := schedule("json", "congested", 17, 300, time.Second)
	origin := newOrigin(jobs, 1, 0)
	request := func(j Job) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		q := httptest.NewRequest(http.MethodPost, j.path(), strings.NewReader(string(j.request())))
		q.Header.Set("Authorization", "Bearer synthetic-A")
		origin.handler("A").ServeHTTP(w, q)
		return w
	}
	found := false
	for _, j := range jobs {
		if j.Refuse {
			if request(j).Code != 429 || request(j).Code != 429 {
				t.Fatal("retry changed rejection")
			}
			found = true
			break
		}
	}
	if !found || request(schedule("json", "steady", 41, 1, time.Second)[0]).Code != 400 {
		t.Fatal("foreign operation reached upstream")
	}
}

func TestWindowClosure(t *testing.T) {
	jobs := schedule("json", "steady", 118, 1, time.Second)
	o := newOrigin(jobs, 1, 0)
	o.mu.Lock()
	o.active["A"] = 1
	if o.outsideWindow() != "in flight" {
		t.Fatal("window started before completion")
	}
	o.active["A"] = 0
	if o.outsideWindow() != "" {
		t.Fatal("empty window")
	}
	o.mu.Unlock()
	for _, tc := range []struct {
		payload, auth, classification string
	}{
		{string(jobs[0].request()), "Bearer synthetic-A", "known operation"},
		{string(schedule("json", "steady", 99, 1, time.Second)[0].request()), "Bearer synthetic-A", "foreign operation"},
		{"{}", "Bearer synthetic-A", "authenticated request"},
		{"{}", "", "unidentified request"},
	} {
		w := httptest.NewRecorder()
		q := httptest.NewRequest(http.MethodPost, jobs[0].path(), strings.NewReader(tc.payload))
		q.Header.Set("Authorization", tc.auth)
		o.handler("A").ServeHTTP(w, q)
		o.mu.Lock()
		if got := o.outsideWindow(); got != tc.classification {
			t.Fatalf("late activity classified as %q", got)
		}
		o.events = nil
		o.mu.Unlock()
	}
}

func TestSemanticAlterationAndFalseTerminal(t *testing.T) {
	j := schedule("tools", "steady", 17, 1, time.Second)[0]
	for _, mutation := range [][2]string{
		{`"max_tokens":4096`, `"max_tokens":1`},
		{`"type":"integer"`, `"type":"boolean"`},
		{`"include_usage":true`, `"include_usage":false`},
	} {
		input := bytes.Replace(j.request(), []byte(mutation[0]), []byte(mutation[1]), 1)
		if j.accepts(input) {
			t.Errorf("altered request accepted: %s", mutation[0])
		}
	}
	w := httptest.NewRecorder()
	j.respond(w)
	invalid := bytes.Replace(w.Body.Bytes(), []byte(j.toolID(1)), []byte("wrong"), 1)
	var result Result
	result.decode(j, bytes.NewReader(invalid), time.Now())
	if result.Valid || !result.Claimed || result.TerminalNS == 0 || result.Error != "invalid_frame" {
		t.Errorf("lost a success claim after a broken frame: %+v", result)
	}
}

func TestOpenLoopSaturationAndGrace(t *testing.T) {
	jobs := schedule("json", "steady", 17, 4, 4*time.Millisecond)
	byRef := map[string]Job{}
	for _, j := range jobs {
		byRef[j.Ref] = j
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		time.Sleep(30 * time.Millisecond)
		byRef[q.Header.Get("X-Replay-ID")].respond(w)
	}))
	defer s.Close()
	d := driver{url: s.URL, limit: 1, client: *s.Client()}
	rows, _, elapsed := d.drive(jobs, 5*time.Millisecond, 5*time.Millisecond, time.Second)
	if r := rows[0]; r.ReadyNS > r.WakeNS || r.WakeNS < 0 || r.WakeNS > r.WorkerNS || r.WorkerNS > r.LagNS {
		t.Fatalf("inconsistent scheduled send timestamps: %+v", r)
	}
	if !rows[0].Valid || rows[0].InWindow || elapsed < 30*time.Millisecond {
		t.Fatalf("late valid result was lost: %+v, %s", rows[0], elapsed)
	}
	for i, row := range rows[1:] {
		if row.Error != "driver_saturated" || row.Ref != jobs[i+1].Ref || row.Started {
			t.Fatalf("a saturated offer must not queue or disappear: %+v", row)
		}
	}
}

func TestRegisteredPromptCorpus(t *testing.T) {
	for _, scene := range []string{"json", "sse", "tools", "long"} {
		n := 1024
		if scene == "long" {
			n = 128 << 10
		}
		sample := schedule(scene, "steady", 73, 3, time.Second)
		repeat := scheduleCorpus(scene, "steady", "repeat", 73, 3, time.Second)
		for i, j := range sample {
			if j.Corpus != "mixed" || repeat[i].Corpus != "repeat" || j.Ref != repeat[i].Ref || j.Digest == repeat[i].Digest ||
				!strings.HasPrefix(j.prompt(), j.Ref) || len(j.prompt()) != n || !strings.Contains(j.prompt(), "记录") || !j.accepts(j.request()) ||
				strings.Contains(j.prompt(), strings.Repeat("x", 64)) || j.accepts(repeat[i].request()) ||
				repeat[i].prompt() != j.Ref+strings.Repeat("x", n-len(j.Ref)) {
				t.Fatalf("wrong delivery contract for %s sample %d", scene, i)
			}
		}
	}
}

func TestErrorEnvelopeIsNotASuccessClaim(t *testing.T) {
	j := schedule("json", "steady", 17, 1, time.Second)[0]
	for _, tc := range []struct {
		payload string
		claim   bool
	}{
		{`{"error":{"type":"upstream_error"}}`, false},
		{`{"error":"explicit"}`, false},
		{`{"error":null,"choices":[{}]}`, true},
		{`{"error":{"type":"upstream_error"},"choices":[{"finish_reason":"stop"}]}`, true},
		{`{"object":"chat.completion","choices":[]}`, true},
		{"", false},
		{"{", false},
	} {
		var r Result
		r.decode(j, strings.NewReader(tc.payload), time.Now())
		if r.Valid || r.Claimed != tc.claim || r.FirstNS != 0 {
			t.Errorf("incorrect success claim for %q: %+v", tc.payload, r)
		}
	}
}
