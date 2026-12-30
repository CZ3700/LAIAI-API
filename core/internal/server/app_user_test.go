package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestE05AppUserMode(t *testing.T) {
	for _, p := range []struct {
		provider, base, field string
		mapping               wireMap
	}{
		{"dify_chat", "https://api.dify.ai", "user", nil},
		{"coze_chat", "https://api.coze.cn", "user_id", wireMap{"public-chat": cozeFixtureBot}},
	} {
		t.Run(p.provider, func(t *testing.T) {
			f := newMappedCloudRig(t, p.provider, p.base, "app-private", p.mapping)
			path := fmt.Sprintf("/api/admin/channels/%d", f.id)
			set := func(mode string, want int) {
				t.Helper()
				w, _ := f.s.doAdmin(t, "PUT", path, wireMap{"app_user_mode": mode})
				if w.Code != want {
					t.Fatalf("%s mode: %d", mode, w.Code)
				}
			}
			var ids []string
			f.reply = func(r *http.Request, body wireMap) *http.Response {
				uid, _ := body[p.field].(string)
				if len(uid) < 16 || strings.Contains(uid, "opaque-person") || strings.Contains(uid, "private") {
					t.Error("raw or empty user")
				}
				ids = append(ids, uid)
				if p.provider == "coze_chat" {
					return cloudReply(r, "text/event-stream", []byte(cozeSuccess))
				}
				if body["response_mode"] == "streaming" {
					return cloudReply(r, "text/event-stream", []byte("data: "+difyAnswer+"\n\ndata: "+difyDone+"\n\n"))
				}
				return cloudReply(r, "application/json", []byte(difyAnswer))
			}
			ask := func(raw string, status int) {
				t.Helper()
				w := f.call(t, appChatPath, strings.TrimSuffix(appChatPrompt, "}")+raw+"}", status)
				if strings.Contains(w.Body.String(), "opaque-person") {
					t.Error("echoed user")
				}
			}
			const user = `,"user":"opaque-person"`
			ask(user, 400)
			f.configure(t, map[bool]string{true: cozeFixtureBot, false: "dify-app"}[p.provider == "coze_chat"], wireMap{"max_concurrent": 7})
			set("raw", 400)
			set("scoped", 200)
			for _, v := range []string{`null`, `false`, `[]`, `""`, `" trimmed"`, `"bad\ncontrol"`, `"` + strings.Repeat("x", 65) + `"`} {
				ask(`,"user":`+v, 400)
			}
			ask(user, 200)
			ask(user+`,"stream":true`, 200)
			ask(`,"user":"opaque-person-b"`, 200)
			ask("", 200)
			ask("", 200)
			original := f.key
			f.key, _ = seedUserWithCredit(t, f.s, p.provider+"-other@example.com", "200")
			ask(user, 200)
			f.key = original
			if len(ids) != 6 || ids[0] != ids[1] {
				t.Fatal("unstable application user")
			}
			seen := map[string]bool{}
			for _, id := range ids[1:] {
				if seen[id] {
					t.Fatal("different scopes shared identity")
				}
				seen[id] = true
			}
			set("anonymous", 200)
			ask(user, 400)
			var cfg string
			if err := f.s.srv.db.Raw("SELECT config_json FROM channels WHERE id=?", f.id).Scan(&cfg).Error; err != nil || !strings.Contains(cfg, `"max_concurrent":7`) {
				t.Fatal("lost configuration")
			}
		})
	}
}

func TestE05AppUserRegistration(t *testing.T) {
	srv, _ := setupRelayServer(t)
	for _, tc := range []struct {
		provider, mode string
		want           int
	}{
		{"openai", "scoped", 400}, {"dify_chat", "raw", 400}, {"dify_chat", "scoped", 201}, {"dify_chat", "anonymous", 201},
	} {
		input := wireMap{"name": tc.provider + "-" + tc.mode, "models": []string{"public-chat"}, "api_key": "app-private", "provider": tc.provider, "app_user_mode": tc.mode}
		w, _ := srv.doAdmin(t, "POST", "/api/admin/channels", input)
		if w.Code != tc.want {
			t.Errorf("create %s %s: %d", tc.provider, tc.mode, w.Code)
		}
	}
	w, _ := srv.doAdmin(t, "GET", "/api/admin/channels", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"app_user_mode":"scoped"`) || !strings.Contains(w.Body.String(), `"app_user_mode":"anonymous"`) {
		t.Fatal("mode not reported")
	}
}
