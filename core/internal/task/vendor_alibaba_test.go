package task

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestE05VendorAlibabaReceipt(t *testing.T) {
	ad := aliTask{image: true}
	ch := chBase("https://dashscope.example/compatible-mode/v1")
	fwd := &forward.ResolvedForward{TargetType: "dashscope_image", UpstreamPath: relay.DashScopeImage}
	ctx := relay.WithVendorIngress(context.Background(), "alibaba", "dashscope")
	for _, id := range []string{"other/123", "..", "a?secret=hidden", "abc#frag", "escaped%2F123", "two words"} {
		res := fixtureResp(200, fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"PENDING"}}`, id))
		res.Request, _ = http.NewRequestWithContext(ctx, "POST", ch.BaseURL, nil)
		if got, err := ad.ParseSubmit(res); err == nil || got != "" {
			t.Error("accepted invalid remote identity")
		}
		if _, err := ad.QueryRequestWithForward(ctx, ch, fwd, "auth", id); err == nil {
			t.Error("assembled a path from an invalid remote identity")
		}
	}
	for _, bad := range []string{
		`"results":[{"url":"https://a.invalid/1"}],"choices":[{}]`,
		`"results":[{"code":"err","message":"filtered"}]`,
		`"results":[{"url":"https://user:secret@a.invalid/1"}]`,
		`"choices":[{"message":{"content":[{"image":"https://a.invalid/1"},{"text":"https://a.invalid/1?sig=secret"}]}}]`,
		`"choices":[{"message":{"content":[{"image":"https://a.invalid/1"},{"text":"private-task"}]}}]`,
		`"choices":[{"message":{"content":[{"image":"https://a.invalid/1"},{"file":"private-location"}]}}]`,
		`"finished":false,"choices":[{"message":{"content":[{"image":"https://a.invalid/1"}]}}]`,
	} {
		body := `{"output":{"task_id":"private-task","task_status":"SUCCEEDED",` + bad + `}}`
		if _, err := ad.ParseQueryFor(fixtureResp(200, body), "private-task"); err == nil {
			t.Error("accepted malformed or private result")
		}
	}
}
