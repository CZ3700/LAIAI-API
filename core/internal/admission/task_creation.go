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
var countTaskCreation = redis.NewScript(`
local minute=tonumber(ARGV[1])
local now=tonumber(ARGV[2])
local ttl=tonumber(ARGV[3])
if now<0 then now=tonumber(redis.call('TIME')[1]) end
if math.floor(now/60)~=minute then return -1 end
for i=2,#KEYS do
 if redis.call('SISMEMBER',KEYS[1],KEYS[i])==0 then
  local used=tonumber(redis.call('GET',KEYS[i]) or '0')
  if not used or used<0 or used~=math.floor(used) then return -1 end
  if used>=tonumber(ARGV[i+2]) then return 0 end
 end
end
for i=2,#KEYS do
 if redis.call('SADD',KEYS[1],KEYS[i])==1 then
  redis.call('INCR',KEYS[i])
  if redis.call('PTTL',KEYS[i])<ttl then redis.call('PEXPIRE',KEYS[i],ttl) end
 end
end
redis.call('PEXPIRE',KEYS[1],ttl)
return 1`)

// CountTaskCreation requires a durable, server-issued task ID. A batch cannot
// identify which task spent a local grant. Replaying a batch on another node
// could also give out the remaining grants twice.
func (w *Windows) CountTaskCreation(ctx context.Context, taskID string, limits []Limit) int {
	if len(limits) == 0 {
		return 0
	}
	if taskID == "" || ctx.Err() != nil {
		return http.StatusServiceUnavailable
	}
	at := w.clock()
	minute := at.Unix() / 60
	op := opPrefix + "task:" + hashScope(taskID) + ":" + strconv.FormatInt(minute, 10)
	keys := []string{op}
	for _, v := range limits {
		if v.Seconds != 60 || v.Max <= 0 || v.Max > 1<<51 {
			return http.StatusServiceUnavailable
		}
		keys = append(keys, rateCounterKey(v.Scope, minute))
	}
	if w.Redis == nil {
		return w.countLocalCreation(at, op, keys[1:], limits)
	}
	now := int64(-1)
	if w.Now != nil {
		now = at.Unix()
	}
	args := []any{minute, now, creationReceiptTTL.Milliseconds()}
	for _, v := range limits {
		args = append(args, v.Max)
	}
	bounded, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	res, err := countTaskCreation.Run(bounded, w.Redis, keys, args...).Int()
	if err != nil || bounded.Err() != nil || res < 0 {
		return http.StatusServiceUnavailable
	}
	if res == 0 {
		return http.StatusTooManyRequests
	}
	return 0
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
