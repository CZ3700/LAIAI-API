package relay

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

func embedBytes(vec ...float32) string {
	raw := make([]byte, 4*len(vec))
	for i, v := range vec {
		binary.LittleEndian.PutUint32(raw[4*i:], math.Float32bits(v))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func retrievalGrant(extra string) string {
	return `{"media_capabilities":[{"enabled":true,"provider":"openai","org_id":1,"config_id":0,"model":"retrieval-v1","adapter":"retrieval-v1","action":"embeddings","input":"text","output":"float","dimensions":2,` + extra + `}]}`
}

func retrievalCall(t *testing.T, g *mediaGateway, path, req string, status int) map[string]any {
	t.Helper()
	resp := g.post(t, t.Context(), path, "application/json", []byte(req))
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status || status != 200 && strings.Contains(string(raw), "private-") {
		t.Fatalf("status=%d want=%d body=%.256s err=%v", resp.StatusCode, status, raw, err)
	}
	var out map[string]any
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if status != 200 {
		g.checkCost(t, "0")
	}
	return out
}

func retrievalFixture(t *testing.T, cfg, response string) *mediaGateway {
	t.Helper()
	return newMediaGateway(t, "openai", "retrieval-v1", cfg, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Model != "retrieval-v1" {
			t.Error("model alias not resolved")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	})
}

func TestM14Retrieval(t *testing.T) {
	const one = `{"model":"alias","input":"hello","dimensions":2}`
	const two = `{"model":"alias","input":["a","b"],"dimensions":2}`
	const single = `{"data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":125000}}`
	const reversed = `{"data":[{"index":1,"embedding":[3,4]},{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":125000}}`
	const b64 = `{"model":"alias","input":"hello","dimensions":2,"encoding_format":"base64"}`
	encoded := func(v string) string {
		return fmt.Sprintf(`{"data":[{"index":0,"embedding":%q}],"usage":{"prompt_tokens":125000}}`, v)
	}
	for _, tc := range []struct {
		name, req, ans string
		count          int
	}{
		{"single_text", one, single, 1},
		{"two_texts", two, reversed, 2},
		{"one_token_sequence", `{"model":"alias","input":[43,12,0]}`, single, 1},
		{"two_token_sequences", `{"model":"alias","input":[[1,2],[3,4]]}`, reversed, 2},
		{"float32_base64", b64, encoded(embedBytes(1, 2)), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := retrievalFixture(t, "{}", tc.ans)
			out := retrievalCall(t, g, "/v1/embeddings", tc.req, 200)
			data := out["data"].([]any)
			if len(data) != tc.count {
				t.Fatal(out)
			}
			for i, row := range data {
				entry := row.(map[string]any)
				if entry["index"] != float64(i) {
					t.Fatalf("index order %v", data)
				}
				if tc.req == b64 {
					if entry["embedding"] != embedBytes(1, 2) {
						t.Fatal(out)
					}
				} else if vec := entry["embedding"].([]any); len(vec) != 2 || vec[0] != float64(2*i+1) {
					t.Fatal(out)
				}
			}
			g.checkCost(t, "0.125")
		})
	}
	for _, tc := range []struct{ name, req, ans string }{
		{"duplicate_index", two, strings.Replace(reversed, `"index":0`, `"index":1`, 1)},
		{"out_of_bounds", two, strings.Replace(reversed, `"index":1`, `"index":2`, 1)},
		{"missing_entry", two, single},
		{"missing_index", one, strings.Replace(single, `"index":0,`, "", 1)},
		{"null_index", one, strings.Replace(single, `"index":0`, `"index":null`, 1)},
		{"bad_dimension", one, strings.Replace(single, "[1,2]", "[1]", 1)},
		{"mixed_dimensions", `{"model":"alias","input":["a","b"]}`, strings.Replace(reversed, "[1,2]", "[1]", 1)},
		{"null_value", one, strings.Replace(single, "[1,2]", "[null,2]", 1)},
		{"float32_overflow", one, strings.Replace(single, "[1,2]", "[1e99,2]", 1)},
		{"invalid_base64", b64, encoded("??")},
		{"unexpected_encoding", one, encoded(embedBytes(1, 2))},
		{"wrong_byte_count", b64, encoded("AQIDBAUGBw==")},
		{"base64_wrong_dimension", b64, encoded(embedBytes(1))},
		{"base64_infinity", b64, encoded(embedBytes(1, float32(math.Inf(1))))},
		{"base64_nan", b64, encoded(embedBytes(1, float32(math.NaN())))},
		{"empty_response", one, `{"data":[]}`},
		{"corrupt_json", one, `{"data":`},
		{"business_error", one, strings.Replace(single, `"data"`, `"error":{"message":"private-detail"},"data"`, 1)},
		{"contradictory_dimensions", one, strings.Replace(single, `"data"`, `"dimensions":3,"data"`, 1)},
		{"contradictory_encoding", one, strings.Replace(single, `"data"`, `"encoding_format":"base64","data"`, 1)},
		{"contradictory_row_dimension", one, strings.Replace(single, `"index"`, `"dimensions":3,"index"`, 1)},
		{"negative_usage", one, strings.Replace(single, "125000", "-1", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := retrievalFixture(t, "{}", tc.ans)
			retrievalCall(t, g, "/v1/embeddings", tc.req, 502)
		})
	}
	t.Run("invalid_shapes_block_before_dispatch", func(t *testing.T) {
		var calls atomic.Int32
		g := newMediaGateway(t, "openai", "retrieval-v1", retrievalGrant(`"allow_split":false`), func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, single)
		})
		for _, fragment := range []string{`[]`, `[1,"two"]`, `[[]]`, `[1.5]`, `[-2]`, `"x","dimensions":0`, `"x","dimensions":3`, `"x","encoding_format":"bogus"`} {
			retrievalCall(t, g, "/v1/embeddings", `{"model":"alias","input":`+fragment+"}", 400)
		}
		if calls.Load() != 0 {
			t.Fatal("dispatched invalid input")
		}
	})
	t.Run("model_dimension_applies_without_client_hint", func(t *testing.T) {
		g := retrievalFixture(t, retrievalGrant(`"allow_split":false`), strings.Replace(single, "[1,2]", "[1]", 1))
		retrievalCall(t, g, "/v1/embeddings", `{"model":"alias","input":"hello"}`, 502)
	})
	t.Run("implicit_index_requires_exact_dialect_grant", func(t *testing.T) {
		noIndex := `{"data":[{"embedding":[1,2]},{"embedding":[3,4]}]}`
		for _, tc := range []struct {
			cfg    string
			status int
		}{
			{retrievalGrant(`"dialect":"ordered"`), 200},
			{strings.Replace(retrievalGrant(`"dialect":"ordered"`), `"org_id":1`, `"org_id":2`, 1), 502},
			{"{}", 502},
		} {
			g := retrievalFixture(t, tc.cfg, noIndex)
			out := retrievalCall(t, g, "/v1/embeddings", two, tc.status)
			if tc.status == 200 && out["data"].([]any)[1].(map[string]any)["index"] != 1.0 {
				t.Fatal(out)
			}
		}
	})
	t.Run("unchanged_wire_for_already_ordered_response", func(t *testing.T) {
		formatted := " {\n " + single[1:] + "\n"
		g := retrievalFixture(t, "{}", formatted)
		resp := g.post(t, t.Context(), "/v1/embeddings", "application/json", []byte(one))
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 || string(raw) != formatted {
			t.Fatalf("original valid response changed: %s err=%v", raw, err)
		}
	})
	t.Run("native_unchanged", func(t *testing.T) {
		g := retrievalFixture(t, "{}", `{"data":{"embedding":[1,2]},"usage":{"total_tokens":125000}}`)
		out := retrievalCall(t, g, "/api/v3/embeddings/multimodal", `{"model":"alias","input":[{"type":"text","text":"hello"},{"type":"text","text":"world"}]}`, 200)
		if _, ok := out["data"].(map[string]any); !ok {
			t.Fatal(out)
		}
		g.checkCost(t, "0.125")
	})
	t.Run("explicit_output_embeddings_dialect", func(t *testing.T) {
		payload := `{"output":{"embeddings":[{"text_index":1,"embedding":[3,4]},{"text_index":0,"embedding":[1,2]}]},"usage":{"total_tokens":125000}}`
		grant := retrievalGrant(`"dialect":"output_embeddings"`)
		g := retrievalFixture(t, grant, payload)
		out := retrievalCall(t, g, "/v1/embeddings", two, 200)
		if out["data"].([]any)[0].(map[string]any)["embedding"].([]any)[0] != 1.0 || out["output"] != nil {
			t.Fatal(out)
		}
		g.checkCost(t, "0.125")
		retrievalCall(t, retrievalFixture(t, "{}", payload), "/v1/embeddings", two, 502)
		bad := strings.Replace(payload, `"embeddings"`, `"error":"private-error","embeddings"`, 1)
		retrievalCall(t, retrievalFixture(t, grant, bad), "/v1/embeddings", two, 502)
	})
	t.Run("batches", testM14Batches)
	t.Run("chunk_context_cancellation", testM14ChunkCancel)
	t.Run("rerank", testM14Rerank)
}

func testM14Batches(t *testing.T) {
	grant := retrievalGrant(`"allow_split":true,"batch_size":16,"model_version":"retrieval-v1"`)
	for _, tc := range []struct {
		name          string
		n, dispatches int
		cfg, bad      string
	}{
		{"one", 1, 1, "{}", ""},
		{"sixteen", 16, 1, "{}", ""},
		{"one_twenty_eight_default", 128, 1, "{}", ""},
		{"one_twenty_eight_split", 128, 8, grant, ""},
		{"no_version_no_split", 128, 1, strings.Replace(grant, `"model_version":"retrieval-v1"`, `"model_version":""`, 1), ""},
		{"wrong_subconfig_no_split", 128, 1, strings.Replace(grant, `"config_id":0`, `"config_id":3`, 1), ""},
		{"remainder", 17, 2, grant, ""},
		{"chunk_dimension", 128, 2, grant, "dimension"},
		{"chunk_version", 128, 2, grant, "version"},
		{"chunk_model", 128, 2, grant, "model"},
		{"chunk_partial", 128, 2, grant, "partial"},
		{"chunk_upstream", 128, 2, grant, "upstream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := make([]string, tc.n)
			for i := range input {
				input[i] = fmt.Sprint(i)
			}
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "retrieval-v1", tc.cfg, func(w http.ResponseWriter, r *http.Request) {
				call := int(calls.Add(1))
				w.Header().Set("Content-Type", "application/json")
				var req struct {
					Model      string   `json:"model"`
					Input      []string `json:"input"`
					Dimensions int      `json:"dimensions"`
					Encoding   string   `json:"encoding_format"`
				}
				err := json.NewDecoder(r.Body).Decode(&req)
				size := tc.n
				if tc.dispatches > 1 {
					size = min(16, tc.n-(call-1)*16)
				}
				if err != nil || req.Model != "retrieval-v1" || req.Dimensions != 2 || req.Encoding != "float" || len(req.Input) != size || r.Header.Get("Authorization") != "Bearer fixture-provider" {
					t.Errorf("bad chunk request %d model=%s inputs=%d dims=%d", call, req.Model, len(req.Input), req.Dimensions)
				}
				rows := make([]map[string]any, len(req.Input))
				for i, v := range req.Input {
					global := (call-1)*16 + i
					if v != fmt.Sprint(global) {
						t.Errorf("input %s want %d", v, global)
					}
					rows[len(rows)-1-i] = map[string]any{"index": i, "embedding": []int{global, global + 1}}
				}
				model := "retrieval-v1"
				if call == 2 {
					switch tc.bad {
					case "dimension":
						rows[0]["embedding"] = []int{1}
					case "version":
						_ = json.NewEncoder(w).Encode(map[string]any{"model": model, "model_version": "unexpected-release", "data": rows, "usage": map[string]int{"total_tokens": 125000, "prompt_tokens": 125000}})
						return
					case "model":
						model = "different-release"
					case "partial":
						rows = rows[1:]
					case "upstream":
						w.WriteHeader(503)
						_, _ = io.WriteString(w, `{"error":"private-detail"}`)
						return
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"model": model, "data": rows, "usage": map[string]int{"total_tokens": 125000, "prompt_tokens": 125000}})
			})
			deadlines := make(chan time.Time, 128)
			transport := g.Relay.Client.Transport
			if transport == nil {
				transport = http.DefaultTransport
			}
			g.Relay.Client.Transport = isolationRoundTripper(func(req *http.Request) (*http.Response, error) {
				deadline, ok := req.Context().Deadline()
				if !ok {
					t.Error("dispatch lacks total deadline")
				}
				deadlines <- deadline
				return transport.RoundTrip(req)
			})
			raw, _ := json.Marshal(map[string]any{"model": "alias", "input": input, "dimensions": 2, "encoding_format": "float"})
			status := 200
			if tc.bad != "" {
				status = 502
			}
			start := time.Now()
			out := retrievalCall(t, g, "/v1/embeddings", string(raw), status)
			if int(calls.Load()) != tc.dispatches {
				t.Fatalf("calls=%d want=%d", calls.Load(), tc.dispatches)
			}
			if len(deadlines) != tc.dispatches {
				t.Fatalf("observed %d of %d deadlines", len(deadlines), tc.dispatches)
			}
			first := <-deadlines
			for len(deadlines) > 0 {
				if next := <-deadlines; !next.Equal(first) {
					t.Fatalf("chunk extended original deadline %v to %v", first, next)
				}
			}
			if status != 200 {
				if out["data"] != nil {
					t.Fatal("partial success leaked")
				}
				return
			}
			rows := out["data"].([]any)
			if len(rows) != tc.n || out["usage"].(map[string]any)["prompt_tokens"] != float64(125000*tc.dispatches) {
				t.Fatal("incomplete batch or usage")
			}
			for i, raw := range rows {
				row := raw.(map[string]any)
				vec := row["embedding"].([]any)
				if row["index"] != float64(i) || len(vec) != 2 || vec[0] != float64(i) || vec[1] != float64(i+1) {
					t.Fatalf("row %d: %v", i, row)
				}
			}
			g.checkCost(t, fmt.Sprint(float64(tc.dispatches)*0.125))
			t.Logf("inputs=%d dimensions=2 calls=%d roundtrip=%v", tc.n, tc.dispatches, time.Since(start))
		})
	}
}

func testM14Rerank(t *testing.T) {
	const base = `{"model":"alias","query":"q","documents":["same","same"]`
	const rows = `{"results":[{"index":1,"relevance_score":0.8,"document":{"text":"same"}},{"index":0,"relevance_score":0.5,"document":{"text":"same"}}],"usage":{"total_tokens":125000},"meta":{"billed_units":{"search_units":7}}}`
	for _, tc := range []struct {
		name, params, ans string
		status            int
	}{
		{"keep_rank_and_duplicates", `,"return_documents":true`, rows, 200},
		{"suppress_documents", `,"return_documents":false`, rows, 200},
		{"wrong_document", `,"return_documents":true`, strings.Replace(rows, "same", "private-different", 1), 502},
		{"missing_document", `,"return_documents":true`, strings.Replace(rows, `,"document":{"text":"same"}`, "", 1), 502},
		{"duplicate_index", "", strings.Replace(rows, `"index":1`, `"index":0`, 1), 502},
		{"invalid_index", "", strings.Replace(rows, `"index":1`, `"index":2`, 1), 502},
		{"filtered_out_document", `,"score_threshold":0.6`, rows, 502},
		{"score_overflow", "", strings.Replace(rows, "0.8", "1e999", 1), 502},
		{"missing_score", "", strings.Replace(rows, `"relevance_score":0.8,`, "", 1), 502},
		{"too_many", `,"top_n":1`, rows, 502},
		{"empty", "", `{"results":[]}`, 502},
		{"filtered_empty", `,"score_threshold":0.99`, `{"results":[],"usage":{"total_tokens":125000}}`, 200},
		{"false_success", "", `{"error":{"message":"private-detail"}}`, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := retrievalFixture(t, "{}", tc.ans)
			out := retrievalCall(t, g, "/v1/rerank", base+tc.params+"}", tc.status)
			if tc.status != 200 {
				return
			}
			results := out["results"].([]any)
			if tc.name == "filtered_empty" {
				if len(results) != 0 {
					t.Fatal(results)
				}
			} else {
				if len(results) != 2 || results[0].(map[string]any)["index"] != 1.0 || results[1].(map[string]any)["index"] != 0.0 {
					t.Fatal(results)
				}
				for _, result := range results {
					_, present := result.(map[string]any)["document"]
					if present != (tc.name == "keep_rank_and_duplicates") {
						t.Fatal(results)
					}
				}
			}
			g.checkCost(t, "0.125")
		})
	}
	t.Run("meta_tokens_keep_search_units_separate", func(t *testing.T) {
		for _, stats := range []string{`"tokens":{"input_tokens":125000},"billed_units":{"search_units":7}`, `"billed_units":{"input_tokens":125000,"search_units":7}`} {
			g := retrievalFixture(t, "{}", `{"results":[{"index":0,"relevance_score":0.75}],"meta":{`+stats+"}}")
			retrievalCall(t, g, "/v1/rerank", base+"}", 200)
			g.checkCost(t, "0.125")
		}
	})
	t.Run("native_nested_suppression", func(t *testing.T) {
		payload := `{"output":{"results":[{"index":0,"relevance_score":0.75,"document":{"text":"private-text"}}]},"usage":{"total_tokens":125000}}`
		g := retrievalFixture(t, "{}", payload)
		out := retrievalCall(t, g, "/api/v1/services/rerank/text-rerank/text-rerank", `{"model":"alias","input":{"query":"q","documents":["same"]},"parameters":{"return_documents":false}}`, 200)
		if strings.Contains(fmt.Sprint(out), "private-text") || out["results"] != nil {
			t.Fatal(out)
		}
		g.checkCost(t, "0.125")
	})
	t.Run("independent_search_unit_diagnostics", func(t *testing.T) {
		got := invocation.ExtractUsageJSON(`{"usage":{"total_tokens":5,"search_units":7,"document":"private-doc"}}`, false)
		if !strings.Contains(got, `"search_units":7`) || !strings.Contains(got, `"total_tokens":5`) || strings.Contains(got, "private-") {
			t.Fatal(got)
		}
	})
}
func testM14ChunkCancel(t *testing.T) {
	grant := retrievalGrant(`"allow_split":true,"batch_size":1,"model_version":"retrieval-v1"`)
	var calls atomic.Int32
	ready, drained := make(chan struct{}), make(chan struct{})
	g := newMediaGateway(t, "openai", "retrieval-v1", grant, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"model":"retrieval-v1","data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":125000}}`)
		case 2:
			close(ready)
			select {
			case <-r.Context().Done():
				close(drained)
			case <-time.After(2 * time.Second):
				t.Error("second dispatch outlived client")
			}
		default:
			t.Error("dispatched more chunks after cancellation")
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.URL+"/v1/embeddings", strings.NewReader(`{"model":"alias","input":["a","b","c"],"dimensions":2}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+mediaTestKey)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan error, 1)
	go func() {
		resp, err := g.Server.Client().Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-ready:
		cancel()
	case <-time.After(2 * time.Second):
		t.Fatal("second dispatch never started")
	}
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("cancellation did not close upstream")
	}
	if err := <-done; err == nil {
		t.Fatal("partial success sent to client")
	}
	g.Server.Close()
	if calls.Load() != 2 {
		t.Fatalf("dispatches=%d", calls.Load())
	}
	g.checkCost(t, "0")
}

func TestM14PerChunkDispatchAdmission(t *testing.T) {
	grant := retrievalGrant(`"allow_split":true,"batch_size":1,"model_version":"retrieval-v1"`)
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprint("strict=", strict), func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "retrieval-v1", grant, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"model":"retrieval-v1","data":[{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":90}}`)
			})
			limits := admission.RatePolicy{ProviderRPM: map[string]int{"openai": 1}}
			if strict {
				limits = admission.RatePolicy{StrictTPM: true}
				if q := g.DB.Exec("UPDATE api_keys SET tpm_limit=150"); q.Error != nil || q.RowsAffected == 0 {
					t.Fatalf("seed tpm %v n=%d", q.Error, q.RowsAffected)
				}
			}
			g.ConfigureRates(limits, nil)
			retrievalCall(t, g, "/v1/embeddings", `{"model":"alias","input":["a","b","c"],"dimensions":2}`, 429)
			if calls.Load() != 1 {
				t.Errorf("expected one dispatch, got %d", calls.Load())
			}
		})
	}
}

func TestM14ReportedZeroAndEnvelope(t *testing.T) {
	const emb = `{"model":"alias","input":"hello","dimensions":2}`
	const rank = `{"model":"alias","query":"q","documents":["same","same"]}`
	const items = `"data":[{"index":0,"embedding":[1,2]}]`
	const rows = `"results":[{"index":1,"relevance_score":0.9}]`
	const nativeRank = "/api/v1/services/rerank/text-rerank/text-rerank"
	for _, tc := range []struct {
		name, path, in, response, cfg string
		status                        int
	}{
		{"prompt_zero", "/v1/embeddings", emb, `{` + items + `,"usage":{"prompt_tokens":0}}`, "{}", 200},
		{"input_zero", "/v1/embeddings", emb, `{` + items + `,"usage":{"input_tokens":0}}`, "{}", 200},
		{"zero_rank_with_units", "/v1/rerank", rank, `{` + rows + `,"usage":{"total_tokens":0},"meta":{"billed_units":{"search_units":7}}}`, "{}", 200},
		{"zero_native_tokens", nativeRank, rank, `{"output":{` + rows + `},"meta":{"tokens":{"input_tokens":0},"billed_units":{"search_units":7}}}`, "{}", 200},
		{"invalid_total", "/v1/embeddings", emb, `{` + items + `,"usage":{"total_tokens":0,"prompt_tokens":2}}`, "{}", 502},
		{"invalid_units", "/v1/rerank", rank, `{` + rows + `,"usage":{"search_units":0},"meta":{"billed_units":{"search_units":7}}}`, "{}", 502},
		{"canceled_envelope", "/v1/embeddings", emb, `{"status":"canceled",` + items + "}", "{}", 502},
		{"failed_row", "/v1/embeddings", emb, `{"data":[{"status":"failed","index":0,"embedding":[1,2]}]}`, "{}", 502},
		{"failed_rank_row", "/v1/rerank", rank, `{"results":[{"status":"cancelled","index":1,"relevance_score":1}]}`, "{}", 502},
		{"invalid_before_mapping", "/v1/embeddings", emb, `{"output":{"status":"failed","embeddings":[{"text_index":0,"embedding":[1,2]}]}}`, retrievalGrant(`"dialect":"output_embeddings"`), 502},
		{"failed_nested_rank", nativeRank, rank, `{"output":{"status":"FAILED",` + rows + "}}", "{}", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := retrievalFixture(t, tc.cfg, tc.response)
			retrievalCall(t, g, tc.path, tc.in, tc.status)
			g.checkCost(t, "0")
		})
	}
	t.Run("mixed_zero_and_positive_chunks", func(t *testing.T) {
		var calls atomic.Int32
		grant := retrievalGrant(`"allow_split":true,"batch_size":1,"model_version":"retrieval-v1"`)
		g := newMediaGateway(t, "openai", "retrieval-v1", grant, func(w http.ResponseWriter, r *http.Request) {
			n := 0
			if calls.Add(1) == 2 {
				n = 125000
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"model":"retrieval-v1",`+items+`,"usage":{"prompt_tokens":%d,"total_tokens":%d}}`, n, n)
		})
		out := retrievalCall(t, g, "/v1/embeddings", `{"model":"alias","input":["a","b"],"dimensions":2}`, 200)
		if out["usage"].(map[string]any)["prompt_tokens"] != 125000.0 || calls.Load() != 2 {
			t.Fatal(out)
		}
		g.checkCost(t, "0.125")
	})
	for _, tc := range []struct {
		name, usage string
		want        int
	}{
		{"reported_zero", `,"usage":{"total_tokens":0}`, 200},
		{"missing", "", 429}, {"null", `,"usage":{"total_tokens":null}`, 429},
	} {
		t.Run("strict_tpm_"+tc.name, func(t *testing.T) {
			g := retrievalFixture(t, "{}", "{"+items+tc.usage+"}")
			g.windows.Now = func() time.Time { return time.Unix(1800000000, 0) }
			g.ConfigureRates(admission.RatePolicy{StrictTPM: true}, nil)
			if err := g.DB.Exec("UPDATE api_keys SET tpm_limit=110").Error; err != nil {
				t.Fatal(err)
			}
			for _, want := range []int{200, tc.want} {
				resp := g.post(t, t.Context(), "/v1/embeddings", "application/json", []byte(emb))
				_, _ = io.Copy(io.Discard, resp.Body)
				if resp.StatusCode != want {
					t.Fatalf("status=%d want=%d", resp.StatusCode, want)
				}
			}
		})
	}
}

func TestM14NestedDeclarationsAndLimits(t *testing.T) {
	const path = "/v1/embeddings"
	for _, decl := range []string{`"dimensions":3`, `"encoding_format":"base64"`, `"dimensions":null`} {
		t.Run(decl, func(t *testing.T) {
			g := retrievalFixture(t, retrievalGrant(`"dialect":"output_embeddings"`), `{"output":{`+decl+`,"embeddings":[{"text_index":0,"embedding":[1,2]}]},"usage":{"prompt_tokens":125000}}`)
			retrievalCall(t, g, path, `{"model":"alias","input":"a","dimensions":2}`, 502)
		})
	}
	for _, tc := range []struct{ path, body string }{
		{path, `{"model":"alias","input":"a"}`},
		{"/v1/rerank", `{"model":"alias","query":"a","documents":["a"]}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "retrieval-v1", "{}", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"results":[{"index":0,"relevance_score":1}],"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":0}}`)
			})
			body := tc.body + strings.Repeat(" ", maxRequestBodySize-len(tc.body))
			retrievalCall(t, g, tc.path, body, 200)
			retrievalCall(t, g, tc.path, body+" ", 413)
			if calls.Load() != 1 {
				t.Errorf("dispatches=%d", calls.Load())
			}
			g.checkCost(t, "0")
		})
	}
}
func TestM14SearchUnitsAcrossChunks(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		want                int
	}{
		{"usage", `,"usage":{"prompt_tokens":0,"search_units":2}`, `,"usage":{"prompt_tokens":0,"search_units":1}`, 3},
		{"meta", `,"usage":{"prompt_tokens":0},"meta":{"billed_units":{"search_units":0},"other":true}`, `,"usage":{"prompt_tokens":0},"meta":{"billed_units":{"search_units":1}}`, 1},
		{"reported_zero", `,"usage":{"prompt_tokens":0,"search_units":0}`, `,"usage":{"prompt_tokens":0,"search_units":0}`, 0},
		{"missing_last", `,"usage":{"prompt_tokens":0},"meta":{"billed_units":{"search_units":2}}`, `,"usage":{"prompt_tokens":0}`, -1},
		{"missing_first", `,"usage":{"prompt_tokens":0}`, `,"usage":{"prompt_tokens":0,"search_units":4}`, -1},
		{"estimated", `,"usage":{"search_units":2}`, `,"usage":{"search_units":3}`, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "retrieval-v1", retrievalGrant(`"allow_split":true,"batch_size":1,"model_version":"v1"`), func(w http.ResponseWriter, r *http.Request) {
				part := tc.first
				if calls.Add(1) > 1 {
					part = tc.second
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"model":"retrieval-v1","model_version":"v1","data":[{"index":0,"embedding":[1,2]}]`+part+"}")
			})
			data := retrievalCall(t, g, "/v1/embeddings", `{"model":"alias","input":["a","b"],"dimensions":2}`, 200)
			raw, _ := json.Marshal(data)
			usage, _ := data["usage"].(map[string]any)
			if tc.want < 0 {
				if strings.Contains(string(raw), "search_units") {
					t.Errorf("incomplete total advertised: %s", raw)
				}
			} else if usage["search_units"] != float64(tc.want) {
				t.Errorf("units=%s", raw)
			}
			if tc.name == "meta" && (!strings.Contains(string(raw), `"other":true`) || strings.Contains(string(raw), `"search_units":0`)) {
				t.Errorf("incorrect metadata: %s", raw)
			}
			if tc.name == "estimated" && usage["prompt_tokens"] != nil {
				t.Error("estimated tokens marked as reported")
			}
			if tc.name != "estimated" {
				g.checkCost(t, "0")
			}
		})
	}
}

func TestM14SeparateNativeMeters(t *testing.T) {
	for _, tc := range []struct {
		name, second, want string
	}{
		{"distinct", `"input_tokens":3,`, `"input_tokens":9`},
		{"zero", `"input_tokens":0,`, `"input_tokens":6`},
		{"missing", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			g := newMediaGateway(t, "openai", "retrieval-v1", retrievalGrant(`"allow_split":true,"batch_size":1,"model_version":"v1"`), func(w http.ResponseWriter, r *http.Request) {
				i := calls.Add(1)
				input := `"input_tokens":6,`
				if i == 2 {
					input = tc.second
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"model":"retrieval-v1","model_version":"v1","data":[{"index":0,"embedding":[1,2]}],"usage":{"input_tokens":%d,"total_tokens":%d},"meta":{"tokens":{"input_tokens":%d,"total_tokens":%d},"billed_units":{%s"search_units":%d,"version":"v1"}}}`, 20+i, 25+i, 7+i, 10+i, input, i)
			})
			data := retrievalCall(t, g, "/v1/embeddings", `{"model":"alias","input":["a","b"],"dimensions":2}`, 200)
			meta := data["meta"].(map[string]any)
			units, _ := json.Marshal(meta["billed_units"])
			tokens, _ := json.Marshal(meta["tokens"])
			usage := data["usage"].(map[string]any)
			if (tc.want == "" && strings.Contains(string(units), "input_tokens")) || !strings.Contains(string(units), tc.want) ||
				!strings.Contains(string(units), `"search_units":3`) || !strings.Contains(string(units), `"version":"v1"`) ||
				string(tokens) != `{"input_tokens":17,"total_tokens":23}` || usage["prompt_tokens"] != 43.0 || usage["total_tokens"] != 53.0 || usage["search_units"] != 3.0 {
				t.Errorf("usage=%v native=%s billed=%s", usage, tokens, units)
			}
		})
	}
}
