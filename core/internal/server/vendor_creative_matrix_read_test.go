package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type creativeView struct {
	ID, Status, Phase, Progress string
	ImageURL, VideoURL          string
	FailReason, Platform        string
	TaskID                      string `json:"task_id"`
	Failure                     string `json:"fail_reason"`
	Properties                  struct{ FinalPrompt string }
	VideoURLs                   []struct{ URL string }
	Buttons                     []struct{ CustomID string }
	Data                        []struct {
		ID, Text, Title string
		Audio           string `json:"audio_url"`
		Cover           string `json:"image_url"`
	}
}

func parseCreativeViews(t *testing.T, raw []byte, suno, batch bool) []creativeView {
	t.Helper()
	if suno {
		var envelope struct {
			Code string
			Data json.RawMessage
		}
		if json.Unmarshal(raw, &envelope) != nil || envelope.Code != "success" {
			t.Fatal("missing Suno query envelope")
		}
		raw = envelope.Data
	}
	if batch {
		var views []creativeView
		if json.Unmarshal(raw, &views) != nil || views == nil {
			t.Fatal("expected a task array")
		}
		return views
	}
	var view creativeView
	if json.Unmarshal(raw, &view) != nil {
		t.Fatal("expected a task object")
	}
	return []creativeView{view}
}

func (v creativeView) check(t *testing.T, suno bool, id, state string) {
	t.Helper()
	got, reason := v.ID, v.FailReason
	if suno {
		got, reason = v.TaskID, v.Failure
		if v.Platform != "sunoapi" {
			t.Fatal("missing Suno platform")
		}
	}
	if got != id || v.Phase != "terminal" || v.Status != state {
		t.Fatalf("expected %s terminal task, got %s/%s, identity matched=%t", state, v.Phase, v.Status, got == id)
	}
	if state == "SUCCESS" && (v.Progress != "100%" || reason != "") {
		t.Fatal("incomplete success")
	}
	if state == "FAILURE" && (reason != "task failed" || v.ImageURL != "" || v.VideoURL != "" || len(v.Data) != 0 || v.Progress == "100%") {
		t.Fatal("failed task exposed content or unfiltered diagnostics")
	}
}

func creativeFetch(root, id string) string {
	if root == "/suno/" {
		return root + "fetch/" + id
	}
	return root + "task/" + id + "/fetch"
}

func (m *creativeMatrix) hidden(t *testing.T, method, path, body, key, id string, batch bool) {
	t.Helper()
	suno := strings.HasPrefix(path, "/suno/")
	status := 404
	if batch {
		status = 200
	}
	raw := m.request(t, method, path, body, key, "", status)
	if strings.Contains(string(raw), id) || strings.Contains(string(raw), "/artifacts/") {
		t.Fatalf("scope leak %s", path)
	}
	switch {
	case batch:
		if len(parseCreativeViews(t, raw, suno, true)) != 0 {
			t.Fatal("batch leaked a task")
		}
	case suno:
		checkSunoRefusal(t, raw, "not_found")
	default:
		checkCreativeError(t, raw, "")
	}
}

func (m *creativeMatrix) checkDelivery(t *testing.T, root, model, id string) {
	t.Helper()
	path := creativeFetch(root, id)
	for _, key := range []string{m.otherKey, m.foreign} {
		m.hidden(t, "GET", path, "", key, id, false)
	}
	if root != "/suno/" {
		otherMode := "/mj/"
		if root == otherMode {
			otherMode = "/fast/mj/"
		}
		m.hidden(t, "GET", creativeFetch(otherMode, id), "", m.key, id, false)
	}
	raw := m.request(t, "GET", path, "", m.key, "", 200)
	v := parseCreativeViews(t, raw, root == "/suno/", false)[0]
	v.check(t, root == "/suno/", id, "SUCCESS")
	content := func(n int) string { return fmt.Sprintf("/v1/tasks/%s/artifacts/%d/content", id, n) }
	switch model {
	case "suno_music":
		if len(v.Data) != 2 || v.Data[0].ID != id+"-1" || v.Data[1].ID != id+"-2" ||
			v.Data[0].Audio != content(1) || v.Data[1].Audio != content(2) || v.Data[0].Cover != content(3) || v.Data[1].Cover != "" {
			t.Fatal("invalid Suno artifact identity or order")
		}
	case "suno_lyrics":
		if len(v.Data) != 1 || v.Data[0].Text != "test-marker" || v.Data[0].Title != "marker-title" || v.Data[0].Audio != "" {
			t.Fatal("missing Suno text marker")
		}
	case "mj_shorten", "mj_describe":
		if v.Properties.FinalPrompt != "test-marker" || v.ImageURL != "" {
			t.Fatal("missing MJ text marker")
		}
	case "mj_video":
		if v.ImageURL != "" || v.VideoURL != content(1) || len(v.VideoURLs) != 2 || v.VideoURLs[0].URL != content(1) || v.VideoURLs[1].URL != content(2) {
			t.Fatal("invalid MJ video references")
		}
	default:
		if v.ImageURL != content(1) {
			t.Fatal("invalid MJ image reference")
		}
		if model == "mj_imagine" && (len(v.Buttons) != 1 || v.Buttons[0].CustomID != "MJ::JOB::upsample::2::"+id) {
			t.Fatal("invalid platform button")
		}
	}
}

func (m *creativeMatrix) queries(t *testing.T, root string, jobs creativeJobs, otherFamily string) {
	t.Helper()
	suno := root == "/suno/"
	for _, batch := range []bool{false, true} {
		method, path := "GET", creativeFetch(root, ":id")
		if suno {
			path = root + "fetch/:task_id"
		}
		if batch {
			method, path = "POST", root+"task/list-by-condition"
			if suno {
				path = root + "fetch"
			}
		}
		target := func(id string) (string, string) {
			if batch {
				return path, fmt.Sprintf(`{"ids":[%q]}`, id)
			}
			return creativeFetch(root, id), ""
		}
		p, body := target(jobs.primary)
		before := m.effects(t)
		checkCreativeError(t, m.request(t, method, p, body, "", "", 401), "missing api key")
		for _, key := range []string{m.otherKey, m.foreign} {
			m.hidden(t, method, p, body, key, jobs.primary, batch)
		}
		m.record(t, before, creativeObservation{method, path, "unauthorized", 401, "missing_key", creativeEffects{}})

		// Read-only routes have no candidate selection. The owner has an
		// existing task of the other provider, unavailable to this dialect.
		before = m.effects(t)
		p, body = target(otherFamily)
		m.hidden(t, method, p, body, m.key, otherFamily, batch)
		status, reason := 404, "wrong_provider"
		if batch {
			status, reason = 200, "wrong_provider_filtered"
		}
		m.record(t, before, creativeObservation{method, path, "unsupported", status, reason, creativeEffects{}})

		for _, tc := range []struct{ name, id, state string }{
			{"success", jobs.primary, "SUCCESS"}, {"upstream_failure", jobs.failed, "FAILURE"},
		} {
			before = m.effects(t)
			p, body = target(tc.id)
			if batch {
				body = fmt.Sprintf(`{"ids":[%q,%q,"missing"]}`, otherFamily, tc.id)
			}
			raw := m.request(t, method, p, body, m.key, "", 200)
			rows := parseCreativeViews(t, raw, suno, batch)
			if len(rows) != 1 || strings.Contains(string(raw), otherFamily) {
				t.Fatal("missing or excess task")
			}
			rows[0].check(t, suno, tc.id, tc.state)
			if tc.state == "SUCCESS" && (suno && len(rows[0].Data) != 2 || !suno && rows[0].ImageURL != "/v1/tasks/"+tc.id+"/artifacts/1/content") {
				t.Fatal("missing success references")
			}
			m.record(t, before, creativeObservation{method, path, tc.name, 200, "stored_" + tc.state, creativeEffects{}})
		}
	}
	if !suno {
		m.externalRead(t, root+"image/:id", jobs, "/fixture/"+jobs.remote, "test-marker")
		m.externalRead(t, root+"task/:id/image-seed", jobs, root+"task/"+jobs.remote+"/image-seed", `{"code":1,"description":"success","result":"4294967295"}`)
	}
}

func (m *creativeMatrix) externalRead(t *testing.T, path string, jobs creativeJobs, upPath, reply string) {
	t.Helper()
	p := strings.ReplaceAll(path, ":id", jobs.primary)
	before := m.effects(t)
	checkCreativeError(t, m.request(t, "GET", p, "", "", "", 401), "missing api key")
	for _, key := range []string{m.otherKey, m.foreign} {
		m.hidden(t, "GET", p, "", key, jobs.primary, false)
	}
	m.record(t, before, creativeObservation{"GET", path, "unauthorized", 401, "missing_key", creativeEffects{}})

	before = m.effects(t)
	m.hidden(t, "GET", strings.ReplaceAll(path, ":id", jobs.text), "", m.key, jobs.text, false)
	m.record(t, before, creativeObservation{"GET", path, "unsupported", 404, "no_image", creativeEffects{}})

	before = m.effects(t)
	m.origin.next.Store(&creativeExchange{"read", "GET", upPath, "", reply, 200})
	raw := m.request(t, "GET", p, "", m.key, "", 200)
	result := "text_marker"
	if strings.HasSuffix(path, "image-seed") {
		out := creativeJSON(t, raw)
		if out["code"] != float64(1) || out["result"] != "4294967295" {
			t.Fatal("bad seed")
		}
		result = "code_1"
	} else if string(raw) != "test-marker" {
		t.Fatal("bad image placeholder")
	}
	m.record(t, before, creativeObservation{"GET", path, "success", 200, result, creativeEffects{Reads: 1}})

	before = m.effects(t)
	m.origin.next.Store(&creativeExchange{"read", "GET", upPath, "", `{"message":"private-error"}`, 503})
	checkCreativeError(t, m.request(t, "GET", p, "", m.key, "", 502), "")
	m.record(t, before, creativeObservation{"GET", path, "upstream_failure", 502, "upstream_503", creativeEffects{Reads: 1}})
}
