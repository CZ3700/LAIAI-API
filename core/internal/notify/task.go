package notify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"gorm.io/gorm"
)

const encryptedTaskTarget = "encrypted-task-target:"

// EnqueueTaskTx snapshots the enabled destinations under the terminal transaction.
// The outbox and delivery receipt use the same opaque destination identifier.
func (d *Dispatcher) EnqueueTaskTx(tx *gorm.DB, eventID string, orgID uint64, event string, payload map[string]any) ([]string, error) {
	if d == nil || tx == nil || eventID == "" {
		return nil, errors.New("notify: task dispatcher unavailable")
	}
	var settings Settings
	if err := tx.Where("id=?", orgID).Take(&settings).Error; err != nil {
		return nil, err
	}
	if !settings.EventEnabled(event) {
		return nil, nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	targets := map[string][]string{ChannelWebhook: {settings.WebhookURL}}
	if settings.EmailEnabled {
		var emails []string
		if err := tx.Raw(`SELECT DISTINCT u.email FROM org_members m JOIN users u ON u.id=m.user_id
            WHERE m.org_id=? AND m.role IN ('superadmin','owner') AND u.status=1`, orgID).Scan(&emails).Error; err != nil {
			return nil, err
		}
		targets[ChannelEmail] = emails
	}
	var ids []string
	for channel, list := range targets {
		for _, address := range list {
			address = strings.TrimSpace(address)
			if address == "" {
				continue
			}
			if d.Keyring == nil {
				return nil, errors.New("notify: keyring unavailable")
			}
			encrypted, err := d.Keyring.Encrypt(address)
			if err != nil {
				return nil, err
			}
			hash := sha256.Sum256([]byte(eventID + "\x00" + channel + "\x00" + address))
			id := hex.EncodeToString(hash[:])
			if err := tx.Exec(`INSERT INTO notify_outbox
                (org_id,event,payload,channel,target,status,next_attempt_at,task_event_id,task_target_id)
                VALUES(?,?,?,?,?,?,clock_timestamp(),?,?) ON CONFLICT DO NOTHING`, orgID, event, string(data), channel,
				encryptedTaskTarget+encrypted, StatusPending, eventID, id).Error; err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (d *Dispatcher) openTarget(row *Outbox) error {
	enc, ok := strings.CutPrefix(row.Target, encryptedTaskTarget)
	if !ok {
		return nil
	}
	if d.Keyring == nil {
		return errors.New("notify: keyring unavailable")
	}
	target, err := d.Keyring.Decrypt(enc)
	if err != nil {
		return err
	}
	row.Target = target
	return nil
}
