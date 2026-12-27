package admission

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Pool is configured once at startup. Use the same slot for all dimensions:
// checking and committing across different slots would oversubscribe nodes.
type Pool struct {
	Policy Policy
	Redis  *redis.Client
	mu     sync.Mutex
	used   map[string]int
}
type Dimension struct {
	Key   string
	Limit int
}
type Lease struct {
	Context context.Context
	release func()
	once    sync.Once
}

func (l *Lease) Close() {
	if l != nil {
		l.once.Do(l.release)
	}
}

var ErrLeaseLost = errors.New("dispatch lease lost")

func (p *Pool) Dimensions(org uint64, parent, target string, parentCap int, class string) []Dimension {
	q := p.Policy
	var dims []Dimension
	add := func(name string, limit int) {
		if limit > 0 {
			dims = append(dims, Dimension{name, q.Share(limit)})
		}
	}
	// A realtime connection holds a total slot while its turns add only
	// response slots. Responses sockets can be idle: only each active turn
	// spends total and organization capacity. Both use the same class pools.
	if class != "ws_response" && class != "ws_socket" {
		add("total", q.Total)
		if q.Org > 0 {
			add("org:"+strconv.FormatUint(org, 10), q.Org)
		}
		if Background(class) && q.ReserveInteractive > 0 {
			dims = append(dims, Dimension{"background", q.Share(q.Total - q.ReserveInteractive)})
		}
	}
	switch class {
	case "ws_turn":
		class = "ws_response"
	case "ws_socket":
		class = "ws"
	}
	add("class:"+class, q.ClassLimit(class))
	if parent != "" {
		add("parent:"+parent, parentCap)
	}
	if target != "" {
		add("target:"+target, q.Target)
	}
	return dims
}

func (p *Pool) acquireLocal(dims []Dimension) (func(), int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range dims {
		if p.used[d.Key] >= d.Limit {
			return nil, http.StatusTooManyRequests
		}
	}
	if p.used == nil {
		p.used = make(map[string]int)
	}
	for _, d := range dims {
		p.used[d.Key]++
	}
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for i := len(dims) - 1; i >= 0; i-- {
			key := dims[i].Key
			p.used[key]--
			if p.used[key] == 0 {
				delete(p.used, key)
			}
		}
	}, 0
}

func (p *Pool) Acquire(ctx context.Context, id string, dims []Dimension, after func()) (*Lease, int) {
	if ctx.Err() != nil {
		return nil, http.StatusServiceUnavailable
	}
	if len(dims) == 0 {
		return &Lease{Context: ctx, release: after}, 0
	}
	if p.Policy.Shared {
		return p.acquireShared(ctx, id, dims, after)
	}
	release, code := p.acquireLocal(dims)
	if code != 0 {
		return nil, code
	}
	return &Lease{Context: ctx, release: func() { release(); after() }}, 0
}

// A renewal requires the same unexpired owner in every dimension. A delayed
// release is harmless because a new attempt always has a distinct nonce.
var update = redis.NewScript(`
local now = redis.call('TIME')
local t = tonumber(now[1])*1000+math.floor(tonumber(now[2])/1000)
local owner=ARGV[1]
local ttl=tonumber(ARGV[2])
for i,k in ipairs(KEYS) do
 redis.call('ZREMRANGEBYSCORE',k,'-inf',t)
 local exists=redis.call('ZSCORE',k,owner)
 if ARGV[3]=='renew' then
  if not exists then return -1 end
 elseif not exists and redis.call('ZCARD',k)>=tonumber(ARGV[3+i]) then
  return 0
 end
end
for i,k in ipairs(KEYS) do
 redis.call('ZADD',k,t+ttl,owner)
 local last=redis.call('ZREVRANGE',k,0,0,'WITHSCORES')
 redis.call('PEXPIREAT',k,tonumber(last[2])+1000)
end
return 1`)

var remove = redis.NewScript(`
for i,k in ipairs(KEYS) do redis.call('ZREM',k,ARGV[1]) end
return 1`)

func (p *Pool) acquireShared(parent context.Context, id string, dims []Dimension, after func()) (*Lease, int) {
	if p.Redis == nil || id == "" {
		return nil, http.StatusServiceUnavailable
	}
	ttl := p.Policy.TTL()
	keys := make([]string, 0, len(dims))
	args := []any{id, ttl.Milliseconds(), "acquire"}
	for _, d := range dims {
		keys = append(keys, "laiai:{dispatch}:v1:"+d.Key)
		args = append(args, d.Limit)
	}
	attempt := func(ctx context.Context) (time.Time, int) {
		start := time.Now()
		bounded, cancel := context.WithTimeout(ctx, min(500*time.Millisecond, ttl/4))
		defer cancel()
		n, err := update.Run(bounded, p.Redis, keys, args...).Int()
		if err != nil || n < 0 || bounded.Err() != nil || time.Since(start) >= ttl/3 {
			return start, http.StatusServiceUnavailable
		}
		if n == 0 {
			return start, http.StatusTooManyRequests
		}
		return start, 0
	}
	start, code := attempt(parent)
	if code != 0 {
		return nil, code
	}
	ctx, cancel := context.WithCancelCause(parent)
	done := make(chan struct{})
	// Keep a separate timer even if redis I/O ignores its context. Never let a
	// late success revive a lease after the conservative local deadline.
	args[2] = "renew"
	go func() {
		defer close(done)
		watchdog := time.AfterFunc(time.Until(start.Add(3*ttl/4)), func() { cancel(ErrLeaseLost) })
		defer watchdog.Stop()
		for {
			timer := time.NewTimer(time.Until(start.Add(ttl / 3)))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			next, status := attempt(ctx)
			if status != 0 || !watchdog.Stop() {
				cancel(ErrLeaseLost)
				return
			}
			start = next
			watchdog.Reset(time.Until(start.Add(3 * ttl / 4)))
		}
	}()
	return &Lease{Context: ctx, release: func() {
		cancel(context.Canceled)
		<-done
		bounded, stop := context.WithTimeout(context.Background(), min(300*time.Millisecond, ttl/4))
		defer stop()
		_ = remove.Run(bounded, p.Redis, keys, id).Err()
		after()
	}}, 0
}
