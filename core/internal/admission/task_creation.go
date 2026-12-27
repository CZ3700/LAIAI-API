package admission

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const creationReceiptTTL = 2 * time.Minute

// The receipt is a set of charged counter keys, in the same Redis slot.
// A peer may have refreshed its policy between attempts. Check every newly
// enabled bucket before charging any, and never refund a disabled bucket.
// Only an initial debit can allocate a group. A replay charges one unit
// for each missing bucket and cannot reissue spare units to another node.
var countTaskCreation = redis.NewScript(`
local minute=tonumber(ARGV[1])
local now=tonumber(ARGV[2])
local ttl=tonumber(ARGV[3])
local n=tonumber(ARGV[4])
if now<0 then now=tonumber(redis.call('TIME')[1]) end
if math.floor(now/60)~=minute then return -1 end
if redis.call('SCARD',KEYS[1])>0 then n=1 end
for i=2,#KEYS do
 if redis.call('SISMEMBER',KEYS[1],KEYS[i])==0 then
  local used=tonumber(redis.call('GET',KEYS[i]) or '0')
  if not used or used<0 or used~=math.floor(used) then return -1 end
  local cap=tonumber(ARGV[i+3])
  if used>=cap then return 0 end
  if used+n>cap then n=1 end
 end
end
for i=2,#KEYS do
 if redis.call('SADD',KEYS[1],KEYS[i])==1 then
  redis.call('INCRBY',KEYS[i],n)
  if redis.call('PTTL',KEYS[i])<ttl then redis.call('PEXPIRE',KEYS[i],ttl) end
 end
end
redis.call('PEXPIRE',KEYS[1],ttl)
return n`)

func (w *Windows) creationCounters(minute int64, limits []Limit) ([]string, int64) {
	keys := make([]string, 0, len(limits))
	n := int64(max(1, w.Policy.LocalBatch))
	for _, v := range limits {
		if v.Seconds != 60 || v.Max <= 0 || v.Max > 1<<51 {
			return nil, 0
		}
		n = min(n, v.Max)
		keys = append(keys, rateCounterKey(v.Scope, minute))
	}
	return keys, n
}

func (w *Windows) creationGrant(minute int64, keys []string, limits []Limit) *Receipt {
	return &Receipt{
		windows: w, units: 1, Window: minute,
		batchKey: grantScope(keys, limits), expires: time.Unix((minute+1)*60, 0),
	}
}

// TaskGrant is owned by one admission attempt. Hot lookups are speculative.
// A waiter emerging from a cold refill holds one unit exclusively so that
// other waiters cannot be promised the same credit.
type TaskGrant struct {
	candidate *Receipt
	held      *Receipt
}

// Take is the last step in the PG admission transaction. Check the window
// again even if the unit was already held before opening the transaction.
func (g *TaskGrant) Take() *Receipt {
	r := g.candidate
	if r == nil {
		return nil
	}
	g.candidate = nil
	w := r.windows
	if g.held == nil && w.takeLocalGrant(r.batchKey, w.clock()) {
		g.held = r
	}
	if g.held == nil || w.clock().Unix()/60 != r.Window {
		return nil
	}
	return r
}

// Refund only after a known failure. Settle is idempotent and cannot
// carry a credit into another window.
func (g *TaskGrant) Refund(ctx context.Context) {
	g.candidate = nil
	if g.held != nil {
		_ = g.held.Settle(ctx, 0, true)
	}
}

func (w *Windows) LocalTaskCreationGrant(limits []Limit) *TaskGrant {
	if w.Policy.LocalBatch <= 0 || len(limits) == 0 {
		return nil
	}
	now := w.clock()
	minute := now.Unix() / 60
	keys, _ := w.creationCounters(minute, limits)
	if keys == nil {
		return nil
	}
	r := w.creationGrant(minute, keys, limits)
	w.mu.Lock()
	w.cleanup(now)
	b := w.grants[r.batchKey]
	w.mu.Unlock()
	if b.n <= 0 || !b.until.After(now) {
		return nil
	}
	return &TaskGrant{candidate: r}
}

// CountTaskCreation returns the status for callers that do not own a PG claim.
func (w *Windows) CountTaskCreation(ctx context.Context, taskID string, limits []Limit) int {
	status, _ := w.ReserveTaskCreation(ctx, taskID, limits)
	return status
}

// ReserveTaskCreation uses the durable, server-issued task ID. If the
// coordinator may have committed, keep the PG claim even on a batch 429.
// Only the original acknowledged reply can feed this minute's local pool.
func (w *Windows) ReserveTaskCreation(ctx context.Context, taskID string, limits []Limit) (status int, uncertain bool) {
	_, status, uncertain = w.AcquireTaskCreation(ctx, taskID, limits, false)
	return status, uncertain
}

// AcquireTaskCreation can return an available local withdrawal instead of
// sending a new debit. Only a first owner can use it. The refill gate is
// released before the caller touches PG, including on a local race.
func (w *Windows) AcquireTaskCreation(ctx context.Context, taskID string, limits []Limit, fresh bool) (local *TaskGrant, status int, uncertain bool) {
	if len(limits) == 0 {
		return nil, 0, false
	}
	if taskID == "" || ctx.Err() != nil {
		return nil, http.StatusServiceUnavailable, false
	}
	at := w.clock()
	minute := at.Unix() / 60
	op := opPrefix + "task:" + hashScope(taskID) + ":" + strconv.FormatInt(minute, 10)
	counters, n := w.creationCounters(minute, limits)
	if counters == nil {
		return nil, http.StatusServiceUnavailable, false
	}
	batch := w.Policy.LocalBatch > 0
	if w.Redis == nil {
		if batch {
			return nil, http.StatusTooManyRequests, false
		}
		return nil, w.countLocalCreation(at, op, counters, limits), false
	}
	now := int64(-1)
	if w.Now != nil {
		now = at.Unix()
	}
	keys := append([]string{op}, counters...)
	args := []any{minute, now, creationReceiptTTL.Milliseconds(), n}
	for _, v := range limits {
		args = append(args, v.Max)
	}
	bounded, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	if n > 1 {
		r := w.creationGrant(minute, counters, limits)
		release, held, code := w.beginRefill(ctx, bounded, r, fresh)
		if release != nil {
			defer release()
		}
		if code != 0 {
			return nil, code, false
		}
		if held {
			return &TaskGrant{candidate: r, held: r}, 0, false
		}
	}
	res, err := countTaskCreation.Run(bounded, w.Redis, keys, args...).Int64()
	if err != nil || bounded.Err() != nil || res < 0 || res > n {
		if batch {
			return nil, http.StatusTooManyRequests, true
		}
		return nil, http.StatusServiceUnavailable, true
	}
	if res == 0 {
		return nil, http.StatusTooManyRequests, false
	}
	if batch && w.clock().Unix()/60 != minute {
		return nil, http.StatusTooManyRequests, true
	}
	if res > 1 {
		w.giveLocalGrant(w.creationGrant(minute, counters, limits), res-1)
	}
	return nil, 0, false
}

func (w *Windows) countLocalCreation(at time.Time, op string, keys []string, limits []Limit) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cleanup(at)
	if w.local == nil {
		w.local = make(map[string]balance)
	}
	for i, key := range keys {
		if !w.local[op+key].until.After(at) && w.local[key].n >= limits[i].Max {
			return http.StatusTooManyRequests
		}
	}
	until := at.Add(creationReceiptTTL)
	for _, key := range keys {
		if !w.local[op+key].until.After(at) {
			w.local[key] = balance{n: w.local[key].n + 1, until: until}
			w.local[op+key] = balance{n: 1, until: until}
		}
	}
	return 0
}
