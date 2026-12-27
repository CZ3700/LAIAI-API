package task

import "testing"

func TestMediaHostsConfiguration(t *testing.T) {
	const valid = `{"model":"clip","vendor":"google","operations":["video","responses"]}`
	for _, raw := range []string{"", "  ", "[]", "[" + valid + "]"} {
		m, err := ParseMediaHosts(raw)
		if err != nil || m.vendor("clip", "responses") != "" && m.vendor("clip", "responses") != "google" {
			t.Fatalf("valid mapping %q %v", raw, err)
		}
	}
	for _, raw := range []string{
		"null", "{}", "[" + valid + "," + valid + "]", "[" + valid + "] {}",
		`[{"model":"a","vendor":"xai","operations":["video","video"]}]`,
		`[{"model":"clip","vendor":"xai","operations":["sync"]}]`,
		`[{"model":"*","vendor":"sora","operations":["video"]}]`,
		`[{"model":"a","vendor":"sunoapi","operations":["video"]}]`,
		`[{"model":"a","vendor":"google","operations":[]}]`,
		`[{"model":"a","vendor":"custom","operations":["video"]}]`,
		`[{"model":"a","vendor":"kling","operations":["video"],"ignored":true}]`,
		`[{"model":"a","model":"b","vendor":"kling","operations":["video"]}]`,
	} {
		if _, err := ParseMediaHosts(raw); err == nil {
			t.Errorf("unexpected mapping: %s", raw)
		}
	}
	m, _ := ParseMediaHosts("[" + valid + "]")
	if m.vendor("clip", "responses") != "google" || m.vendor("clip", "video") != "google" || m.vendor("CLIP", "responses") != "" || m.vendor("clip-x", "video") != "" {
		t.Fatal("host registration must be exact")
	}
}
