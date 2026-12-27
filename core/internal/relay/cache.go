package relay

import (
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

const ttlCacheShards = 64
const ttlCacheShardMask = ttlCacheShards - 1

// 进程内 TTL 缓存（WS-2 热读缓存）：64 分片 RWMutex + 分片级 singleflight 防击穿 + clobber 防御。
// 只缓存"极少变、读极热"的运营配置（价目/倍率/活跃渠道快照），不缓存任何资金可变字段。

type ttlEntry[V any] struct {
	val V
	at  time.Time
}

type ttlShard[K comparable, V any] struct {
	mu       sync.RWMutex
	entries  map[K]ttlEntry[V]
	gen      uint64 // 每次 invalidate/invalidateAll 自增；getOrLoad 据此防 clobber
	lastEvic time.Time
	sf       singleflight.Group
	_        [24]byte // cache-line padding to minimize cross-core false sharing
}

type ttlCache[K comparable, V any] struct {
	shards [ttlCacheShards]ttlShard[K, V]
	ttl    time.Duration
	now    func() time.Time
	hashFn func(K) uint64
	sfKey  func(K) string
}

func fnv1aString(s string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

func mixUint64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func newTTLCache[K comparable, V any](ttl time.Duration, now func() time.Time) *ttlCache[K, V] {
	return newTTLCacheWithHash[K, V](ttl, now, nil, nil)
}

func newTTLCacheWithHash[K comparable, V any](ttl time.Duration, now func() time.Time, hashFn func(K) uint64, sfKeyFn func(K) string) *ttlCache[K, V] {
	if now == nil {
		now = time.Now
	}
	c := &ttlCache[K, V]{ttl: ttl, now: now, hashFn: hashFn, sfKey: sfKeyFn}
	for i := range c.shards {
		c.shards[i].entries = map[K]ttlEntry[V]{}
	}
	return c
}

func (c *ttlCache[K, V]) shardFor(key K) *ttlShard[K, V] {
	if c.hashFn != nil {
		return &c.shards[c.hashFn(key)&ttlCacheShardMask]
	}
	switch v := any(key).(type) {
	case string:
		return &c.shards[fnv1aString(v)&ttlCacheShardMask]
	case uint64:
		return &c.shards[mixUint64(v)&ttlCacheShardMask]
	default:
		return &c.shards[0]
	}
}

func (c *ttlCache[K, V]) singleflightKey(key K) string {
	if c.sfKey != nil {
		return c.sfKey(key)
	}
	if s, ok := any(key).(string); ok {
		return s
	}
	return ""
}

// getOrLoad 命中且未过期 → 仅持分片读锁返回；否则 singleflight 合并回源并在锁外 load，按 generation 防 clobber。
var errCacheSuperseded = errors.New("relay: configuration changed twice during load")
var errColdLoadCapacity = errors.New("relay: configuration load capacity exhausted")

// Cold queries are bounded across cache types. Never serve a stale credential
// as fallback. Concurrent hits on a single key still share one slot.
var coldLoads = make(chan struct{}, 64)

func boundedLoad[V any](load func() (V, error)) (V, error) {
	select {
	case coldLoads <- struct{}{}:
	default:
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case coldLoads <- struct{}{}:
		case <-timer.C:
			var zero V
			return zero, errColdLoadCapacity
		}
	}
	defer func() { <-coldLoads }()
	return load()
}

func (c *ttlCache[K, V]) getOrLoad(key K, load func() (V, error)) (V, error) {
	if c == nil {
		return load()
	}
	sh := c.shardFor(key)
	var zero V
	for range 2 {
		now := c.now()
		sh.mu.RLock()
		gen := sh.gen
		hit, ok := sh.entries[key]
		sh.mu.RUnlock()
		if ok && now.Sub(hit.at) < c.ttl {
			return hit.val, nil
		}
		fetch := func() (any, error) {
			at := c.now()
			sh.mu.RLock()
			entry, hit := sh.entries[key]
			current := gen == sh.gen
			sh.mu.RUnlock()
			if !current {
				return nil, errCacheSuperseded
			}
			if hit && at.Sub(entry.at) < c.ttl {
				return entry, nil
			}
			v, err := boundedLoad(load)
			if err != nil {
				return nil, err
			}
			entry = ttlEntry[V]{val: v, at: at}
			sh.mu.Lock()
			if sh.gen == gen {
				sh.entries[key] = entry
				if at.Sub(sh.lastEvic) > c.ttl*10 {
					for k, old := range sh.entries {
						if at.Sub(old.at) >= c.ttl {
							delete(sh.entries, k)
						}
					}
					sh.lastEvic = at
				}
			}
			sh.mu.Unlock()
			return entry, nil
		}
		var res any
		var err error
		if sfk := c.singleflightKey(key); sfk != "" {
			res, err, _ = sh.sf.Do(strconv.FormatUint(gen, 10)+"/"+sfk, fetch)
		} else {
			res, err = fetch()
		}
		sh.mu.RLock()
		current := sh.gen == gen
		sh.mu.RUnlock()
		if !current {
			continue
		}
		if err != nil {
			return zero, err
		}
		return res.(ttlEntry[V]).val, nil
	}
	return zero, errCacheSuperseded
}

func (c *ttlCache[K, V]) invalidate(key K) {
	if c == nil {
		return
	}
	sh := c.shardFor(key)
	sh.mu.Lock()
	delete(sh.entries, key)
	sh.gen++
	sh.mu.Unlock()

}

func (c *ttlCache[K, V]) invalidateAll() {
	if c == nil {
		return
	}
	for i := range c.shards {
		sh := &c.shards[i]
		sh.mu.Lock()
		sh.entries = map[K]ttlEntry[V]{}
		sh.gen++
		sh.mu.Unlock()
	}
}

type snapEntry[V any] struct {
	val V
	at  time.Time
}

// snapCache：无锁热读单值快照（atomic.Pointer），慢路径 singleflight 防击穿 + clobber 防御。
type snapCache[V any] struct {
	ptr     atomic.Pointer[snapEntry[V]]
	ttl     time.Duration
	now     func() time.Time
	writeMu sync.Mutex
	gen     uint64
	sf      singleflight.Group
}

func newSnapCache[V any](ttl time.Duration, now func() time.Time) *snapCache[V] {
	if now == nil {
		now = time.Now
	}
	return &snapCache[V]{ttl: ttl, now: now}
}

func (c *snapCache[V]) getOrLoad(load func() (V, error)) (V, error) {
	if c == nil {
		return load()
	}
	var zero V
	for range 2 {
		now := c.now()
		if e := c.ptr.Load(); e != nil && now.Sub(e.at) < c.ttl {
			return e.val, nil
		}
		c.writeMu.Lock()
		gen := c.gen
		c.writeMu.Unlock()
		res, err, _ := c.sf.Do(strconv.FormatUint(gen, 10), func() (any, error) {
			at := c.now()
			if e := c.ptr.Load(); e != nil && at.Sub(e.at) < c.ttl {
				return e, nil
			}
			v, err := boundedLoad(load)
			if err != nil {
				return nil, err
			}
			entry := &snapEntry[V]{val: v, at: at}
			c.writeMu.Lock()
			if c.gen == gen {
				c.ptr.Store(entry)
			}
			c.writeMu.Unlock()
			return entry, nil
		})
		c.writeMu.Lock()
		current := c.gen == gen
		c.writeMu.Unlock()
		if !current {
			continue
		}
		if err != nil {
			return zero, err
		}
		return res.(*snapEntry[V]).val, nil
	}
	return zero, errCacheSuperseded
}

func (c *snapCache[V]) invalidate() {
	if c == nil {
		return
	}
	c.writeMu.Lock()
	c.gen++
	c.ptr.Store(nil)
	c.writeMu.Unlock()
}
