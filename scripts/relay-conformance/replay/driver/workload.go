// A workload is materialized once, hashed and reused for every arm. No
// gateway-specific choice (including its choice of pool) belongs here.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/laiai/laiai-next/core/internal/relay/testdata/routing"
)

var scenes = []string{"json", "sse", "tools", "long", "embeddings"}

type Job struct {
	Corpus      string `json:"corpus"`
	Scene       string `json:"scene"`
	Ref         string `json:"ref"`
	AtNS        int64  `json:"at_ns"`
	Digest      string `json:"input_sha256"`
	Constrained bool   `json:"d_limited"`
	Slow        bool   `json:"a_slow"`
	Refuse      bool   `json:"a_reject"`
	Expect      string `json:"expect"`
}

func schedule(scene, phase string, seed, count int, duration time.Duration) []Job {
	return scheduleCorpus(scene, phase, "mixed", seed, count, duration)
}

func scheduleCorpus(scene, phase, corpus string, seed, count int, duration time.Duration) []Job {
	jobs := make([]Job, count)
	var middle []int
	for i := range jobs {
		j := &jobs[i]
		j.Corpus = corpus
		j.Scene = scene
		j.Constrained = phase == "congested"
		j.Ref = routing.Reference(seed, i, phase+"/"+scene)
		j.AtNS = int64(duration)/int64(count)*int64(i) + int64(duration)%int64(count)*int64(i)/int64(count)
		j.Digest = fmt.Sprintf("%x", sha256.Sum256(j.request()))
		j.Expect = map[string]string{"json": "text_4096", "sse": "text_100x64_done", "tools": "two_tools_30_parts_done", "long": "text_64x64_done", "embeddings": "ordered_32x256"}[scene]
		if phase == "congested" && 3*i >= count && 3*i < 2*count {
			j.Slow = true
			middle = append(middle, i)
		}
	}
	// A fixed-size sample without replacement. The script follows the
	// external ordinal even when the request never reaches A or is retried.
	rng := rand.New(rand.NewPCG(uint64(seed), uint64(count)))
	rng.Shuffle(len(middle), func(a, b int) { middle[a], middle[b] = middle[b], middle[a] })
	for _, i := range middle[:(len(middle)+10)/20] {
		jobs[i].Refuse = true
	}
	return jobs
}

func (j Job) stream() bool { return j.Scene == "sse" || j.Scene == "tools" || j.Scene == "long" }
func (j Job) path() string {
	if j.Scene == "embeddings" {
		return "/v1/embeddings"
	}
	return "/v1/chat/completions"
}
func (j Job) model() string {
	if j.Scene == "embeddings" {
		return "text-embedding-3-small"
	}
	return "gpt-4o-mini"
}

// Keep a repetitive input as a stress control. The comparison corpus
// instead has bounded words and separators so a single huge tokenization
// run does not dominate the cost of an otherwise normal document.
var mixedDocument = func() string {
	var b strings.Builder
	b.Grow((128 << 10) + 256)
	verbs := []string{"sort the records by date", "report the median duration", "summarize the lagging requests", "list the unresolved orders"}
	for i := 1; b.Len() < 128<<10; i++ {
		fmt.Fprintf(&b, " 记录 %05d。区域 %d 的样本用时 %d ms，计数 %d。Group %d, row %d. Please %s. ", i, i%7, 12+i*11%979, 3+i%421, i%13, 3*i+2, verbs[i%len(verbs)])
	}
	return b.String()
}()

func (j Job) prompt() string {
	n := 1024
	if j.Scene == "long" {
		n = 128 << 10
	}
	if j.Corpus == "repeat" {
		return j.Ref + strings.Repeat("x", n-len(j.Ref))
	}
	end := n - len(j.Ref)
	for end > 0 && !utf8.RuneStart(mixedDocument[end]) {
		end--
	}
	return j.Ref + mixedDocument[:end] + strings.Repeat(" ", n-len(j.Ref)-end)
}
func (j Job) inputs() []string {
	items := make([]string, 32)
	for i := range items {
		items[i] = fmt.Sprintf("%s-%03d", j.Ref, i)
	}
	return items
}
func (j Job) toolName(i int) string { return []string{"read_east", "read_west"}[i] }
func (j Job) toolID(i int) string   { return fmt.Sprintf("call_%s_%d", j.Ref, i) }
func (j Job) args(i int) string {
	return fmt.Sprintf(`{"key":"%s","lane":%d,"padding":"%s"}`, j.Ref, i, strings.Repeat("p", 180))
}

type object = map[string]any

func encode(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}
func toolParameters() object {
	return object{
		"type":       "object",
		"properties": object{"key": object{"type": "string"}, "lane": object{"type": "integer"}, "padding": object{"type": "string"}},
		"required":   []string{"key", "lane", "padding"},
	}
}

func (j Job) request() []byte {
	if j.Scene == "embeddings" {
		return encode(object{"model": j.model(), "dimensions": 256, "encoding_format": "float", "input": j.inputs()})
	}
	body := object{"model": j.model(), "messages": []object{{"role": "user", "content": j.prompt()}}, "max_tokens": 4096, "stream": j.stream()}
	if j.stream() {
		body["stream_options"] = object{"include_usage": true}
	}
	if j.Scene == "tools" {
		var tools []object
		for i := range 2 {
			tools = append(tools, object{"type": "function", "function": object{"name": j.toolName(i), "parameters": toolParameters()}})
		}
		body["tools"] = tools
		body["parallel_tool_calls"] = true
	}
	return encode(body)
}

// Check semantic inputs even if a gateway reorders or supplements JSON.
func (j Job) accepts(data []byte) bool {
	var q struct {
		Model    string
		Stream   bool
		Messages []struct{ Role, Content string }
		Tools    []struct {
			Type     string
			Function struct {
				Name       string
				Parameters object
			}
		}
		Parallel      bool `json:"parallel_tool_calls"`
		Input         []string
		Dimensions    int
		Encoding      string `json:"encoding_format"`
		MaxTokens     int    `json:"max_tokens"`
		StreamOptions struct {
			Usage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if json.Unmarshal(data, &q) != nil || q.Model != j.model() || q.Stream != j.stream() {
		return false
	}
	if j.Scene == "embeddings" {
		if q.Dimensions != 256 || q.Encoding != "float" || len(q.Input) != 32 {
			return false
		}
		for i, want := range j.inputs() {
			if q.Input[i] != want {
				return false
			}
		}
		return true
	}
	if q.MaxTokens != 4096 || q.StreamOptions.Usage != j.stream() || len(q.Messages) != 1 || q.Messages[0].Role != "user" || q.Messages[0].Content != j.prompt() {
		return false
	}
	if j.Scene != "tools" {
		return len(q.Tools) == 0
	}
	if !q.Parallel || len(q.Tools) != 2 {
		return false
	}
	for i, tool := range q.Tools {
		if tool.Type != "function" || tool.Function.Name != j.toolName(i) || !bytes.Equal(encode(tool.Function.Parameters), encode(toolParameters())) {
			return false
		}
	}
	return true
}

func (j Job) text() string {
	n := 100 * 64
	switch j.Scene {
	case "long", "json":
		n = 4096
	}
	// 28 ASCII bytes + 3 UTF-8 bytes + 33 ASCII bytes.
	return strings.Repeat(j.Ref+"好"+strings.Repeat("y", 33), n/64)
}
func (j Job) vector(i int) []float64 {
	buf := make([]float64, 256)
	sum := sha256.Sum256([]byte(j.Ref))
	for k := range buf {
		buf[k] = float64((int(binary.LittleEndian.Uint16(sum[(k%16)*2:]))+257*i+k)%65536-32768) / 32768
	}
	return buf
}

func (j Job) respond(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	if j.Scene == "embeddings" {
		data := make([]object, 32)
		for i := range data {
			data[i] = object{"object": "embedding", "index": i, "embedding": j.vector(i)}
		}
		_, _ = w.Write(encode(object{"object": "list", "model": j.model(), "data": data, "usage": object{"prompt_tokens": 256, "total_tokens": 256}}))
		return
	}
	usage := object{"prompt_tokens": 256, "completion_tokens": 1024, "total_tokens": 1280}
	if j.Scene == "long" {
		usage = object{"prompt_tokens": 32768, "completion_tokens": 1024, "total_tokens": 33792}
	}
	chunk := object{"id": "chatcmpl-" + j.Ref, "model": j.model(), "created": 1730000000, "object": "chat.completion"}
	if !j.stream() {
		chunk["usage"] = usage
		chunk["choices"] = []object{{"index": 0, "message": object{"role": "assistant", "content": j.text()}, "finish_reason": "stop"}}
		_, _ = w.Write(encode(chunk))
		return
	}
	chunk["object"] = "chat.completion.chunk"
	w.Header().Set("Content-Type", "text/event-stream")
	frame := func(delta object, finish any) bool {
		chunk["choices"] = []object{{"index": 0, "delta": delta, "finish_reason": finish}}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", encode(chunk)); err != nil {
			return false
		}
		return http.NewResponseController(w).Flush() == nil
	}
	if !frame(object{"role": "assistant"}, nil) {
		return
	}
	finish := "stop"
	if j.Scene == "tools" {
		finish = "tool_calls"
		for n := range 30 {
			calls := make([]object, 2)
			for i := range calls {
				raw := j.args(i)
				f := object{"arguments": raw[n*len(raw)/30 : (n+1)*len(raw)/30]}
				calls[i] = object{"index": i, "function": f}
				if n == 0 {
					f["name"] = j.toolName(i)
					calls[i]["id"] = j.toolID(i)
					calls[i]["type"] = "function"
				}
			}
			if !frame(object{"tool_calls": calls}, nil) {
				return
			}
		}
	} else {
		text := j.text()
		for n := 0; n < len(text); n += 64 {
			if !frame(object{"content": text[n : n+64]}, nil) {
				return
			}
		}
	}
	if !frame(object{}, finish) {
		return
	}
	chunk["choices"] = []object{}
	chunk["usage"] = usage
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", encode(chunk))
}
