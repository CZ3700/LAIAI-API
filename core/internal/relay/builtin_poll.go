package relay

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"
)

// BuiltinPoll binds one native task to one unmanaged account for one request.
// The selection does not confer permission to send. Validate reads the primary
// again after admission, including ownership of the individual task reference.
type BuiltinPoll struct {
	db           *gorm.DB
	channel      *Channel
	orgID, keyID uint64
	reference    string
	target       CredentialTarget
	enc          string
}

// PrepareBuiltinPoll combines selection, reference ownership and preflight
// for the single-slot case. A nil result without an error requests the full
// selection path (including managed leases, HA and separate stores).
func (s *ExtensionStore) PrepareBuiltinPoll(ctx context.Context, db *gorm.DB, ch *Channel, orgID, keyID uint64, taskID string, pin uint64) (*BuiltinPoll, error) {
	if s == nil || db == nil || s.db != db || db.Dialector.Name() != "postgres" || ch == nil ||
		ch.SelectedConfigID != 0 || ch.inheritedCredential || len(ch.Credentials) > 1 || orgID == 0 || keyID == 0 || taskID == "" {
		return nil, nil
	}
	p := &BuiltinPoll{db: db, channel: ch, orgID: orgID, keyID: keyID, reference: extensionReferenceHash(taskID)}
	slot, err := p.read(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id, enc, ok := slot.selectKey(ch, pin)
	// A legacy pin must resolve to the original mirror. The query excludes
	// even disabled siblings, so there can be at most one matching child.
	if !ok || enc == "" || pin == 0 && enc != ch.CredentialEnc || slot.validate(ch, id, enc, false) != nil {
		return nil, ErrCredentialUnavailable
	}
	p.target, p.enc = credentialTarget(ch, id), enc
	return p, nil
}

func (p *BuiltinPoll) Credential() (uint64, string) { return p.target.CredentialID, p.enc }

func (p *BuiltinPoll) read(ctx context.Context) (directSlot, error) {
	var slot directSlot
	ch := p.channel
	if p.db.DryRun || p.db.Error != nil || ctx.Err() != nil || ch.ID == 0 || ch.credentialUnavailable ||
		ch.SelectedConfigID != 0 || ch.inheritedCredential || ch.OwnerOrgID != 0 && ch.OwnerOrgID != p.orgID {
		return slot, ErrCredentialUnavailable
	}
	const query = directSlotColumns + ", " + builtinTaskAvailable + " FROM" + directSlotSource + "$4 AND c.owner_org_id=$5" + directSlotUnmanaged
	row := p.db.Statement.ConnPool.QueryRowContext(ctx, query, p.orgID, p.keyID, p.reference, ch.ID, ch.OwnerOrgID)
	if row == nil {
		return slot, ErrCredentialUnavailable
	}
	var available bool
	err := row.Scan(&slot.parentStatus, &slot.provider, &slot.baseURL, &slot.id, &slot.status, &slot.enc, &available)
	if err != nil {
		return slot, err
	}
	if !available {
		return slot, ErrAdapterUnavailable
	}
	return slot, ctx.Err()
}

func (p *BuiltinPoll) Validate(ctx context.Context, observation *CredentialDispatch) error {
	*observation = CredentialDispatch{}
	id := p.target.CredentialID
	if p.target != credentialTarget(p.channel, id) {
		return ErrCredentialUnavailable
	}
	slot, err := p.read(ctx)
	if err != nil || slot.validate(p.channel, id, p.enc, false) != nil {
		return ErrCredentialUnavailable
	}
	observation.unmanaged = p.target
	return nil
}
