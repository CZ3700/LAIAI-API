package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

type cozeChatAdapter struct {
	bot           string
	suppressUsage bool
}

func cozeID(id string) bool {
	if id == "" || len(id) > 20 || id[0] == '0' {
		return false
	}
	for _, b := range []byte(id) {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}

// An exact one-to-one binding prevents an alias, client model, or platform
// catalog fallback from being used as another bot's identity.
func (ch *Channel) cozeBinding() (string, bool) {
	models := ch.Models
	if models == "" || strings.ContainsAny(models, ",*") || strings.TrimSpace(models) != models {
		return "", false
	}
	mapping := ch.compiled
	if mapping == nil {
		var err error
		mapping, err = parseModelMapping(ch.ModelMapping)
		if err != nil {
			return "", false
		}
	} else if mapping.mappingSource != ch.ModelMapping || mapping.mappingError != nil {
		return "", false
	}
	if len(mapping.exactMap) != 1 || len(mapping.rawMapping) != 1 {
		return "", false
	}
	bot := mapping.exactMap[models]
	return bot, bot != models && cozeID(bot)
}

func ValidCozeBinding(models, mapping string) bool {
	_, ok := (&Channel{Models: models, ModelMapping: mapping}).cozeBinding()
	return ok
}

func (a *cozeChatAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	if ch == nil || ch.Provider != ProviderCozeChat || !ch.admitsFixedChat(ch.Models) || !ValidCloudAPIKey(credential) {
		return nil, unavailableFeature("deployment")
	}
	bot, ok := ch.cozeBinding()
	if !ok || req["model"] != bot {
		return nil, unavailableFeature("deployment")
	}
	query, suppress, missing := appChatInput(req, ch.AppUserMode() == scopedAppUser)
	if missing != "" {
		return nil, unavailableFeature(missing)
	}
	if requested, _ := req["stream"].(bool); requested != stream {
		return nil, unavailableFeature("stream")
	}
	// One upstream streaming request also serves blocking clients. No historical
	// conversation, status poll or follow-up request is necessary.
	user, err := upstreamAppUser(ctx, ch, req)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]any{
		"bot_id": bot, "user_id": user, "stream": true, "auto_save_history": false,
		"additional_messages": []any{map[string]any{"role": "user", "content_type": "text", "content": query}},
	})
	if err != nil {
		return nil, unavailableFeature("messages")
	}
	root := strings.TrimSuffix(strings.TrimSuffix(ch.BaseURL, "/"), "/v3")
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, root+"/v3/chat", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+credential)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	a.bot, a.suppressUsage = bot, suppress
	return r, nil
}
