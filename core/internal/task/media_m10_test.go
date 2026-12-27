package task

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestM10Duration(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         float64
	}{
		{"seconds", `,"duration":15.5`, 15.5},
		{"milliseconds", `,"duration_ms":15500`, 15.5},
		{"equivalent", `,"duration":"15.500","duration_ms":15500`, 15.5},
		{"conflicting fields", `,"duration":15.5,"duration_ms":20000`, 0},
		{"missing", "", 0},
		{"zero", `,"duration":0`, 0},
		{"negative", `,"duration":-1`, 0},
		{"invalid ms", `,"duration_ms":0.01`, 0},
		{"not finite", `,"duration":"Inf"`, 0},
		{"overflow", `,"duration":1e50`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"status":"succeeded","result":{"video_url":"https://example.invalid/a.mp4"%s}}`, tc.fields)
			resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}
			defer resp.Body.Close()
			got, err := (volcMediaEnhanceTask{}).ParseQuery(resp)
			if err != nil || got.Status != StatusSucceeded || got.Duration != tc.want || (got.DurationSource == "provider") != (tc.want > 0) {
				t.Fatalf("duration=%v source=%q expected=%v err=%v", got.Duration, got.DurationSource, tc.want, err)
			}
		})
	}
}

func TestMediaErrorLabels(t *testing.T) {
	for _, err := range []error{
		errors.New("vendor failed to read /private-input?access=secret"),
		fmt.Errorf("backfill SQL detail: %w", errors.New("private-input")),
	} {
		if got := summarizeSubmitErr(err); got != "task submit failed" {
			t.Errorf("unbounded diagnostic %q", got)
		}
	}
}
