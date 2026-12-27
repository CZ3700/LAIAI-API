package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
)

// Dify binds the application to its key. The end user and conversation must
// never be copied from another request, an override, or the public model.
type difyChatAdapter struct{ suppressUsage bool }

func (a *difyChatAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	if ch == nil || ch.Provider != ProviderDifyChat || !nonblank(req["model"]) || !ch.admitsFixedChat(stringValue(req["model"])) || !ValidCloudAPIKey(credential) {
		return nil, unavailableFeature("deployment")
	}
	query, suppress, missing := appChatInput(req, ch.AppUserMode() == scopedAppUser)
	if missing != "" {
		return nil, unavailableFeature(missing)
	}
	requested, _ := req["stream"].(bool)
	if stream != requested {
		return nil, unavailableFeature("stream")
	}
	mode := "blocking"
	if stream {
		mode = "streaming"
	}
	user, err := upstreamAppUser(ctx, ch, req)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{
		"query": query, "inputs": map[string]any{}, "response_mode": mode,
		"user": user, "auto_generate_name": false,
	})
	if err != nil {
		return nil, unavailableFeature("messages")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, difyChatRoot+"/v1/chat-messages", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+credential)
	r.Header.Set("Content-Type", "application/json")
	a.suppressUsage = suppress
	return r, nil
}
