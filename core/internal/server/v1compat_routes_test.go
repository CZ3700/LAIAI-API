//go:build integration

package server

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Local all-in-one routing masks missing gateway mounts. Exercise an admin
// session on a second pool with exactly the roles used by the edge proxy.
func TestPlayground2026SplitIngressPG(t *testing.T) {
	ark := newMockArk(t)
	rig := newMediaRig(t, ark.srv.URL, 10)
	admin := mediaServer(t, rig.db, "admin")
	gateway := mediaServer(t, rig.peer, "gateway")
	user, orgID := seedUserSession(t, admin, "studio@example.test")
	grantCredit(t, admin, orgID, "100", "studio-split")
	const studio = "/api/v1/playground-2026"
	caddy, err := os.ReadFile(filepath.Join("..", "..", "..", "infra", "Caddyfile"))
	if err != nil {
		t.Fatal(err)
	}
	matcher := func(block, prefix string) []string {
		_, body, ok := strings.Cut(string(caddy), "@"+block+"_plane {")
		if ok {
			for line := range strings.Lines(body) {
				if rule, matched := strings.CutPrefix(strings.TrimSpace(line), prefix); matched {
					return strings.Fields(rule)
				}
				if strings.TrimSpace(line) == "}" {
					break
				}
			}
		}
		t.Fatalf("missing %s in %s matcher", prefix, block)
		return nil
	}
	gatewayPaths, controlExclusions := matcher("gateway", "path "), matcher("control", "not path ")
	for _, tt := range []struct {
		name, method, path, pattern string
	}{
		{"catalog", "GET", "/public-config", ""},
		{"album", "GET", "/albums", ""},
		{"prompt", "POST", "/prompt-optimize", "/prompt-optimize"},
		{"persist", "POST", "/assets/persist", "/assets/persist"},
		{"image", "POST", "/relay/v1/images/generations", "/relay/*"},
		{"video", "POST", "/relay/v1/video/generations", "/relay/*"},
		{"content", "HEAD", "/relay/v1/tasks/abc/artifacts/1/content", "/relay/*"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target, other := admin, gateway
			if tt.pattern != "" {
				target, other = gateway, admin
				if !slices.Contains(gatewayPaths, studio+tt.pattern) || !slices.Contains(controlExclusions, studio+tt.pattern) {
					t.Errorf("Caddy does not dispatch %s exclusively to gateway", tt.path)
				}
			}
			for _, check := range []struct {
				server *gin999
				want   int
			}{{target, http.StatusUnauthorized}, {other, http.StatusNotFound}} {
				res, _ := mediaReq(check.server, tt.method, studio+tt.path, "", "", nil)
				if res.Code != check.want {
					t.Errorf("%s %s = %d, want %d", tt.method, tt.path, res.Code, check.want)
				}
			}
		})
	}
	res, _ := admin.do(t, http.MethodGet, studio+"/public-config", user, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("user catalog = %d", res.Code)
	}
	res, accepted := gateway.do(t, http.MethodPost, pg2026RelayPrefix+"/v1/video/generations", user, map[string]any{
		"model":   "seedance-test",
		"content": []map[string]any{{"type": "text", "text": "snow"}},
	})
	if res.Code != http.StatusAccepted {
		t.Fatalf("split gateway should admit and queue the video, got %d", res.Code)
	}
	id, _ := accepted["id"].(string)
	if id == "" {
		t.Fatal("missing id for queued video")
	}
	taskPath := pg2026RelayPrefix + "/v1/tasks/" + id
	res, _ = gateway.do(t, http.MethodDelete, taskPath, user, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("cancel queued task: %d", res.Code)
	}
	res, task := gateway.do(t, http.MethodGet, taskPath, user, nil)
	if res.Code != http.StatusOK || task["status"] != "cancelled" {
		t.Fatalf("after cancel: %d status=%v", res.Code, task["status"])
	}
}
