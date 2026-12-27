package task

import (
	"errors"
	"strings"
	"testing"
)

func TestWorkflowScopeSelection(t *testing.T) {
	const policy = `{"pause_delivery":true,"org_models":[
 {"org_id":5,"model":"A","create_rpm":8,"timeout_seconds":600},
 {"org_id":5,"model":"a","create_rpm":2},
 {"org_id":6,"model":"B","create_rpm":3,"bind_seconds":180},
 {"org_id":7,"model":"A","create_rpm":11}
 ]}`
	for _, c := range []struct {
		org   uint64
		model string
		want  modelPolicy
	}{
		{5, "A", modelPolicy{CreateRPM: 8, TimeoutSec: 600}},
		{5, "a", modelPolicy{CreateRPM: 2}},
		{6, "B", modelPolicy{CreateRPM: 3, BindSec: 180}},
		{7, "A", modelPolicy{CreateRPM: 11}},
		{5, "B", modelPolicy{}}, {6, "A", modelPolicy{}}, {9, "A", modelPolicy{}},
	} {
		in := SubmitInput{OrgID: c.org, Model: c.model}
		p, err := policyForCreate([]byte(policy), &in)
		want := c.want.CreateRPM != 0
		if err != nil || !p.PauseDelivery || p.enabled(c.org, c.model) != want || p.Models[c.model] != c.want {
			t.Errorf("wrong pair %d/%s err=%v", c.org, c.model, err)
		}
		if len(p.Models) > 1 || len(p.OrgIDs) > 1 || !want && (len(p.Models) != 0 || len(p.OrgIDs) != 0) {
			t.Error("another organization's rule reached the submission")
		}
	}
	// The pre-existing global per-model rate hint is distinct from v2 selection.
	in := SubmitInput{OrgID: 6, Model: "A"}
	p, err := policyForCreate([]byte(`{"org_ids":[5],"models":{"A":{"create_rpm":4}}}`), &in)
	if err != nil || p.enabled(6, "A") || p.Models["A"].CreateRPM != 4 || !p.enabled(5, "A") {
		t.Fatal("existing selector changed")
	}
	p, err = policyForCreate([]byte(`{"org_ids":[],"models":{},"org_models":[{"org_id":6,"model":"A"}]}`), &in)
	if err != nil || !p.enabled(6, "A") {
		t.Fatal("explicit pair with defaults did not activate")
	}
}

func TestWorkflowScopeInvalid(t *testing.T) {
	const good = `{"org_id":5,"model":"A"}`
	in := SubmitInput{OrgID: 5, Model: "A"}
	for i, raw := range []string{
		`{"org_models":null}`, `{"org_models":{}}`,
		`{"org_models":[` + good + "," + good + `]}`,
		`{"org_ids":[5],"org_models":[]}`,
		`{"models":{"A":{}},"org_models":[]}`,
		`{"org_models":[` + good + `],"org_models":[]}`,
		`{"org_models":[{"model":"A","org_id":5,"ORG_ID":6}]}`,
		`{"org_models":[{"model":"A","org_id":0}]}`,
		`{"org_models":[{"model":"A","org_id":9223372036854775808}]}`,
		`{"org_models":[{"model":"A ","org_id":5}]}`,
		`{"org_models":[{"model":"","org_id":5}]}`,
		`{"org_models":[{"model":"A","org_id":5,"creat_rpm":1}]}`,
		`{"org_models":[{"model":"A","org_id":5,"create_rpm":-1}]}`,
		`{"org_models":[{"model":"A","org_id":5,"create_rpm":null}]}`,
		`{"org_models":[{"model":"A","org_id":5,"timeout_seconds":604801}]}`,
		`{"org_models":[` + good + `,{"org_id":6,"model":"B","bind_seconds":-1}]}`,
		`{"org_models":[],"padding":"` + strings.Repeat("a", 1<<20) + `"}`,
	} {
		p, err := policyForCreate([]byte(raw), &in)
		if !errors.Is(err, errUnavailable) || p.enabled(in.OrgID, in.Model) {
			t.Errorf("accepted invalid selector %d", i)
		}
	}
}
