// Standalone HTTP load client and independent upstream process. The
// controller launches separate binaries with -mode=drive and -mode=origin.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"regexp"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay/testdata/routing"
)

type Block struct {
	Scene    string `json:"scene"`
	Phase    string `json:"phase"`
	Seed     int    `json:"seed"`
	WarmNS   int64  `json:"warm_ns"`
	InjectNS int64  `json:"inject_ns"`
	GraceNS  int64  `json:"grace_ns"`
	DrainNS  int64  `json:"drain_ns"`
	Warm     []Job  `json:"warm"`
	Jobs     []Job  `json:"jobs"`
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func write(path string, v any) {
	check(os.WriteFile(path+".tmp", encode(v), 0600))
	check(os.Rename(path+".tmp", path))
}
func wait(path string, d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	panic("control marker timeout: " + path)
}
func jsonl[T any](path string, rows []T) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	check(err)
	b := bufio.NewWriterSize(f, 1<<18)
	e := json.NewEncoder(b)
	for _, row := range rows {
		check(e.Encode(row))
	}
	check(b.Flush())
	check(f.Close())
}

func loadBlock(i int) (Block, string, bool) {
	path := fmt.Sprintf("plan-%d.json", i)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			var b Block
			check(json.Unmarshal(data, &b))
			return b, fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSpace(data))), true
		}
		if !os.IsNotExist(err) {
			check(err)
		}
		if _, err := os.Stat("stop"); err == nil {
			return Block{}, "", false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func serve(capD int, delay time.Duration) {
	origin := newOrigin(nil, capD, delay)
	var servers []*httptest.Server
	urls := map[string]string{}
	for _, id := range []string{"A", "B", "C", "D"} {
		s := httptest.NewServer(origin.handler(id))
		servers = append(servers, s)
		urls[id] = s.URL
	}
	write("upstreams.json", urls)
	for i := 0; ; i++ {
		block, signature, ok := loadBlock(i)
		if !ok {
			for _, s := range servers {
				s.Close()
			}
			origin.mu.Lock()
			reason := origin.outsideWindow()
			origin.mu.Unlock()
			if reason != "" {
				panic("late upstream activity at stop " + reason)
			}
			return
		}
		origin.mu.Lock()
		if reason := origin.outsideWindow(); reason != "" {
			origin.mu.Unlock()
			panic("late upstream activity between windows " + reason)
		}
		origin.jobs = map[string]Job{}
		for _, j := range append(block.Warm, block.Jobs...) {
			origin.jobs[j.Ref] = j
		}
		origin.mu.Unlock()
		write(fmt.Sprintf("loaded-%d", i), signature)
		wait(fmt.Sprintf("delivered-%d", i), 24*time.Hour)
		deadline := time.Now().Add(30 * time.Second)
		for {
			origin.mu.Lock()
			active := 0
			for _, n := range origin.active {
				active += n
			}
			if active == 0 {
				jsonl(fmt.Sprintf("upstream-%d.jsonl", i), origin.events)
				origin.events = nil
				origin.mu.Unlock()
				break
			}
			origin.mu.Unlock()
			if time.Now().After(deadline) {
				panic("upstream did not drain")
			}
			time.Sleep(time.Millisecond)
		}
		write(fmt.Sprintf("captured-%d", i), signature)
	}
}

type observedBody struct {
	io.Reader
	start  time.Time
	result *Result
}

func (b observedBody) Read(buf []byte) (int, error) {
	n, err := b.Reader.Read(buf)
	if n > 0 {
		at := time.Since(b.start).Nanoseconds()
		if b.result.ByteNS == 0 {
			b.result.ByteNS = at
		}
		b.result.LastNS = at
	}
	return n, err
}

type driver struct {
	url, key     string
	client       http.Client
	limit, nodes int
	fixed        bool
}

func checkedBody(j Job) []byte {
	body := j.request()
	if fmt.Sprintf("%x", sha256.Sum256(body)) != j.Digest {
		panic("workload digest mismatch")
	}
	return body
}

func (d *driver) execute(ctx context.Context, j Job, body []byte, at, end time.Time, result *Result) {
	var writes atomic.Int32
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			writes.Add(1)
		}
	}}
	q, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), "POST", d.url+j.path(), bytes.NewReader(body))
	check(err)
	q.GetBody = nil
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Authorization", "Bearer "+d.key)
	q.Header.Set("X-Replay-ID", j.Ref)
	start := time.Now()
	result.LagNS = start.Sub(at).Nanoseconds()
	if !start.Before(end) {
		result.Error = "driver_late"
		return
	}
	result.Started = true
	defer func() {
		result.Written = int(writes.Load())
		result.ElapsedNS = time.Since(start).Nanoseconds()
		result.InWindow = !time.Now().After(end)
		if ctx.Err() != nil {
			result.CanceledNS = result.ElapsedNS
			result.Error = "timeout"
			result.Valid = false
		}
	}()
	response, err := d.client.Do(q)
	if err != nil {
		result.Error = "transport"
		return
	}
	defer response.Body.Close()
	result.HeadersNS = time.Since(start).Nanoseconds()
	result.Status = response.StatusCode
	reader := observedBody{response.Body, start, result}
	if result.Status != 200 {
		_, _ = io.Copy(io.Discard, io.LimitReader(reader, 1<<20))
		result.Error = "http"
		return
	}
	result.decode(j, reader, start)
}

// One scheduled offer per logical operation. Saturation records a missed
// offer and invalidates the round. It never delays the next scheduled offer.
func (d *driver) drive(jobs []Job, inject, grace, drain time.Duration) ([]Result, time.Time, time.Duration) {
	rows := make([]Result, len(jobs))
	slots := make(chan struct{}, d.limit)
	var wg sync.WaitGroup
	// Prepare a small, fixed lookahead. Rendering a 128 KiB prompt and
	// computing its digest at the deadline adds artificial generator lag.
	// No request starts before its registered timestamp. Client saturation
	// and a missed target remain visible; slot acquisition never blocks.
	bodies := make([][]byte, min(16, len(jobs)))
	for i := range bodies {
		bodies[i] = checkedBody(jobs[i])
	}
	start := time.Now()
	end := start.Add(inject + grace)
	ctx, cancel := context.WithDeadline(context.Background(), start.Add(inject+drain))
	defer cancel()
	for i, j := range jobs {
		slot := i % len(bodies)
		body := bodies[slot]
		at := start.Add(time.Duration(j.AtNS))
		// Record the controller, sleep, worker and request build independently.
		// The actual offer time is still taken immediately before client.Do.
		rows[i].ReadyNS = time.Since(at).Nanoseconds()
		time.Sleep(time.Until(at))
		rows[i].WakeNS = time.Since(at).Nanoseconds()
		rows[i].Ref = j.Ref
		select {
		case slots <- struct{}{}:
			wg.Go(func() {
				defer func() { <-slots }()
				rows[i].WorkerNS = time.Since(at).Nanoseconds()
				d.execute(ctx, j, body, at, end, &rows[i])
			})
		default:
			rows[i].Error = "driver_saturated"
		}
		if next := i + len(bodies); next < len(jobs) {
			bodies[slot] = checkedBody(jobs[next])
		}
	}
	wg.Wait()
	time.Sleep(time.Until(start.Add(inject)))
	took := time.Since(start)
	if d.fixed {
		time.Sleep(time.Until(end))
	}
	return rows, start, took
}

func (d *driver) marker(i int, name string) {
	id := fmt.Sprintf("%s-%d", name, i)
	write(id, true)
	for n := 1; n <= d.nodes; n++ {
		wait(fmt.Sprintf("node%d/%s.ok", n, id), 45*time.Second)
	}
}
func (d *driver) run() {
	tr := &http.Transport{MaxIdleConns: d.limit, MaxIdleConnsPerHost: d.limit, MaxConnsPerHost: d.limit, IdleConnTimeout: 90 * time.Second, DisableCompression: true}
	d.client = http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer tr.CloseIdleConnections()
	for i := 0; ; i++ {
		b, signature, ok := loadBlock(i)
		if !ok {
			return
		}
		wait(fmt.Sprintf("loaded-%d", i), 30*time.Second)
		drain := time.Duration(b.DrainNS)
		d.marker(i, "pre")
		var warmTime time.Duration
		if len(b.Warm) > 0 {
			pre, _, actual := d.drive(b.Warm, time.Duration(b.WarmNS), 0, drain)
			warmTime = actual
			jsonl(fmt.Sprintf("warm-%d.jsonl", i), pre)
		}
		d.marker(i, "begin")
		measure, start, actual := d.drive(b.Jobs, time.Duration(b.InjectNS), time.Duration(b.GraceNS), drain)
		d.marker(i, "end")
		gatewayElapsed := time.Since(start)
		write(fmt.Sprintf("delivered-%d", i), true)
		jsonl(fmt.Sprintf("client-%d.jsonl", i), measure)
		wait(fmt.Sprintf("captured-%d", i), 40*time.Second)
		d.marker(i, "flush")
		d.marker(i, "save")
		write(fmt.Sprintf("window-%d.json", i), object{"workload_id": signature, "clock": "monotonic", "started_utc": start.UTC(),
			"driver_procs":   runtime.GOMAXPROCS(0),
			"warm_actual_ns": int64(warmTime), "client_elapsed_ns": int64(actual), "gateway_elapsed_ns": int64(gatewayElapsed),
			"drain_actual_ns": max(0, int64(actual)-b.InjectNS), "cutoff_ns": b.InjectNS + b.GraceNS, "controller_ns": int64(time.Since(start))})
	}
}

func main() {
	mode := flag.String("mode", "", "plan|matrix|origin|drive")
	scene := flag.String("scene", "json", "workload")
	corpus := flag.String("corpus", "mixed", "mixed|repeat")
	phase := flag.String("phase", "steady", "phase")
	seed := flag.Int("seed", 17, "external block seed")
	count := flag.Int("n", 10, "offers")
	warmCount := flag.Int("warm-n", 0, "warm-up offers")
	warm := flag.Duration("warm", 0, "warm-up")
	inject := flag.Duration("inject", time.Second, "arrival window")
	grace := flag.Duration("grace", time.Second, "fixed post-injection completion allowance")
	drain := flag.Duration("drain", 30*time.Second, "hard client drain cap")
	fixed := flag.Bool("fixed", false, "keep the whole post-injection window open")
	limit := flag.Int("limit", 128, "driver in-flight cap")
	nodes := flag.Int("nodes", 1, "gateway nodes")
	gateway := flag.String("gateway", "", "loopback caddy")
	dcap := flag.Int("d-cap", 4, "pool D active limit")
	delay := flag.Duration("delay", 5*time.Millisecond, "base latency")

	flag.Parse()
	switch *mode {
	case "matrix":
		all, err := routing.Matrix()
		check(err)
		check(json.NewEncoder(os.Stdout).Encode(all))
		return
	case "plan":
		if (*corpus != "mixed" && *corpus != "repeat") || !slices.Contains(scenes, *scene) || (*phase != "steady" && *phase != "congested") || *count < 1 || *warmCount < 0 || *inject <= 0 || *drain < *grace || *grace < 0 || *warm < 0 {
			panic("invalid plan")
		}
		b := Block{*scene, *phase, *seed, int64(*warm), int64(*inject), int64(*grace), int64(*drain), scheduleCorpus(*scene, "warm", *corpus, *seed, *warmCount, *warm), scheduleCorpus(*scene, *phase, *corpus, *seed, *count, *inject)}
		check(json.NewEncoder(os.Stdout).Encode(b))
		return
	}
	switch *mode {
	case "origin":
		serve(*dcap, *delay)
	case "drive":
		if !regexp.MustCompile(`^http://127\.0\.0\.1:[1-9][0-9]{3,4}$`).MatchString(*gateway) {
			panic("loopback only")
		}
		key, err := os.ReadFile("node1/key")
		check(err)
		(&driver{url: *gateway, key: string(key), limit: *limit, nodes: *nodes, fixed: *fixed}).run()
	default:
		panic("invalid mode")
	}
}
