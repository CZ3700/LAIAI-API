package relay

import (
	"net/http/httptest"
	"testing"
)

func TestE07DispatchCounters(t *testing.T) {
	var r Relay
	ch := &Channel{ID: 1}
	spec := attemptSpec{protocol: "openai", operation: "embeddings"}
	first := &retryBudget{calls: 1, spec: spec}
	// Initial request, one actual retry, then two more independent chunks.
	for i, budget := range []*retryBudget{first, first, {spec: spec}, {spec: spec}} {
		budget.calls = i + 1
		req := httptest.NewRequest("POST", "/embeddings", nil)
		r.startAttempt(t.Context(), req, 1, ch, budget, nil, "local")
		if i == 0 {
			budget.trace.fail(false, 0, false, true)
		} else {
			budget.trace.complete(attemptResult{terminal: "completed", delivery: "delivered"}, 200, 0, true)
		}
		budget.finishTrace()
		if budget.trace.row.Attempt != i+1 {
			t.Fatal("physical sequence changed")
		}
	}
	for i := 1; i <= 2; i++ {
		tr := r.newAttemptTrace(t.Context(), 1, ch, attemptSpec{protocol: "realtime", operation: "turn"}, i, nil, "socket")
		tr.complete(attemptResult{terminal: "completed", delivery: "delivered"}, 200, 0, true)
		tr.release()
	}
	var total, retries int64
	for _, s := range r.metrics.view() {
		total += s.Count
		retries += s.Retries
		if s.Operation == "turn" && s.Retries != 0 {
			t.Errorf("independent turns counted as retries: %d", s.Retries)
		}
	}
	if total != 6 || retries != 1 || r.metrics.active.Load() != 0 {
		t.Fatalf("dispatches=%d retries=%d active=%d", total, retries, r.metrics.active.Load())
	}
}

func TestE07OperationLabels(t *testing.T) {
	for operation, want := range map[string]string{
		"generate_content": "generate_content", "gemini.generate_content": "generate_content",
		"messages.count_tokens": "count_tokens", "gemini.count_tokens": "count_tokens",
		"responses.compact": "compact", "responses.ws": "socket", "ark.responses": "responses",
		"caller-supplied": "other",
	} {
		if got := operationName(operation); got != want || operationName(got) != want {
			t.Errorf("operation %q got %q, want stable %q", operation, got, want)
		}
	}
}

func TestE07PinnedDriverAndMediaLabels(t *testing.T) {
	e := &ExtensionCall{adapter: &compiledAdapter{}}
	e.adapter.manifest.Version = "1.2.3"
	for driver, want := range map[string]string{"js": "plugin", "mapping": "mapping"} {
		e.adapter.manifest.Driver = driver
		if v := e.TraceAdapterVersion(); v != want+"-1.2.3" || driverName(v) != want {
			t.Errorf("driver %q version %q", driver, v)
		}
	}
	if protocolName("media") != "media" || operationName("task_enhance") != "task_enhance" || driverName("media-v2") != "native" {
		t.Fatal("known media labels lost")
	}
}
