package relay

import (
	"fmt"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/pricing"
)

func TestHostedImageResultValidity(t *testing.T) {
	r := &Relay{Now: time.Now}
	for _, test := range []struct{ vendor, success string }{
		{"doubao", `"data":[{"url":"https://cdn.invalid/frame.png"}]`},
		{"alibaba", `"output":{"choices":[{"message":{"content":[{"image":"https://cdn.invalid/frame.png"}]}}]}`},
	} {
		h := &hostedImage{vendor: test.vendor, n: 1}
		refusal := []byte(`{"finish_reason":"content_filter",` + test.success + "}")
		if result := r.hostedImageResult(t.Context(), h, refusal, false); result.count != 0 || result.state != "image_refused" {
			t.Errorf("%s counted a refused image", test.vendor)
		}
		for _, extra := range []string{`"status":"pending",`, `"task_status":"RUNNING",`, `"success":false,`, `"code":"failed",`, `"error":{},`, `"status":"failed","status":"completed",`,
			`"finished":false,`, `"model":"wrong",`, `"done":false,`} {
			raw := []byte("{" + extra + test.success + "}")
			result := r.hostedImageResult(t.Context(), h, raw, false)
			if result.count != 0 || result.state != "image_invalid" {
				t.Errorf("%s counted an invalid response %s", test.vendor, extra)
			}
		}
	}
}

func TestHostedImageResolutionPricing(t *testing.T) {
	rule := &pricing.BillingRule{BillingRule: "image_resolution_io", PricingTiers: `[{"resolution":"4k"},{"resolution":"1k"},{"resolution":"1.5k","enabled":false},{"resolution":"2K"}]`}
	for input, want := range map[string]string{
		"1K": "1k", "1024x1024": "1k", "1024x1025": "2K", "1536x1536": "2K", "1.5K": "2K",
		"2k": "2K", "2048x2048": "2K", "4096x1024": "2K", "1024x4096": "2K",
		"3K": "4k", "2048x2049": "4k", "4096x4096": "4k", "4K": "4k",
	} {
		host := &hostedImage{vendor: "doubao", fields: map[string]any{"size": input}, refs: 2}
		features := extractImageFeaturesFromMap(host.pricingInput(nil, rule), 3)
		if features.Resolution != want || features.Size != input || features.ImageRefCount == nil || *features.ImageRefCount != 2 {
			t.Errorf("resolution for %q: got %+v want tier %q", input, features, want)
		}
	}
}

func TestHostedImageReferences(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1/img", "http://169.254.169.254/a", "http://[::1]/a", "http://[::ffff:7f00:1]/img", "http://0x7f.0.0.1/a", "http://localhost./a", "http://127.1/frame", "http://.invalid/", "https://cdn.invalid:65536/a", "https://user:pw@cdn.invalid/a"} {
		if hostedImageURL(raw, false) {
			t.Errorf("expected invalid or local address to be refused: %s", raw)
		}
	}
	if !hostedImageURL("https://cdn.invalid/a", false) || !hostedImageURL("http://127.0.0.1:9000/frame", true) || hostedImageURL("http://169.254.169.254/a", true) {
		t.Error("incorrect media URL scope")
	}
}

func TestHostedImageCapabilities(t *testing.T) {
	for _, tc := range []struct {
		model, provider, vendor string
		n, refs                 int
		size                    string
		want                    bool
	}{
		{"doubao-seedream-4-5-251128", "volcengine", "doubao", 1, 1, "2048x2048", true},
		{"doubao-seedream-4-5-251128", "volcengine", "doubao", 1, 1, "1024x1024", false},
		{"doubao-seedream-4-0-250828", "modelark", "doubao", 1, 0, "1K", true},
		{"doubao-seedream-5-0-pro-260628", "modelark", "doubao", 1, 11, "1.5K", false},
		{"doubao-seedream-5-0-lite-260128", "modelark", "doubao", 1, 1, "3K", true},
		{"qwen-image-plus", "dashscope", "alibaba", 1, 1, "", false},
		{"qwen-image-plus", "dashscope", "alibaba", 1, 0, "1024x1024", true},
		{"qwen-image-plus", "dashscope", "alibaba", 1, 0, "8192x128", false},
		{"qwen-image-edit", "dashscope", "alibaba", 2, 1, "", false},
		{"qwen-image-edit-plus", "dashscope", "alibaba", 6, 3, "", true},
		{"qwen-image-edit-plus", "dashscope", "alibaba", 1, 0, "", false},
		{"qwen-image-edit-plus", "dashscope", "alibaba", 1, 4, "", false},
		{"qwen-image-2.0", "wan", "alibaba", 6, 0, "", true},
		{"qwen-image-3.0", "openai", "alibaba", 1, 1, "", false},
	} {
		t.Run(fmt.Sprintf("%s/%d/%d/%s", tc.model, tc.n, tc.refs, tc.size), func(t *testing.T) {
			h := &hostedImage{vendor: tc.vendor, n: tc.n, refs: tc.refs, fields: map[string]any{"size": tc.size}}
			if h.accepts(&Channel{Provider: tc.provider}, tc.model, nil) != tc.want {
				t.Fatal("wrong image capability")
			}
		})
	}
}

func TestHostedImagePerItemFailure(t *testing.T) {
	for _, tc := range []struct{ vendor, body string }{
		{"doubao", `{"data":[{"status":"pending","url":"https://cdn.invalid/a"}]}`},
		{"alibaba", `{"output":{"choices":[{"message":{"role":"user","content":[{"image":"https://cdn.invalid/a"}]}}]}}`},
		{"alibaba", `{"output":{"choices":[{"message":{"content":[{"error":{},"image":"https://cdn.invalid/a"}]}}]}}`},
		{"alibaba", `{"output":{"choices":[{"message":{"content":[{"image":"https://cdn.invalid/a"}],"error":{}}}]}}`},
	} {
		h := &hostedImage{vendor: tc.vendor, n: 1}
		if len(h.resultURLs([]byte(tc.body))) != 0 {
			t.Errorf("invalid %s result counted as output", tc.vendor)
		}
	}
}
