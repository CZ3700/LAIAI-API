package relay

import (
	"net/http"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestR06AdapterModelPool(t *testing.T) {
	ctx := t.Context()
	client := testredis.Start(t)
	a, b := &Relay{invRedis: client}, &Relay{invRedis: client}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://fixture.invalid/path", nil)
	if err != nil {
		t.Fatal(err)
	}
	pool := poolID(req)
	key := "laiai:retry:v1:" + pool
	// Existing v1 origin state must remain authoritative after a rolling
	// upgrade. Model cooldowns must live on that same Redis Cluster key.
	if err := client.HSet(ctx, key, "u", 17, "c", 0).Err(); err != nil {
		t.Fatal(err)
	}
	model := adapterModelPool(req, &Channel{ID: 10}, 2, "deployment")
	budget := retryBudget{source: pool, adapterModelPool: model}
	resp := &http.Response{StatusCode: 429, Header: http.Header{}}
	resp.Header.Set("X-RateLimit-Scope", "model")
	resp.Header.Set("Retry-After", "7200")
	budget.reject(ctx, a, resp, "rate_limit", upstreamDisposition{}, false)
	if n, err := client.HLen(ctx, key).Result(); err != nil || n != 3 {
		t.Errorf("model scope was not stored with the existing origin, fields=%d err=%v", n, err)
	}
	for _, scope := range []string{model, adapterModelPool(req, &Channel{ID: 10}, 2, "other")} {
		var attempt retryBudget
		attempt.start(ctx, time.Minute, 3)
		attempt.calls, attempt.again, attempt.adapterModelPool = 1, true, scope
		ok, _ := attempt.take(ctx, b, nil, req)
		if scope == model && (ok || attempt.status != 429) || scope != model && !ok {
			t.Errorf("wrong scope or budget result: permitted=%v status=%d", ok, attempt.status)
		}
	}
	if n, err := client.HGet(ctx, key, "u").Int64(); err != nil || n != 7 {
		t.Errorf("expected exactly one receiving pool debit, got %d", n)
	}
	if ttl := client.PTTL(ctx, key).Val(); ttl < 119*time.Minute {
		t.Errorf("unrelated dispatch shortened model wait to %s", ttl)
	}
	a.retryTokens(ctx, pool, retryCool, time.Minute)
	var base retryBudget
	base.start(ctx, time.Minute, 3)
	base.adapterModelPool = adapterModelPool(req, &Channel{ID: 10}, 3, "other")
	if ok, _ := base.take(ctx, b, nil, req); ok || base.status != 429 {
		t.Fatal("model scope bypassed existing origin cooldown")
	}
}
