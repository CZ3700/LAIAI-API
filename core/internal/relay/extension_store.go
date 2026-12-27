package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/adapterhost"
	"github.com/laiai/laiai-next/core/internal/forward"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ExtensionStore has no HTTP client. Import, verification and trial therefore
// cannot pass a request to the transport. The only executable path is Open on
// the pinned, separate adapter worker.
type ExtensionStore struct {
	db     *gorm.DB
	keys   map[string]ed25519.PublicKey
	worker adapterhost.Config
	now    func() time.Time
}

func NewExtensionStore(db *gorm.DB) *ExtensionStore {
	store := &ExtensionStore{db: db, now: time.Now}
	var trusted map[string]ed25519.PublicKey
	if forward.DecodeAdapterJSON([]byte(os.Getenv("LAIAI_ADAPTER_PUBLIC_KEYS")), &trusted) == nil {
		store.keys = trusted
		store.worker = adapterhost.Config{Worker: os.Getenv("LAIAI_ADAPTER_WORKER"), SHA256: os.Getenv("LAIAI_ADAPTER_WORKER_SHA256")}
	}
	return store
}

type ExtensionVersion struct {
	Digest        string          `gorm:"primaryKey" json:"digest"`
	Provider      string          `json:"provider"`
	Version       string          `json:"version"`
	Operation     string          `json:"operation"`
	Driver        string          `json:"driver"`
	SigningKey    string          `json:"signing_key"`
	ExpiresAt     int64           `json:"expires_at"`
	HostMin       int             `json:"host_min"`
	HostMax       int             `json:"host_max"`
	PackageJSON   string          `json:"-"`
	SubmitPath    string          `json:"-"`
	UploadedBy    string          `json:"uploaded_by"`
	UploadedAt    int64           `json:"uploaded_at"`
	Trial         *ExtensionTrial `gorm:"-" json:"trial,omitempty"`
	TrialJSON     string          `json:"-"`
	TrialBy       string          `json:"trial_by,omitempty"`
	TrialAt       int64           `json:"trial_at,omitempty"`
	ApprovedUntil int64           `json:"approved_until,omitempty"`
	ApprovedBy    string          `json:"approved_by,omitempty"`
	ApprovedAt    int64           `json:"approved_at,omitempty"`
	References    int64           `gorm:"column:references_count;->;-:migration" json:"references"`
}

func (ExtensionVersion) TableName() string { return "adapter_versions" }

type ExtensionTrial struct {
	Digest      string   `json:"digest"`
	Against     string   `json:"against,omitempty"`
	Fixtures    int      `json:"fixtures"`
	Modes       []string `json:"modes"`
	Passed      bool     `json:"passed"`
	Changed     bool     `json:"changed"`
	EncodedHash string   `json:"encoded_hash"`
	DecodedHash string   `json:"decoded_hash"`
}

type ExtensionScope struct {
	OrgID     uint64 `json:"org_id"`
	ChannelID uint64 `json:"channel_id"`
	ConfigID  uint64 `json:"config_id"`
	Model     string `json:"model"`
}
type extensionTarget struct {
	ExtensionScope
	Operation string `json:"operation"`
}

type ExtensionBinding struct {
	Target         extensionTarget `gorm:"embedded" json:"target"`
	Digest         string          `json:"digest"`
	PreviousDigest string          `json:"previous_digest"`
	RolloutBPS     int             `json:"rollout_bps"`
	Revision       uint64          `json:"revision"`
	ChangedBy      string          `json:"changed_by"`
	ChangedAt      int64           `json:"changed_at"`
}

func (ExtensionBinding) TableName() string { return "adapter_bindings" }

type ExtensionEvent struct {
	ID string `json:"id"`
	ExtensionScope
	Digest         string `json:"digest"`
	PreviousDigest string `json:"previous_digest,omitempty"`
	Revision       uint64 `json:"revision,omitempty"`
	Action         string `json:"action"`
	Actor          string `json:"actor"`
	OccurredAt     int64  `json:"occurred_at"`
}

func (ExtensionEvent) TableName() string { return "adapter_events" }

func versionEvent(tx *gorm.DB, action, actor, digest string, now int64, binding *ExtensionBinding) error {
	if actor == "" {
		return ErrAdapterUnavailable
	}
	event := ExtensionEvent{ID: rand.Text(), Action: action, Actor: actor, Digest: digest, OccurredAt: now}
	if binding != nil {
		event.ExtensionScope = binding.Target.ExtensionScope
		event.PreviousDigest = binding.PreviousDigest
		event.Revision = binding.Revision
	}
	return tx.Create(&event).Error
}

func (s *ExtensionStore) Versions(ctx context.Context) ([]ExtensionVersion, error) {
	var result []ExtensionVersion
	err := s.db.WithContext(ctx).Model(&ExtensionVersion{}).
		Select("adapter_versions.*, (SELECT COUNT(*) FROM adapter_references r WHERE r.digest = adapter_versions.digest AND expires_at > ?) AS references_count", s.now().Unix()).
		Order("uploaded_at DESC, digest").Limit(200).Find(&result).Error
	for i := range result {
		if proof := result[i].trial(); proof.Passed {
			result[i].Trial = &proof
		}
	}
	return result, err
}

func (s *ExtensionStore) History(ctx context.Context, digest string) ([]ExtensionEvent, error) {
	var result []ExtensionEvent
	err := s.db.WithContext(ctx).Where("digest = ? OR previous_digest = ?", digest, digest).Order("occurred_at DESC, id").Limit(200).Find(&result).Error
	return result, err
}

func (s *ExtensionStore) Upload(ctx context.Context, pkg SignedAdapter, actor string) (ExtensionVersion, error) {
	now := s.now()
	ad, err := compileAdapter(s.keys, pkg, now)
	if err != nil {
		return ExtensionVersion{}, err
	}
	data, err := json.Marshal(pkg)
	if err != nil || len(data) > forward.MaxAdapterMetadata {
		return ExtensionVersion{}, ErrAdapterUnavailable
	}
	m := ad.manifest
	version := ExtensionVersion{Digest: ad.digest, Provider: m.Provider, Version: m.Version, Operation: m.Operation, Driver: m.Driver, SigningKey: pkg.KeyID,
		ExpiresAt: pkg.ExpiresAt, HostMin: m.HostMin, HostMax: m.HostMax, PackageJSON: string(data), SubmitPath: m.Path, UploadedBy: actor, UploadedAt: now.Unix()}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&version)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAdapterConflict
		}
		return versionEvent(tx, "upload", actor, version.Digest, now.Unix(), nil)
	})
	return version, err
}

// Every read verifies the stored bytes against a currently trusted key. A
// copied or edited row cannot inherit an earlier trial or approval.
func (s *ExtensionStore) load(tx *gorm.DB, digest string, approved bool) (ExtensionVersion, *compiledAdapter, error) {
	var version ExtensionVersion
	if len(digest) != 64 || tx.Where("digest = ?", digest).Take(&version).Error != nil {
		return version, nil, ErrAdapterUnavailable
	}
	var pkg SignedAdapter
	if forward.DecodeAdapterJSON([]byte(version.PackageJSON), &pkg) != nil {
		return version, nil, ErrAdapterUnavailable
	}
	now := s.now()
	registry, err := NewProviderRegistry(s.keys, []SignedAdapter{pkg}, now)
	if err != nil {
		return version, nil, ErrAdapterUnavailable
	}
	key := forward.AdapterKey{Provider: version.Provider, Version: version.Version, Operation: version.Operation}
	ad, err := registry.Lookup(key, false, false, now)
	if err != nil || ad.digest != digest ||
		version.Driver != ad.manifest.Driver || version.ExpiresAt != pkg.ExpiresAt || version.SigningKey != pkg.KeyID || version.SubmitPath != ad.manifest.Path ||
		version.HostMin != ad.manifest.HostMin || version.HostMax != ad.manifest.HostMax {
		return version, nil, ErrAdapterUnavailable
	}
	if approved && (version.ApprovedUntil <= s.now().Unix() || version.ApprovedUntil > version.ExpiresAt || version.ApprovedBy == "" || !version.tested(ad)) {
		return version, nil, ErrAdapterConflict
	}
	return version, ad, nil
}

func (v ExtensionVersion) trial() ExtensionTrial {
	var proof ExtensionTrial
	if v.TrialAt == 0 || v.TrialBy == "" || forward.DecodeAdapterJSON([]byte(v.TrialJSON), &proof) != nil ||
		proof.Digest != v.Digest || proof.Fixtures != 3 || len(proof.EncodedHash) != 64 || len(proof.DecodedHash) != 64 {
		return ExtensionTrial{}
	}
	return proof
}

func (v ExtensionVersion) tested(ad *compiledAdapter) bool {
	proof := v.trial()
	return proof.Passed && slices.Equal(proof.Modes, ad.trialModes())
}

// Comparison is read-only. Integrity and historical approval are required,
// but an expired package never needs to run or become dispatchable again.
func (s *ExtensionStore) priorTrial(db *gorm.DB, digest string, candidate *compiledAdapter) (ExtensionTrial, error) {
	var row ExtensionVersion
	if len(digest) != 64 || digest == candidate.digest || db.Where("digest = ?", digest).Take(&row).Error != nil ||
		row.ApprovedBy == "" || row.ApprovedAt == 0 || row.ApprovedUntil > row.ExpiresAt || row.ApprovedUntil <= row.ApprovedAt {
		return ExtensionTrial{}, ErrAdapterConflict
	}
	var pkg SignedAdapter
	var manifest adapterManifest
	if forward.DecodeAdapterJSON([]byte(row.PackageJSON), &pkg) != nil || pkg.digest() != digest || !pkg.signedBy(s.keys) ||
		pkg.KeyID != row.SigningKey || pkg.ExpiresAt != row.ExpiresAt || forward.DecodeAdapterJSON(pkg.Manifest, &manifest) != nil ||
		manifest.Provider != candidate.manifest.Provider || manifest.Operation != candidate.manifest.Operation ||
		row.Provider != manifest.Provider || row.Operation != manifest.Operation || row.Version != manifest.Version {
		return ExtensionTrial{}, ErrAdapterConflict
	}
	proof := row.trial()
	if !proof.Passed {
		return ExtensionTrial{}, ErrAdapterConflict
	}
	return proof, nil
}

func (s *ExtensionStore) Trial(ctx context.Context, digest, against, actor string) (ExtensionTrial, error) {
	db := s.db.WithContext(ctx)
	version, ad, err := s.load(db, digest, false)
	if err != nil {
		return ExtensionTrial{}, err
	}
	if version.ApprovedAt != 0 {
		return ExtensionTrial{}, ErrAdapterConflict
	}
	proof, err := s.synthetic(ctx, ad)
	if err != nil {
		return ExtensionTrial{}, err
	}
	if against != "" {
		prior, err := s.priorTrial(db, against, ad)
		if err != nil {
			return ExtensionTrial{}, err
		}
		proof.Against = against
		proof.Changed = prior.EncodedHash != proof.EncodedHash || prior.DecodedHash != proof.DecodedHash
	}
	payload, _ := json.Marshal(proof)
	now := s.now().Unix()
	err = db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&ExtensionVersion{}).Where("digest = ? AND package_json = ? AND approved_at = 0 AND expires_at > ?", digest, version.PackageJSON, now).
			Updates(map[string]any{"trial_at": now, "trial_by": actor, "trial_json": string(payload)})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAdapterConflict
		}
		return versionEvent(tx, "trial", actor, digest, now, nil)
	})
	return proof, err
}

func (s *ExtensionStore) Approve(ctx context.Context, digest string, until int64, actor string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		v, ad, err := s.load(tx, digest, false)
		if err != nil {
			return err
		}
		now := s.now().Unix()
		if !v.tested(ad) || until <= now || until > v.ExpiresAt {
			return ErrAdapterConflict
		}
		res := tx.Model(&ExtensionVersion{}).Where("digest = ? AND trial_json = ? AND package_json = ? AND approved_until = ?", digest, v.TrialJSON, v.PackageJSON, v.ApprovedUntil).
			Updates(map[string]any{"approved_by": actor, "approved_at": now, "approved_until": until})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAdapterConflict
		}
		return versionEvent(tx, "approve", actor, digest, now, nil)
	})
}

func (t extensionTarget) query(tx *gorm.DB) *gorm.DB {
	return tx.Where("org_id = ? AND channel_id = ? AND config_id = ? AND model = ? AND operation = ?", t.OrgID, t.ChannelID, t.ConfigID, t.Model, t.Operation)
}

func (scope ExtensionScope) valid() bool {
	return scope.OrgID != 0 && scope.ChannelID != 0 && scope.Model != "" && len(scope.Model) <= 255
}

// Binding reads the current revision from storage. An absent row starts at
// revision zero, while a rolled back binding retains its CAS generation.
func (s *ExtensionStore) Binding(ctx context.Context, scope ExtensionScope, operation string) (ExtensionBinding, error) {
	if !scope.valid() || operation != "chat.text" && operation != "video.task" {
		return ExtensionBinding{}, ErrAdapterUnavailable
	}
	target := extensionTarget{ExtensionScope: scope, Operation: operation}
	var binding ExtensionBinding
	err := target.query(s.db.WithContext(ctx)).Take(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ExtensionBinding{Target: target}, nil
	}
	return binding, err
}

// Policy can change after a successful trial. Confirm the current worker
// before activating a JS package or sending a polling request for it.
func (s *ExtensionStore) checkWorker(ctx context.Context, ad *compiledAdapter) error {
	if ad.manifest.Driver != "js" {
		return nil
	}
	worker, err := adapterhost.Open(ctx, s.worker, ad.script, ad.digest, ad.manifest.Operation)
	if err != nil {
		return err
	}
	worker.Close()
	return nil
}

func (s *ExtensionStore) Switch(ctx context.Context, digest string, scope ExtensionScope, expected uint64, bps int, rollback bool, actor string) (ExtensionBinding, error) {
	action := "activate"
	if rollback {
		action = "rollback"
	}
	return s.changeBinding(ctx, digest, scope, expected, bps, action, actor)
}

// Deactivate withdraws only the default used by new requests. A publisher
// or worker may already have been removed. Do not execute the package or
// rewrite existing references, whose authority is checked on every call.
func (s *ExtensionStore) Deactivate(ctx context.Context, digest string, scope ExtensionScope, expected uint64, actor string) (ExtensionBinding, error) {
	return s.changeBinding(ctx, digest, scope, expected, 10000, "deactivate", actor)
}

func (s *ExtensionStore) changeBinding(ctx context.Context, digest string, scope ExtensionScope, expected uint64, bps int, action, actor string) (ExtensionBinding, error) {
	var next ExtensionBinding
	if !scope.valid() || bps < 1 || bps > 10000 {
		return next, ErrAdapterUnavailable
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var v ExtensionVersion
		if action == "deactivate" || action == "rollback" {
			// An expired or revoked package must still be removable from the defaults.
			if tx.Where("digest = ?", digest).Take(&v).Error != nil {
				return ErrAdapterUnavailable
			}
		} else {
			var err error
			var ad *compiledAdapter
			v, ad, err = s.load(tx, digest, true)
			if err != nil {
				return err
			}
			ch, err := loadExtensionChannel(tx, scope)
			if err != nil || v.Provider != ch.Provider {
				return ErrAdapterUnavailable
			}
			if err = s.checkWorker(ctx, ad); err != nil {
				return err
			}
		}
		target := extensionTarget{ExtensionScope: scope, Operation: v.Operation}
		var prior ExtensionBinding
		err := target.query(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&prior).Error
		first := errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && !first {
			return err
		}
		if prior.Revision != expected {
			return ErrAdapterConflict
		}
		now := s.now().Unix()
		next = ExtensionBinding{Target: target, Digest: digest, PreviousDigest: prior.Digest, Revision: expected + 1, RolloutBPS: bps, ChangedBy: actor, ChangedAt: now}
		if action != "activate" && (first || digest == "" || digest != prior.Digest) {
			return ErrAdapterConflict
		}
		if action == "deactivate" {
			next.Digest = ""
		} else if action == "rollback" {
			next.Digest, next.RolloutBPS = prior.PreviousDigest, 10000
			if next.Digest != "" {
				prev, ad, e := s.load(tx, next.Digest, true)
				if e != nil || prev.Provider != v.Provider || prev.Operation != v.Operation {
					return ErrAdapterConflict
				}
				if e = s.checkWorker(ctx, ad); e != nil {
					return e
				}
			}
		} else if digest == prior.Digest {
			if bps == prior.RolloutBPS {
				return ErrAdapterConflict
			}
			next.PreviousDigest = prior.PreviousDigest
		} else if prior.Digest != "" && v.trial().Against != prior.Digest {
			return ErrAdapterConflict
		}
		var res *gorm.DB
		if first {
			res = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&next)
		} else {
			res = target.query(tx.Model(&ExtensionBinding{})).Where("revision = ?", expected).Select("*").Updates(&next)
		}
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAdapterConflict
		}
		return versionEvent(tx, action, actor, next.Digest, now, &next)
	})
	return next, err
}

func loadExtensionChannel(tx *gorm.DB, scope ExtensionScope) (*Channel, error) {
	ch, err := LoadChannelForID(tx, scope.ChannelID)
	if err != nil || ch.Status != 1 || ch.OwnerOrgID != 0 && ch.OwnerOrgID != scope.OrgID || !ch.ServesModel(scope.Model) {
		return nil, ErrAdapterUnavailable
	}
	if scope.ConfigID != 0 {
		var count int64
		if tx.Table("channel_sub_targets t").Joins("JOIN channel_configs c ON c.id = t.config_id").Where("t.channel_id = ? AND t.config_id = ? AND t.status = 1 AND c.status = 1", ch.ID, scope.ConfigID).Count(&count).Error != nil || count != 1 {
			return nil, ErrAdapterUnavailable
		}
		HydrateChannelConfig(tx, ch, scope.ConfigID)
		if ch.SelectedConfigID != scope.ConfigID {
			return nil, ErrAdapterUnavailable
		}
	}
	if ch.Converter != "" || ch.Proxy != "" || ch.UpstreamPath != "" || strings.TrimSpace(ch.HeaderOverride) != "" && ch.HeaderOverride != "{}" ||
		ValidateAdvancedUpstreamURL(ch.BaseURL, ch.OwnerOrgID == 0 && AllowPrivateFromDB(tx)) != nil {
		return nil, ErrAdapterUnavailable
	}
	return ch, nil
}

type ExtensionSnapshot struct {
	bindings map[extensionTarget]ExtensionBinding
}

// LoadExtensionSnapshot accepts the caller's read-only route transaction. It
// deliberately excludes executable bytes, secrets, approval and revocation.
func LoadExtensionSnapshot(tx *gorm.DB) (*ExtensionSnapshot, error) {
	var rows []ExtensionBinding
	snapshot := &ExtensionSnapshot{bindings: map[extensionTarget]ExtensionBinding{}}
	if tx.Dialector.Name() == "sqlite" && !tx.Migrator().HasTable(&ExtensionBinding{}) {
		return snapshot, nil
	}
	if err := tx.Where("digest <> ''").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		snapshot.bindings[row.Target] = row
	}
	return snapshot, nil
}

func (r *Relay) extensionSnapshot(ctx context.Context, snap *routeSnapshot) (*ExtensionSnapshot, error) {
	if snap != nil && snap.extensions != nil {
		return snap.extensions, nil
	}
	return LoadExtensionSnapshot(r.DB.WithContext(ctx))
}

func extensionScopeHash(ch *Channel, model string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\n%s\n%d\n%s", ch.Provider, ch.BaseURL, ch.OwnerOrgID, ch.UpstreamModel(model)))))
}
