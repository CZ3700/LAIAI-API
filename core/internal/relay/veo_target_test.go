package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const targetVeoModel = "veo-3.1-generate-001"

func TestVeoTargetManagedGrant(t *testing.T) {
	a, b, clock := leaseFixtures(t)
	raw, _ := testSAJSON(t, "")
	secret := "us-central1|" + raw
	ch, slot := enrollFixture(t, a, "vertex", secret, CredentialVertex, "my-proj", 0)
	var calls atomic.Int32
	a.exchange = func(context.Context, *gcpServiceAccount, time.Time) (string, int64, error) {
		return fmt.Sprintf("synthetic-%d", calls.Add(1)), 30, nil
	}
	oldClient := gcpTokenHTTPClient
	gcpTokenHTTPClient = &http.Client{Transport: isolationRoundTripper(func(*http.Request) (*http.Response, error) {
		t.Error("managed grant fell back to unmanaged token exchange")
		return nil, errors.New("unexpected unmanaged exchange")
	})}
	t.Cleanup(func() { gcpTokenHTTPClient = oldClient })
	validate := func(ctx context.Context) error {
		return a.validate(ctx, ch, 7, slot.CredentialID, "m", ch.CredentialEnc)
	}
	acquire := func(n int32) context.Context {
		t.Helper()
		ctx, target, err := a.AuthorizeVeo(t.Context(), ch, slot.CredentialID, secret, targetVeoModel)
		if err != nil || validate(ctx) != nil || calls.Load() != n {
			t.Fatalf("expected valid grant %d (calls=%d): %v", n, calls.Load(), err)
		}
		if target.BaseURL != ch.BaseURL+"/v1" || target.Resource != "projects/my-proj/locations/us-central1/publishers/google/models/"+targetVeoModel {
			t.Fatal("wrong physical Vertex target")
		}
		req := httptest.NewRequest("POST", target.BaseURL+"/"+target.Resource+":predictLongRunning", nil)
		target.Authorize(req)
		if req.Header.Get("Authorization") != fmt.Sprintf("Bearer synthetic-%d", n) || req.Header.Get("X-Goog-Api-Key") != "" || req.Header.Get("X-Goog-User-Project") != "my-proj" {
			t.Fatal("wrong outbound grant")
		}
		return ctx
	}
	old := acquire(1)
	acquire(1)
	clock.Add(30)
	if validate(old) == nil {
		t.Fatal("expired grant survived dispatch validation")
	}
	fresh := acquire(2)
	if validate(old) == nil {
		t.Fatal("old grant inherited a newer version")
	}
	state, err := b.State(t.Context(), slot)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.ChangeState(t.Context(), slot, state.Version, "paused"); err != nil {
		t.Fatal(err)
	}
	if validate(fresh) == nil {
		t.Fatal("paused grant survived dispatch validation")
	}
	if _, _, err := a.AuthorizeVeo(t.Context(), ch, slot.CredentialID, secret, targetVeoModel); err == nil || calls.Load() != 2 {
		t.Fatal("paused credential issued another grant")
	}
}

func TestVeoTargetOrigin(t *testing.T) {
	for _, base := range []string{"https://fixture.invalid", "https://fixture.invalid/", "https://fixture.invalid/v1/", "https://fixture.invalid/v1beta/"} {
		ch := &Channel{Provider: "veo", BaseURL: base}
		_, target, err := (*CredentialManager)(nil).AuthorizeVeo(t.Context(), ch, 0, "synthetic", targetVeoModel)
		if err != nil || target.BaseURL != "https://fixture.invalid/v1beta" || target.Resource != "models/"+targetVeoModel {
			t.Errorf("wrong Google endpoint for %s: %v", base, err)
		}
	}
	for _, base := range []string{"", "https://", "https://fixture.invalid?bad", "https://user@fixture.invalid", "https://fixture.invalid/#frag", "https://fixture.invalid/%2e%2e", "https://fixture.invalid/../elsewhere", "https://fixture.invalid//bad", "https://fixture.invalid/some path"} {
		if (&Channel{Provider: "veo", BaseURL: base}).AllowsVeo(targetVeoModel) {
			t.Errorf("accepted invalid endpoint %q", base)
		}
	}
	for _, provider := range []string{"veo", "vertex"} {
		if (&Channel{Provider: provider, BaseURL: "https://fixture.invalid", OwnerOrgID: 1}).AllowsVeo(targetVeoModel) {
			t.Errorf("accepted disallowed BYOK provider %s", provider)
		}
	}
}
