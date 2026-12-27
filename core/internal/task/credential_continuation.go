package task

import (
	"context"
	"encoding/json"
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
	var dispatch relay.CredentialDispatch
	if err := dispatch.Validate(ctx, t.service.DB, t.channel, t.orgID, t.id, t.model, t.enc); err != nil {
		return nil, relay.ErrCredentialUnavailable
	}
	resp, err := t.base.RoundTrip(req)
	if !t.media || t.channel.AuthorizesMediaResponse(req) {
		dispatch.Record(ctx, t.service.DB, t.channel, t.id, t.model, t.enc, resp)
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

// An ID may be reused after an in-place credential or endpoint edit. Check
// the material selected for this actual request as well as the database IDs.
func (s *Service) matchesTaskAccount(ctx context.Context, t *Task, ch *relay.Channel, id uint64, credential string) bool {
	if !taskTargetMatches(t, ch) || credential == "" || s.Keyring == nil || t.CredentialID != 0 && id != t.CredentialID {
		return false
	}
	if t.WorkflowVersion == 2 {
		return t.run != nil && s.matchesSnapshot(t.run.RouteEnc, ch, credential)
	}
	var m taskRequestMeta
	if t.RequestMetaJSON != "" && json.Unmarshal([]byte(t.RequestMetaJSON), &m) != nil {
		return false
	}
	if m.LegacyRouteEnc != "" {
		return s.matchesSnapshot(m.LegacyRouteEnc, ch, credential)
	}
	// Historical tasks retain the pin they actually recorded. Before scope
	// snapshots, the original channel, configuration and credential IDs
	// were the only evidence. A saved scope must still match.
	if m.AccountScope == "" || m.AccountScope == digest("credential:"+credential) {
		return true
	}
	if ch.SelectedConfigID == 0 {
		return false
	}
	p, err := s.policy(ctx)
	return err == nil && m.AccountScope == accountScope(p, ch, credential)
}

// Apply the same target checks to initial dispatch, recovery, polling,
// cancellation and secondary stages. Asynchronous jobs require an account.
func (s *Service) openTaskCredential(ch *relay.Channel, id uint64, encrypted string) (string, error) {
	if s.Keyring == nil || ch == nil || encrypted == "" {
		return "", errPinnedCredential
	}
	value, err := s.Keyring.Decrypt(encrypted)
	if err != nil || value == "" || !ch.AllowsCredentialValue(id, value) {
		return "", errPinnedCredential
	}
	return value, nil
}

// Callers still check live revocation immediately before each network hop.
func (s *Service) taskCredential(ctx context.Context, t *Task, ch *relay.Channel) (uint64, string, string, error) {
	return s.matchContinuation(ctx, ch, t.OrgID, t.CredentialID, t.dispatchModel(), func(id uint64, key string) bool { return s.matchesTaskAccount(ctx, t, ch, id, key) })
}

// The saved route decides which generation can resume. Try at most the
// current value and its unexpired predecessor, always in the same slot.
func (s *Service) matchContinuation(ctx context.Context, ch *relay.Channel, orgID, pin uint64, model string, match func(uint64, string) bool) (uint64, string, string, error) {
	id, enc, ok := s.credentialForContinuation(ctx, ch, orgID, pin, model)
	if !ok || pin != 0 && pin != id || s.Keyring == nil {
		return 0, "", "", errPinnedCredential
	}
	if plain, err := s.openTaskCredential(ch, id, enc); err == nil && match(id, plain) {
		return id, plain, enc, nil
	}
	if old, ok := relay.PreviousContinuationCredential(ctx, s.DB, ch, orgID, id, model, enc); ok {
		if plain, err := s.openTaskCredential(ch, id, old); err == nil && match(id, plain) {
			return id, plain, old, nil
		}
	}
	return 0, "", "", errPinnedCredential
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
	id, plain, enc, err := s.taskCredential(ctx, t, ch)
	if err != nil || s.validateDispatchCredential(ctx, ch, t.OrgID, id, t.Model, enc) != nil {
		return "", nil, false
	}
	return plain, s.credentialClient(ch, t.OrgID, id, t.Model, enc), true
}
