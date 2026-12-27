package server

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// One silent 32x32 H.264 frame in an MP4 container. Keep the video valid so
// that rejecting a contradictory step cannot be attributed to invalid bytes.
const omniContractMP4 = "AAAAIGZ0eXBpc29tAAACAGlzb21pc28yYXZjMW1wNDEAAALxbW9vdgAAAGxtdmhkAAAAAAAAAAAAAAAAAAAD6AAAA+gAAQAA" +
	"AQAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAAABAAAAAAAAAAAAAAAAAABAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"AAAAAgAAAkB0cmFrAAAAXHRraGQAAAADAAAAAAAAAAAAAAABAAAAAAAAA+gAAAAAAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAA" +
	"AAAAAAABAAAAAAAAAAAAAAAAAABAAAAAACAAAAAgAAAAAAAkZWR0cwAAABxlbHN0AAAAAAAAAAEAAAPoAAAAAAABAAAAAAG4" +
	"bWRpYQAAACBtZGhkAAAAAAAAAAAAAAAAAABAAAAAQABVxAAAAAAALWhkbHIAAAAAAAAAAHZpZGUAAAAAAAAAAAAAAABWaWRl" +
	"b0hhbmRsZXIAAAABY21pbmYAAAAUdm1oZAAAAAEAAAAAAAAAAAAAACRkaW5mAAAAHGRyZWYAAAAAAAAAAQAAAAx1cmwgAAAA" +
	"AQAAASNzdGJsAAAAv3N0c2QAAAAAAAAAAQAAAK9hdmMxAAAAAAAAAAEAAAAAAAAAAAAAAAAAAAAAACAAIABIAAAASAAAAAAA" +
	"AAABDExhdmMgbGlieDI2NAAAAAAAAAAAAAAAAAAAAAAAAAAAGP//AAAANWF2Y0MBZAAK/+EAGGdkAAqs2UlsBEAAAAMAQAAA" +
	"AwCDxIllgAEABmjr48siwP34+AAAAAAQcGFzcAAAAAEAAAABAAAAFGJ0cnQAAAAAAAAA+AAAAAAAAAAYc3R0cwAAAAAAAAAB" +
	"AAAAAQAAQAAAAAAcc3RzYwAAAAAAAAABAAAAAQAAAAEAAAABAAAAFHN0c3oAAAAAAAAAHwAAAAEAAAAUc3RjbwAAAAAAAAAB" +
	"AAADIQAAAD11ZHRhAAAANW1ldGEAAAAAAAAAIWhkbHIAAAAAAAAAAG1kaXJhcHBsAAAAAAAAAAAAAAAACGlsc3QAAAAIZnJl" +
	"ZQAAACdtZGF0AAAAG2WIhAAV//7sz34FNyA8i/WUCHS1bnXje6EP/w=="

func omniContractGateway(t *testing.T, up *httptest.Server) (*mediaRig, *gin999) {
	t.Helper()
	r := newMediaRig(t, up.URL, 100)
	setupMediaProvider(t, r, "volcengine")
	enableCreative(t, r, up.URL+"/edge/v1", "vertex", omniModel)
	sa := cloudServiceAccount(t, up.URL+"/token")
	replaceMediaAccount(t, r, "vertex", strings.Replace(sa, "us-east5|", "global|", 1))
	gateway := mediaServer(t, r.db, "gateway")
	enableHostMedia(t, gateway, omniRules)
	return r, gateway
}

func TestE05VertexOmniExactNumbers(t *testing.T) {
	var requests atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/token" {
			fmt.Fprint(w, `{"access_token":"synthetic-omni","expires_in":3600}`)
			return
		}
		w.WriteHeader(400)
	}))
	defer up.Close()
	r, gateway := omniContractGateway(t, up)
	for _, tc := range []struct{ path, body string }{
		{mediaPath, strings.Replace(omniVideos, `"15"`, `15.000000000000000001`, 1)},
		{"/v1/responses", strings.Replace(omniResponses, `"seed":0`, `"seed":4294967295.0000000001`, 1)},
	} {
		before, sent := hostLedger(t, r), requests.Load()
		w, _ := mediaReq(gateway, "POST", tc.path, r.key, tc.body, nil)
		after := hostLedger(t, r)
		if w.Code != 400 && w.Code != 422 || requests.Load() != sent || after != before {
			t.Errorf("%s rounded a non-integer control HTTP=%d upstream=%d holds=%d", tc.path, w.Code, requests.Load()-sent, after.Releases-before.Releases)
		}
	}
}

func TestE05VertexOmniReceiptConflicts(t *testing.T) {
	for _, tc := range []struct {
		name, create, poll, step, part string
	}{
		{name: "wrong_create_model", create: `"model":"foreign-model",`},
		{name: "create_errors", create: `"errors":[{"message":"failed"}],`},
		{name: "wrong_poll_model", poll: `"model":"foreign-model",`},
		{name: "failed_step", step: `"status":"failed","error":{"message":"failed"},`},
		{name: "failed_part", part: `"status":"failed","error":{"message":"failed"},`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts, polls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == "POST" && req.URL.Path == "/token":
					fmt.Fprint(w, `{"access_token":"synthetic-omni","expires_in":3600}`)
				case req.Method == "POST" && req.URL.Path == omniPath:
					posts.Add(1)
					fmt.Fprintf(w, `{"id":"int_a",%s"status":"in_progress"}`, tc.create)
				case req.Method == "GET" && req.URL.Path == omniPath+"/int_a":
					poll, step, part := tc.poll, tc.step, tc.part
					if polls.Add(1) > 1 {
						// The same operation and bytes can settle once the
						// provider returns an unambiguous completed result.
						poll, step, part = "", "", ""
					}
					fmt.Fprintf(w, `{"id":"int_a",%s"status":"completed","steps":[{%s"type":"model_output","content":[{%s"type":"video","mime_type":"video/mp4","data":%q}]}]}`, poll, step, part, omniContractMP4)
				default:
					t.Error("unexpected Vertex request")
					w.WriteHeader(404)
				}
			}))
			defer up.Close()
			r, gateway := omniContractGateway(t, up)
			w, out := mediaReq(gateway, "POST", mediaPath, r.key, omniVideos, nil)
			id, _ := out["id"].(string)
			if w.Code != 200 || id == "" || posts.Load() != 1 {
				t.Fatalf("expected one task HTTP=%d posts=%d", w.Code, posts.Load())
			}
			poll := func() {
				mediaSQL(t, r.peer, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
				r.other.srv.taskService.PollOnce(t.Context())
			}
			if tc.create == "" {
				poll()
			}
			var state struct {
				Phase, Confirmation string
				Held                bool
			}
			err := r.peer.Raw(`SELECT r.phase,s.confirmation,h.status=0 AND h.captured_amount=0 AND t.cost_usd=0 AS held
				FROM tasks t JOIN task_runs r USING(task_id) JOIN task_steps s USING(task_id)
				JOIN ledger_holds h ON h.id=t.hold_id WHERE t.task_id=?`, id).Scan(&state).Error
			if err != nil || !state.Held || state.Phase == "terminal" {
				t.Fatalf("contradictory receipt settled %+v err=%v", state, err)
			}
			if tc.create != "" {
				if state.Phase != "confirming" || state.Confirmation != "unknown" || w.Header().Get("Retry-After") == "" || polls.Load() != 0 ||
					out["phase"] != "confirming" || out["reason_code"] != "acceptance_unknown" {
					t.Fatalf("ambiguous create bound %+v", state)
				}
				return
			}
			if polls.Load() != 1 {
				t.Fatal("first receipt was not checked")
			}
			poll()
			assertTerminal(t, r, id, "succeeded")
			clip, err := base64.StdEncoding.DecodeString(omniContractMP4)
			w, _ = mediaReq(r.other, "GET", mediaPath+"/"+id+"/content", r.key, "", nil)
			totals := hostLedger(t, r)
			if err != nil || w.Code != 200 || w.Body.String() != string(clip) || posts.Load() != 1 || totals.Captures != 1 || totals.Releases != 0 {
				t.Fatalf("recovery HTTP=%d posts=%d ledger=%+v", w.Code, posts.Load(), totals)
			}
		})
	}
}
