package relay

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/redis/go-redis/v9"
)

const (
	affinityTTL        = 5 * time.Minute
	maxAffinityEntries = 16384
	maxPrefixBytes     = 512
	affinityRevisions  = "laiai:{affinity}:v2:evictions"
)

func extractPromptPrefix(req map[string]any, limit int) []byte {
	msgs, ok := req["messages"].([]any)
	if !ok || len(msgs) == 0 {
		return nil
	}
	var b strings.Builder
	b.Grow(min(limit, 256))
	for _, rm := range msgs {
		m, ok := rm.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		if role != "" {
			b.WriteString(role[:min(len(role), limit-b.Len())])
			if b.Len() < limit {
				b.WriteByte(':')
			}
		}
		switch content := m["content"].(type) {
		case string:
			b.WriteString(content[:min(len(content), limit-b.Len())])
		case []any:
			for _, rawPart := range content {
				part, ok := rawPart.(map[string]any)
				if !ok {
					continue
				}
				if txt, ok := part["text"].(string); ok && txt != "" {
					b.WriteString(txt[:min(len(txt), limit-b.Len())])
				}
				if b.Len() >= limit {
					break
				}
			}
		}
		if b.Len() >= limit {
			break
		}
		b.WriteByte('\n')
	}
	s := b.String()
	if len(s) == 0 {
		return nil
	}
	if len(s) >= limit {
		return []byte(strings.ToValidUTF8(s[:limit], ""))
	}
	return []byte(s)
}

// Shared reads never trust a local hint. current is the value actually
// observed before dispatch, not a freshly-read generation after completion.
type affinityObservation struct {
	affinityChoice
	target     affinityTarget
	current    string
	generation uint64
	hit        bool
	valid      bool
}
type affinityEntry struct {
	value   string
	expires time.Time
	strict  bool
}
type affinityUpdate struct {
	seen affinityObservation
	next affinityTarget
}

type affinityStore struct {
	claims admission.Pool

	mu         sync.Mutex
	entries    map[string]affinityEntry
	evicted    map[string]uint64
	reset      uint64
	generation uint64
	redis      *redis.Client
	now        func() time.Time
	async      chan affinityUpdate
	done       chan struct{}

	hits, misses, constrained, evictions, obsolete, errors atomic.Uint64
}

func (s *affinityStore) init(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now != nil {
		s.now = now
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.entries == nil {
		s.entries = make(map[string]affinityEntry)
		s.evicted = make(map[string]uint64)
	}
}

func (s *affinityStore) useRedis(cli *redis.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.redis = cli
	s.claims.Redis = cli
	s.claims.Policy.Shared = cli != nil
}

func (s *affinityStore) startAsync(cli *redis.Client) {
	if cli == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.redis = cli
	s.claims.Redis = cli
	s.claims.Policy.Shared = cli != nil
	if s.async != nil {
		return
	}
	queue, done := make(chan affinityUpdate, 4096), make(chan struct{})
	s.async, s.done = queue, done
	go func() {
		defer close(done)
		for u := range queue {
			s.mu.Lock()
			draining := s.async != queue
			s.mu.Unlock()
			if draining {
				return
			}
			s.commit(context.Background(), u.seen, u.next)
		}
	}()
}

func (s *affinityStore) stopAsync() {
	s.mu.Lock()
	q, done := s.async, s.done
	s.async, s.done = nil, nil
	if q != nil {
		close(q)
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Only TTL refreshes may be dropped. New assignments and strict sessions
// are synchronously published for reads from a different gateway.
func (s *affinityStore) save(ctx context.Context, seen affinityObservation, next affinityTarget) {
	if !seen.valid || next.Parent == 0 {
		return
	}
	if !seen.strict && seen.hit && seen.target == next {
		s.mu.Lock()
		if s.async != nil {
			select {
			case s.async <- affinityUpdate{seen, next}:
			default:
				s.obsolete.Add(1)
			}
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
	s.commit(ctx, seen, next)
}

func redisAffKey(k string) string { return "laiai:{affinity}:v2:session:" + k }

// Compare decimal revision strings without converting 64-bit identifiers
// or counters through Lua doubles. A parent revocation covers its children,
// while a config revocation follows that config across all of its parents.
const affinityWatermarkLua = `
local function after(a,b)
 return #a>#b or (#a==#b and a>b)
end
local function invalidated(parent,cfg)
 local p=redis.call('HGET',KEYS[1],parent) or '0'
 if cfg=='0' then return p end
 local c=redis.call('HGET',KEYS[1],'cfg:'..cfg) or '0'
 if after(c,p) then return c end
 return p
end
`

var readAffinity = redis.NewScript(affinityWatermarkLua + `
local g=redis.call('HGET',KEYS[1],'global') or '0'
local val=redis.call('GET',KEYS[2]) or ''
local parent,cfg=string.match(val,'^(%d+)/(%d+)/')
local gone='0'
if parent then gone=invalidated(parent,cfg) end
return {g,val,gone}`)

var writeAffinity = redis.NewScript(affinityWatermarkLua + `
local g=redis.call('HGET',KEYS[1],'global') or '0'
if after(ARGV[1],g) or after(invalidated(ARGV[5],ARGV[6]),ARGV[1]) then return 0 end
if (redis.call('GET',KEYS[2]) or '')~=ARGV[2] then return 0 end
redis.call('SET',KEYS[2],ARGV[3],'PX',ARGV[4])
return 1`)

var invalidateAffinity = redis.NewScript(`
local n=redis.call('HINCRBY',KEYS[1],'global',1)
redis.call('HSET',KEYS[1],ARGV[1],n)
return n`)

func decodeAffinity(value string) (affinityTarget, uint64, error) {
	parts := strings.Split(value, "/")
	if len(parts) != 5 || parts[3] == "" || parts[4] == "" {
		return affinityTarget{}, 0, errors.New("invalid affinity value")
	}
	parent, e1 := strconv.ParseUint(parts[0], 10, 64)
	cfg, e2 := strconv.ParseUint(parts[1], 10, 64)
	gen, e3 := strconv.ParseUint(parts[2], 10, 64)
	if parent == 0 || e1 != nil || e2 != nil || e3 != nil {
		return affinityTarget{}, 0, errors.New("invalid affinity identity")
	}
	return affinityTarget{Parent: parent, Config: cfg, Digest: parts[3]}, gen, nil
}

func (s *affinityStore) observe(ctx context.Context, choice affinityChoice) (affinityObservation, error) {
	o := affinityObservation{affinityChoice: choice}
	if choice.key == "" {
		return o, nil
	}
	var removed uint64
	s.mu.Lock()
	cli := s.redis
	if cli == nil {
		o.generation = s.generation
		if v, ok := s.entries[choice.key]; ok {
			if v.expires.After(s.now()) {
				o.current = v.value
			} else {
				delete(s.entries, choice.key)
			}
		}
		if o.current != "" {
			target, _, _ := decodeAffinity(o.current)
			removed = s.invalidated(target)
		}
	}
	s.mu.Unlock()
	if cli != nil {
		bounded, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		row, err := readAffinity.Run(bounded, cli, []string{affinityRevisions, redisAffKey(choice.key)}).StringSlice()
		if err != nil || len(row) != 3 {
			s.errors.Add(1)
			return o, errors.New("affinity storage unavailable")
		}
		o.current = row[1]
		var e1, e2 error
		o.generation, e1 = strconv.ParseUint(row[0], 10, 64)
		removed, e2 = strconv.ParseUint(row[2], 10, 64)
		if e1 != nil || e2 != nil {
			return o, errors.New("invalid affinity generation")
		}
	}
	if o.current != "" {
		target, gen, err := decodeAffinity(o.current)
		if err != nil {
			return o, err
		}
		if gen >= removed && gen <= o.generation {
			o.target = target
			o.hit = true
			s.hits.Add(1)
		} else if choice.strict {
			s.constrained.Add(1)
			return o, errors.New("pinned account unavailable")
		}
	}
	o.valid = true
	if !o.hit {
		s.misses.Add(1)
	}
	return o, nil
}

func (s *affinityStore) commit(ctx context.Context, o affinityObservation, next affinityTarget) bool {
	if !o.valid || next.Parent == 0 || o.key == "" || o.ttl <= 0 || o.strict && o.hit && next != o.target {
		return false
	}
	value := fmt.Sprintf("%d/%d/%d/%s/%s", next.Parent, next.Config, o.generation, next.Digest, newRequestID())
	s.mu.Lock()
	cli := s.redis
	if cli == nil {
		defer s.mu.Unlock()
		now := s.now()
		old := s.entries[o.key]
		if !old.expires.After(now) {
			old.value = ""
		}
		if o.generation > s.generation || o.generation < max(s.reset, s.invalidated(next)) || o.current != old.value {
			s.obsolete.Add(1)
			return false
		}
		if len(s.entries) >= maxAffinityEntries {
			for k, e := range s.entries {
				if !e.expires.After(now) || !e.strict && k != o.key {
					delete(s.entries, k)
					break
				}
			}
			if _, ok := s.entries[o.key]; !ok && len(s.entries) >= maxAffinityEntries {
				return false
			}
		}
		s.entries[o.key] = affinityEntry{value, now.Add(o.ttl), o.strict}
		return true
	}
	s.mu.Unlock()
	bounded, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	ok, err := writeAffinity.Run(bounded, cli, []string{affinityRevisions, redisAffKey(o.key)}, o.generation, o.current, value, o.ttl.Milliseconds(), next.Parent, next.Config).Int()
	if err != nil {
		s.errors.Add(1)
		return false
	}
	if ok != 1 {
		s.obsolete.Add(1)
		return false
	}
	return true
}

// Strict entries survive local invalidation so subsequent authorization
// checks cannot silently turn a constrained session into a fresh route.
func (s *affinityStore) clearLocal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	s.reset = s.generation
	for k, e := range s.entries {
		if !e.strict {
			delete(s.entries, k)
		}
	}
}

func (s *affinityStore) invalidated(t affinityTarget) uint64 {
	rev := s.evicted[strconv.FormatUint(t.Parent, 10)]
	if t.Config != 0 {
		rev = max(rev, s.evicted["cfg:"+strconv.FormatUint(t.Config, 10)])
	}
	return rev
}

func (s *affinityStore) evictChannel(ctx context.Context, id uint64) {
	s.evictTarget(ctx, id, 0)
}

func (s *affinityStore) evictTarget(ctx context.Context, id, cfg uint64) {
	if id == 0 {
		return
	}
	key := strconv.FormatUint(id, 10)
	if cfg != 0 {
		key = "cfg:" + strconv.FormatUint(cfg, 10)
	}
	s.evictions.Add(1)
	s.mu.Lock()
	cli := s.redis
	if cli == nil {
		if s.evicted == nil {
			s.evicted = make(map[string]uint64)
		}
		s.generation++
		s.evicted[key] = s.generation
	}
	s.mu.Unlock()
	if cli != nil {
		bounded, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		if err := invalidateAffinity.Run(bounded, cli, []string{affinityRevisions}, key).Err(); err != nil {
			s.errors.Add(1)
		}
	}
}

// A first use must not let two simultaneous requests establish different
// accounts. The temporary claim never makes an incomplete result reusable.
func (s *affinityStore) begin(ctx context.Context, c affinityChoice) (affinityObservation, *admission.Lease, int) {
	o, err := s.observe(ctx, c)
	if !c.strict {
		return o, nil, 0
	}
	if err != nil {
		return o, nil, 503
	}
	if o.hit {
		return o, nil, 0
	}
	l, code := s.claims.Acquire(ctx, newRequestID(), []admission.Dimension{{Key: "affinity:" + c.key, Limit: 1}}, func() {})
	if code != 0 {
		return o, nil, code
	}
	// A previous first-use claim can have just committed and released.
	o, err = s.observe(l.Context, c)
	if err != nil {
		l.Close()
		return o, nil, 503
	}
	if o.hit {
		l.Close()
		return o, nil, 0
	}
	return o, l, 0
}
