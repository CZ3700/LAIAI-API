package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrProbeDisabled = errors.New("protocol probes disabled")
	ErrProbeTarget   = errors.New("unsupported protocol probe target or feature")
	ErrProbeChanged  = errors.New("protocol probe target changed")
	ErrProbeFailed   = errors.New("synthetic protocol verification failed")
)

// ParseProtocolPolicy is used at startup. Unknown switches fail closed, so a
// misspelled rollback flag cannot silently keep a sensitive feature active.
func ParseProtocolPolicy(disabled, probeMode string) (ProtocolPolicy, error) {
	p := ProtocolPolicy{ProbeMode: strings.TrimSpace(probeMode)}
	switch p.ProbeMode {
	case "", "off", "loopback", "authorized_https":
	default:
		return ProtocolPolicy{}, errors.New("invalid LAIAI_PROTOCOL_PROBE")
	}
	for raw := range strings.SplitSeq(disabled, ",") {
		switch strings.TrimSpace(raw) {
		case "":
		case "interactions":
			p.DisableInteractions = true
		case "cache_mapping":
			p.DisableCacheMapping = true
		case "count_tokens":
			p.DisableCount = true
		case "directory":
			p.DisableDirectory = true
		case "native":
			p.DisableNative = true
		case "compact":
			p.DisableCompact = true
		case "auto_compact":
			p.DisableAutoCompact = true
		case "websocket":
			p.DisableWebSocket = true
		case "multiplex":
			p.DisableMultiplex = true
		case "prewarm":
			p.DisablePrewarm = true
		case "new_bindings":
			p.StopNewBindings = true
		default:
			return ProtocolPolicy{}, errors.New("invalid LAIAI_PROTOCOL_DISABLED")
		}
	}
	return p, nil
}

// The operator chooses an existing channel, public model and declaration.
// No arbitrary URL, request body, authorization header or tool input is allowed.
type ProtocolProbe struct {
	Model   string          `json:"model"`
	Profile ProtocolProfile `json:"profile"`
}

func (p ProtocolProbe) endpoint(db *gorm.DB, id uint64) (*Channel, error) {
	snap, err := loadRouteSnapshot(db)
	if err != nil {
		return nil, ErrProbeTarget
	}
	for i := range snap.channels {
		ch := &snap.channels[i]
		if ch.ID != id {
			continue
		}
		if ch.OwnerOrgID != 0 || ch.isAdvancedCustom() || ch.Proxy != "" || ch.Converter != "" || ch.DefaultForwardRuleID != 0 || ch.ModelForwardRuleID(p.Model) != 0 || !ch.ServesModel(p.Model) {
			break
		}
		if len(ch.subTargets) == 0 && p.Profile.ConfigID == 0 {
			return ch, nil
		}
		for _, sub := range ch.subTargets {
			if sub.ConfigID == p.Profile.ConfigID && sub.APIKeyEnc != "" {
				return hydrateSubTarget(ch, sub, &routedCandidate{ch: ch}), nil
			}
		}
		break
	}
	return nil, ErrProbeTarget
}

func probeClient(mode, address string) (*http.Client, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, ErrProbeTarget
	}
	switch mode {
	case "loopback":
		// Numeric literals only: no DNS, proxy or alternate host resolution.
		if u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() {
			return nil, ErrProbeTarget
		}
	case "authorized_https":
		if u.Scheme != "https" {
			return nil, ErrProbeTarget
		}
	default:
		return nil, ErrProbeDisabled
	}
	client := NewGuardedClient(12*time.Second, mode == "loopback")
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client, nil
}

func (r *Relay) ProbeChannelProtocol(ctx context.Context, id uint64, request ProtocolProbe) (ProtocolEvidence, error) {
	mode := r.protocolPolicy().ProbeMode
	if mode != "loopback" && mode != "authorized_https" {
		return ProtocolEvidence{}, ErrProbeDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	ch, err := request.endpoint(r.DB.WithContext(ctx), id)
	if err != nil {
		return ProtocolEvidence{}, err
	}
	p := request.Profile
	if p.Evidence != (ProtocolEvidence{}) || p.Suspended || p.validate(ch) != nil || r.ResolveUpstreamModel(ch, request.Model) != p.Model {
		return ProtocolEvidence{}, ErrProbeTarget
	}
	target, err := newProbeTarget(ch, p, mode)
	if err != nil {
		return ProtocolEvidence{}, err
	}
	if !r.directProtocolTarget(ch, request.Model, p, target.path) {
		return ProtocolEvidence{}, ErrProbeTarget
	}
	accounts := activeProtocolAccounts(ch)
	if len(accounts) == 0 || len(accounts) > 16 || len(accounts)*len(p.Features) > 64 {
		return ProtocolEvidence{}, ErrProbeTarget
	}
	verified, err := ProbeProtocol(ctx, ch, p, r.Now(), func(ctx context.Context, _ RelayMode, _, feature string) error {
		// A failed or rotated account invalidates the entire profile. Keep
		// network I/O outside the publication transaction.
		for _, account := range accounts {
			if account.ChannelID != ch.ID || ValidateDispatchCredential(ctx, r.DB, ch, 0, account.ID, request.Model, account.Enc) != nil || r.protocolPolicy().ProbeMode != mode || !r.currentProtocolAccounts(ctx, ch) {
				return ErrProbeChanged
			}
			credential, err := r.Keyring.Decrypt(account.Enc)
			if err != nil || !usableCredential(credential) {
				return ErrProbeFailed
			}
			if err := target.check(ctx, credential, feature); err != nil {
				return ErrProbeFailed
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrProbeChanged) {
			return ProtocolEvidence{}, ErrProbeChanged
		}
		return ProtocolEvidence{}, ErrProbeFailed
	}
	err = r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked Channel
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND status=1 AND owner_org_id=0", id).Take(&locked).Error != nil || locked.ConfigJSON != ch.ConfigJSON {
			return ErrProbeChanged
		}
		current, err := request.endpoint(tx, id)
		if err != nil || !r.directProtocolTarget(current, request.Model, p, target.path) || verified.fingerprint(current) != verified.Evidence.Fingerprint {
			return ErrProbeChanged
		}
		cfg, err := mergeProtocolProfile(locked.ConfigJSON, verified)
		if err != nil {
			return err
		}
		q := tx.Model(&locked).Update("config_json", cfg)
		if q.Error != nil || q.RowsAffected != 1 {
			return ErrProbeChanged
		}
		return nil
	})
	if err != nil {
		return ProtocolEvidence{}, ErrProbeChanged
	}
	r.InvalidateCache(KindChannel, "")
	return verified.Evidence, nil
}

func mergeProtocolProfile(raw string, p ProtocolProfile) (string, error) {
	config := map[string]json.RawMessage{}
	if strings.TrimSpace(raw) != "" && (json.Unmarshal([]byte(raw), &config) != nil || config == nil) {
		return "", ErrProbeTarget
	}
	var rows []json.RawMessage
	if existing := config["protocols"]; existing != nil && json.Unmarshal(existing, &rows) != nil {
		return "", ErrProbeTarget
	}
	keep := rows[:0]
	for _, row := range rows {
		var old ProtocolProfile
		if json.Unmarshal(row, &old) != nil {
			return "", ErrProbeTarget
		}
		if old.ConfigID != p.ConfigID || old.Model != p.Model || old.Operation != p.Operation || old.Version != p.Version {
			keep = append(keep, row)
		}
	}
	if len(keep) >= 512 {
		return "", ErrProbeTarget
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if config["protocols"], err = json.Marshal(append(keep, b)); err != nil {
		return "", err
	}
	data, err := json.Marshal(config)
	if err != nil || len(data) > 1<<20 {
		return "", fmt.Errorf("invalid channel protocol configuration")
	}
	return string(data), nil
}
