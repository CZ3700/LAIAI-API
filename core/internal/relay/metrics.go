package relay

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

// Each value admitted as a dimension must appear in this finite vocabulary.
// No raw provider name, model, endpoint, user or request ID reaches a label.
func protocolName(s string) string {
	switch s {
	case "openai", "deepseek", "responses", "anthropic", "gemini", "realtime", "ark", "native", "ws", "media":
		return s
	case "":
		return "openai"
	}
	return "other"
}
func operationName(s string) string {
	switch s {
	case "chat", "completion", "edit", "alpha_search", "search", "fetch", "count_tokens", "responses", "compact", "messages", "embeddings", "rerank", "audio", "realtime", "image", "image_edit", "task_create", "task_enhance", "task_poll", "task_cancel", "download", "asset", "socket", "turn", "interactions", "files", "batch", "moderation", "probe":
		return s
	case "generate_content", string(ModeGeminiGenerate):
		return "generate_content"
	case string(ModeGeminiCount), string(ModeMessagesCount):
		return "count_tokens"
	case string(ModeResponsesCompact):
		return "compact"
	case string(ModeResponsesWS):
		return "socket"
	case string(ModeArkResponses):
		return "responses"
	case "image generation":
		return "image"
	case "image editing":
		return "image_edit"
	}
	return "other"
}
func errorName(s string) string {
	switch s {
	case "":
		return "none"
	case "capacity", "rate", "upstream", "connect", "transport", "client", "rejected", "timeout", "invalid", "truncated", "refused", "plugin_timeout", "unavailable", "empty", "billing":
		return s
	}
	return "other"
}
func driverName(version string) string {
	switch {
	case strings.HasPrefix(version, "native-"), version == "media-v2":
		return "native"
	case strings.HasPrefix(version, "plugin-"):
		return "plugin"
	case strings.HasPrefix(version, "mapping-"):
		return "mapping"
	}
	return "other"
}

var boundsUs = [...]int64{100, 250, 500, 1000, 2500, 5000, 10000, 20000, 50000, 100000, 200000, 500000, 1000000, 2000000, 5000000, 10000000, 30000000, 60000000}
var phaseNames = [...]string{"admission", "queue", "routing", "dispatch", "dns", "connect", "tls", "first_byte", "first_content", "first_delivery", "delivery_lag", "release"}

type histogram struct {
	bins [len(boundsUs) + 1]atomic.Int64
}

func (h *histogram) observe(us int64) {
	if us <= 0 {
		return
	}
	i, _ := slices.BinarySearch(boundsUs[:], us)
	h.bins[i].Add(1)
}

type metricKey struct {
	Protocol  string `json:"protocol"`
	Operation string `json:"operation"`
	Region    string `json:"region"`
	Family    string `json:"error_family"`
	Driver    string `json:"driver"`
}
type metricSeries struct {
	total, retries, unknown, limited, empty, truncated, pluginTimeout atomic.Int64
	phases                                                            [len(phaseNames)]histogram
}

// Each counter describes a local decision before sending. A request may
// encounter several denials and still succeed on a different route.
type dispatchDenials struct {
	lease, noCandidate, open, circuit atomic.Int64
	revoked, source, credential       atomic.Int64
	tokens, window, budget            atomic.Int64
	cooldown, firstPool, retryPool    atomic.Int64
}

func (d *dispatchDenials) snapshot() map[string]int64 {
	return map[string]int64{
		"chat_no_candidate":      d.noCandidate.Load(),
		"dispatch_lease":         d.lease.Load(),
		"circuit_open":           d.open.Load(),
		"circuit_unavailable":    d.circuit.Load(),
		"grant_changed":          d.revoked.Load(),
		"source_unavailable":     d.source.Load(),
		"credential":             d.credential.Load(),
		"token_window":           d.tokens.Load(),
		"request_window":         d.window.Load(),
		"dispatch_budget":        d.budget.Load(),
		"pool_cooldown":          d.cooldown.Load(),
		"first_pool_unavailable": d.firstPool.Load(),
		"retry_unavailable":      d.retryPool.Load(),
	}
}

type relayMetrics struct {
	denied                               dispatchDenials
	values                               sync.Map
	countersOnly                         atomic.Bool
	rejected                             [3]atomic.Int64
	active                               atomic.Int64
	requests, clientErrors, serverErrors atomic.Int64
	missingLogs, missingAttempts         atomic.Int64
	quotaWriteFailures                   atomic.Int64
}
type seriesView struct {
	metricKey
	Count         int64              `json:"count"`
	Retries       int64              `json:"retries"`
	Unknown       int64              `json:"unknown_effect"`
	Limited       int64              `json:"rate_limited"`
	Empty         int64              `json:"no_content"`
	Truncated     int64              `json:"truncated"`
	PluginTimeout int64              `json:"plugin_timeout"`
	Phases        map[string][]int64 `json:"histograms,omitempty"`
}

func (m *relayMetrics) record(a invocation.Attempt, retried bool) {
	k := metricKey{Protocol: protocolName(a.Protocol), Operation: operationName(a.Operation), Region: "unspecified", Family: errorName(a.ErrorFamily), Driver: driverName(a.AdapterVersion)}
	v, ok := m.values.Load(k)
	if !ok {
		v, _ = m.values.LoadOrStore(k, new(metricSeries))
	}
	s := v.(*metricSeries)
	s.total.Add(1)
	if retried {
		s.retries.Add(1)
	}
	if a.Effect == "unknown" {
		s.unknown.Add(1)
	}
	if a.StatusCode == 429 {
		s.limited.Add(1)
	}
	if a.Stream && a.Frames == 0 {
		s.empty.Add(1)
	}
	if a.Terminal == "truncated" {
		s.truncated.Add(1)
	}
	if a.ErrorFamily == "plugin_timeout" {
		s.pluginTimeout.Add(1)
	}
	if m.countersOnly.Load() {
		return
	}
	for i, val := range [len(phaseNames)]int64{a.AdmittedUs, a.QueueUs, a.RoutedUs - a.AdmittedUs, a.DispatchUs - a.RoutedUs, a.DNSUs, a.ConnectUs, a.TLSUs, a.FirstByteUs - a.DispatchUs, a.FirstContentUs - a.DispatchUs, a.FirstWriteUs, a.FirstWriteUs - a.FirstContentUs, a.ReleasedUs} {
		s.phases[i].observe(val)
	}
}

func (m *relayMetrics) view() []seriesView {
	out := make([]seriesView, 0)
	m.values.Range(func(k, v any) bool {
		s := v.(*metricSeries)
		row := seriesView{metricKey: k.(metricKey), Count: s.total.Load(), Retries: s.retries.Load(), Unknown: s.unknown.Load(), Limited: s.limited.Load(), Empty: s.empty.Load(), Truncated: s.truncated.Load(), PluginTimeout: s.pluginTimeout.Load()}
		if !m.countersOnly.Load() {
			row.Phases = make(map[string][]int64, len(phaseNames))
			for i, n := range phaseNames {
				bins := make([]int64, len(boundsUs)+1)
				for j := range bins {
					bins[j] = s.phases[i].bins[j].Load()
				}
				row.Phases[n] = bins
			}
		}
		out = append(out, row)
		return true
	})
	slices.SortFunc(out, func(a, b seriesView) int {
		return cmp.Or(cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Operation, b.Operation), cmp.Compare(a.Family, b.Family), cmp.Compare(a.Driver, b.Driver), cmp.Compare(a.Region, b.Region))
	})
	return out
}

func (r *Relay) CountersOnly(on bool) { r.metrics.countersOnly.Store(on) }

// BeginIngress counts at entry, including requests that cannot acquire a
// permit or produce a log. HTTP status and upstream terminal are independent.
func (r *Relay) BeginIngress() { r.metrics.requests.Add(1) }
func (r *Relay) EndIngress(status int) {
	switch {
	case status >= 500:
		r.metrics.serverErrors.Add(1)
	case status >= 400:
		r.metrics.clientErrors.Add(1)
	}
}

func (r *Relay) ObserveRejection(status int) {
	switch status {
	case 429:
		r.metrics.rejected[0].Add(1)
	case 503:
		r.metrics.rejected[1].Add(1)
	default:
		r.metrics.rejected[2].Add(1)
	}
}

// Pull-only snapshot. An unavailable collector never blocks a handler.
func (r *Relay) Metrics() map[string]any {
	drops := r.metrics.missingLogs.Load()
	if r.Rec != nil {
		drops += r.Rec.Dropped()
	}
	active, queued := r.Entrance.Snapshot()
	out := map[string]any{
		"bucket_upper_bounds_us": boundsUs,
		"series":                 r.metrics.view(),
		"attempt_drops":          r.metrics.missingAttempts.Load() + r.Rec.AttemptDrops(),
		"log_drops":              drops,
		"active":                 active,
		"dispatches_in_flight":   r.metrics.active.Load(),
		"queued":                 queued,
		"ingress": map[string]int64{
			"requests":      r.metrics.requests.Load(),
			"client_errors": r.metrics.clientErrors.Load(),
			"server_errors": r.metrics.serverErrors.Load(),
		},
		"dispatch_denials": r.metrics.denied.snapshot(),
		"rejected": map[string]int64{
			"capacity_or_rate": r.metrics.rejected[0].Load(),
			"unavailable":      r.metrics.rejected[1].Load(),
			"other":            r.metrics.rejected[2].Load(),
		},
	}
	if reserve := dberr.CompletionStats(r.DB); reserve.Enabled {
		out["completion_reserve"] = reserve
	}
	if writes, enabled := r.usageCoalescer.WriteStats(); enabled {
		out["usage_writes"] = writes
	}
	if failed := r.metrics.quotaWriteFailures.Load(); failed > 0 {
		out["key_usage_sync_failures"] = failed
	}
	if b := r.feedback.Load(); b != nil {
		out["adaptive"] = map[string]any{"mode": b.mode, "shadow_compared": b.compared.Load(), "shadow_different": b.different.Load(), "plan_miss": b.stale.Load(), "chosen": b.chose.Load(), "dropped": b.dropped.Load()}
	}
	return out
}
