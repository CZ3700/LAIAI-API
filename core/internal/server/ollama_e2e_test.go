package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
)

func TestE05OllamaIngress(t *testing.T) {
	srv, db := setupRelayServer(t)
	var calls atomic.Int32
	var state atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Model    string                           `json:"model"`
			Stream   bool                             `json:"stream"`
			Messages []struct{ Role, Content string } `json:"messages"`
			Options  struct {
				Count int `json:"num_predict"`
			} `json:"options"`
		}
		if r.Method != "POST" || r.URL.RequestURI() != "/tenant/api/chat" || r.Header.Get("Authorization") != "Bearer sk-fixture-only" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "internal:7b" || len(body.Messages) != 1 || body.Messages[0].Content != "你好" || body.Messages[0].Role != "user" || body.Options.Count != 64 {
			t.Errorf("unexpected upstream contract at %s model=%s", r.URL.Path, body.Model)
			http.Error(w, "unexpected", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if state.Load() == 1 {
			fmt.Fprint(w, `{"error":"never-forward-internal-detail"}`)
			return
		}
		if body.Stream {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			fmt.Fprintln(w, `{"model":"internal:7b","message":{"role":"assistant","content":"回答"},"done":false}`)
			w.(http.Flusher).Flush()
			if state.Load() == 2 {
				fmt.Fprintln(w, `{"error":"never-forward-internal-detail"}`)
				return
			}
			fmt.Fprintln(w, `{"model":"internal:7b","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":11,"eval_count":18}`)
			return
		}
		fmt.Fprint(w, `{"model":"internal:7b","message":{"role":"assistant","content":"回答"},"done":true,"done_reason":"stop","prompt_eval_count":11,"eval_count":18}`)
	}))
	t.Cleanup(up.Close)
	create := map[string]any{
		"name": "native-chat", "provider": "ollama", "base_url": up.URL + "/tenant/v1",
		"api_key": "sk-fixture-only", "models": []string{"test-model"},
		"model_mapping": map[string]string{"test-model": "internal:7b"},
		"converter":     "openai_chat_to_ollama_chat",
	}
	if w, _ := srv.doAdmin(t, "POST", "/api/admin/channels", create); w.Code != 400 {
		t.Fatalf("private target with converter enabled by default %d", w.Code)
	}
	if err := db.Exec("INSERT INTO ext_settings (name,value) VALUES ('advanced_custom_allow_private','true')").Error; err != nil {
		t.Fatal(err)
	}
	create["upstream_path"] = "/other"
	if w, _ := srv.doAdmin(t, "POST", "/api/admin/channels", create); w.Code != 400 {
		t.Fatalf("accepted custom path %d", w.Code)
	}
	delete(create, "upstream_path")
	create["provider"] = "openai"
	if w, _ := srv.doAdmin(t, "POST", "/api/admin/channels", create); w.Code != 400 {
		t.Fatalf("accepted unrelated provider %d", w.Code)
	}
	create["provider"] = "ollama"
	if w, out := srv.doAdmin(t, "POST", "/api/admin/channels", create); w.Code != 201 {
		t.Fatalf("create %d %v", w.Code, out)
	}
	if w, out := srv.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{"model": "test-model", "input_usd_per_1m": "2", "output_usd_per_1m": "6"}); w.Code != 200 {
		t.Fatalf("price %d %v", w.Code, out)
	}
	key, org := seedUserWithCredit(t, srv, "ollama-fixture@example.com", "10")
	gw := httptest.NewServer(srv.engine)
	t.Cleanup(gw.Close)
	routes := []string{gw.URL}
	if os.Getenv("LAIAI_TEST_CADDY") == "1" {
		proxy, _ := testCaddy(t, gw.URL, gw.URL)
		routes = append(routes, proxy)
	}
	send := func(root string, stream bool, extra map[string]any) (int, string) {
		t.Helper()
		payload := map[string]any{"model": "test-model", "max_tokens": 64, "messages": []any{map[string]any{"role": "user", "content": "你好"}}, "stream": stream}
		for k, v := range extra {
			payload[k] = v
		}
		b, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(t.Context(), "POST", root+"/v1/chat/completions", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("internal:7b")) || bytes.Contains(raw, []byte("never-forward-internal-detail")) {
			t.Fatal("private upstream fields exposed")
		}
		return res.StatusCode, string(raw)
	}
	check := func(count int64) {
		t.Helper()
		acc := ledger.Account{}
		if err := db.Where("org_id=? AND type=?", uint64(org), ledger.AccountUserCredit).First(&acc).Error; err != nil {
			t.Fatal(err)
		}
		var captures int64
		if err := db.Model(&ledger.JournalEntry{}).Where("kind=?", ledger.KindCapture).Count(&captures).Error; err != nil {
			t.Fatal(err)
		}
		expected := decimal.NewFromInt(10).Sub(decimal.New(130, -6).Mul(decimal.NewFromInt(count)))
		if !acc.HeldAmount.IsZero() || captures != count || !acc.PostedBalance.Equal(expected) {
			t.Fatalf("held %s balance %s want %s captures %d want %d", acc.HeldAmount, acc.PostedBalance, expected, captures, count)
		}
	}
	var successes int64
	for _, root := range routes {
		for _, extra := range []map[string]any{{"n": 2}, {"tool_choice": "required"}, {"unmapped": "must not disappear"}, {"max_completion_tokens": 42}} {
			status, _ := send(root, false, extra)
			if status != 400 || int64(calls.Load()) != successes {
				t.Fatalf("unsupported %v status %d dispatched %d", extra, status, calls.Load())
			}
		}
		check(successes)
		for _, stream := range []bool{false, true} {
			status, body := send(root, stream, nil)
			successes++
			if status != 200 || int64(calls.Load()) != successes || !strings.Contains(body, "回答") || !strings.Contains(body, `"model":"test-model"`) || !strings.Contains(body, `"total_tokens":29`) || stream != (strings.Count(body, "data: [DONE]") == 1) {
				t.Fatalf("stream %v status %d calls %d body %.490s", stream, status, calls.Load(), body)
			}
			check(successes)
		}
	}
	state.Store(1)
	if status, body := send(routes[0], false, nil); status != 502 || int64(calls.Load()) != successes+1 {
		t.Fatalf("2xx error mapped to %d %.120s calls %d", status, body, calls.Load())
	}
	check(successes)
	state.Store(2)
	if status, body := send(routes[0], true, nil); status != 200 || !strings.Contains(body, "回答") || !strings.Contains(body, "error") || strings.Contains(body, "[DONE]") || int64(calls.Load()) != successes+2 {
		t.Fatalf("partial %d %.300s calls %d", status, body, calls.Load())
	}
	var acc ledger.Account
	if err := db.Where("org_id=? AND type=?", uint64(org), ledger.AccountUserCredit).First(&acc).Error; err != nil || !acc.HeldAmount.IsZero() {
		t.Fatalf("partial delivery held %s: %v", acc.HeldAmount, err)
	}
}
