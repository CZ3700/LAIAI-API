package main

import (
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"
)

var reference = regexp.MustCompile(`r14_[0-9a-f]{24}`)

type received struct {
	Ref      string `json:"ref"`
	Pool     string `json:"pool"`
	AtNS     int64  `json:"at_ns"`
	DelayNS  int64  `json:"delay_ns"`
	Active   int    `json:"active"`
	Status   int    `json:"status"`
	Accepted bool   `json:"accepted"`
	InputOK  bool   `json:"input_ok"`
	Canceled bool   `json:"canceled"`
	EndNS    int64  `json:"end_ns"`
}
type origin struct {
	jobs   map[string]Job
	start  time.Time
	limit  int
	delay  time.Duration
	mu     sync.Mutex
	active map[string]int
	events []received
}

func newOrigin(jobs []Job, dCap int, baseline time.Duration) *origin {
	o := &origin{jobs: map[string]Job{}, start: time.Now(), limit: dCap, delay: baseline, active: map[string]int{}}
	for _, j := range jobs {
		o.jobs[j.Ref] = j
	}
	return o
}

func (o *origin) handler(pool string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		f := received{Pool: pool, AtNS: time.Since(o.start).Nanoseconds()}
		o.mu.Lock()
		o.active[pool]++
		f.Active = o.active[pool]
		o.mu.Unlock()
		defer func() {
			f.EndNS = time.Since(o.start).Nanoseconds()
			o.mu.Lock()
			o.active[pool]--
			o.events = append(o.events, f)
			o.mu.Unlock()
		}()
		body, err := io.ReadAll(io.LimitReader(q.Body, 1<<20))
		f.Ref = string(reference.Find(body))
		o.mu.Lock()
		j, found := o.jobs[f.Ref]
		o.mu.Unlock()
		f.InputOK = err == nil && found && q.Method == "POST" && q.URL.RequestURI() == j.path() && q.Header.Get("Authorization") == "Bearer synthetic-"+pool && j.accepts(body)
		if !f.InputOK {
			f.Status = 400
			http.Error(w, "unrecognized synthetic request", 400)
			return
		}
		if pool == "A" && j.Refuse || pool == "D" && j.Constrained && f.Active > o.limit {
			f.Status = 429
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"fixture capacity"}}`)
			return
		}
		f.Accepted = true
		delay := o.delay
		if pool == "A" && j.Slow {
			delay += 800 * time.Millisecond
		}
		f.DelayNS = int64(delay)
		select {
		case <-q.Context().Done():
			f.Canceled = true
			return
		case <-time.After(delay):
		}
		f.Status = 200
		j.respond(w)
		f.Canceled = q.Context().Err() != nil
	})
}
