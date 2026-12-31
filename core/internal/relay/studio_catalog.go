package relay

import (
	"context"

	"github.com/laiai/laiai-next/core/internal/identity"
)

// PinStudioRoute refreshes a split service before pinning. Catalog selection
// and immediate prompt optimization must see the very same channel revision.
func (r *Relay) PinStudioRoute(ctx context.Context) (context.Context, error) {
	if err := r.syncRoute(ctx); err != nil {
		return ctx, err
	}
	return r.PinRoute(ctx)
}

// StudioCatalog projects the same immutable route and rate view used by the
// gateway. Reading the model picker never issues a key or reserves a channel.
func (r *Relay) StudioCatalog(ctx context.Context, key *identity.APIKey, endpoints map[string]string) (map[string]CatalogModel, error) {
	available, err := r.PricedModelsForKey(ctx, key)
	if err != nil {
		return nil, err
	}
	view, err := r.requestRoute(ctx)
	if err != nil {
		return nil, err
	}
	for model := range available {
		path, listed := endpoints[model]
		if !listed {
			delete(available, model)
			continue
		}
		routes, _ := view.operationRoutes(key, model, func(ch *Channel) bool {
			mode := ModeAudioTranscriptions
			upstream := r.ResolveUpstreamModel(ch, model)
			switch path {
			case "/v1/audio/transcriptions":
				if usesExtension(ch) || !r.transcriptionPriced(ch, model) ||
					!supportedTranscription(ch, key.OrgID, upstream, "transcriptions", "json") {
					return false
				}
			case "/v1/audio/speech", "/v1/audio/generations":
				if usesExtension(ch) || !r.speechPriced(ch, model, 0, nil) {
					return false
				}
				mode = ModeAudioSpeech
			case "/v1/images/generations", "/v1/images/edits", "/api/v1/tools-sync/enhance-image", "/api/v1/tools-sync/remove-image-background":
				return r.imagePriced(ch, model, nil, nil)
			default:
				_, rule := r.resolveBillingRuleForChannel(ch, model)
				return rule != nil || view.catalog.prices[model] != nil
			}
			fwd, err := r.resolveForwardRuleForChannel(ctx, ch, model, inferInboundCategory(path), path)
			if err != nil {
				return false
			}
			if fwd != nil && fwd.UpstreamPath != "" {
				return true
			}
			_, err = modeUpstreamSpec(ch, mode, upstream)
			return err == nil
		})
		if routes == nil {
			delete(available, model)
		}
	}
	return available, nil
}
