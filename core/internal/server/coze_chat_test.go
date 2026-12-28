package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
)

const cozeFixtureBot = "7300000000000000001"
const cozeFixtureChat = `"id":"200","conversation_id":"100","bot_id":"` + cozeFixtureBot + `"`
const cozeFixtureMessage = `"id":"300","conversation_id":"100","bot_id":"` + cozeFixtureBot + `","chat_id":"200","type":"answer","role":"assistant","content_type":"text"`
const cozeCreated = "event:conversation.chat.created\ndata:{" + cozeFixtureChat + `,"status":"created"}` + "\n\n"
const cozeStarted = "event:conversation.chat.in_progress\ndata:{" + cozeFixtureChat + `,"status":"in_progress"}` + "\n\n"
const cozeDelta = "event:conversation.message.delta\ndata:{" + cozeFixtureMessage + `,"content":"海风"}` + "\n\n"
const cozeFull = "event:conversation.message.completed\ndata:{" + cozeFixtureMessage + `,"content":"海风"}` + "\n\n"
const cozeUsage = `"usage":{"input_count":8,"output_count":3,"token_count":11}`
const cozeComplete = "event:conversation.chat.completed\ndata:{" + cozeFixtureChat + `,"status":"completed","last_error":{"code":0,"msg":""},` + cozeUsage + "}\n\n"
const cozeEnd = "event:done\ndata:\"[DONE]\"\n\n"
const cozeSuccess = cozeCreated + cozeStarted + cozeDelta + cozeFull + cozeComplete + cozeEnd

func TestE05CozeCannotReplay(t *testing.T) {
	for _, status := range []int{429, 500, 502, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			mapping := wireMap{"public-chat": cozeFixtureBot}
			f := newMappedCloudRig(t, "coze_chat", "https://api.coze.cn", "app-1", mapping)
			w, _ := f.s.doAdmin(t, "POST", "/api/admin/channels", wireMap{"name": "second", "provider": "coze_chat", "base_url": "https://api.coze.cn", "api_key": "app-2", "models": []string{"public-chat"}, "model_mapping": mapping})
			if w.Code != 201 {
				t.Fatalf("second channel: %d", w.Code)
			}
			f.s.srv.relay.Client.Transport = mediaRoundTrip(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
				}
				f.hits.Add(1)
				if status == 0 {
					return nil, io.ErrUnexpectedEOF
				}
				resp := cloudReply(r, "application/json", []byte(`{"code":1,"msg":"private"}`))
				resp.StatusCode = status
				resp.Status = fmt.Sprintf("%d %s", status, http.StatusText(status))
				return resp, nil
			})
			w = vendorRequest(t, f.s, appChatPath, f.key, appChatPrompt, nil)
			if w.Code < 400 || f.hits.Load() != 1 || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("status %d calls %d", w.Code, f.hits.Load())
			}
		})
	}
}

func TestE05CozeBinding(t *testing.T) {
	srv, _ := setupRelayServer(t)
	valid := func() wireMap {
		return wireMap{"name": "bot", "provider": "coze_chat", "base_url": "https://api.coze.cn", "api_key": "app-private", "models": []string{"public-chat"}, "model_mapping": wireMap{"public-chat": cozeFixtureBot}}
	}
	for i, bad := range []wireMap{
		{"model_mapping": wireMap{}}, {"model_mapping": wireMap{"public-chat": "id?query"}},
		{"model_mapping": wireMap{"public-*": cozeFixtureBot}}, {"model_mapping": wireMap{"re:^public-": cozeFixtureBot}},
		{"models": []string{"public-chat", "other"}}, {"model_mapping": wireMap{"other": cozeFixtureBot}},
		{"base_url": "https://api.coze.cn.invalid"}, {"base_url": "http://api.coze.com"}, {"base_url": "https://api.coze.cn/v3/chat"},
		{"param_override": `{"user_id":"shared"}`}, {"converter": "none"}, {"header_override": `{"X-Bot":"other"}`},
	} {
		input := valid()
		for k, v := range bad {
			input[k] = v
		}
		w, _ := srv.doAdmin(t, "POST", "/api/admin/channels", input)
		if w.Code != 400 {
			t.Errorf("invalid channel %d: %d", i, w.Code)
		}
	}
	w, ch := srv.doAdmin(t, "POST", "/api/admin/channels", valid())
	if w.Code != 201 {
		t.Fatalf("valid registration: %d", w.Code)
	}
	for _, patch := range []wireMap{{"models": []string{"other"}}, {"model_mapping": wireMap{}}, {"model_mapping": wireMap{"other": cozeFixtureBot}}, {"model_mapping": wireMap{"public-chat": "wrong"}}} {
		w, _ = srv.doAdmin(t, "PUT", fmt.Sprintf("/api/admin/channels/%v", ch["id"]), patch)
		if w.Code != 400 {
			t.Errorf("broken binding accepted: %d", w.Code)
		}
	}
	w, _ = srv.doAdmin(t, "PUT", fmt.Sprintf("/api/admin/channels/%v", ch["id"]), wireMap{"models": []string{"other"}, "model_mapping": wireMap{"other": "7300000000000000002"}})
	if w.Code != 200 {
		t.Errorf("atomic remap: %d", w.Code)
	}
}

func TestE05CozeChat(t *testing.T) {
	for _, base := range []string{"https://api.coze.cn", "https://api.coze.com/v3"} {
		f := newMappedCloudRig(t, "coze_chat", base, "app-private", wireMap{"public-chat": cozeFixtureBot})
		users := map[string]bool{}
		reply := cozeSuccess
		f.reply = func(r *http.Request, b wireMap) *http.Response {
			user, _ := b["user_id"].(string)
			msg, _ := b["additional_messages"].([]any)
			if len(msg) != 1 {
				t.Error("message count")
				return cloudReply(r, "application/json", nil)
			}
			m, _ := msg[0].(wireMap)
			if r.URL.String() != strings.TrimSuffix(base, "/v3")+"/v3/chat" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer app-private" ||
				len(b) != 5 || b["stream"] != true || b["auto_save_history"] != false || b["bot_id"] != cozeFixtureBot ||
				len(user) < 16 || users[user] || len(m) != 3 || m["content"] != " 原文 \n海风 " || m["content_type"] != "text" || m["role"] != "user" {
				t.Error("Coze wire contract or identity")
			}
			users[user] = true
			return cloudReply(r, "text/event-stream", []byte(reply))
		}
		for _, extra := range []string{`"bot_id":"123"`, `"user_id":"private"`, `"conversation_id":"100"`, `"max_tokens":44`, `"tools":[{"type":"function","function":{"name":"call"}}]`} {
			f.call(t, appChatPath, strings.TrimSuffix(appChatPrompt, "}")+","+extra+"}", 400)
		}
		for _, extra := range []string{"", `,"stream":true`, `,"stream":true,"stream_options":{"include_usage":false}`} {
			body := f.call(t, appChatPath, strings.TrimSuffix(appChatPrompt, "}")+extra+"}", 200).Body.String()
			if !strings.Contains(body, `"model":"public-chat"`) || strings.Count(body, "海风") != 1 || strings.Contains(body, cozeFixtureBot) ||
				strings.Contains(body, "private") || strings.Contains(body, "conversation_id") || strings.Count(body, `"finish_reason":"stop"`) != 1 ||
				(extra != "") != (strings.Count(body, "[DONE]") == 1) || strings.Contains(body, `"total_tokens":11`) == strings.Contains(extra, "false") {
				t.Errorf("wrong response: %.230s", body)
			}
		}
		if len(users) != 3 {
			t.Fatal("user identity reused")
		}
		reply = strings.TrimSuffix(cozeSuccess, cozeEnd)
		f.call(t, appChatPath, appChatPrompt, 502)
		reply = cozeCreated + cozeDelta + strings.Replace(cozeFull, "海风", "其他", 1) + cozeComplete + cozeEnd
		partial := f.call(t, appChatPath, strings.TrimSuffix(appChatPrompt, "}")+`,"stream":true}`, 200).Body.String()
		if !strings.Contains(partial, "海风") || strings.Contains(partial, "[DONE]") || strings.Contains(partial, "其他") {
			t.Error("false terminal")
		}
		var open int64
		if err := f.s.srv.db.Model(&ledger.Account{}).Where("held_amount<>0").Count(&open).Error; err != nil || open != 0 {
			t.Errorf("open holds=%d err=%v", open, err)
		}
	}
}
