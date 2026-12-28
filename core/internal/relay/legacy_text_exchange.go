package relay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func ValidLegacyTextCredential(converter, key string) bool {
	if len(key) > 8192 {
		return false
	}
	switch converter {
	case ConverterToPalm:
		return ValidCloudAPIKey(key)
	case ConverterToWenxin:
		if ticket, ok := strings.CutPrefix(key, "ticket:"); ok {
			return ValidCloudAPIKey(ticket)
		}
		id, secret, ok := strings.Cut(key, "|")
		return ok && ValidCloudAPIKey(id) && ValidCloudAPIKey(secret)
	case ConverterToZhipuV3:
		id, secret, ok := strings.Cut(key, ".")
		return ok && !strings.Contains(secret, ".") && ValidCloudAPIKey(id) && ValidCloudAPIKey(secret)
	}
	return false
}

// The old v3 wire format uses milliseconds for both times and a bare
// Authorization token. Never put the source key in the Chat request.
func zhipuV3Authorization(key string, now time.Time) string {
	id, secret, _ := strings.Cut(key, ".")
	encode := base64.RawURLEncoding.EncodeToString
	claims, _ := json.Marshal(map[string]any{"api_key": id, "timestamp": now.UnixMilli(), "exp": now.Add(5 * time.Minute).UnixMilli()})
	payload := encode([]byte(`{"typ":"JWT","alg":"HS256","sign_type":"SIGN"}`)) + "." + encode(claims)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return payload + "." + encode(mac.Sum(nil))
}

var errLegacyExchange = errors.New("historical chat exchange unavailable")
var errLegacyRevoked = errors.New("historical chat target no longer available")

// Obtain one ticket from the same origin as the selected model. A ticket
// never crosses tenants, channel edits or requests, even on key rotation.
func wenxinTicket(client *http.Client, model *http.Request, key string) (string, error) {
	if ticket, ok := strings.CutPrefix(key, "ticket:"); ok {
		return ticket, nil
	}
	id, secret, _ := strings.Cut(key, "|")
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {id}, "client_secret": {secret}}
	target := url.URL{Scheme: model.URL.Scheme, Host: model.URL.Host, Path: "/oauth/2.0/token"}
	req, err := http.NewRequestWithContext(model.Context(), http.MethodPost, target.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", errLegacyExchange
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, _, err := sendOnce(client, req)
	if err != nil {
		return "", errLegacyExchange
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errLegacyExchange
	}
	const maxGrant = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGrant+1))
	if err != nil || len(raw) > maxGrant {
		return "", errLegacyExchange
	}
	grant, ok := strictObject(raw)
	_, hasError := grant["error"]
	_, hasCode := grant["error_code"]
	ticket, _ := grant["access_token"].(string)
	_, validExpiry := intBound(grant, "expires_in", 1, 1<<31)
	if !ok || hasError || hasCode || !validExpiry || !ValidCloudAPIKey(ticket) {
		return "", errLegacyExchange
	}
	return ticket, nil
}

func (a *legacyTextAdapter) exchange(client *http.Client, req *http.Request, key string, recheck func() error) (*http.Response, bool, error) {
	if !ValidLegacyTextCredential(a.converter, key) {
		return nil, false, errLegacyExchange
	}
	// Keep grant data off the original request used for metering and traces.
	wire := req.Clone(req.Context())
	switch a.converter {
	case ConverterToWenxin:
		ticket, err := wenxinTicket(client, wire, key)
		if err != nil {
			_ = req.Body.Close()
			return nil, false, errLegacyExchange
		}
		// An administrator can revoke the route or pause its credential
		// during the separate HTTP exchange. Do not acquire a second lease.
		if !strings.HasPrefix(key, "ticket:") && (recheck == nil || recheck() != nil) {
			_ = req.Body.Close()
			return nil, false, errLegacyRevoked
		}
		wire.URL.RawQuery = url.Values{"access_token": {ticket}}.Encode()
	case ConverterToPalm:
		wire.Header.Set("X-Goog-Api-Key", key)
	case ConverterToZhipuV3:
		wire.Header.Set("Authorization", zhipuV3Authorization(key, time.Now()))
	default:
		return nil, false, errLegacyExchange
	}
	resp, sent, err := sendOnce(client, wire)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, sent, req.Context().Err()
		}
		return nil, sent, errLegacyExchange
	}
	resp.Request = req
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		resp.Body = http.NoBody
		resp.ContentLength = 0
		resp.Header = http.Header{"Retry-After": resp.Header.Values("Retry-After")}
	}
	return resp, sent, nil
}
