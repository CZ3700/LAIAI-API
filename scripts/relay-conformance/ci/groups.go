// Run the existing Go checks with a bounded per-process timeout. Only the
// server test binary is partitioned. Full in-process checks use gate.py.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	server      = "github.com/laiai/laiai-next/core/internal/server"
	adapterHost = "github.com/laiai/laiai-next/core/internal/adapterhost"
)

func main() {
	race := flag.Bool("race", false, "enable race detection")
	flag.Parse()
	if err := run(flag.Args(), *race); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(patterns []string, race bool) error {
	if len(patterns) == 0 {
		return errors.New("package selection is empty")
	}
	build := []string{"-tags=sonic"}
	count := 6
	if race {
		build = append(build, "-race")
		count = 24
	}
	// Ask Go to resolve build constraints and overlaps exactly once.
	cmd := exec.Command("go", slices.Concat([]string{"list"}, build, patterns)...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	pkgs := strings.Fields(string(out))
	if len(pkgs) == 0 {
		return errors.New("no matching Go packages")
	}
	batches, hasServer := packageBatches(pkgs)
	for _, batch := range batches {
		args := append([]string{"test", "-count=1", "-timeout=10m"}, build...)
		cmd = exec.Command("go", append(args, batch...)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	if !hasServer {
		return nil
	}
	return runServer(build, count)
}

// The adapter host enforces a 10 ms wall-clock event deadline across an
// actual process boundary. Finish compiling and running unrelated packages
// before starting that test. Keep the same flags, selection and failure path.
func packageBatches(pkgs []string) ([][]string, bool) {
	var ordinary []string
	for _, pkg := range pkgs {
		if pkg != server && pkg != adapterHost {
			ordinary = append(ordinary, pkg)
		}
	}
	var batches [][]string
	if len(ordinary) > 0 {
		batches = append(batches, ordinary)
	}
	if slices.Contains(pkgs, adapterHost) {
		batches = append(batches, []string{adapterHost})
	}
	return batches, slices.Contains(pkgs, server)
}

func testGroups(inventory string, count int) ([][]string, error) {
	if count < 1 {
		return nil, errors.New("empty group count")
	}
	var names []string
	for line := range strings.Lines(inventory) {
		name := strings.TrimSpace(line)
		if !token.IsIdentifier(name) {
			return nil, errors.New("unexpected output in test inventory")
		}
		if strings.HasPrefix(name, "Benchmark") {
			continue
		} // go test does not run benchmarks
		if !strings.HasPrefix(name, "Test") && !strings.HasPrefix(name, "Fuzz") && !strings.HasPrefix(name, "Example") {
			return nil, errors.New("unknown test type")
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil, errors.New("no server tests")
	}
	slices.Sort(names)
	groups := make([][]string, min(len(names), count))
	for i, name := range names {
		if i > 0 && names[i-1] == name {
			return nil, fmt.Errorf("duplicate test %s", name)
		}
		j := i % len(groups)
		groups[j] = append(groups[j], name)
	}
	return groups, nil
}

func runServer(build []string, count int) error {
	dir, err := os.MkdirTemp("", "laiai-ci-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	bin, err := filepath.Abs(filepath.Join(dir, "server.test"))
	if err != nil {
		return err
	}
	cmd := exec.Command("go", slices.Concat([]string{"test", "-c", "-o", bin}, build, []string{server})...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	const cwd = "core/internal/server"
	list := exec.Command(bin, "-test.list=.", "-test.timeout=10m")
	list.Dir = cwd
	raw, err := list.Output()
	if err != nil {
		return fmt.Errorf("list server tests: %w", err)
	}
	groups, err := testGroups(string(raw), count)
	if err != nil {
		return err
	}
	total, skipped := 0, 0
	for i, tests := range groups {
		fmt.Printf("server group %d/%d, %d top-level tests\n", i+1, len(groups), len(tests))
		started := time.Now()
		n, err := runGroup(bin, cwd, tests)
		if err != nil {
			return err
		}
		fmt.Printf("group %d complete in %.3fs, passed=%d skipped=%d\n", i+1, time.Since(started).Seconds(), len(tests)-n, n)
		total += len(tests)
		skipped += n
	}
	fmt.Printf("ok  %s  passed=%d skipped=%d groups=%d\n", server, total-skipped, skipped, len(groups))
	return nil
}

func runGroup(bin, cwd string, tests []string) (int, error) {
	cmd := exec.Command("go", "tool", "test2json", "-p", server, "-t", bin,
		"-test.v=test2json", "-test.count=1", "-test.timeout=10m",
		"-test.run=^("+strings.Join(tests, "|")+")$")
	cmd.Dir = cwd
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	n, checkErr := receipts(pipe, tests, os.Stdout, cwd)
	// Let the test finish even if a failed subtest caused an early return.
	_, _ = io.Copy(io.Discard, pipe)
	return n, errors.Join(checkErr, cmd.Wait())
}

// test2json includes client inputs in subtest labels and assertion bodies.
// Only retain locations in regular test files next to the test process.
var assertionLine = regexp.MustCompile(`^[ \t]*([a-zA-Z0-9_]+_test\.go):([1-9][0-9]{0,6}):`)

const pollCase = "TestM03Leases/1000_without_wakeups"

var pollSample = regexp.MustCompile(`^[ \t]*media_m03_test\.go:[1-9][0-9]{0,6}: POLL_SAMPLE p95_ns=([1-9][0-9]{0,10}) max_ns=([1-9][0-9]{0,10})\n?$`)

const providerCase = "TestSpecR10SharedRates"

var providerSample = regexp.MustCompile(`^[ \t]*media_review_test\.go:[1-9][0-9]{0,6}: PROVIDER_SAMPLE statuses=([1-5][0-9]{2}),([1-5][0-9]{2}),([1-5][0-9]{2}),([1-5][0-9]{2}) minutes=([0-4]) used=([0-4]) before=([0-4]) after=([0-4])\n?$`)

// A shared rate failure can predate the disconnect. Rebuild only this
// four-request fixture's numeric outcome, even if its final verdict is fail.
type providerProgress struct {
	samples int
	values  [8]int
}

func (p *providerProgress) record(action, output string, summary io.Writer) error {
	switch action {
	case "output":
		if m := providerSample.FindStringSubmatch(output); m != nil {
			p.samples++
			for i := range p.values {
				p.values[i], _ = strconv.Atoi(m[i+1])
			}
		}
	case "pass", "fail":
		if p.samples == 1 {
			v := p.values
			_, err := fmt.Fprintf(summary, "r10-provider statuses=%d,%d,%d,%d minutes=%d used=%d before=%d after=%d\n",
				v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7])
			return err
		}
	}
	return nil
}

type testProgress struct {
	child        int
	sites        []string
	pollSamples  int
	p95, maximum int64
}

// Only the fixed 1000-task fixture emits this measurement. Rebuild the
// summary from bounded integers. The testing log itself stays private.
func (p *testProgress) poll(action, output string, summary io.Writer) error {
	switch action {
	case "output":
		if match := pollSample.FindStringSubmatch(output); match != nil {
			p.pollSamples++
			p.p95, _ = strconv.ParseInt(match[1], 10, 64)
			p.maximum, _ = strconv.ParseInt(match[2], 10, 64)
		}
	case "pass", "fail":
		if p.pollSamples == 1 && p.p95 <= p.maximum {
			_, err := fmt.Fprintf(summary, "m03-poll tasks=1000 slots=16 p95_ns=%d max_ns=%d\n", p.p95, p.maximum)
			return err
		}
	}
	return nil
}

func (p *testProgress) observe(cwd, output string) {
	if len(p.sites) == 8 {
		return
	}
	m := assertionLine.FindStringSubmatch(output)
	if m == nil {
		return
	}
	site := m[1] + ":" + m[2]
	if slices.Contains(p.sites, site) {
		return
	}
	if f, err := os.Lstat(filepath.Join(cwd, m[1])); err == nil && f.Mode().IsRegular() {
		p.sites = append(p.sites, site)
	}
}

func (p *testProgress) failure(name string) error {
	if p == nil {
		return fmt.Errorf("server test failed: %s", name)
	}
	sites := "-"
	if len(p.sites) != 0 {
		sites = strings.Join(p.sites, ",")
	}
	return fmt.Errorf("server test failed: %s child=%d sites=%s", name, p.child, sites)
}

// Never print raw test output. Require exactly one start and one final verdict
// per inventoried top-level name as well as a successful package exit.
func receipts(stream io.Reader, tests []string, summary io.Writer, cwd string) (int, error) {
	state := make(map[string]string, len(tests))
	for _, name := range tests {
		state[name] = "pending"
	}
	var provider providerProgress
	active := make(map[string]*testProgress)
	children := make(map[string]int)
	decoder := json.NewDecoder(stream)
	done := false
	for {
		var event struct{ Action, Test, Output string }
		err := decoder.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil || done {
			return 0, errors.New("malformed or trailing server event")
		}
		name, _, child := strings.Cut(event.Test, "/")
		if p := active[event.Test]; p != nil {
			switch event.Test {
			case pollCase:
				err = p.poll(event.Action, event.Output, summary)
			case providerCase:
				err = provider.record(event.Action, event.Output, summary)
			}
			if err != nil {
				return 0, err
			}
		}
		switch event.Action {
		case "run":
			p := &testProgress{}
			if child {
				children[name]++
				p.child = children[name]
			}
			active[event.Test] = p
		case "output":
			if p := active[event.Test]; p != nil {
				p.observe(cwd, event.Output)
			}
		case "pass", "skip":
			delete(active, event.Test)
		case "fail":
			if _, ok := state[name]; ok {
				return 0, active[event.Test].failure(name)
			}
			return 0, errors.New("server test process failed")
		}
		if name == "" {
			done = event.Action == "pass"
			continue
		}
		if child {
			if event.Action == "run" && state[name] != "running" {
				return 0, errors.New("subtest outside its planned parent")
			}
			continue
		}
		switch event.Action {
		case "run":
			if state[name] != "pending" {
				return 0, errors.New("duplicate or unplanned test")
			}
			state[name] = "running"
		case "pass", "skip":
			if state[name] != "running" {
				return 0, errors.New("unmatched test result")
			}
			state[name] = event.Action
		}
	}
	if !done {
		return 0, errors.New("missing successful package result")
	}
	// Report only the prevalidated top-level identifiers, in inventory order.
	// A subtest name or a skip reason can contain request data.
	var skipped []string
	for _, name := range tests {
		switch state[name] {
		case "pass":
			continue
		case "skip":
			skipped = append(skipped, name)
		default:
			return 0, fmt.Errorf("missing result: %s", name)
		}
	}
	if len(skipped) > 0 {
		if _, err := fmt.Fprintln(summary, "server skipped:", strings.Join(skipped, ",")); err != nil {
			return 0, err
		}
	}
	return len(skipped), nil
}
