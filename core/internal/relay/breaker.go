package relay

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	breakerThreshold   = 5                // 连续可靠性失败 N 次 → open
	breakerCooldown    = 30 * time.Second // open → 半开 的冷却
	breakerProbeExpiry = 60 * time.Second // 半开探活无结果视为丢失，允许再探（防探活名额泄漏）
)

// The epoch fences in-flight results. Revision also changes on intermediate
// failures and probe claims so a stale operator action cannot clear them.
type circuitRecord struct {
	Epoch      uint64 `json:"epoch"`
	Revision   uint64 `json:"revision"`
	Failures   int    `json:"failures"`
	Until      int64  `json:"until"`
	LeaseUntil int64  `json:"lease_until"`
	Lease      string `json:"lease"`
}

type CircuitStatus struct {
	ConfigID   uint64    `json:"config_id"`
	Melted     bool      `json:"is_melted"`
	Demoted    bool      `json:"is_demoted"`
	Remaining  int       `json:"remaining_seconds"`
	Failures   int       `json:"consecutive_failures"`
	Revision   uint64    `json:"revision"`
	ObservedAt time.Time `json:"observed_at"`
	Source     string    `json:"source"`
	Probing    bool      `json:"probing"`

	credentialDenied bool
}

type circuitStore struct {
	pending map[string]time.Time
	redis   *redis.Client
	clock   func() time.Time // deterministic tests; production uses the coordinator's clock
	mu      sync.Mutex
	local   map[string]circuitRecord
}

var (
	ErrCircuitConflict = errors.New("circuit revision changed")
	ErrCircuitUnknown  = errors.New("circuit state unavailable")
	errCircuitOpen     = errors.New("circuit open")
)

type CircuitOutcome uint8

const (
	CircuitCanceled CircuitOutcome = iota
	CircuitSuccess
	CircuitFailure
)

type CircuitPermit struct {
	r            *Relay
	channelID    uint64
	key          string
	config       uint64
	epoch        uint64
	lease        string
	once         sync.Once
	credential   *CircuitPermit
	isCredential bool
}

func circuitTarget(ch *Channel) (string, uint64) {
	id := finalConfigID(ch)
	if id != 0 {
		return "laiai:circuit:v2:cfg:" + strconv.FormatUint(id, 10), id
	}
	return "laiai:circuit:v2:ch:" + strconv.FormatUint(ch.ID, 10), 0
}

func statusOf(state circuitRecord, cfg uint64, source string, now time.Time) CircuitStatus {
	ms := now.UnixMilli()
	until := max(state.Until, state.LeaseUntil)
	return CircuitStatus{ConfigID: cfg, Source: source, ObservedAt: now.UTC(), Failures: state.Failures, Revision: state.Revision,
		Melted: state.Until != 0, Demoted: state.Failures > 0, Remaining: int(max(int64(0), until-ms+999) / 1000), Probing: state.LeaseUntil > ms}
}

// A healthy, closed circuit is a read-only fast path. The compare-and-set
// encompasses the entire record (including epoch), not just the failure
// counter. Admission and administrative reset linearize at the same key.
var circuitWrite = redis.NewScript(`
local current = redis.call('GET',KEYS[1]) or ''
if current~=ARGV[1] then return 0 end
redis.call('SET',KEYS[1],ARGV[2],'EX',ARGV[3])
return 1`)

func (s *circuitStore) change(ctx context.Context, key string, cfg uint64, edit func(*circuitRecord, time.Time) error) (CircuitStatus, error) {
	unavailable := CircuitStatus{Source: "unknown", ConfigID: cfg, ObservedAt: time.Now().UTC()}
	if ctx.Err() != nil {
		return unavailable, ErrCircuitUnknown
	}
	if s.redis == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		now := time.Now()
		if s.clock != nil {
			now = s.clock()
		}
		record := s.local[key]
		prev := record
		err := edit(&record, now)
		if err == nil && record != prev {
			record.Revision++
			if s.local == nil {
				s.local = map[string]circuitRecord{}
			}
			s.local[key] = record
		}
		return statusOf(record, cfg, "local", now), err
	}
	// The normal path needs one round trip. Read clock and state together,
	// minimizing skew when one of the relay hosts has a bad wall clock.
	for range 12 {
		var raw *redis.StringCmd
		var instant *redis.TimeCmd
		_, err := s.redis.Pipelined(ctx, func(p redis.Pipeliner) error {
			raw = p.Get(ctx, key)
			instant = p.Time(ctx)
			return nil
		})
		if err != nil && !errors.Is(err, redis.Nil) || instant.Err() != nil {
			return unavailable, ErrCircuitUnknown
		}
		now := instant.Val()
		if s.clock != nil {
			now = s.clock()
		}
		var record circuitRecord
		if raw.Err() == nil {
			if json.Unmarshal([]byte(raw.Val()), &record) != nil || record.Revision == 0 || record.Failures < 0 {
				return unavailable, ErrCircuitUnknown
			}
		} else if !errors.Is(raw.Err(), redis.Nil) {
			return unavailable, ErrCircuitUnknown
		}
		prev := record
		if err := edit(&record, now); err != nil {
			return statusOf(prev, cfg, "redis", now), err
		}
		if record == prev {
			return statusOf(record, cfg, "redis", now), nil
		}
		record.Revision++
		body, _ := json.Marshal(record)
		ok, err := circuitWrite.Run(ctx, s.redis, []string{key}, raw.Val(), body, 7*86400).Int()
		if err != nil {
			return unavailable, ErrCircuitUnknown
		}
		if ok == 1 {
			// Retain the last negative observation for diagnosis. No relay
			// may independently probe using local state during a partition.
			s.mu.Lock()
			if s.local == nil {
				s.local = map[string]circuitRecord{}
			}
			if prev := s.local[key]; prev.Revision < record.Revision {
				s.local[key] = record
			}
			s.mu.Unlock()
			return statusOf(record, cfg, "redis", now), nil
		}
	}
	return unavailable, ErrCircuitUnknown
}

func (r *Relay) AdmitTarget(ctx context.Context, ch *Channel) (*CircuitPermit, CircuitStatus, error) {
	if ch == nil || ch.ID == 0 {
		return nil, CircuitStatus{Source: "unknown"}, ErrCircuitUnknown
	}
	key, cfg := circuitTarget(ch)
	permit, status, err := r.admitCircuit(ctx, ch.ID, key, cfg)
	if permit == nil || ch.SelectedConfigID == 0 || ch.credentialVersion == "" {
		return permit, status, err
	}
	// A shared config can inherit different accounts from different parents.
	// Only this configuration and this version of its credential cool down.
	accountKey := "laiai:circuit:v2:account:" + strconv.FormatUint(cfg, 10) + ":" + ch.credentialVersion
	account, accountStatus, err := r.admitCircuit(ctx, ch.ID, accountKey, cfg)
	if account == nil {
		permit.Finish(CircuitCanceled)
		accountStatus.credentialDenied = true
		return nil, accountStatus, err
	}
	account.isCredential = true
	permit.credential = account
	return permit, status, nil
}

func (r *Relay) admitCircuit(ctx context.Context, channelID uint64, key string, cfg uint64) (*CircuitPermit, CircuitStatus, error) {
	permit := &CircuitPermit{r: r, key: key, channelID: channelID, config: cfg}
	status, err := r.circuits.change(ctx, key, cfg, func(rec *circuitRecord, now time.Time) error {
		permit.epoch, permit.lease = rec.Epoch, ""
		if rec.Until == 0 {
			return nil
		}
		if rec.Until > now.UnixMilli() || rec.LeaseUntil > now.UnixMilli() {
			return errCircuitOpen
		}
		permit.lease = newRequestID()
		rec.Lease, rec.LeaseUntil = permit.lease, now.Add(breakerProbeExpiry).UnixMilli()
		return nil
	})
	if errors.Is(err, errCircuitOpen) {
		return nil, status, nil
	}
	if err != nil {
		return nil, status, err
	}
	return permit, status, nil
}

func (p *CircuitPermit) Finish(outcome CircuitOutcome) {
	p.finish(outcome, breakerThreshold)
}

func (p *CircuitPermit) finish(outcome CircuitOutcome, threshold int) {
	if p == nil {
		return
	}
	p.once.Do(func() {
		if p.credential != nil {
			// A network error says nothing about the selected credential.
			// An explicit account rejection was already handled separately.
			if outcome == CircuitSuccess {
				p.credential.Finish(CircuitSuccess)
			} else {
				p.credential.Finish(CircuitCanceled)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		status, err := p.r.circuits.change(ctx, p.key, p.config, func(rec *circuitRecord, now time.Time) error {
			if rec.Epoch != p.epoch || rec.Lease != p.lease || p.lease != "" && now.UnixMilli() >= rec.LeaseUntil {
				return nil
			}
			rec.Lease, rec.LeaseUntil = "", 0
			switch outcome {
			case CircuitSuccess:
				if rec.Until != 0 {
					rec.Epoch++
				}
				rec.Until, rec.Failures = 0, 0
			case CircuitFailure:
				rec.Failures++
				if rec.Failures >= threshold || rec.Until != 0 {
					rec.Epoch++
					rec.Until = now.Add(breakerCooldown).UnixMilli()
				}
			}
			return nil
		})
		if err != nil && p.r.Log != nil {
			p.r.Log.Warn("target circuit update unavailable", "channel", p.channelID, "config", p.config)
		}
		if !p.isCredential && status.Melted && outcome == CircuitFailure {
			p.r.aff.evictTarget(ctx, p.channelID, p.config)
		}
	})
}

func (r *Relay) ReadCircuit(ctx context.Context, ch *Channel) (CircuitStatus, error) {
	key, cfg := circuitTarget(ch)
	return r.circuits.change(ctx, key, cfg, func(*circuitRecord, time.Time) error { return nil })
}

func (r *Relay) ResetCircuit(ctx context.Context, ch *Channel, expected uint64) (CircuitStatus, int, error) {
	key, cfg := circuitTarget(ch)
	count := 0
	state, err := r.circuits.change(ctx, key, cfg, func(rec *circuitRecord, _ time.Time) error {
		if rec.Revision != expected {
			return ErrCircuitConflict
		}
		if rec.Failures > 0 || rec.Until != 0 {
			count = 1
		}
		*rec = circuitRecord{Epoch: rec.Epoch + 1, Revision: rec.Revision}
		return nil
	})
	if err != nil {
		return state, 0, err
	}
	return state, count, nil
}

// ReadCircuits pipelines independent target keys, including keys on different
// Redis slots. A failed read is an explicit unknown state, never green.
func (r *Relay) ReadCircuits(ctx context.Context, targets []Channel) ([]CircuitStatus, error) {
	result := make([]CircuitStatus, len(targets))
	if r.circuits.redis == nil {
		for i := range targets {
			status, err := r.ReadCircuit(ctx, &targets[i])
			if err != nil {
				return nil, err
			}
			result[i] = status
		}
		return result, nil
	}
	keys := map[string]*redis.StringCmd{}
	var clock *redis.TimeCmd
	_, err := r.circuits.redis.Pipelined(ctx, func(p redis.Pipeliner) error {
		for i := range targets {
			key, _ := circuitTarget(&targets[i])
			if keys[key] == nil {
				keys[key] = p.Get(ctx, key)
			}
		}
		clock = p.Time(ctx)
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) || clock.Err() != nil {
		return nil, ErrCircuitUnknown
	}
	for i := range targets {
		key, cfg := circuitTarget(&targets[i])
		raw := keys[key]
		var rec circuitRecord
		if raw.Err() == nil {
			if json.Unmarshal([]byte(raw.Val()), &rec) != nil || rec.Revision == 0 || rec.Failures < 0 {
				return nil, ErrCircuitUnknown
			}
		} else if !errors.Is(raw.Err(), redis.Nil) {
			return nil, ErrCircuitUnknown
		}
		result[i] = statusOf(rec, cfg, "redis", clock.Val())
	}
	return result, nil
}

// A user rejection or a credential / model-specific fault cannot reset
// another request's target failure streak or count as a successful probe.
func (p *CircuitPermit) Rejected(status int) {
	if status >= 500 && status < 600 {
		p.Finish(CircuitFailure)
		return
	}
	p.Finish(CircuitCanceled)
}
