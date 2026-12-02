// smoke：多协议网关冒烟验证器（fixture 纪律的"真实 raw response"环节工具化）。
//
// 验证端点可达性、认证模式（Bearer / x-api-key / x-goog-api-key）、响应契约与 usage 统计。
// 覆盖 Chat、Responses、Anthropic Messages、Gemini Native & Interactions、Embeddings、
// Rerank、Images、Audio TTS、Async Video 及账户/模型列表接口。
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type smokeConfig struct {
	BaseURL        string
	APIKey         string
	Timeout        time.Duration
	Models         string
	CheckAccount   bool
	ResponsesModel string
	AnthropicModel string
	GeminiModel    string
	EmbedModel     string
	RerankModel    string
	ImageModel     string
	TTSModel       string
	VideoModel     string
}

type result struct {
	Model     string
	Mode      string
	OK        bool
	Status    int
	RequestID string
	InTokens  int64
	OutTokens int64
	FRT       time.Duration
	Err       string
}

func main() {
	models := flag.String("models", "", "逗号分隔的 OpenAI Chat 待验证模型列表")
	timeout := flag.Duration("timeout", 90*time.Second, "单次调用超时")
	checkAccount := flag.Bool("check-account", false, "检查 /v1/balance、/v1/user/balance、/v1/models、/v1beta/models")
	responsesModel := flag.String("responses-model", "", "待验证 Responses 协议模型")
	anthropicModel := flag.String("anthropic-model", "", "待验证 Anthropic /v1/messages 模型")
	geminiModel := flag.String("gemini-model", "", "待验证 Gemini /v1/models/:generateContent 与 /v1/interactions 模型")
	embedModel := flag.String("embed-model", "", "待验证 Embeddings 模型")
	rerankModel := flag.String("rerank-model", "", "待验证 Rerank 模型")
	imageModel := flag.String("image-model", "", "待验证图像生成模型")
	ttsModel := flag.String("tts-model", "", "待验证 TTS 语音合成模型")
	videoModel := flag.String("video-model", "", "待验证异步视频生成模型（提交+查询+取消清理）")
	flag.Parse()

	cfg := smokeConfig{
		BaseURL:        strings.TrimRight(os.Getenv("LAIAI_URL"), "/"),
		APIKey:         os.Getenv("LAIAI_SMOKE_KEY"),
		Timeout:        *timeout,
		Models:         *models,
		CheckAccount:   *checkAccount,
		ResponsesModel: strings.TrimSpace(*responsesModel),
		AnthropicModel: strings.TrimSpace(*anthropicModel),
		GeminiModel:    strings.TrimSpace(*geminiModel),
		EmbedModel:     strings.TrimSpace(*embedModel),
		RerankModel:    strings.TrimSpace(*rerankModel),
		ImageModel:     strings.TrimSpace(*imageModel),
		TTSModel:       strings.TrimSpace(*ttsModel),
		VideoModel:     strings.TrimSpace(*videoModel),
	}
	hasWork := strings.TrimSpace(cfg.Models) != "" || cfg.CheckAccount ||
		cfg.ResponsesModel != "" || cfg.AnthropicModel != "" || cfg.GeminiModel != "" ||
		cfg.EmbedModel != "" || cfg.RerankModel != "" || cfg.ImageModel != "" ||
		cfg.TTSModel != "" || cfg.VideoModel != ""
	if cfg.BaseURL == "" || cfg.APIKey == "" || !hasWork {
		fmt.Fprintln(os.Stderr, "usage: LAIAI_URL=... LAIAI_SMOKE_KEY=... smoke -models m1,m2,... [-check-account] [-responses-model ...] ...")
		os.Exit(1)
	}

	results, failed := runSmoke(cfg)

	fmt.Printf("\n%-28s %-14s %-5s %-6s %-8s %-8s %-9s %s\n",
		"MODEL / TARGET", "MODE", "OK", "HTTP", "IN_TOK", "OUT_TOK", "FRT", "REQUEST_ID / ERROR")
	fmt.Println(strings.Repeat("-", 116))
	for _, r := range results {
		okStr := "PASS"
		detail := r.RequestID
		if !r.OK {
			okStr = "FAIL"
			detail = r.Err
		}
		fmt.Printf("%-28s %-14s %-5s %-6d %-8d %-8d %-9s %s\n",
			r.Model, r.Mode, okStr, r.Status, r.InTokens, r.OutTokens,
			r.FRT.Round(time.Millisecond), detail)
	}
	fmt.Printf("\n%d checks, %d failed\n", len(results), failed)
	if failed > 0 {
		os.Exit(2)
	}
}

func runSmoke(cfg smokeConfig) ([]result, int) {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	client := &http.Client{Timeout: timeout}

	var results []result
	add := func(r result) {
		results = append(results, r)
	}

	if cfg.CheckAccount {
		for _, r := range smokeAccount(client, baseURL, cfg.APIKey) {
			add(r)
		}
	}
	for _, model := range strings.Split(cfg.Models, ",") {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		for _, stream := range []bool{false, true} {
			add(smokeOne(client, baseURL, cfg.APIKey, model, stream))
		}
	}
	if cfg.ResponsesModel != "" {
		add(smokeResponses(client, baseURL, cfg.APIKey, cfg.ResponsesModel, false))
		add(smokeResponses(client, baseURL, cfg.APIKey, cfg.ResponsesModel, true))
	}
	if cfg.AnthropicModel != "" {
		add(smokeAnthropic(client, baseURL, cfg.APIKey, cfg.AnthropicModel, false))
		add(smokeAnthropic(client, baseURL, cfg.APIKey, cfg.AnthropicModel, true))
	}
	if cfg.GeminiModel != "" {
		for _, r := range smokeGemini(client, baseURL, cfg.APIKey, cfg.GeminiModel) {
			add(r)
		}
	}
	if cfg.EmbedModel != "" {
		add(smokeEmbeddings(client, baseURL, cfg.APIKey, cfg.EmbedModel))
	}
	if cfg.RerankModel != "" {
		add(smokeRerank(client, baseURL, cfg.APIKey, cfg.RerankModel))
	}
	if cfg.ImageModel != "" {
		add(smokeImage(client, baseURL, cfg.APIKey, cfg.ImageModel))
	}
	if cfg.TTSModel != "" {
		add(smokeTTS(client, baseURL, cfg.APIKey, cfg.TTSModel))
	}
	if cfg.VideoModel != "" {
		add(smokeVideo(client, baseURL, cfg.APIKey, cfg.VideoModel))
	}

	failed := 0
	for _, r := range results {
		if !r.OK {
			failed++
		}
	}
	return results, failed
}

func doSmokeJSON(client *http.Client, method, endpoint string, headers map[string]string, payload any) (*http.Response, []byte, time.Duration, error) {
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, 0, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, endpoint, bodyReader)
	if err != nil {
		return nil, nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, time.Since(start), err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp, raw, time.Since(start), readErr
}

func smokeAccount(client *http.Client, baseURL, apiKey string) []result {
	checks := []struct {
		name    string
		path    string
		headers map[string]string
		field   string
	}{
		{"/v1/balance", "/v1/balance", map[string]string{"Authorization": "Bearer " + apiKey}, "success"},
		{"/v1/user/balance", "/v1/user/balance", map[string]string{"Authorization": "Bearer " + apiKey}, "success"},
		{"/v1/models", "/v1/models", map[string]string{"Authorization": "Bearer " + apiKey}, "data"},
		{"/v1beta/models", "/v1beta/models", map[string]string{"x-goog-api-key": apiKey}, "models"},
	}
	out := make([]result, 0, len(checks))
	for _, ch := range checks {
		r := result{Model: ch.name, Mode: "get"}
		resp, raw, frt, err := doSmokeJSON(client, http.MethodGet, baseURL+ch.path, ch.headers, nil)
		r.FRT = frt
		if err != nil {
			r.Err = "unreachable: " + err.Error()
			out = append(out, r)
			continue
		}
		r.Status = resp.StatusCode
		r.RequestID = resp.Header.Get("X-Request-Id")
		if resp.StatusCode != http.StatusOK {
			r.Err = strings.TrimSpace(string(raw))
			out = append(out, r)
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			r.Err = "invalid json: " + err.Error()
			out = append(out, r)
			continue
		}
		if _, ok := m[ch.field]; !ok {
			r.Err = "missing field " + ch.field
			out = append(out, r)
			continue
		}
		r.OK = true
		out = append(out, r)
	}
	return out
}

func smokeOne(client *http.Client, baseURL, apiKey, model string, stream bool) result {
	mode := "json"
	if stream {
		mode = "stream"
	}
	r := result{Model: model, Mode: mode}

	body, _ := json.Marshal(map[string]any{
		"model": model, "stream": stream, "max_tokens": 32,
		"messages": []map[string]string{{"role": "user", "content": "Reply with the single word: pong"}},
	})
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		r.Err = err.Error()
		return r
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	defer resp.Body.Close()
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusOK {
		raw := make([]byte, 512)
		n, _ := resp.Body.Read(raw)
		r.Err = strings.TrimSpace(string(raw[:n]))
		return r
	}

	if stream {
		sawContent, sawDone := false, false
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if r.FRT == 0 && line != "" {
				r.FRT = time.Since(start)
			}
			data, ok := strings.CutPrefix(line, "data:")
			if !ok {
				continue
			}
			data = strings.TrimSpace(data)
			if data == "[DONE]" {
				sawDone = true
				continue
			}
			var chunk struct {
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
				} `json:"choices"`
				Usage *struct {
					PromptTokens     int64 `json:"prompt_tokens"`
					CompletionTokens int64 `json:"completion_tokens"`
				} `json:"usage"`
			}
			if json.Unmarshal([]byte(data), &chunk) != nil {
				continue
			}
			if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
				sawContent = true
			}
			if chunk.Usage != nil {
				r.InTokens, r.OutTokens = chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens
			}
		}
		switch {
		case !sawContent:
			r.Err = "stream produced no content delta"
		case !sawDone:
			r.Err = "stream missing [DONE]"
		case r.OutTokens == 0:
			r.Err = "stream missing usage (billing falls back to estimate — check provider)"
		default:
			r.OK = true
		}
		return r
	}

	r.FRT = time.Since(start)
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		r.Err = "response not parseable: " + err.Error()
		return r
	}
	r.InTokens, r.OutTokens = parsed.Usage.PromptTokens, parsed.Usage.CompletionTokens
	switch {
	case len(parsed.Choices) == 0 || parsed.Choices[0].Message.Content == "":
		r.Err = "empty completion content"
	case r.OutTokens == 0:
		r.Err = "missing usage (billing falls back to estimate — check provider)"
	default:
		r.OK = true
	}
	return r
}

func smokeResponses(client *http.Client, baseURL, apiKey, model string, stream bool) result {
	mode := "resp-json"
	if stream {
		mode = "resp-stream"
	}
	r := result{Model: model, Mode: mode}
	payload := map[string]any{
		"model":             model,
		"stream":            stream,
		"max_output_tokens": 32,
		"input":             []map[string]any{{"role": "user", "content": "Reply with OK"}},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/responses", bytes.NewReader(b))
	if err != nil {
		r.Err = err.Error()
		return r
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	defer resp.Body.Close()
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		r.Err = strings.TrimSpace(string(raw))
		return r
	}
	if stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		r.FRT = time.Since(start)
		if err != nil {
			r.Err = err.Error()
			return r
		}
		if !strings.Contains(string(raw), "event: response.completed") {
			r.Err = "responses stream missing response.completed event"
			return r
		}
		r.OK = true
		return r
	}
	r.FRT = time.Since(start)
	var parsed struct {
		Object string `json:"object"`
		Status string `json:"status"`
		Usage  struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		r.Err = "response not parseable: " + err.Error()
		return r
	}
	r.InTokens, r.OutTokens = parsed.Usage.InputTokens, parsed.Usage.OutputTokens
	if parsed.Object != "response" || parsed.Status != "completed" {
		r.Err = fmt.Sprintf("unexpected responses shape object=%q status=%q", parsed.Object, parsed.Status)
		return r
	}
	r.OK = true
	return r
}

func smokeAnthropic(client *http.Client, baseURL, apiKey, model string, stream bool) result {
	mode := "ant-json"
	if stream {
		mode = "ant-stream"
	}
	r := result{Model: model, Mode: mode}
	payload := map[string]any{
		"model":      model,
		"max_tokens": 32,
		"stream":     stream,
		"messages":   []map[string]any{{"role": "user", "content": "Reply with OK"}},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/messages", bytes.NewReader(b))
	if err != nil {
		r.Err = err.Error()
		return r
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	defer resp.Body.Close()
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		r.Err = strings.TrimSpace(string(raw))
		return r
	}
	if stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		r.FRT = time.Since(start)
		if err != nil {
			r.Err = err.Error()
			return r
		}
		if !strings.Contains(string(raw), "message_stop") {
			r.Err = "anthropic stream missing message_stop"
			return r
		}
		r.OK = true
		return r
	}
	r.FRT = time.Since(start)
	var parsed struct {
		Type    string `json:"type"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		r.Err = "response not parseable: " + err.Error()
		return r
	}
	r.InTokens, r.OutTokens = parsed.Usage.InputTokens, parsed.Usage.OutputTokens
	if parsed.Type != "message" || len(parsed.Content) == 0 {
		r.Err = fmt.Sprintf("unexpected anthropic shape type=%q", parsed.Type)
		return r
	}
	r.OK = true
	return r
}

func smokeGemini(client *http.Client, baseURL, apiKey, model string) []result {
	hdrs := map[string]string{"x-goog-api-key": apiKey}
	genBody := map[string]any{
		"contents": []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "Reply with OK"}}}},
	}
	r1 := result{Model: model, Mode: "gem-v1"}
	resp, raw, frt, err := doSmokeJSON(client, http.MethodPost, baseURL+"/v1/models/"+model+":generateContent", hdrs, genBody)
	r1.FRT = frt
	if err != nil {
		r1.Err = "unreachable: " + err.Error()
	} else {
		r1.Status = resp.StatusCode
		r1.RequestID = resp.Header.Get("X-Request-Id")
		if resp.StatusCode != http.StatusOK {
			r1.Err = strings.TrimSpace(string(raw))
		} else {
			var parsed struct {
				Candidates []any `json:"candidates"`
				Usage      struct {
					PromptTokenCount     int64 `json:"promptTokenCount"`
					CandidatesTokenCount int64 `json:"candidatesTokenCount"`
				} `json:"usageMetadata"`
			}
			if e := json.Unmarshal(raw, &parsed); e != nil || len(parsed.Candidates) == 0 {
				r1.Err = "invalid gemini response"
			} else {
				r1.InTokens, r1.OutTokens = parsed.Usage.PromptTokenCount, parsed.Usage.CandidatesTokenCount
				r1.OK = true
			}
		}
	}

	r2 := result{Model: model, Mode: "gem-stream"}
	resp2, raw2, frt2, err2 := doSmokeJSON(client, http.MethodPost, baseURL+"/v1beta/models/"+model+":streamGenerateContent?alt=sse", hdrs, genBody)
	r2.FRT = frt2
	if err2 != nil {
		r2.Err = "unreachable: " + err2.Error()
	} else {
		r2.Status = resp2.StatusCode
		r2.RequestID = resp2.Header.Get("X-Request-Id")
		if resp2.StatusCode != http.StatusOK {
			r2.Err = strings.TrimSpace(string(raw2))
		} else if !strings.Contains(string(raw2), "candidates") {
			r2.Err = "gemini stream missing candidates"
		} else {
			r2.OK = true
		}
	}

	r3 := result{Model: model, Mode: "gem-interact"}
	interBody := map[string]any{"model": model, "input": "Reply with OK"}
	resp3, raw3, frt3, err3 := doSmokeJSON(client, http.MethodPost, baseURL+"/v1/interactions", hdrs, interBody)
	r3.FRT = frt3
	if err3 != nil {
		r3.Err = "unreachable: " + err3.Error()
	} else {
		r3.Status = resp3.StatusCode
		r3.RequestID = resp3.Header.Get("X-Request-Id")
		if resp3.StatusCode != http.StatusOK {
			r3.Err = strings.TrimSpace(string(raw3))
		} else if !strings.Contains(string(raw3), "candidates") {
			r3.Err = "interactions response missing candidates"
		} else {
			r3.OK = true
		}
	}
	return []result{r1, r2, r3}
}

func smokeEmbeddings(client *http.Client, baseURL, apiKey, model string) result {
	r := result{Model: model, Mode: "embeddings"}
	resp, raw, frt, err := doSmokeJSON(client, http.MethodPost, baseURL+"/v1/embeddings",
		map[string]string{"Authorization": "Bearer " + apiKey},
		map[string]any{"model": model, "input": "smoke test embedding"},
	)
	r.FRT = frt
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusOK {
		r.Err = strings.TrimSpace(string(raw))
		return r
	}
	var parsed struct {
		Data  []any `json:"data"`
		Usage struct {
			PromptTokens int64 `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Data) == 0 {
		r.Err = "invalid embeddings response"
		return r
	}
	r.InTokens = parsed.Usage.PromptTokens
	r.OK = true
	return r
}

func smokeRerank(client *http.Client, baseURL, apiKey, model string) result {
	r := result{Model: model, Mode: "rerank"}
	resp, raw, frt, err := doSmokeJSON(client, http.MethodPost, baseURL+"/v1/rerank",
		map[string]string{"Authorization": "Bearer " + apiKey},
		map[string]any{"model": model, "query": "capital of France", "documents": []string{"Paris", "Berlin"}},
	)
	r.FRT = frt
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusOK {
		r.Err = strings.TrimSpace(string(raw))
		return r
	}
	var parsed struct {
		Results []any `json:"results"`
		Usage   struct {
			TotalTokens int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Results) == 0 {
		r.Err = "invalid rerank response"
		return r
	}
	r.InTokens = parsed.Usage.TotalTokens
	r.OK = true
	return r
}

func smokeImage(client *http.Client, baseURL, apiKey, model string) result {
	r := result{Model: model, Mode: "image"}
	resp, raw, frt, err := doSmokeJSON(client, http.MethodPost, baseURL+"/v1/images/generations",
		map[string]string{"Authorization": "Bearer " + apiKey},
		map[string]any{"model": model, "prompt": "minimal geometric icon", "n": 1},
	)
	r.FRT = frt
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusOK {
		r.Err = strings.TrimSpace(string(raw))
		return r
	}
	var parsed struct {
		Data []any `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Data) == 0 {
		r.Err = "invalid image response"
		return r
	}
	r.OutTokens = int64(len(parsed.Data))
	r.OK = true
	return r
}

func smokeTTS(client *http.Client, baseURL, apiKey, model string) result {
	r := result{Model: model, Mode: "tts"}
	resp, raw, frt, err := doSmokeJSON(client, http.MethodPost, baseURL+"/v1/audio/speech",
		map[string]string{"Authorization": "Bearer " + apiKey},
		map[string]any{"model": model, "input": "hello smoke test", "voice": "alloy"},
	)
	r.FRT = frt
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusOK {
		r.Err = strings.TrimSpace(string(raw))
		return r
	}
	if len(raw) == 0 {
		r.Err = "empty audio payload"
		return r
	}
	r.OK = true
	return r
}

func smokeVideo(client *http.Client, baseURL, apiKey, model string) result {
	r := result{Model: model, Mode: "video-async"}
	hdrs := map[string]string{"Authorization": "Bearer " + apiKey}
	resp, raw, frt, err := doSmokeJSON(client, http.MethodPost, baseURL+"/v1/video/generations", hdrs,
		map[string]any{"model": model, "prompt": "minimal smooth geometric motion", "duration": 4},
	)
	r.FRT = frt
	if err != nil {
		r.Err = "unreachable: " + err.Error()
		return r
	}
	r.Status = resp.StatusCode
	r.RequestID = resp.Header.Get("X-Request-Id")
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		r.Err = strings.TrimSpace(string(raw))
		return r
	}
	var createOut struct {
		ID     string `json:"id"`
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &createOut)
	taskID := createOut.TaskID
	if taskID == "" {
		taskID = createOut.ID
	}
	if taskID == "" {
		r.Err = "missing task id in response: " + strings.TrimSpace(string(raw))
		return r
	}

	gResp, gRaw, _, gErr := doSmokeJSON(client, http.MethodGet, baseURL+"/v1/video/generations/"+taskID, hdrs, nil)
	if gErr != nil || gResp.StatusCode != http.StatusOK {
		r.Err = fmt.Sprintf("query task failed: status=%v err=%v", statusOf(gResp), gErr)
		return r
	}
	if !strings.Contains(string(gRaw), `"task_id"`) {
		r.Err = "query response missing task_id"
		return r
	}
	dResp, _, _, dErr := doSmokeJSON(client, http.MethodDelete, baseURL+"/v1/video/generations/"+taskID, hdrs, nil)
	if dErr != nil || (dResp.StatusCode != http.StatusOK && dResp.StatusCode != http.StatusConflict) {
		r.Err = fmt.Sprintf("cancel task failed: status=%v err=%v", statusOf(dResp), dErr)
		return r
	}
	r.OK = true
	return r
}

func statusOf(resp *http.Response) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}
