package relay

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptrace"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

// Capture actual first-byte progress. Reading, decompressing and validating a
// large result can dominate total latency and should not skew channel FRT.
type retrievalTimer struct {
	start time.Time
	first atomic.Int64
}

func (r *Relay) traceRetrieval(req *http.Request, t *retrievalTimer) *http.Request {
	trace := &httptrace.ClientTrace{GotFirstResponseByte: func() {
		t.first.CompareAndSwap(0, max(1, r.Now().Sub(t.start).Milliseconds()))
	}}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

func (r *Relay) retrievalParsed(inv *invocation.Invocation, t *retrievalTimer, count, dimensions int) {
	inv.FRTMs = int(t.first.Load())
	r.Log.Info("retrieval parsed", "req", inv.RequestID, "count", count, "dimensions", dimensions,
		"first_byte_ms", inv.FRTMs, "parsed_ms", r.Now().Sub(t.start).Milliseconds())
}

type retrievalObject = map[string]json.RawMessage

// Pointers preserve explicit zero, including when a provider supplies
// search units and no token measurements or reports the two independently.
type retrievalMeter struct {
	Prompt      *int64 `json:"prompt_tokens"`
	Total       *int64 `json:"total_tokens"`
	Input       *int64 `json:"input_tokens"`
	SearchUnits *int64 `json:"search_units"`
}

type retrievalMeta struct {
	BilledUnits retrievalMeter `json:"billed_units"`
	Tokens      retrievalMeter `json:"tokens"`
}

type retrievalUsage struct {
	retrievalMeter
	meta          retrievalMeta
	observedTotal *int64 // independently reported total, never used as a billing override
}

// Keep units distinct from tokens even when the model has no token meter.
func retrievalUsageJSON(tokens int64, total, units *int64) string {
	counts := map[string]int64{"prompt_tokens": tokens, "total_tokens": *cmp.Or(total, &tokens)}
	if units != nil {
		counts["search_units"] = *units
	}
	data, _ := json.Marshal(map[string]any{"usage": counts})
	return string(data)
}

func (u retrievalMeter) valid() bool {
	for _, n := range []*int64{u.Prompt, u.Total, u.Input, u.SearchUnits} {
		if n != nil && (*n < 0 || *n > math.MaxInt64/maxEmbeddingChunks) {
			return false
		}
	}
	return u.Total == nil || (u.Prompt == nil || *u.Total >= *u.Prompt) && (u.Input == nil || *u.Total >= *u.Input)
}

func parseRetrievalObject(raw []byte) (retrievalObject, retrievalUsage, bool) {
	var obj retrievalObject
	var usage retrievalUsage
	if json.Unmarshal(raw, &obj) != nil || obj == nil || mediaBusinessError(obj) {
		return nil, usage, false
	}
	if presentJSON(obj["usage"]) && json.Unmarshal(obj["usage"], &usage) != nil {
		return nil, usage, false
	}
	usage.observedTotal = usage.Total
	if presentJSON(obj["meta"]) {
		meta := &usage.meta
		if json.Unmarshal(obj["meta"], meta) != nil || !meta.BilledUnits.valid() || !meta.Tokens.valid() {
			return nil, usage, false
		}
		if usage.SearchUnits != nil && meta.BilledUnits.SearchUnits != nil && *usage.SearchUnits != *meta.BilledUnits.SearchUnits {
			return nil, usage, false
		}
		usage.SearchUnits = cmp.Or(usage.SearchUnits, meta.BilledUnits.SearchUnits)
		if usage.Prompt == nil && usage.Total == nil && usage.Input == nil {
			usage.observedTotal = meta.Tokens.Total
			if meta.Tokens.Input == nil && meta.Tokens.Prompt == nil && meta.Tokens.Total == nil {
				usage.observedTotal = meta.BilledUnits.Total
			}
			usage.Input = cmp.Or(meta.Tokens.Input, meta.Tokens.Prompt, meta.Tokens.Total, meta.BilledUnits.Input, meta.BilledUnits.Prompt, meta.BilledUnits.Total)
		}
	}
	if !usage.valid() {
		return nil, usage, false
	}
	return obj, usage, true
}

func retrievalIndex(row retrievalObject, limit int) (int, bool) {
	raw := row["index"]
	var i int
	if !presentJSON(raw) || json.Unmarshal(raw, &i) != nil || i < 0 || i >= limit {
		return 0, false
	}
	return i, true
}

// A Base64 embedding is a sequence of little-endian float32s. The decoded
// byte count alone cannot detect NaN and infinity. JSON null would silently
// decode as float32(0), so reject it explicitly as well.
func vectorDimension(raw json.RawMessage, encoding string) int {
	if len(raw) == 0 {
		return 0
	}
	if encoding == "base64" {
		var s string
		if json.Unmarshal(raw, &s) != nil || len(s) == 0 || strings.ContainsAny(s, "\r\n") {
			return 0
		}
		b, err := base64.StdEncoding.Strict().DecodeString(s)
		if err != nil || len(b)%4 != 0 {
			return 0
		}
		for i := 0; i < len(b); i += 4 {
			bits := binary.LittleEndian.Uint32(b[i:])
			if bits&0x7f800000 == 0x7f800000 {
				return 0
			}
		}
		return len(b) / 4
	}
	var v []float32
	if raw[0] != '[' || bytes.Contains(raw, []byte("null")) || json.Unmarshal(raw, &v) != nil {
		return 0
	}
	return len(v)
}

type embeddingResult struct {
	root    retrievalObject
	rows    []retrievalObject
	usage   retrievalUsage
	changed bool
}

// Select the wire dialect before any conversion. Only an exact grant enables
// output.embeddings translation. A native object stays native on the wire.
func (p *embeddingPlan) rows(obj retrievalObject) ([]retrievalObject, bool) {
	data := obj["data"]
	if p.native && len(data) > 0 && data[0] == '{' {
		var row retrievalObject
		if json.Unmarshal(data, &row) != nil {
			return nil, false
		}
		return []retrievalObject{row}, true
	}
	if p.dialect == "output_embeddings" {
		var output retrievalObject
		if data != nil || json.Unmarshal(obj["output"], &output) != nil || mediaBusinessError(output) || !p.consistentDeclaration(output) {
			return nil, false
		}
		data = output["embeddings"]
	}
	var rows []retrievalObject
	if json.Unmarshal(data, &rows) != nil {
		return nil, false
	}
	return rows, true
}

func (p *embeddingPlan) consistentDeclaration(obj retrievalObject) bool {
	if raw, ok := obj["dimensions"]; ok {
		var dim int
		if json.Unmarshal(raw, &dim) != nil || dim <= 0 || p.dimensions != 0 && dim != p.dimensions {
			return false
		}
		p.dimensions = dim
	}
	return obj["encoding_format"] == nil || rawString(obj, "encoding_format") == p.encoding
}

// Validate the full chunk before committing a single row. Never infer an
// omitted index on a generic OpenAI response, including a one-row response.
func (p *embeddingPlan) parse(raw []byte, offset, n int) *embeddingResult {
	obj, usage, ok := parseRetrievalObject(raw)
	if !ok || !p.consistentDeclaration(obj) {
		return nil
	}
	if p.split() {
		version := cmp.Or(rawString(obj, "model_version"), rawString(obj, "model"))
		if version != p.version || rawString(obj, "model") != p.model {
			return nil
		}
	}
	rows, ok := p.rows(obj)
	if !ok || len(rows) != n || n == 0 {
		return nil
	}
	out := &embeddingResult{root: obj, rows: make([]retrievalObject, n), usage: usage}
	translate := p.dialect == "output_embeddings"
	implicit := (p.native || p.dialect == "ordered") && rows[0]["index"] == nil
	for pos, row := range rows {
		if row == nil || mediaBusinessError(row) || !p.consistentDeclaration(row) {
			return nil
		}
		if translate {
			if row["index"] != nil {
				return nil
			}
			row["index"] = row["text_index"]
			delete(row, "text_index")
			row["object"] = json.RawMessage(`"embedding"`)
		}
		i, valid := retrievalIndex(row, n)
		if implicit {
			if row["index"] != nil {
				return nil
			}
			i, valid = pos, true
		}
		if !valid || out.rows[i] != nil {
			return nil
		}
		dim := vectorDimension(row["embedding"], p.encoding)
		if dim <= 0 || p.dimensions != 0 && dim != p.dimensions {
			return nil
		}
		p.dimensions = dim
		if !p.native && (implicit || offset != 0) {
			row["index"] = json.RawMessage(strconv.Itoa(offset + i))
		}
		out.changed = out.changed || translate || implicit || i != pos
		out.rows[i] = row
	}
	if translate {
		delete(obj, "output")
		obj["object"] = json.RawMessage(`"list"`)
		if obj["model"] == nil {
			obj["model"], _ = json.Marshal(p.model)
		}
	}
	return out
}

type rerankOptions struct {
	TopN       *int     `json:"top_n"`
	TopK       *int     `json:"top_k"`
	ReturnDocs *bool    `json:"return_documents"`
	Threshold  *float64 `json:"score_threshold"`
	MinScore   *float64 `json:"min_score"`
}

func (o rerankOptions) merge(nested rerankOptions) rerankOptions {
	o.TopN = cmp.Or(o.TopN, nested.TopN)
	o.TopK = cmp.Or(o.TopK, nested.TopK)
	o.ReturnDocs = cmp.Or(o.ReturnDocs, nested.ReturnDocs)
	o.Threshold = cmp.Or(o.Threshold, nested.Threshold)
	o.MinScore = cmp.Or(o.MinScore, nested.MinScore)
	return o
}

func rerankDocumentMatches(got json.RawMessage, expected any) bool {
	if !presentJSON(got) {
		return false
	}
	var doc any
	if json.Unmarshal(got, &doc) != nil {
		return false
	}
	if _, plain := expected.(string); plain {
		if wrapped, ok := doc.(map[string]any); ok {
			doc = wrapped["text"]
		}
	}
	return reflect.DeepEqual(doc, expected)
}

// Ranking is global. Keep provider order, identify duplicate documents by
// their original index, and never stitch scores from separate requests.
func validateRerank(raw []byte, docs []any, options rerankOptions, native bool) ([]byte, retrievalUsage, bool) {
	obj, usage, ok := parseRetrievalObject(raw)
	if !ok {
		return nil, usage, false
	}
	parent := obj
	if native && presentJSON(obj["output"]) {
		parent = nil
		if json.Unmarshal(obj["output"], &parent) != nil || mediaBusinessError(parent) {
			return nil, usage, false
		}
	}
	var rows []retrievalObject
	if json.Unmarshal(parent["results"], &rows) != nil || rows == nil {
		return nil, usage, false
	}
	limit := len(docs)
	for _, v := range []*int{options.TopN, options.TopK} {
		if v != nil {
			limit = min(limit, *v)
		}
	}
	if len(rows) > limit || len(rows) == 0 && options.Threshold == nil && options.MinScore == nil {
		return nil, usage, false
	}
	seen := make(map[int]bool, len(rows))
	changed := false
	for _, row := range rows {
		i, valid := retrievalIndex(row, len(docs))
		if !valid || seen[i] || mediaBusinessError(row) {
			return nil, usage, false
		}
		seen[i] = true
		var score float64
		if !presentJSON(row["relevance_score"]) || json.Unmarshal(row["relevance_score"], &score) != nil || math.IsInf(score, 0) || math.IsNaN(score) {
			return nil, usage, false
		}
		if options.Threshold != nil && score < *options.Threshold || options.MinScore != nil && score < *options.MinScore {
			return nil, usage, false
		}
		if options.ReturnDocs != nil && !*options.ReturnDocs {
			if _, ok := row["document"]; ok {
				delete(row, "document")
				changed = true
			}
		} else if options.ReturnDocs != nil || presentJSON(row["document"]) {
			if !rerankDocumentMatches(row["document"], docs[i]) {
				return nil, usage, false
			}
		}
	}
	if changed {
		parent["results"], _ = json.Marshal(rows)
		if native && presentJSON(obj["output"]) {
			obj["output"], _ = json.Marshal(parent)
		}
		raw, _ = json.Marshal(obj)
	}
	return raw, usage, true
}
