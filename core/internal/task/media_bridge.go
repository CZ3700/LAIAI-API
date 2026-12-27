package task

import (
	"context"
	"errors"
	"net/http"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// The extension build replaces this file with its provider adapter and credential store.
func (s *Service) taskAdaptor(ctx context.Context, ch *relay.Channel, fwd *forward.ResolvedForward, orgID, keyID uint64, model, taskID string, continuation bool) (Adaptor, error) {
	return adaptorForTask(ch.Provider, fwd)
}

func (s *Service) credentialForDispatch(ctx context.Context, ch *relay.Channel, orgID, pinned uint64, model string) (uint64, string, bool) {
	db := s.DB.WithContext(ctx)
	if pinned == 0 {
		return relay.SelectCredential(db, ch)
	}
	var c relay.ChannelCredential
	err := db.Where("id=? AND channel_id=? AND status=?", pinned, ch.ID, relay.CredentialActive).First(&c).Error
	return pinned, c.CredentialEnc, err == nil && c.CredentialEnc != ""
}

func (s *Service) credentialForContinuation(ctx context.Context, ch *relay.Channel, orgID, pinned uint64, model string) (uint64, string, bool) {
	if pinned == 0 {
		return 0, ch.CredentialEnc, ch.CredentialEnc != ""
	}
	return s.credentialForDispatch(ctx, ch, orgID, pinned, model)
}

func (s *Service) validateDispatchCredential(ctx context.Context, ch *relay.Channel, orgID, credentialID uint64, model, enc string) error {
	if credentialID == 0 {
		if ch.CredentialEnc == enc && enc != "" {
			return nil
		}
	} else if _, current, ok := s.credentialForDispatch(ctx, ch, orgID, credentialID, model); ok && current == enc {
		return nil
	}
	return errors.New("task: dispatch credential unavailable")
}

func (s *Service) recordCredentialResponse(ctx context.Context, ch *relay.Channel, credentialID uint64, model, enc string, resp *http.Response) {
}
