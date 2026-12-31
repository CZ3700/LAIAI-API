package task

import (
	"context"
	"errors"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

type pollRoute struct {
	adapter         Adaptor
	forward         *forward.ResolvedForward
	id              uint64
	credential, enc string
	direct          *relay.BuiltinPoll
}

// Only native, first-stage requests can combine their initial primary reads.
// Google authorization, extensions and complex slot selection retain their
// own grant, fallback and previous-generation rules.
func (s *Service) resolvePollRoute(ctx context.Context, t *Task, ch *relay.Channel) (pollRoute, string) {
	var route pollRoute
	var err error
	if t.WorkflowVersion == 2 && t.Stage == 1 && usesNativeTask(ch.Provider, ch.Converter) && nativeVeoVersion(ch.Provider) == "" {
		route.direct, err = s.Extensions.PrepareBuiltinPoll(ctx, s.DB, ch, t.OrgID, t.APIKeyID, t.TaskID, t.CredentialID)
		if errors.Is(err, relay.ErrAdapterUnavailable) {
			return pollRoute{}, "adapter_unavailable"
		}
		if err != nil {
			return pollRoute{}, "credential_unavailable"
		}
	}
	if route.direct != nil {
		route.id, route.enc = route.direct.Credential()
		route.credential, err = s.openTaskCredential(ch, route.id, route.enc)
		if err != nil || t.run == nil {
			return pollRoute{}, "credential_unavailable"
		}
		// Use precisely the forward rule whose account proof just matched.
		snap, ok := s.matchedSnapshot(t.run.RouteEnc, ch, route.credential)
		if !ok {
			return pollRoute{}, "credential_unavailable"
		}
		route.forward = snap.Forward
		route.adapter, err = adaptorForTask(ch.Provider, route.forward)
	} else {
		route.id, route.credential, route.enc, err = s.taskCredential(ctx, t, ch)
		if err != nil {
			return pollRoute{}, "credential_unavailable"
		}
		route.forward, err = s.fixedRoute(t, ch)
		if err != nil {
			return pollRoute{}, "route_unavailable"
		}
		route.adapter, err = s.taskAdaptor(ctx, ch, route.forward, t.OrgID, t.APIKeyID, t.dispatchModel(), t.TaskID, t)
	}
	if err != nil {
		return pollRoute{}, "adapter_unavailable"
	}
	return route, ""
}
