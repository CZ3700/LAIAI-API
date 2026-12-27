package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Both organizations can use both models. Selection of the durable workflow
// must not create the two unintended pairs of a Cartesian product.
func TestM01WorkflowOrganizationModels(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 60)
	keyB, org := seedUserWithCredit(t, r.app, "workflow-b@example.invalid", "5000")
	orgB := uint64(org)
	if orgB == r.org {
		t.Fatal("test organizations must differ")
	}
	const alternate = "seedance-alternate"
	reply, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "other", "provider": "volcengine", "base_url": ark.srv.URL, "api_key": "sk-upstream-secret", "models": []string{alternate},
	})
	if reply.Code != 201 {
		t.Fatalf("channel status %d", reply.Code)
	}
	reply, _ = r.app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{
		"model": alternate, "input_usd_per_1m": "0", "output_usd_per_1m": "10",
	})
	if reply.Code != 200 {
		t.Fatalf("pricing status %d", reply.Code)
	}
	apply := func(value string) {
		t.Helper()
		mediaSQL(t, r.db, `UPDATE ext_settings SET value=? WHERE name='media.workflow'`, value)
	}
	request := func(app *gin999, key, body, idem string, status int) string {
		t.Helper()
		var headers map[string]string
		if idem != "" {
			headers = map[string]string{"Idempotency-Key": idem}
		}
		w, out := mediaReq(app, "POST", mediaPath, key, body, headers)
		if w.Code != status {
			t.Fatalf("expected %d, received %d", status, w.Code)
		}
		id, _ := out["id"].(string)
		if (status == http.StatusAccepted) != (id != "") {
			t.Fatalf("unexpected task identity on HTTP %d", status)
		}
		return id
	}
	counts := func(calls, workflows int64) {
		t.Helper()
		var runs, tasks, holds int64
		for table, dst := range map[string]*int64{"task_runs": &runs, "tasks": &tasks, "ledger_holds": &holds} {
			if err := r.peer.Table(table).Count(dst).Error; err != nil {
				t.Fatal(err)
			}
		}
		if runs != workflows || tasks != calls || holds != calls || ark.submits.Load() != calls {
			t.Fatalf("sends=%d tasks=%d holds=%d workflows=%d", ark.submits.Load(), tasks, holds, runs)
		}
	}
	read := func(key, id string) {
		t.Helper()
		w, obj := mediaReq(r.other, "GET", mediaPath+"/"+id, key, "", nil)
		if w.Code != 200 || obj["id"] != id {
			t.Fatalf("recovery GET %d", w.Code)
		}
	}
	bodyB := strings.Replace(mediaBody, "seedance-test", alternate, 1)
	policy := fmt.Sprintf(`{"org_models":[
 {"org_id":%d,"model":"seedance-test","create_rpm":10,"timeout_seconds":900,"bind_seconds":120},
 {"org_id":%d,"model":%q,"create_rpm":20,"timeout_seconds":600,"bind_seconds":60}
 ]}`, r.org, orgB, alternate)
	apply(policy)
	request(r.app, r.key, bodyB, "out-of-scope", 422)
	request(r.other, keyB, mediaBody, "out-of-scope", 422)
	counts(0, 0)
	first := request(r.app, r.key, mediaBody, "shared", 202)
	second := request(r.other, keyB, bodyB, "shared", 202)
	if first == second {
		t.Fatal("organizations shared a task")
	}
	for id, gap := range map[string]int{first: 780, second: 540} {
		var got int
		if r.peer.Raw(`SELECT extract(epoch FROM deadline-bind_deadline)::integer FROM task_runs WHERE task_id=?`, id).Scan(&got).Error != nil || got != gap {
			t.Fatalf("wrong workflow deadlines: gap=%d want=%d", got, gap)
		}
	}
	counts(2, 2)
	// A bad selector blocks creates, without stranding a previous result.
	apply(strings.Replace(policy, "{", `{"org_ids":[1],`, 1))
	request(r.app, r.key, mediaBody, "invalid", 503)
	read(keyB, second)
	counts(2, 2)
	apply(`{"org_models":[]}`)
	read(r.key, first)
	if request(r.other, r.key, mediaBody, "shared", 202) != first || request(r.app, keyB, bodyB, "shared", 202) != second {
		t.Fatal("withdrawal lost a previous reservation")
	}
	request(r.app, r.key, strings.Replace(mediaBody, "sunset", "dawn", 1), "shared", 409)
	request(r.app, r.key, mediaBody, "new", 422)
	counts(2, 2)
	// Selection is not a grant. Each of the two off-diagonal requests is
	// still possible on the existing legacy path, without an idempotency key.
	apply(policy)
	request(r.app, r.key, bodyB, "", 202)
	request(r.other, keyB, mediaBody, "", 202)
	counts(4, 2)
	// The old selector remains a product when it is intentionally used.
	apply(fmt.Sprintf(`{"org_ids":[%d,%d],"models":{"seedance-test":{},%q:{}}}`, r.org, orgB, alternate))
	request(r.app, r.key, bodyB, "legacy-choice", 202)
	request(r.other, keyB, mediaBody, "legacy-choice", 202)
	counts(6, 4)
}
