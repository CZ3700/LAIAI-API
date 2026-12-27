package task

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func veoOperationFixture(provider string) *nativeVeoTask {
	const model = "veo-3.1-generate-001"
	resource, base := "models/"+model, "https://fixture.invalid/v1beta"
	if provider == "vertex" {
		resource, base = "projects/fixture/locations/us-east5/publishers/google/models/"+model, "https://fixture.invalid/v1"
	}
	return &nativeVeoTask{channel: &relay.Channel{Provider: provider}, model: model, operation: resource + "/operations/test-1", target: relay.VeoTarget{Resource: resource, BaseURL: base}}
}

func TestVeoOperationProof(t *testing.T) {
	for _, provider := range []string{"veo", "vertex"} {
		t.Run(provider, func(t *testing.T) {
			a := veoOperationFixture(provider)
			name := fmt.Sprintf(`{"name":%q`, a.operation)
			for _, bad := range []string{
				`{"name":"other","done":true,"error":{"code":13}}`,
				name + `,"name":"duplicate"}`,
				name + `,"done":true}{}`,
				name + `,"done":"true","error":{"message":"malformed"}}`,
				name + `,"done":false,"error":{"code":13}}`,
				name + `,"done":true,"error":{"code":13},"response":{}}`,
				name + `,"done":true,"error":{}}`,
				name + `,"done":true,"response":{"videos":[{"mimeType":"video/mp4"}]}}`,
				name + `,"done":true,"response":{"videos":[{"mimeType":"video/mp4","bytesBase64Encoded":"bad"}]}}`,
				name + `,"done":true,"response":{"videos":[{"mimeType":"video/mp4","bytesBase64Encoded":"YQ==","gcsUri":"gs://external"}]}}`,
				name + `,"done":true,"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":"https://external.invalid/v1beta/files/q:download"}}]}}}`,
			} {
				if result, err := a.ParseQuery(fixtureResp(200, bad)); err == nil || result.Status != "" {
					t.Errorf("malformed proof accepted: %s as %s", bad, result.Status)
				}
			}
			for _, suffix := range []string{`}`, `,"done":false}`} {
				if result, err := a.ParseQuery(fixtureResp(200, name+suffix)); err != nil || result.Status != StatusRunning {
					t.Errorf("pending receipt rejected: %v", err)
				}
			}
			filtered := `{"raiMediaFilteredCount":1}`
			if provider == "veo" {
				filtered = `{"generateVideoResponse":` + filtered + `}`
			}
			if result, err := a.ParseQuery(fixtureResp(200, name+`,"done":true,"response":`+filtered+`}`)); err != nil || result.Status != StatusFailed {
				t.Errorf("missing filtered outcome: %v", err)
			}
			for _, badID := range []string{"", "..", "x/y", "x?alt", "x%2Ffile", "x#file", strings.Repeat("x", 257)} {
				if _, err := a.ParseSubmit(fixtureResp(200, fmt.Sprintf(`{"name":"%s/operations/%s"}`, a.target.Resource, badID))); err == nil {
					t.Errorf("accepted non-local id: %q", badID)
				}
			}
		})
	}
}

func TestVeoOperationFile(t *testing.T) {
	a := veoOperationFixture("veo")
	canonical := a.target.BaseURL + "/files/demo:download?alt=media"
	if got, ok := a.fileRef(canonical + "&key=upstream&access_token=secret"); !ok || got != canonical {
		t.Fatal("query credentials retained")
	}
	for _, bad := range []string{
		"https://other.invalid/v1beta/files/demo:download", "http://fixture.invalid/v1beta/files/demo:download",
		"https://fixture.invalid:8443/v1beta/files/demo:download", "https://user@fixture.invalid/v1beta/files/demo:download",
		a.target.BaseURL + "/files/../other:download", canonical + "#frag", a.target.BaseURL + "/files/%2F:download",
		a.target.BaseURL + "/files/secret", a.target.BaseURL + "/bad/files/demo:download",
	} {
		if _, ok := a.fileRef(bad); ok {
			t.Errorf("accepted wrong file %q", bad)
		}
	}
}

func TestVeoOperationBase64(t *testing.T) {
	for _, encoded := range []string{"", "AB==", "AAAA\n", "QA=", "AA==AA==", strings.Repeat("A", 1020) + "AA==AA=="} {
		if validMediaBase64(encoded) {
			t.Errorf("accepted invalid base64 of length %d", len(encoded))
		}
	}
	for _, encoded := range []string{"QA==", "YWI=", strings.Repeat("A", 4096)} {
		if !validMediaBase64(encoded) {
			t.Errorf("rejected valid base64 of length %d", len(encoded))
		}
	}
}

// Generate a long, valid JSON suffix without retaining a full clip in the test.
type veoJSONPadding struct{ read int64 }

func (p *veoJSONPadding) Read(buf []byte) (int, error) {
	for i := range buf {
		buf[i] = ' '
	}
	p.read += int64(len(buf))
	return len(buf), nil
}
func TestVeoOperationLimit(t *testing.T) {
	if maxVertexOperationBytes != 64<<20 {
		t.Fatal("unexpected operation limit")
	}
	for _, size := range []int64{maxVertexOperationBytes, maxVertexOperationBytes + 1} {
		pad := new(veoJSONPadding)
		resp := fixtureResp(200, "")
		resp.ContentLength = -1
		resp.Body = io.NopCloser(io.MultiReader(strings.NewReader("{}"), io.LimitReader(pad, size-2)))
		_, err := readVideoOperation(resp, true)
		if (err == nil) != (size == maxVertexOperationBytes) || pad.read+2 > maxVertexOperationBytes+1 {
			t.Fatalf("size=%d read=%d err=%v", size, pad.read, err)
		}
	}
	resp := fixtureResp(200, "{}")
	resp.ContentLength = maxVertexOperationBytes + 1
	if _, err := readVideoOperation(resp, true); err == nil {
		t.Fatal("oversize Content-Length accepted")
	}
}

func TestVeoOperationMetadataBudget(t *testing.T) {
	// A single clip can be large. Unrelated nested metadata must not turn
	// the wire allowance into millions of decoded objects.
	a := veoOperationFixture("vertex")
	raw := fmt.Sprintf(`{"name":%q,"done":true,"metadata":[%s{}],"response":{"videos":[{"mimeType":"video/mp4","bytesBase64Encoded":"YQ=="}]}}`, a.operation, strings.Repeat("{},", 5000))
	if result, err := a.ParseQuery(fixtureResp(200, raw)); err == nil || result.Status != "" {
		t.Fatal("excessive operation metadata was accepted")
	}
}
