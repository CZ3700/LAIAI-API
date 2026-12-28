package task

import (
	"fmt"
	"strings"
	"testing"
)

// Item IDs are provider metadata. None of these addresses are fetched.
func TestM06ProviderOutputIdentity(t *testing.T) {
	for _, tc := range []struct {
		name              string
		adapter           Adaptor
		primary, envelope string
	}{
		{"vidu", viduTask{}, "video", `{"task_id":"job","state":"success","creations":[%s,%s]}`},
		{"kling", klingTask{}, "video", `{"data":{"task_id":"job","task_status":"succeed","task_result":{"videos":[%s,%s]}}}`},
		{"kling-v3", klingV3Task{}, "video", `{"task_id":"job","status":"success","outputs":[%s,%s]}`},
		{"suno", sunoTask{}, "audio", `{"task_id":"job","status":"success","data":[%s,%s]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := func(id, asset string) string {
				return fmt.Sprintf(`{"id":%s,"url":"https://media.invalid/%s","audio_url":"https://media.invalid/%s","cover_url":"https://media.invalid/%s-cover"}`, id, asset, asset, asset)
			}
			parse := func(a, b string) []Artifact {
				t.Helper()
				q, err := parseTaskQuery(tc.adapter, fixtureResp(200, fmt.Sprintf(tc.envelope, a, b)), "job")
				if err != nil || q.Status != "succeeded" || len(q.Artifacts) != 4 {
					t.Fatalf("invalid result: %d outputs, err=%v", len(q.Artifacts), err)
				}
				return q.Artifacts
			}
			const a, b = "9007199254740992", "9007199254740993"
			first := parse(item(a, "a"), item(b, "b"))
			next := parse(item(b, "new-b"), item(a, "new-a"))
			positions, ok := artifactOrdinals(first, next, tc.primary)
			if !ok || positions[1] != 2 || positions[2] != 1 || positions[3] != 4 || positions[4] != 3 {
				t.Fatalf("refresh must recognize the original item before renewing its URL: %v", positions)
			}
			swapped := append([]Artifact(nil), next...)
			swapped[3].PrimaryOrdinal = 1
			if _, ok := artifactOrdinals(first, swapped, tc.primary); ok {
				t.Fatal("accepted a cover for a different primary")
			}
			missing := strings.Replace(item(a, "new-a"), a, "null", 1)
			if _, ok := artifactOrdinals(first, parse(item(b, "new-b"), missing), tc.primary); ok {
				t.Fatal("accepted a replacement without its previous item identifier")
			}
		})
	}
}
