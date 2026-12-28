package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

const maxEmbeddingChunks = 128

type embeddingRequest struct {
	Model      string `json:"model"`
	Input      any    `json:"input"`
	Dimensions *int   `json:"dimensions"`
	Encoding   string `json:"encoding_format"`
	count      int
	kind       string
	native     bool
}

func tokenSequence(seq []any) bool {
	for _, v := range seq {
		id, ok := v.(float64)
		if !ok || id < 0 || id > math.MaxInt32 || id != math.Trunc(id) {
			return false
		}
	}
	return len(seq) > 0
}

// A flat token sequence represents one input, never one row per token. A
// native multimodal input may contain several parts of a single embedding.
func (req *embeddingRequest) validate(path string) bool {
	req.native = path == "/api/v3/embeddings/multimodal"
	req.Encoding = cmp.Or(req.Encoding, "float")
	if req.Encoding != "float" && req.Encoding != "base64" || req.Dimensions != nil && *req.Dimensions <= 0 {
		return false
	}
	req.count, req.kind = 1, "text"
	switch v := req.Input.(type) {
	case string:
		return v != ""
	case []any:
		if len(v) == 0 {
			return false
		}
		switch v[0].(type) {
		case float64:
			req.kind = "tokens"
			return tokenSequence(v)
		case map[string]any:
			req.kind = "multimodal"
			for _, part := range v {
				obj, ok := part.(map[string]any)
				if !ok || len(obj) == 0 {
					return false
				}
			}
			return req.native
		case string:
			for _, item := range v {
				if _, ok := item.(string); !ok {
					return false
				}
			}
		case []any:
			req.kind = "tokens"
			for _, item := range v {
				seq, ok := item.([]any)
				if !ok || !tokenSequence(seq) {
					return false
				}
			}
		default:
			return false
		}
		req.count = len(v)
		return true
	}
	return false
}

// A plan is rebuilt on each candidate before the first dispatch. Once the
// first response arrives, model, version, route, credentials and deadline
// are pinned. Only input slices vary, and all chunks run serially.
type embeddingPlan struct {
	searchUnits, reportedTotal        *int64
	meta                              retrievalMeta
	model, version, encoding, dialect string
	count, size, dimensions           int
	native, estimated                 bool
	template                          retrievalObject
	inputs                            []any
}

func (p *embeddingPlan) split() bool { return p.size < p.count }

func (req *embeddingRequest) checkGrant(grant *mediaCapability) *relayInputError {
	if grant == nil {
		return nil
	}
	if grant.Dimensions > 0 && req.Dimensions != nil && *req.Dimensions != grant.Dimensions {
		return &relayInputError{"unsupported embedding dimensions for this model"}
	}
	if !req.native && (grant.Dialect == "" || grant.Dialect == "ordered" || grant.Dialect == "output_embeddings") && grant.AllowSplit && grant.BatchSize > 0 && grant.ModelVersion != "" && grant.Dimensions > 0 && 1+(req.count-1)/grant.BatchSize > maxEmbeddingChunks {
		return &relayInputError{"too many embedding chunks"}
	}
	return nil
}

func (req *embeddingRequest) prepare(ch *Channel, org uint64, model string, body []byte) (embeddingPlan, []byte, error) {
	p := embeddingPlan{model: model, encoding: req.Encoding, count: req.count, size: req.count, native: req.native}
	if req.Dimensions != nil {
		p.dimensions = *req.Dimensions
	}
	grant := mediaCapabilityFor(ch, org, model, "retrieval-v1", "embeddings", req.kind, req.Encoding)
	if grant == nil {
		return p, body, nil
	}
	if problem := req.checkGrant(grant); problem != nil {
		return p, nil, problem
	}
	if grant.Dimensions > 0 {
		p.dimensions = grant.Dimensions
	}
	if !p.native {
		switch grant.Dialect {
		case "", "ordered", "output_embeddings":
			p.dialect = grant.Dialect
		default:
			return p, body, nil
		}
	}
	if p.native || !grant.AllowSplit || grant.BatchSize <= 0 || grant.BatchSize >= p.count || grant.ModelVersion == "" || grant.Dimensions <= 0 {
		return p, body, nil
	}
	p.size, p.version = grant.BatchSize, grant.ModelVersion
	p.inputs, _ = req.Input.([]any)
	if len(p.inputs) != p.count || json.Unmarshal(body, &p.template) != nil {
		return p, nil, &relayInputError{"invalid embedding batch"}
	}
	first, err := p.chunk(0)
	return p, first, err
}

func (p *embeddingPlan) chunk(start int) ([]byte, error) {
	inputs, err := json.Marshal(p.inputs[start:min(p.count, start+p.size)])
	if err != nil {
		return nil, err
	}
	p.template["input"] = inputs
	return json.Marshal(p.template)
}

// The first request's lease remains held until the entire batch closes.
// A chunk is fresh work, never a transport replay or a new route selection.
func (r *Relay) dispatchEmbeddingChunk(a *forwardAttempt, key *identity.APIKey, inv *invocation.Invocation, req *http.Request, limit int64) ([]byte, int) {
	ctx, ch := a.dispatch, a.ch
	// The previous chunk has already been verified. A local refusal is
	// neither another dispatch nor an upstream error.
	a.done = true
	var source CredentialDispatch
	if r.CheckDispatch(ctx, key, ch) != nil || source.Validate(ctx, r.DB, ch, key.OrgID, a.credID, inv.Model, a.credentialEnc) != nil {
		return nil, http.StatusServiceUnavailable
	}
	a.tokens = &tokenWindow{key: key, model: inv.Model, estimate: max(1, (req.ContentLength+3)/4)}
	if code := r.prepareTokens(ctx, a.tokens, ch, req); code != 0 {
		return nil, code
	}
	if _, code := r.DispatchWindow(ctx, ch, inv.RequestID, inv.Attempts+1); code != 0 {
		r.settleTokens(ctx, a.tokens, 0, true)
		return nil, code
	}
	a.done = false
	inv.Attempts++
	b := retryBudget{calls: inv.Attempts, spec: attemptSpec{operation: "embeddings", protocol: inv.Protocol, model: inv.Model}}
	r.startAttempt(ctx, req, key.OrgID, ch, &b, a.wire, inv.RequestID)
	a.trace = b.trace
	resp, sent, err := sendOnce(r.clientFor(ch), req)
	source.Record(ctx, r.DB, ch, a.credID, inv.Model, a.credentialEnc, resp)
	if err != nil {
		r.settleTokens(ctx, a.tokens, 0, !sent)
		a.trace.fail(sent, 0, ctx.Err() == context.DeadlineExceeded, false)
		a.done = true
		if ctx.Err() == nil {
			a.circuit.Finish(CircuitFailure)
		}
		return nil, upstreamFailureStatus(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		r.settleTokens(ctx, a.tokens, 0, resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408)
		a.trace.fail(sent, resp.StatusCode, false, false)
		a.done = true
		a.circuit.Rejected(resp.StatusCode)
		return nil, http.StatusBadGateway
	}
	response := wrapCompressedBody(resp)
	defer response.Close()
	if ch.EnforcesStrictResponse() && !IsLLMContentType(resp.Header.Get("Content-Type")) {
		return nil, http.StatusBadGateway
	}
	raw, err := readResponseBody(response, limit)
	if err != nil {
		return nil, upstreamFailureStatus(err)
	}
	return raw, 0
}

func (r *Relay) collectEmbeddings(p *embeddingPlan, key *identity.APIKey, a *forwardAttempt, inv *invocation.Invocation, first *http.Request, raw []byte) ([]byte, int64, int) {
	var root retrievalObject
	var all []retrievalObject
	var inputTokens, totalTokens int64
	remaining := int64(maxJSONResponseBytes - len(raw))
	for offset := 0; offset < p.count; offset += p.size {
		if offset != 0 {
			if first == nil || remaining <= 0 {
				return nil, 0, http.StatusBadGateway
			}
			ctx := a.dispatch
			if err := ctx.Err(); err != nil {
				return nil, 0, upstreamFailureStatus(err)
			}
			payload, err := p.chunk(offset)
			if err != nil {
				return nil, 0, http.StatusBadGateway
			}
			req := first.Clone(ctx)
			req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
			req.Body, _ = req.GetBody()
			req.ContentLength = int64(len(payload))
			req.Header.Del("Content-Length")
			var status int
			raw, status = r.dispatchEmbeddingChunk(a, key, inv, req, remaining)
			if status != 0 {
				return nil, 0, status
			}
			remaining -= int64(len(raw))
		}
		n := min(p.size, p.count-offset)
		result := p.parse(raw, offset, n)
		if result == nil {
			return nil, 0, http.StatusBadGateway
		}
		u := result.usage
		if offset == 0 {
			p.searchUnits, p.meta = u.SearchUnits, u.meta
		} else {
			p.searchUnits = sumReported(p.searchUnits, u.SearchUnits)
			p.meta.Tokens.add(u.meta.Tokens)
			p.meta.BilledUnits.add(u.meta.BilledUnits)
		}
		reported := cmp.Or(u.Prompt, u.Input, u.Total)
		var tokens int64
		if reported != nil {
			tokens = *reported
		} else {
			p.estimated = true
			if p.split() {
				slice := p.inputs[offset : offset+n]
				body, _ := json.Marshal(slice)
				tokens = countEmbeddingsTokens(slice, len(body))
			}
		}
		if p.split() {
			// A prior estimate can make the aggregate estimated even if the
			// final upstream response explicitly supplied its own count.
			a.chunkUsage = offset+n == p.count && reported != nil
			r.settleTokens(a.dispatch, a.tokens, tokens, reported != nil)
			a.tokens = nil
			if offset+n < p.count {
				// Intermediate vectors are never written to the downstream socket.
				a.trace.complete(attemptResult{terminal: "completed", delivery: "none"}, http.StatusOK, 0, reported != nil)
				a.trace.release()
				a.trace = nil
			}
		}
		inputTokens += tokens
		totalTokens += *cmp.Or(u.observedTotal, &tokens)
		if !p.estimated {
			p.reportedTotal = &totalTokens
		} else {
			p.reportedTotal = nil
		}
		if p.native || !p.split() && !result.changed {
			return raw, inputTokens, 0
		}
		if offset == 0 {
			root = result.root
		}
		all = append(all, result.rows...)
	}
	root["data"], _ = json.Marshal(all)
	if p.split() {
		p.mergeUsage(root, inputTokens, totalTokens)
	}
	result, err := json.Marshal(root)
	if err != nil || len(result) > maxJSONResponseBytes {
		return nil, 0, http.StatusBadGateway
	}
	return result, inputTokens, 0
}

// A missing reading in any chunk makes its aggregate unknown. Each
// reading was bounded before addition. Never mutate provider pointers:
// search units may also be referenced by the native billing envelope.
func sumReported(a, b *int64) *int64 {
	if a == nil || b == nil {
		return nil
	}
	total := *a + *b
	return &total
}

func (m *retrievalMeter) add(chunk retrievalMeter) {
	m.Prompt = sumReported(m.Prompt, chunk.Prompt)
	m.Input = sumReported(m.Input, chunk.Input)
	m.Total = sumReported(m.Total, chunk.Total)
	m.SearchUnits = sumReported(m.SearchUnits, chunk.SearchUnits)
}

// The logical input, native token counts, and billed units may all differ.
// Update each independently, retaining unrelated native metadata.
func (p *embeddingPlan) mergeUsage(root retrievalObject, input, total int64) {
	counts := map[string]int64{}
	if !p.estimated {
		counts["prompt_tokens"], counts["total_tokens"] = input, total
	}
	if p.searchUnits != nil {
		counts["search_units"] = *p.searchUnits
	}
	if len(counts) == 0 {
		delete(root, "usage")
	} else {
		root["usage"], _ = json.Marshal(counts)
	}
	var meta retrievalObject
	if json.Unmarshal(root["meta"], &meta) != nil || meta == nil {
		return
	}
	for path, meter := range map[string]retrievalMeter{"tokens": p.meta.Tokens, "billed_units": p.meta.BilledUnits} {
		var counters retrievalObject
		if json.Unmarshal(meta[path], &counters) != nil || counters == nil {
			continue
		}
		for key, value := range map[string]*int64{
			"prompt_tokens": meter.Prompt, "input_tokens": meter.Input,
			"total_tokens": meter.Total, "search_units": meter.SearchUnits,
		} {
			if _, present := counters[key]; !present {
				continue
			}
			if value == nil {
				delete(counters, key)
			} else {
				counters[key], _ = json.Marshal(*value)
			}
		}
		meta[path], _ = json.Marshal(counters)
	}
	root["meta"], _ = json.Marshal(meta)
}
