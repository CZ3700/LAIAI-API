package relay

import (
	"context"
)

// The display fingerprint alone is insufficient: bind evidence to the exact
// active credential pool, including the encrypted values and selection mode.
// Exclude volatile telemetry (last use, health) that does not change identity.
type protocolAccount struct {
	ChannelID, ID    uint64
	Enc, Fingerprint string
	Weight           int
}

func activeProtocolAccounts(ch *Channel) []protocolAccount {
	if ch.SelectedConfigID != 0 || len(ch.Credentials) == 0 {
		return []protocolAccount{{ChannelID: ch.ID, Enc: ch.CredentialEnc}}
	}
	accounts := make([]protocolAccount, 0, len(ch.Credentials))
	for _, cred := range ch.Credentials {
		if cred.Status == CredentialActive {
			accounts = append(accounts, protocolAccount{cred.ChannelID, cred.ID, cred.CredentialEnc, cred.Fingerprint, cred.ModeWeight})
		}
	}
	return accounts
}

// Validate the live target independently of the read cache. This protects the
// interval between a credential/config change and its invalidation message.
func (r *Relay) currentProtocolAccounts(ctx context.Context, ch *Channel) bool {
	db := r.DB.WithContext(ctx)
	var stored Channel
	err := db.Where("id=? AND status=1 AND owner_org_id=?", ch.ID, ch.OwnerOrgID).Take(&stored).Error
	if err != nil || stored.ConfigJSON != ch.ConfigJSON || stored.Models != ch.Models || stored.UserGroupsCSV != ch.UserGroupsCSV || stored.ExcludeUserGroupsCSV != ch.ExcludeUserGroupsCSV {
		return false
	}
	current := &stored
	if ch.SelectedConfigID != 0 {
		var sub ChannelSubTargetMeta
		result := db.Raw(`SELECT st.config_id, st.model_mapping_json,cc.provider_type,cc.base_url,cc.api_key_enc
            FROM channel_sub_targets st JOIN channel_configs cc ON cc.id=st.config_id
            WHERE st.channel_id=? AND st.config_id=? AND st.status=1 AND cc.status=1`, ch.ID, ch.SelectedConfigID).Scan(&sub)
		if result.Error != nil || result.RowsAffected != 1 || sub.APIKeyEnc == "" {
			return false
		}
		stored.compile()
		current = hydrateSubTarget(&stored, sub, &routedCandidate{ch: &stored})
	} else {
		if db.Where("channel_id=? AND status=?", ch.ID, CredentialActive).Order("id").Find(&stored.Credentials).Error != nil {
			return false
		}
		if len(stored.Credentials) == 0 {
			var total int64
			if db.Model(&ChannelCredential{}).Where("channel_id=?", ch.ID).Count(&total).Error != nil || total != 0 || stored.CredentialEnc == "" {
				return false
			}
		}
	}
	var endpoint ProtocolProfile
	return endpoint.fingerprint(current) == endpoint.fingerprint(ch)
}
