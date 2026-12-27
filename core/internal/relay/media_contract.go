package relay

import (
	"encoding/json"
	"net/url"
	"strings"
)

// Optional extensions are granted for a concrete child of a channel in the
// pinned routing snapshot. No wildcard or fallback from one org/model to
// another. Missing, incomplete or ambiguous grants leave the extension off.
type mediaCapability struct {
	Dialect      string  `json:"dialect"`
	Dimensions   int     `json:"dimensions"`
	AllowSplit   bool    `json:"allow_split"`
	BatchSize    int     `json:"batch_size"`
	ModelVersion string  `json:"model_version"`
	MaxChars     int     `json:"max_chars"`
	Enabled      bool    `json:"enabled"`
	OrgID        uint64  `json:"org_id"`
	ConfigID     *uint64 `json:"config_id"`
	Provider     string  `json:"provider"`
	Model        string  `json:"model"`
	Adapter      string  `json:"adapter"`
	Action       string  `json:"action"`
	Input        string  `json:"input"`
	Output       string  `json:"output"`
}

func mediaCapabilityFor(ch *Channel, org uint64, model, adapter, action, input, output string) *mediaCapability {
	if ch == nil || org == 0 || model == "" || ch.Provider == "" || input == "" || output == "" {
		return nil
	}
	var cfg struct {
		Grants []mediaCapability `json:"media_capabilities"`
	}
	if !strings.Contains(ch.ConfigJSON, "media_capabilities") || json.Unmarshal([]byte(ch.ConfigJSON), &cfg) != nil {
		return nil
	}
	var match *mediaCapability
	for i := range cfg.Grants {
		g := &cfg.Grants[i]
		if g.OrgID != org || g.ConfigID == nil || *g.ConfigID != ch.SelectedConfigID || g.Provider != ch.Provider || g.Model != model ||
			g.Adapter != adapter || g.Action != action || g.Input != input || g.Output != output {
			continue
		}
		if !g.Enabled || match != nil {
			return nil
		}
		match = g
	}
	return match
}

// Reference validation is distinct from fetching. A server fetching a
// user/provider-supplied URL must still use the guarded media transport.
func validMediaURL(s string) bool {
	if strings.ContainsAny(s, " \t\r\n\\") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func mediaBusinessError(obj map[string]json.RawMessage) bool {
	if presentJSON(obj["error"]) || presentJSON(obj["errors"]) && string(obj["errors"]) != "[]" || string(obj["success"]) == "false" {
		return true
	}
	if mediaFailureStatus(rawString(obj, "status")) {
		return true
	}
	switch string(obj["code"]) {
	case "", "null", "0", `"0"`, "200", `"200"`, `"OK"`, `"Success"`, `"success"`:
		return false
	}
	return true
}

func mediaFailureStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "failure", "error", "canceled", "cancelled", "incomplete", "rejected", "expired":
		return true
	}
	return false
}
