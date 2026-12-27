package admission

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// RatePolicy is independent of maximum concurrency. Preallocation applies to
// request counts only. A TPM reservation always talks to its window owner.
type RatePolicy struct {
	CountRPM    int            `json:"count_rpm"`
	ProviderRPM map[string]int `json:"provider_rpm"`
	LocalBatch  int            `json:"local_batch"`
	StrictTPM   bool           `json:"strict_tpm"`
}

func ParseRates(raw string, shared bool) (RatePolicy, error) {
	var p RatePolicy
	if strings.TrimSpace(raw) == "" {
		return p, nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") || d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF {
		return RatePolicy{}, errors.New("invalid window policy")
	}
	if p.CountRPM < 0 || p.CountRPM > 1_000_000_000 {
		return RatePolicy{}, errors.New("invalid count_rpm")
	}
	if p.LocalBatch < 0 || p.LocalBatch > 1000 || p.LocalBatch > 0 && !shared {
		return RatePolicy{}, errors.New("local_batch requires Redis and 1..1000")
	}
	for k, v := range p.ProviderRPM {
		if v < 1 || v > 1_000_000_000 || k == "" || strings.ToLower(strings.TrimSpace(k)) != k {
			return RatePolicy{}, errors.New("invalid provider_rpm entry")
		}
	}
	return p, nil
}

type Limit struct {
	Scope   string
	Max     int64
	Seconds int64
}

type balance struct {
	n     int64
	until time.Time
}

type Windows struct {
	Policy RatePolicy
	Redis  *redis.Client
	// Nil uses the Redis clock for shared quotas. Dedicated fake clocks can
	// exercise multiple windows synchronously without pausing real transports.
	Now      func() time.Time
	Lifetime time.Duration
	mu       sync.Mutex
	localID  string
	local    map[string]balance
	grants   map[string]balance
	refills  map[string]*refillGate
	sweep    time.Time
}

type Receipt struct {
	windows  *Windows
	keys     []string
	owner    string
	units    int64
	batchKey string
	expires  time.Time
	Window   int64
	once     sync.Once
	err      error
}

func (w *Windows) clock() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Windows) cleanup(now time.Time) {
	if now.Before(w.sweep) {
		return
	}
	w.sweep = now.Add(time.Minute)
	for _, state := range []map[string]balance{w.local, w.grants} {
		for k, b := range state {
			if !b.until.After(now) {
				delete(state, k)
			}
		}
	}
}

func hashScope(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

func rateCounterKey(scope string, epoch int64) string {
	return "laiai:{rate}:v2:" + hashScope(scope) + ":" + strconv.FormatInt(epoch, 10)
}

// Only grants for the same ordered counters, window and caps can be pooled.
func grantScope(keys []string, limits []Limit) string {
	var scope strings.Builder
	for i, key := range keys {
		fmt.Fprintf(&scope, "%s=%d;", key, limits[i].Max)
	}
	return scope.String()
}

// A cold pool has one local refiller at a time. The same scope includes
// all the counters, their caps and windows. Hot consumers never wait here.
type refillGate struct {
	turn  chan struct{}
	users int
}

// lockRefill shares the caller's bounded Redis deadline. No grant mutex
// is held while waiting for a predecessor or communicating with Redis.
func (w *Windows) lockRefill(ctx context.Context, scope string) func() {
	w.mu.Lock()
	g := w.refills[scope]
	if g == nil {
		if w.refills == nil {
			w.refills = make(map[string]*refillGate)
		}
		g = &refillGate{turn: make(chan struct{}, 1)}
		w.refills[scope] = g
	}
	g.users++
	w.mu.Unlock()

	drop := func() {
		w.mu.Lock()
		g.users--
		if g.users == 0 {
			delete(w.refills, scope)
		}
		w.mu.Unlock()
	}
	select {
	case g.turn <- struct{}{}:
		return func() {
			<-g.turn
			drop()
		}
	case <-ctx.Done():
		drop()
		return nil
	}
}

// Recheck the pool only after the previous response has been published.
// A takeover must confirm its own Redis receipt and cannot use a spare.
func (w *Windows) beginRefill(ctx, bounded context.Context, r *Receipt, allowLocal bool) (release func(), held bool, status int) {
	release = w.lockRefill(bounded, r.batchKey)
	now := w.clock()
	switch {
	case ctx.Err() != nil:
		status = http.StatusServiceUnavailable
	case release == nil || bounded.Err() != nil || !r.expires.After(now):
		status = http.StatusTooManyRequests
	case allowLocal:
		held = w.takeLocalGrant(r.batchKey)
	}
	return
}

// A single Lua operation owns every related counter. Every key, including
// the operation receipt, has the same Redis Cluster slot. Never forward a
// raw key, user label or model payload into the Redis key space.
var reserveRate = redis.NewScript(`
local n=tonumber(ARGV[1])
local ttl=tonumber(ARGV[2])
local now=tonumber(ARGV[3])
if now < 0 then now=tonumber(redis.call('TIME')[1]) end
local prior=redis.call('GET',KEYS[1])
if prior then
 if tonumber(prior)==n then return 1 end
 return -1
end
for i=2,#KEYS do
 local off=4+(i-2)*3
 if math.floor(now/tonumber(ARGV[off+1]))~=tonumber(ARGV[off+2]) then return -2 end
 local current=tonumber(redis.call('GET',KEYS[i]) or '0')
 if current+n>tonumber(ARGV[off]) then return 0 end
end
for i=2,#KEYS do
 redis.call('INCRBY',KEYS[i],n)
 local remain=redis.call('PTTL',KEYS[i])
 if remain<ttl then redis.call('PEXPIRE',KEYS[i],ttl) end
end
redis.call('SET',KEYS[1],n,'PX',ttl)
return 1`)

var settleRate = redis.NewScript(`
local held=tonumber(redis.call('GET',KEYS[1]) or '-1')
if held==0 then return 1 end
if held<0 or held~=tonumber(ARGV[1]) then return 0 end
for i=2,#KEYS do
 local used=tonumber(redis.call('GET',KEYS[i]) or '-1')
 if used<held then return 0 end
end
for i=2,#KEYS do redis.call('INCRBY',KEYS[i],tonumber(ARGV[2])-held) end
redis.call('SET',KEYS[1],0,'KEEPTTL')
return 1`)

// Only a trusted, freshly generated operation ID may be passed. Reservations
// for the same logical key must be made once at ingress. Attempts have
// distinct IDs even on the same route and after an admission-only skip.
func (w *Windows) Reserve(ctx context.Context, id string, limits []Limit, units int64, tokens bool) (*Receipt, int) {
	if len(limits) == 0 {
		return nil, 0
	}
	if id == "" || ctx.Err() != nil || units <= 0 || units > 1<<51 {
		return nil, http.StatusServiceUnavailable
	}
	at := w.clock()
	batch := !tokens && w.Policy.LocalBatch > 0 && w.Redis != nil && units == 1
	ttl := 2 * time.Minute
	if tokens {
		ttl = max(30*time.Minute, w.Lifetime+5*time.Minute)
	}
	receipt := &Receipt{windows: w, owner: id, Window: at.Unix() / max(int64(1), limits[0].Seconds), units: units}
	minGrant := int64(w.Policy.LocalBatch)
	for _, v := range limits {
		if v.Max <= 0 || v.Max > 1<<51 || v.Seconds != 60 && v.Seconds != 1 {
			return nil, http.StatusServiceUnavailable
		}
		ep := at.Unix() / v.Seconds
		key := rateCounterKey(v.Scope, ep)
		receipt.keys = append(receipt.keys, key)
		minGrant = min(minGrant, v.Max)
		if batch {
			end := time.Unix((ep+1)*v.Seconds, 0)
			if receipt.expires.IsZero() || end.Before(receipt.expires) {
				receipt.expires = end
			}
		}
	}
	if w.Redis == nil {
		return w.reserveLocal(at, receipt, limits, ttl)
	}
	if batch {
		receipt.batchKey = grantScope(receipt.keys, limits)
		if w.takeLocalGrant(receipt.batchKey) {
			return receipt, 0
		}
	}
	bounded, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	if batch && minGrant > 1 {
		release, held, code := w.beginRefill(ctx, bounded, receipt, true)
		if release != nil {
			defer release()
		}
		if code != 0 {
			return nil, code
		}
		if held {
			return receipt, 0
		}
	}
	now := int64(-1)
	if w.Now != nil {
		now = at.Unix()
	}
	keys := append([]string{"laiai:{rate}:v2:op:" + hashScope(id+strings.Join(receipt.keys, ","))}, receipt.keys...)
	args := []any{units, ttl.Milliseconds(), now}
	for _, v := range limits {
		args = append(args, v.Max, v.Seconds, at.Unix()/v.Seconds)
	}
	take := func(n int64) (int, error) {
		args[0] = n
		return reserveRate.Run(bounded, w.Redis, keys, args...).Int()
	}
	n := units
	if batch {
		n = minGrant
	}
	res, err := take(n)
	if batch && err == nil && res == 0 && n > 1 {
		n = 1
		res, err = take(1)
	}
	if err != nil || res < 0 || bounded.Err() != nil {
		if batch {
			return nil, http.StatusTooManyRequests
		}
		return nil, http.StatusServiceUnavailable
	}
	if res == 0 {
		return nil, http.StatusTooManyRequests
	}
	if batch {
		if !receipt.expires.After(w.clock()) {
			return nil, http.StatusTooManyRequests
		}
		w.giveLocalGrant(receipt, n-1)
	} else {
		receipt.keys = keys
	}
	return receipt, 0
}

func (w *Windows) reserveLocal(now time.Time, r *Receipt, limits []Limit, ttl time.Duration) (*Receipt, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cleanup(now)
	for i, key := range r.keys {
		if w.local[key].n+r.units > limits[i].Max {
			return nil, http.StatusTooManyRequests
		}
	}
	if w.local == nil {
		w.local = make(map[string]balance)
	}
	for _, key := range r.keys {
		b := w.local[key]
		b.n += r.units
		b.until = now.Add(ttl)
		w.local[key] = b
	}
	return r, 0
}

func (w *Windows) takeLocalGrant(k string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	// Waiting for the balance lock may straddle a second or a minute.
	// The caller's timestamp selected a bucket; it cannot authorize use.
	at := w.clock()
	w.cleanup(at)
	b := w.grants[k]
	if b.n <= 0 || !b.until.After(at) {
		return false
	}
	b.n--
	w.grants[k] = b
	return true
}
func (w *Windows) giveLocalGrant(r *Receipt, n int64) {
	if n <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !r.expires.After(w.clock()) {
		return
	}
	if w.grants == nil {
		w.grants = make(map[string]balance)
	}
	w.grants[r.batchKey] = balance{w.grants[r.batchKey].n + n, r.expires}
}

var ErrSettlement = errors.New("admission window could not be reconciled")

// Explicit 0 is a refund. Absent or untrusted usage keeps the full reserve.
// Receipts retain their original limits, windows and store until completion.
func (r *Receipt) Settle(ctx context.Context, actual int64, known bool) error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		if !known || actual == r.units {
			return
		}
		if actual < 0 || actual > 1<<51 {
			r.err = ErrSettlement
			return
		}
		w := r.windows
		if r.batchKey != "" {
			w.giveLocalGrant(r, r.units-actual)
			return
		}
		if w.Redis != nil {
			r.err = r.settleShared(ctx, actual)
			return
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		r.err = w.settleLocalLocked(r.keys, r.units, actual)
	})
	return r.err
}

func (r *Receipt) settleShared(ctx context.Context, actual int64) error {
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 750*time.Millisecond)
	defer cancel()
	n, err := settleRate.Run(bounded, r.windows.Redis, r.keys, r.units, actual).Int()
	if err != nil || n != 1 {
		return ErrSettlement
	}
	return nil
}

func (w *Windows) settleLocalLocked(keys []string, units, actual int64) error {
	for _, key := range keys {
		if w.local[key].n < units {
			return ErrSettlement
		}
	}
	for _, key := range keys {
		b := w.local[key]
		b.n += actual - units
		w.local[key] = b
	}
	return nil
}
