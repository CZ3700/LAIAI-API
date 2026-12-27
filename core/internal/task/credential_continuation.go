package task

import (
	"context"
	"net/http"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// Some legacy result fetchers own the HTTP call. Check the authority inside
// their transport so that a second hop cannot outlive a revoked first hop.
type taskCredentialTransport struct {
	base       http.RoundTripper
	service    *Service
	channel    *relay.Channel
	orgID, id  uint64
	model, enc string
	media      bool
}

func (t taskCredentialTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	if err := t.service.validateDispatchCredential(ctx, t.channel, t.orgID, t.id, t.model, t.enc); err != nil {
		return nil, relay.ErrCredentialUnavailable
	}
	resp, err := t.base.RoundTrip(req)
	if !t.media || t.channel.AuthorizesMediaResponse(req) {
		t.service.recordCredentialResponse(ctx, t.channel, t.id, t.model, t.enc, resp)
	}
	return resp, err
}

func (s *Service) credentialClient(ch *relay.Channel, orgID, id uint64, model, enc string) *http.Client {
	client := *s.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s.guardTaskClient(&client, ch, orgID, id, model, enc, false)
	return &client
}

// The supplied client belongs to this operation. Preserve its existing
// transport and redirect policy, especially the cross-origin media guard.
func (s *Service) guardTaskClient(client *http.Client, ch *relay.Channel, orgID, id uint64, model, enc string, media bool) {
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = taskCredentialTransport{base: base, service: s, channel: ch, orgID: orgID, id: id, model: model, enc: enc, media: media}
}

func taskTargetMatches(t *Task, ch *relay.Channel) bool {
	return t != nil && ch != nil && t.ChannelID == ch.ID && t.ChannelConfigID == ch.SelectedConfigID && t.Provider == ch.Provider
}

// Legacy native task operations may not adopt a signed adapter task, use a
// different sub-target, or substitute a different account for a missing pin.
func (s *Service) nativeContinuation(ctx context.Context, t *Task, ch *relay.Channel) (string, *http.Client, bool) {
	if !taskTargetMatches(t, ch) || s.Keyring == nil {
		return "", nil, false
	}
	if t.TaskID != "" && !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
		return "", nil, false
	}
	id, enc, ok := s.credentialForContinuation(ctx, ch, t.OrgID, t.CredentialID, t.Model)
	if !ok || s.validateDispatchCredential(ctx, ch, t.OrgID, id, t.Model, enc) != nil {
		return "", nil, false
	}
	plain, err := s.Keyring.Decrypt(enc)
	if err != nil || plain == "" {
		return "", nil, false
	}
	return plain, s.credentialClient(ch, t.OrgID, id, t.Model, enc), true
}
