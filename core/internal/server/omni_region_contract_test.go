package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// The actual decrypted Vertex slot determines its location. A higher
// priority regional account must not consume a hold or hide a global one.
func TestE05VertexOmniRegionalEligibility(t *testing.T) {
	for _, mode := range []string{"global_only", "regional_first", "regional_only", "mixed_pool"} {
		t.Run(mode, func(t *testing.T) {
			var posts, tokens, wrong atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == "POST" && req.URL.Path == "/token":
					tokens.Add(1)
					fmt.Fprint(w, `{"access_token":"synthetic-global","expires_in":3600}`)
				case req.Method == "POST" && req.URL.Path == omniPath:
					fmt.Fprintf(w, `{"id":"int_%d","status":"in_progress"}`, posts.Add(1))
				default:
					wrong.Add(1)
					w.WriteHeader(400)
				}
			}))
			defer up.Close()
			r := newMediaRig(t, up.URL, 100)
			setupMediaProvider(t, r, "volcengine")
			enableCreative(t, r, up.URL+"/edge/v1", "vertex", omniModel)
			global := strings.Replace(cloudServiceAccount(t, up.URL+"/token"), "us-east5|", "global|", 1)
			replaceMediaAccount(t, r, "vertex", global)
			if mode == "mixed_pool" {
				// Both entries are live. Round robin would otherwise give
				// one of the two API surfaces a regional service account.
				enc, err := testKeyring(t).Encrypt(cloudServiceAccount(t, up.URL+"/regional/token"))
				if err != nil {
					t.Fatal(err)
				}
				mediaSQL(t, r.db, "UPDATE channels SET credential_mode='polling' WHERE name='vertex'")
				mediaSQL(t, r.db, `INSERT INTO channel_credentials(channel_id,credential_enc,status)
					SELECT id, ?, 1 FROM channels WHERE name='vertex'`, enc)
			} else if mode != "global_only" {
				addVendorTarget(t, r, "regional", "vertex", up.URL+"/regional/v1", omniModel, 10000)
				replaceMediaAccount(t, r, "regional", cloudServiceAccount(t, up.URL+"/regional/token"))
			}
			if mode == "regional_only" {
				mediaSQL(t, r.db, "UPDATE channels SET status=0 WHERE name='vertex'")
			}
			app := mediaServer(t, r.db, "gateway")
			enableHostMedia(t, app, omniRules)
			for _, tc := range []struct{ path, body string }{{mediaPath, omniVideos}, {"/v1/responses", omniResponses}} {
				before := posts.Load()
				w, out := mediaReq(app, "POST", tc.path, r.key, tc.body, nil)
				if mode == "regional_only" {
					if w.Code < 400 || posts.Load() != 0 || tokens.Load() != 0 {
						t.Errorf("%s regional route accepted HTTP=%d posts=%d tokens=%d", tc.path, w.Code, posts.Load(), tokens.Load())
					}
					continue
				}
				id, _ := out["id"].(string)
				if tc.path == "/v1/responses" {
					id = "tsk_" + strings.TrimPrefix(id, "resp_media_")
				}
				var bound bool
				err := r.peer.Raw(`SELECT c.name='vertex' AND h.status=0 AND h.amount=0.03123456 AND s.confirmation='accepted'
					FROM tasks t JOIN channels c ON c.id=t.channel_id JOIN ledger_holds h ON h.id=t.hold_id
					JOIN task_steps s ON s.task_id=t.task_id WHERE t.task_id=? AND t.org_id=?`, id, r.org).Scan(&bound).Error
				if err != nil || !bound || w.Code != 200 || posts.Load()-before != 1 {
					t.Errorf("%s global route missing HTTP=%d posts=%d bound=%t err=%v", tc.path, w.Code, posts.Load()-before, bound, err)
				}
			}
			var state struct{ Tasks, Holds int }
			err := r.peer.Raw(`SELECT (SELECT count(*) FROM tasks) AS tasks,
				(SELECT count(*) FROM ledger_holds WHERE ref_type='task') AS holds`).Scan(&state).Error
			want := int(posts.Load())
			if err != nil || wrong.Load() != 0 || state.Tasks != want || state.Holds != want {
				t.Fatalf("unexpected regional activity requests=%d rows=%+v global posts=%d err=%v", wrong.Load(), state, want, err)
			}
		})
	}
}
