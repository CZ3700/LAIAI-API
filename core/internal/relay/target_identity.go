package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// Only an explicit reference to the identical provider and base (including
// the account path) may reuse a parent. An API key belonging to a selected
// child never shares the parent's decrypted cache, even after a decrypt error.
func mayInherit(ch *Channel, s ChannelSubTargetMeta) bool {
	if ch == nil || ch.compiled == nil || ch.credentialUnavailable ||
		!slices.Contains(ch.compiled.inheritCredentialIDs, s.ConfigID) || ch.CredentialEnc == "" || s.ConfigID == 0 {
		return false
	}
	if targetProvider(ch, s) != ch.Provider || strings.TrimSpace(ch.BaseURL) == "" {
		return false
	}
	if s.BaseURL != "" && strings.TrimRight(s.BaseURL, "/") != strings.TrimRight(ch.BaseURL, "/") {
		return false
	}
	// Rotating or multiple child credentials are never implicitly promoted to
	// an inherited key. The selected ciphertext must itself still be active.
	if len(ch.Credentials) > 0 {
		for _, item := range ch.Credentials {
			if item.Status == CredentialActive && item.CredentialEnc == ch.CredentialEnc {
				return true
			}
		}
		return false
	}
	return true
}
func hasTargetIdentity(ch *Channel, s ChannelSubTargetMeta) bool {
	if s.invalidCredential || s.ChannelID != 0 && s.ChannelID != ch.ID {
		return false
	}
	return strings.TrimSpace(s.APIKeyEnc) != "" || mayInherit(ch, s)
}

func (c *Channel) bindSubCredential(sub ChannelSubTargetMeta) {
	inherited := sub.APIKeyEnc == ""
	if !inherited {
		c.CredentialEnc = sub.APIKeyEnc
	}
	c.Credentials = []ChannelCredential{}
	if c.compiled == nil {
		c.compile()
	}
	view := *c.compiled
	if !inherited {
		view.plainCred = sub.plainAPIKey
	}
	c.compiled = &view
	c.inheritedCredential = inherited
	c.credentialUnavailable = false
	c.TargetRPM = sub.RPMLimit
	hash := sha256.Sum256([]byte(c.CredentialEnc))
	c.credentialVersion = hex.EncodeToString(hash[:12])
}
