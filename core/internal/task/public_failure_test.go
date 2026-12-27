package task

import "testing"

func TestM04PublicFailureReason(t *testing.T) {
	for _, public := range []string{"content policy violation", "content_policy", "quota exceeded", "video filtered", "submit rejected: invalid_input", "submit rejected: " + mjSensitiveWords} {
		if got := publicTaskFailure(public); got != public {
			t.Fatalf("lost documented failure %q", public)
		}
		for _, extra := range []string{"?ticket=private", "\nresponse details", " https://provider.invalid/private-id"} {
			if got := publicTaskFailure(public + extra); got != "upstream reported failure" {
				t.Fatalf("free text escaped after %s", public)
			}
		}
	}
	for _, raw := range []string{"", "private-operation", "{details}", "quota exceeded\ninput", "submit rejected: private"} {
		if got := publicTaskFailure(raw); got != "upstream reported failure" {
			t.Error("unrecognized reason is not public")
		}
	}
}
