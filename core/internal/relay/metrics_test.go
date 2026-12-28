package relay

import (
	"encoding/json"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

func TestE07Phases(t *testing.T) {
	var m relayMetrics
	start := time.Now()
	now := start
	tr := &attemptTrace{clock: func() time.Time { return now }, start: start, metrics: &m, row: invocation.Attempt{Protocol: "openai", Operation: "chat", Stream: true}}
	hooks := tr.httpTrace()
	hooks.GotConn(httptrace.GotConnInfo{Reused: true})
	now = start.Add(10 * time.Millisecond)
	hooks.GotFirstResponseByte()
	now = start.Add(20 * time.Millisecond)
	tr.frame(eventKeepAlive, tr.elapsed(), false)
	tr.frame(eventMetadata, tr.elapsed(), true)
	if tr.row.FirstContentUs != 0 || tr.row.FirstWriteUs != 0 {
		t.Fatal("heartbeat recorded as content")
	}
	now = start.Add(90 * time.Millisecond)
	received := tr.elapsed()
	now = now.Add(40 * time.Millisecond)
	tr.frame(eventDelta, received, true)
	now = now.Add(50 * time.Millisecond)
	tr.frame(eventTool, tr.elapsed(), true)
	tr.complete(attemptResult{terminal: "completed", delivery: "delivered", committed: true}, 200, 8, true)
	tr.release()
	a := tr.row
	if a.FirstByteUs != 10000 || a.FirstContentUs != 90000 || a.FirstWriteUs != 130000 || a.LastContentUs != 180000 || !a.Reused || a.ReleasedUs < 180000 || a.Frames != 2 {
		t.Fatalf("invalid phases %+v", a)
	}
	tr.release()
	for i := range 100000 {
		a.RequestID = "secret-external-" + string(rune(i))
		a.Protocol = a.RequestID
		a.Operation = a.RequestID
		a.AdapterVersion = a.RequestID
		a.ErrorFamily = a.RequestID
		m.record(a, false)
	}
	v := m.view()
	if len(v) != 2 {
		t.Fatalf("%d series under unbounded identifiers", len(v))
	}
	var total int64
	for _, series := range v {
		total += series.Count
	}
	if total != 100001 {
		t.Fatalf("attempts %d", total)
	}
	encoded, err := json.Marshal(v)
	if err != nil || strings.Contains(string(encoded), "secret-external") {
		t.Fatalf("raw labels or invalid JSON %v", err)
	}
}
