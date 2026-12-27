package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// A direct preset and an HA reference share an upstream failure domain.
// Keep SelectedConfigID untouched: credential ownership and billing depend
// on whether this is a direct channel or a real sub-target.
func finalConfigID(ch *Channel) uint64 {
	if ch == nil {
		return 0
	}
	if ch.SelectedConfigID != 0 || ch.RawProviderType == "high_availability_group" {
		return ch.SelectedConfigID
	}
	return ch.PresetID
}

func usableCredential(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && value != "placeholder-key"
}

// Only explicit, independent self-hosted deployments have historically
// allowed an encrypted empty credential. A missing envelope, a disabled
// key pool or an unusable HA child must never opt in via this exception.
func selfHostedKeyless(provider string) bool {
	switch provider {
	case "ollama", "vllm", "xinference":
		return true
	}
	return false
}

// AllowsCredentialValue checks successful decryptions for relay and task
// dispatch. It does not replace live authorization via ValidateDispatchCredential.
func (ch *Channel) AllowsCredentialValue(credentialID uint64, plain string) bool {
	if ch == nil || ch.credentialUnavailable {
		return false
	}
	if plain != "" {
		return usableCredential(plain)
	}
	return credentialID == 0 && ch.OwnerOrgID == 0 && ch.SelectedConfigID == 0 && ch.PresetID == 0 &&
		ch.RawProviderType != "high_availability_group" && !ch.hasSubRelations && len(ch.Credentials) == 0 &&
		strings.TrimSpace(ch.CredentialEnc) != "" && strings.TrimSpace(ch.BaseURL) != "" && selfHostedKeyless(ch.Provider)
}

// Only an explicit reference to the identical provider and base (including
// the account path) may reuse a parent. An API key belonging to a selected
// child never shares the parent's decrypted cache, even after a decrypt error.
func targetCredentialSlot(ch *Channel, s ChannelSubTargetMeta) (uint64, bool) {
	if ch == nil || ch.OwnerOrgID != 0 || s.ConfigID == 0 || s.invalidCredential || s.ChannelID != 0 && s.ChannelID != ch.ID {
		return 0, false
	}
	if s.APIKeyEnc != "" {
		return 0, strings.TrimSpace(s.APIKeyEnc) != ""
	}
	if ch.compiled == nil || ch.credentialUnavailable || ch.SelectedConfigID != 0 ||
		!slices.Contains(ch.compiled.inheritCredentialIDs, s.ConfigID) || strings.TrimSpace(ch.CredentialEnc) == "" ||
		targetProvider(ch, s) != ch.Provider || strings.TrimSpace(ch.BaseURL) == "" ||
		s.BaseURL != "" && strings.TrimRight(s.BaseURL, "/") != strings.TrimRight(ch.BaseURL, "/") {
		return 0, false
	}
	// Only the active slot backing the parent mirror may be inherited.
	// A disabled, missing or ambiguous mirror cannot borrow another account.
	var slot uint64
	for _, item := range ch.Credentials {
		if item.Status == CredentialActive && item.CredentialEnc == ch.CredentialEnc {
			if slot != 0 || item.ID == 0 || item.ChannelID != ch.ID {
				return 0, false
			}
			slot = item.ID
		}
	}
	return slot, slot != 0 || len(ch.Credentials) == 0
}

func hasTargetIdentity(ch *Channel, s ChannelSubTargetMeta) bool {
	_, ok := targetCredentialSlot(ch, s)
	return ok
}

func (c *Channel) bindSubCredential(parent *Channel, sub ChannelSubTargetMeta, slot uint64) {
	if c.compiled == nil {
		c.compile()
	}
	view := *c.compiled
	c.inheritedCredential = sub.APIKeyEnc == ""
	if c.inheritedCredential {
		c.inheritedSlot = slot
		c.inheritedScope = credentialScope(parent)
		view.plainCred = parent.compiled.plainCred
	} else {
		c.CredentialEnc = sub.APIKeyEnc
		view.plainCred = sub.plainAPIKey
	}
	c.compiled = &view
	c.Credentials = []ChannelCredential{}
	c.credentialUnavailable = false
	c.TargetRPM = sub.RPMLimit
	c.credentialVersion = credentialDigest(c.CredentialEnc)
}

func credentialDigest(enc string) string {
	hash := sha256.Sum256([]byte(enc))
	return hex.EncodeToString(hash[:12])
}
