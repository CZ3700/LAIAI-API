package relay

import (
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
func (c *ttlCache[K, V]) getOrLoad(key K, load func() (V, error)) (V, error) {
	if c == nil {
		return load()
	}
	sh := c.shardFor(key)
	now := c.now()

	sh.mu.RLock()
	if e, ok := sh.entries[key]; ok && now.Sub(e.at) < c.ttl {
		v := e.val
		sh.mu.RUnlock()
		return v, nil
	}
	sh.mu.RUnlock()

	sfk := c.singleflightKey(key)
	if sfk == "" {
		return c.loadIntoShard(sh, key, load)
	}
	res, err, _ := sh.sf.Do(sfk, func() (any, error) {
		// Re-check under read lock in case a concurrent load populated it just before Do entered.
		checkNow := c.now()
		sh.mu.RLock()
		if e, ok := sh.entries[key]; ok && checkNow.Sub(e.at) < c.ttl {
			v := e.val
			sh.mu.RUnlock()
			return v, nil
		}
		sh.mu.RUnlock()
		return c.loadIntoShard(sh, key, load)
	})
	if err != nil {
		var zero V
		return zero, err
	}
	return res.(V), nil
}

func (c *ttlCache[K, V]) loadIntoShard(sh *ttlShard[K, V], key K, load func() (V, error)) (V, error) {
	sh.mu.RLock()
	genAtStart := sh.gen
	sh.mu.RUnlock()

	loadedAt := c.now()
	v, err := load()
	if err != nil {
		var zero V
		return zero, err
	}

	sh.mu.Lock()
	if sh.gen == genAtStart {
		sh.entries[key] = ttlEntry[V]{val: v, at: loadedAt}
		if loadedAt.Sub(sh.lastEvic) > c.ttl*10 {
			for k, e := range sh.entries {
				if loadedAt.Sub(e.at) >= c.ttl {
					delete(sh.entries, k)
				}
			}
			sh.lastEvic = loadedAt
		}
	}
	sh.mu.Unlock()
	return v, nil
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
	if sfk := c.singleflightKey(key); sfk != "" {
		sh.sf.Forget(sfk)
	}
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
	now := c.now()
	if e := c.ptr.Load(); e != nil && now.Sub(e.at) < c.ttl {
		return e.val, nil
	}

	res, err, _ := c.sf.Do("snap", func() (any, error) {
		checkNow := c.now()
		if e := c.ptr.Load(); e != nil && checkNow.Sub(e.at) < c.ttl {
			return e.val, nil
		}
		c.writeMu.Lock()
		genAtStart := c.gen
		c.writeMu.Unlock()

		loadedAt := c.now()
		v, err := load()
		if err != nil {
			return nil, err
		}

		c.writeMu.Lock()
		if c.gen == genAtStart {
			c.ptr.Store(&snapEntry[V]{val: v, at: loadedAt})
		}
		c.writeMu.Unlock()
		return v, nil
	})
	if err != nil {
		var zero V
		return zero, err
	}
	return res.(V), nil
}

func (c *snapCache[V]) invalidate() {
	if c == nil {
		return
	}
	c.writeMu.Lock()
	c.gen++
	c.ptr.Store(nil)
	c.writeMu.Unlock()
	c.sf.Forget("snap")
}
