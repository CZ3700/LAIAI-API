package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
)

const appChatPrompt = `{"model":"public-chat","messages":[{"role":"user","content":" 原文 \n海风 "}]}`
const appChatPath = "/v1/chat/completions"
const difyIdentity = `"message_id":"message-private","conversation_id":"conversation-private","task_id":"task-private"`
const difyUsage = `"metadata":{"usage":{"prompt_tokens":11,"completion_tokens":18,"total_tokens":29,"total_price":"private"},"retriever_resources":[{"content":"private"}]}`
const difyAnswer = `{"event":"message",` + difyIdentity + `,"answer":"答案"}`
const difyDone = `{"event":"message_end",` + difyIdentity + `,` + difyUsage + `}`

func TestE05DifyChat(t *testing.T) {
	f := newCloudRig(t, "dify_chat", "", "fixture-dify")
	f.configure(t, "app-internal", nil)
	users := map[string]bool{}
	f.reply = func(r *http.Request, b wireMap) *http.Response {
		u, _ := b["user"].(string)
		inputs, ok := b["inputs"].(map[string]any)
		if r.Method != "POST" || r.URL.String() != "https://api.dify.ai/v1/chat-messages" || r.Header.Get("Authorization") != "Bearer fixture-dify" ||
			!ok || len(inputs) != 0 || b["query"] != " 原文 \n海风 " || b["auto_generate_name"] != false || len(b) != 5 || len(u) < 16 || users[u] || strings.Contains(u, "private") {
			t.Error("Dify wire changed or reused end-user identity")
		}
		users[u] = true
		if b["response_mode"] == "blocking" {
			return cloudReply(r, "application/json", []byte(`{"event":"message","mode":"chat",`+difyIdentity+`,"answer":"答案",`+difyUsage+`}`))
		}
		if b["response_mode"] != "streaming" {
			t.Error("mode")
		}
		raw := "event: ping\n\n" + "data: " + difyAnswer + "\n\ndata: " + difyDone + "\n\n"
		return cloudReply(r, "text/event-stream", []byte(raw))
	}
	for _, extra := range []string{`"tools":[{"type":"function","function":{"name":"update"}}]`, `"max_tokens":64`, `"temperature":0`, `"n":2`, `"conversation_id":"old"`, `"workflow_id":"other"`, `"response_format":{"type":"json_object"}`} {
		f.call(t, appChatPath, strings.TrimSuffix(appChatPrompt, "}")+","+extra+"}", 400)
	}
	for _, body := range []string{
		`{"model":"public-chat","messages":[{"role":"user","content":"a"},{"role":"user","content":"b"}]}`,
		`{"model":"public-chat","messages":[{"role":"system","content":"system"},{"role":"user","content":"b"}]}`,
		`{"model":"public-chat","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a"}}]}]}`,
	} {
		f.call(t, appChatPath, body, 400)
	}
	for _, extra := range []string{``, `,"stream":true,"stream_options":{"include_usage":true}`, `,"stream":true,"stream_options":{"include_usage":false}`} {
		w := f.call(t, appChatPath, strings.TrimSuffix(appChatPrompt, "}")+extra+"}", 200)
		body := w.Body.String()
		if strings.Contains(body, "private") || strings.Contains(body, "app-internal") || !strings.Contains(body, `"model":"public-chat"`) ||
			!strings.Contains(body, "答案") || !strings.Contains(body, `"finish_reason":"stop"`) || strings.Contains(body, `"total_tokens":29`) == strings.Contains(extra, "false") ||
			(extra != "") != (strings.Count(body, "data: [DONE]") == 1) {
			t.Errorf("content or usage mismatch for %s: %.230s", extra, body)
		}
	}
	if len(users) != 3 {
		t.Errorf("distinct users %d", len(users))
	}
	var holds, charges int64
	db := f.s.srv.db
	if err := db.Model(&ledger.Account{}).Where("held_amount<>0").Count(&holds).Error; err != nil || holds != 0 {
		t.Errorf("holds=%d err=%v", holds, err)
	}
	if err := db.Model(&ledger.JournalEntry{}).Where("kind=?", ledger.KindCapture).Count(&charges).Error; err != nil || charges != 3 {
		t.Errorf("charges=%d err=%v", charges, err)
	}
}

func TestE05DifyCannotReplay(t *testing.T) {
	for _, status := range []int{429, 500, 502} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := newCloudRig(t, "dify_chat", "", "app-1")
			w, _ := f.s.doAdmin(t, "POST", "/api/admin/channels", wireMap{"name": "second", "provider": "dify_chat", "api_key": "app-2", "models": []string{"public-chat"}})
			if w.Code != 201 {
				t.Fatalf("second channel: %d", w.Code)
			}
			f.reply = func(r *http.Request, b wireMap) *http.Response {
				resp := cloudReply(r, "application/json", []byte(`{"code":"app_unavailable","message":"private"}`))
				resp.StatusCode = status
				resp.Status = fmt.Sprintf("%d %s", status, http.StatusText(status))
				return resp
			}
			w = vendorRequest(t, f.s, appChatPath, f.key, appChatPrompt, nil)
			if w.Code < 400 || f.hits.Load() != 1 || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("status %d calls %d", w.Code, f.hits.Load())
			}
		})
	}
}

func TestE05DifyTerminal(t *testing.T) {
	for i, suffix := range []string{
		"", `{"event":"error","message":"private"}`, `{"event":"workflow_paused"}`, `{"event":"message_replace","answer":"private"}`,
		`{"event":"message_file","url":"private"}`, `{"event":"message_end"}`, strings.Replace(difyDone, "message-private", "other", 1),
		strings.Replace(difyDone, "task-private", "other", 1), strings.Replace(difyDone, "conversation-private", "other", 1),
		strings.Replace(difyDone, ":29", ":30", 1), strings.Replace(difyDone, ":11", ":-1", 1),
		`{"event":"workflow_finished","task_id":"task-private","data":{"status":"failed"}}`,
		`{"event":"message_end",` + difyIdentity + `,"files":[{"id":"private"}]}`,
		`{"event":"message_end",` + difyIdentity + `,"status":"error"}`,
		`{"event":"message_end",` + difyIdentity + `,"metadata":{"files":[{"id":"private"}]}}`,
		`{"event":"workflow_started","task_id":"other"}` + "\n\ndata: " + difyDone,
		difyAnswer + "\n\nevent: error\n\ndata: " + difyDone,
	} {
		t.Run(fmt.Sprintf("terminal-%02d", i), func(t *testing.T) {
			// Faults must reach the reader independently of prior circuit state.
			f := newCloudRig(t, "dify_chat", "", "app-key")
			f.reply = func(r *http.Request, b wireMap) *http.Response {
				body := "data: " + difyAnswer + "\n\n"
				if suffix != "" {
					body += "data: " + suffix + "\n\n"
				}
				return cloudReply(r, "text/event-stream", []byte(body))
			}
			req := strings.TrimSuffix(appChatPrompt, "}") + `,"stream":true}`
			body := f.call(t, appChatPath, req, 200).Body.String()
			if !strings.Contains(body, "答案") || strings.Contains(body, "[DONE]") || strings.Contains(body, "private") || strings.Contains(body, `"finish_reason":"stop"`) {
				t.Errorf("false success for %.66s: %.128s", suffix, body)
			}
		})
	}
}

func TestE05DifyLostReceipt(t *testing.T) {
	f := newCloudRig(t, "dify_chat", "", "app-1")
	w, _ := f.s.doAdmin(t, "POST", "/api/admin/channels", wireMap{"name": "another", "provider": "dify_chat", "api_key": "app-2", "models": []string{"public-chat"}})
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
	f.s.srv.relay.Client.Transport = mediaRoundTrip(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		f.hits.Add(1)
		return nil, io.ErrUnexpectedEOF
	})
	w = vendorRequest(t, f.s, appChatPath, f.key, appChatPrompt, nil)
	if w.Code < 400 || f.hits.Load() != 1 {
		t.Fatalf("status %d dispatched %d", w.Code, f.hits.Load())
	}
}
