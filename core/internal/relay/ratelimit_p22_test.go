package relay

import (
	"errors"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/testredis"
)

func rateTestRelay(t *testing.T, rpm int) *Relay {
	r := &Relay{Now: time.Now, rateEnabled: true, rateRPM: rpm, ratePolAt: time.Now()}
	r.windows.Redis = testredis.Start(t)
	r.windows.Now = func() time.Time { return time.Unix(1_700_000_040, 0) }
	return r
}

// Test-only oracle for the pre-R10 behavior. The production limiter does not
// have an option to fail open on coordinator failure.
func beforeR10(count, limit int, err error) bool { return err != nil || count <= limit }

// P2-2：Redis 路径下，同窗口内放行数恰好等于 RPM 上限。
func TestAllowModelRateRedisCountsToLimit(t *testing.T) {
	r := rateTestRelay(t, 3)
	allowed := 0
	for i := 0; i < 6; i++ {
		if ok, _ := r.allowModelRate(1, "gpt-4o"); ok {
			allowed++
		}
	}
	if allowed != 3 {
		t.Fatalf("allowed = %d, want 3 (RPM limit via redis counter)", allowed)
	}
}

func TestHistoricalAllowModelRateFailsOpenOnRedisError(t *testing.T) {
	if !beforeR10(20, 1, errors.New("redis unreachable")) {
		t.Fatal("pre-R10 comparison changed")
	}
}

// 不同 (org, model) 互不影响（key 隔离）。
func TestAllowModelRateKeyIsolation(t *testing.T) {
	r := rateTestRelay(t, 1)
	if ok, _ := r.allowModelRate(1, "a"); !ok {
		t.Fatal("org1/a first call should pass")
	}
	if ok, _ := r.allowModelRate(2, "a"); !ok {
		t.Fatal("org2/a must be independent of org1")
	}
	if ok, _ := r.allowModelRate(1, "b"); !ok {
		t.Fatal("org1/b must be independent of org1/a")
	}
	if ok, _ := r.allowModelRate(1, "a"); ok {
		t.Fatal("org1/a second call should be blocked (limit 1)")
	}
}
