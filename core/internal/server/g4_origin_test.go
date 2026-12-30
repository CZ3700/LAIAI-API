//go:build unix && g4restart

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// g4OriginIssues is independent of the current task or load cycle. A call
// received between two snapshots must never disappear at the next switch.
// Keep only a bounded set of classifications, never request data.
type g4OriginIssues struct {
	mu      sync.Mutex
	count   uint64
	samples []g4OriginSample
}

type g4OriginSample struct {
	At       int64  `json:"at_ms"`
	Kind     string `json:"kind"`
	Method   string `json:"method"`
	Route    string `json:"route"`
	HasAuth  bool   `json:"has_auth"`
	HasQuery bool   `json:"has_query"`
	HasBody  bool   `json:"has_body"`
}

func (d *g4OriginIssues) add(r *http.Request, kind string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.count++
	if len(d.samples) >= 64 {
		return
	}
	s := g4OriginSample{At: time.Now().UnixMilli(), Kind: kind}
	if r != nil {
		s.Method = "other"
		switch r.Method {
		case "GET", "HEAD", "POST", "OPTIONS":
			s.Method = r.Method
		}
		p := r.URL.Path
		switch {
		case p == "/":
			s.Route = "root"
		case p == "/realtime":
			s.Route = "realtime"
		case p == "/v1/chat/completions":
			s.Route = "chat"
		case strings.HasPrefix(p, "/file/"):
			s.Route = "file"
		case strings.Contains(p, "/contents/generations/tasks"):
			s.Route = "task"
		default:
			s.Route = "other"
		}
		s.HasAuth = len(r.Header.Values("Authorization")) > 0
		s.HasBody = r.ContentLength != 0
		s.HasQuery = r.URL.RawQuery != ""
	}
	d.samples = append(d.samples, s)
}

func (d *g4OriginIssues) save(t *testing.T, dir string) uint64 {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	hotSave(t, dir, "unexpected", map[string]any{
		"count": d.count, "samples": append([]g4OriginSample{}, d.samples...),
	})
	return d.count
}

func TestG4OriginClassifications(t *testing.T) {
	dir := t.TempDir()
	var d g4OriginIssues
	if d.save(t, dir) != 0 {
		t.Fatal("non-empty initial audit")
	}
	read := func() []byte {
		data, err := os.ReadFile(filepath.Join(dir, "unexpected.json"))
		hotRequire(t, err)
		return data
	}
	if string(read()) != `{"count":0,"samples":[]}` {
		t.Fatal("invalid empty report")
	}
	req := httptest.NewRequest("PRIVATE", "/file/sensitive?do=sensitive", strings.NewReader("sensitive"))
	req.Header.Set("Authorization", "sensitive")
	var wg sync.WaitGroup
	for range 80 {
		wg.Go(func() { d.add(req, "invalid") })
	}
	wg.Wait()
	if d.save(t, dir) != 80 {
		t.Fatal("lost event count")
	}
	raw := read()
	var result struct {
		Count   int
		Samples []g4OriginSample
	}
	hotRequire(t, json.Unmarshal(raw, &result))
	if result.Count != 80 || len(result.Samples) != 64 || strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "sensitive") {
		t.Fatal("unexpected classification size or content")
	}
	for _, s := range result.Samples {
		if s.Kind != "invalid" || s.Method != "other" || s.Route != "file" || !s.HasAuth || !s.HasBody || !s.HasQuery || s.At <= 0 {
			t.Fatal("wrong call shape")
		}
	}
}

func TestG4OriginAcrossCycles(t *testing.T) {
	v := &soakVendor{}
	serve := func(path string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		v.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Fatalf("unexpected response %d", w.Code)
		}
	}
	serve("/", 404)
	current := &soakRound{tag: "fixture", slots: make(chan struct{}, 2), issues: &v.issues}
	v.current.Store(current)
	serve("/file/fixture", 200)
	view := current.evidence(0)
	if view["downloads"] != int32(1) || view["unexpected"] != int32(0) || v.issues.count != 1 {
		t.Fatal("snapshot omitted expected delivery")
	}
	serve("/", 400)
	serve("/file/fixture", 200)
	v.current.Store(&soakRound{tag: "next", issues: &v.issues})
	if v.issues.save(t, t.TempDir()) != 3 || v.issues.samples[0].Kind != "before_first_cycle" ||
		v.issues.samples[1].Kind != "invalid" || v.issues.samples[2].Kind != "late_action" {
		t.Fatal("missing pre-test or post-snapshot actions")
	}
}
