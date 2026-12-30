package relay

// 熔断器单测（breaker.go）：连败开闸、冷却半开单探活、探活成败转移、picker 降级保证。

import (
	"log/slog"
	"os"
	"sync"

	"github.com/laiai/laiai-next/core/internal/testredis"
	"testing"
	"time"
)

func newBreakerRelay() (*legacyBreaker, *time.Time) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	r := &Relay{
		Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
		Now: func() time.Time { return now },
	}
	return &legacyBreaker{Relay: r}, &now
}

func TestBreakerTripsAfterConsecutiveFailures(t *testing.T) {
	r, _ := newBreakerRelay()
	for i := 0; i < breakerThreshold-1; i++ {
		r.breakerNote(1, false)
		if !r.breakerAllow(1) {
			t.Fatalf("tripped early at fail %d (threshold=%d)", i+1, breakerThreshold)
		}
	}
	r.breakerNote(1, false) // 第 threshold 次
	if r.breakerAllow(1) {
		t.Fatal("want open after threshold consecutive failures")
	}
	// 中途成功清零：另一渠道不受影响
	if !r.breakerAllow(2) {
		t.Fatal("channel 2 must be unaffected")
	}
}

func TestBreakerSuccessResetsCount(t *testing.T) {
	r, _ := newBreakerRelay()
	for i := 0; i < breakerThreshold-1; i++ {
		r.breakerNote(1, false)
	}
	r.breakerNote(1, true) // 成功清零
	for i := 0; i < breakerThreshold-1; i++ {
		r.breakerNote(1, false)
	}
	if !r.breakerAllow(1) {
		t.Fatal("count must reset on success (4+4 non-consecutive fails must not trip)")
	}
}

func TestBreakerHalfOpenSingleProbe(t *testing.T) {
	r, nowPtr := newBreakerRelay()
	for i := 0; i < breakerThreshold; i++ {
		r.breakerNote(1, false)
	}
	if r.breakerAllow(1) {
		t.Fatal("want open")
	}
	*nowPtr = nowPtr.Add(breakerCooldown + time.Second) // 冷却期满
	if !r.breakerAllow(1) {
		t.Fatal("half-open must admit exactly one probe")
	}
	if r.breakerAllow(1) {
		t.Fatal("second concurrent probe must be rejected")
	}
	// 探活成功 → 闭合恢复全量（连续两次询问都放行，不再是单探活名额）
	r.breakerNote(1, true)
	first := r.breakerAllow(1)
	second := r.breakerAllow(1)
	if !first || !second {
		t.Fatal("closed after successful probe: all traffic admitted")
	}
}

func TestBreakerProbeFailureReopens(t *testing.T) {
	r, nowPtr := newBreakerRelay()
	for i := 0; i < breakerThreshold; i++ {
		r.breakerNote(1, false)
	}
	*nowPtr = nowPtr.Add(breakerCooldown + time.Second)
	if !r.breakerAllow(1) {
		t.Fatal("probe admit")
	}
	r.breakerNote(1, false) // 探活失败 → 重回冷却
	if r.breakerAllow(1) {
		t.Fatal("want re-open after failed probe")
	}
	*nowPtr = nowPtr.Add(breakerCooldown + time.Second)
	if !r.breakerAllow(1) {
		t.Fatal("second probe after second cooldown")
	}
}

func TestBreakerProbeExpiryReclaims(t *testing.T) {
	r, nowPtr := newBreakerRelay()
	for i := 0; i < breakerThreshold; i++ {
		r.breakerNote(1, false)
	}
	*nowPtr = nowPtr.Add(breakerCooldown + time.Second)
	if !r.breakerAllow(1) {
		t.Fatal("probe admit")
	}
	// 探活请求丢失（永无 note）：超时后名额可再认领，渠道不会卡死在半开
	*nowPtr = nowPtr.Add(breakerProbeExpiry + time.Second)
	if !r.breakerAllow(1) {
		t.Fatal("expired probe slot must be reclaimable")
	}
}

// picker 降级保证：全部候选被熔断挡住 → reopen 清除排除并 bypass，可用性不比无熔断差。
func TestBreakerPickerReopenBypass(t *testing.T) {
	r, _ := newBreakerRelay()
	for i := 0; i < breakerThreshold; i++ {
		r.breakerNote(7, false)
	}
	p := r.newBreakerPicker()
	p.legacyBypass = true // historical policy comparison only
	exclude := map[uint64]bool{}
	if p.admit(7, exclude) {
		t.Fatal("open channel must be rejected")
	}
	if !exclude[7] {
		t.Fatal("rejected channel must be excluded")
	}
	// 模拟 pick 失败 → reopen
	if !p.reopen(exclude) {
		t.Fatal("reopen must succeed when channels were breaker-skipped")
	}
	if exclude[7] {
		t.Fatal("reopen must clear breaker-caused excludes")
	}
	if !p.admit(7, exclude) {
		t.Fatal("bypass mode must admit everything")
	}
	// 没有熔断跳过时 reopen 返回 false（真无渠道）
	p2 := r.newBreakerPicker()
	if p2.reopen(map[uint64]bool{}) {
		t.Fatal("reopen without breaker skips must return false")
	}
}

func TestR08SingleProbeAcrossNodes(t *testing.T) {
	cli := testredis.Start(t)
	ctx := t.Context()
	la, now := newBreakerRelay()
	lb, _ := newBreakerRelay()
	a, b := la.Relay, lb.Relay
	b.Now = a.Now
	for _, r := range []*Relay{a, b} {
		r.UseRedisRateLimiter(cli)
		r.circuits.clock = r.Now
	}
	target := &Channel{ID: 31, SelectedConfigID: 77}
	otherParent := &Channel{ID: 39, SelectedConfigID: 77}
	sibling := &Channel{ID: 31, SelectedConfigID: 81}
	hold, _, err := a.AdmitTarget(ctx, target)
	if err != nil || hold == nil {
		t.Fatal("first request denied")
	}
	for i := range breakerThreshold {
		r := []*Relay{a, b}[i%2]
		p, s, err := r.AdmitTarget(ctx, target)
		if err != nil || p == nil || s.Failures != i {
			t.Fatalf("failure %d %+v %v", i, s, err)
		}
		p.Finish(CircuitFailure)
	}
	hold.Finish(CircuitSuccess)
	if p, s, err := b.AdmitTarget(ctx, otherParent); p != nil || err != nil || !s.Melted || s.Remaining != 30 {
		t.Fatalf("stale success changed circuit %+v %v", s, err)
	}
	if p, _, err := b.AdmitTarget(ctx, sibling); p == nil || err != nil {
		t.Fatal("sibling was ejected")
	} else {
		p.Finish(CircuitSuccess)
	}
	*now = now.Add(breakerCooldown)
	leases := make(chan *CircuitPermit, 100)
	var wg sync.WaitGroup
	begin := make(chan struct{})
	for i := range 100 {
		wg.Go(func() {
			<-begin
			p, _, err := []*Relay{a, b}[i%2].AdmitTarget(ctx, target)
			if err != nil {
				t.Error(err)
			}
			if p != nil {
				leases <- p
			}
		})
	}
	close(begin)
	wg.Wait()
	if len(leases) != 1 {
		t.Fatalf("got %d probes", len(leases))
	}
	probe := <-leases
	probe.Finish(CircuitCanceled)
	probe.Finish(CircuitSuccess)
	retry, status, err := a.AdmitTarget(ctx, target)
	if retry == nil || !status.Melted || err != nil {
		t.Fatalf("canceled probe did not relinquish claim: %+v %v", status, err)
	}
	retry.Finish(CircuitFailure)
	if p, s, err := b.AdmitTarget(ctx, target); p != nil || err != nil || s.Remaining != 30 {
		t.Fatalf("probe did not re-open %+v %v", s, err)
	}
	*now = now.Add(breakerCooldown)
	probe, _, err = a.AdmitTarget(ctx, target)
	if probe == nil || err != nil {
		t.Fatal("re-probe blocked")
	}
	*now = now.Add(breakerProbeExpiry + time.Second)
	retry, _, err = b.AdmitTarget(ctx, target)
	if retry == nil || err != nil {
		t.Fatal("expired probe did not release lease")
	}
	probe.Finish(CircuitSuccess)
	if p, _, _ := a.AdmitTarget(ctx, target); p != nil {
		t.Error("expired success cleared a later claim")
	}
	retry.Finish(CircuitSuccess)
	if p, s, err := b.AdmitTarget(ctx, target); p == nil || s.Melted || err != nil {
		t.Fatalf("valid terminal failed to close %+v", s)
	}
	for range breakerThreshold {
		p, _, _ := a.AdmitTarget(ctx, target)
		p.Finish(CircuitFailure)
	}
	*now = now.Add(breakerCooldown)
	_ = cli.Close()
	for _, r := range []*Relay{a, b} {
		if p, s, err := r.AdmitTarget(ctx, target); err == nil || p != nil || s.Source != "unknown" {
			t.Fatalf("unavailable coordinator produced a probe: %+v %v", s, err)
		}
	}
}

func TestR08LegacyBypassIsNotDefault(t *testing.T) {
	r, _ := newBreakerRelay()
	for range breakerThreshold {
		r.breakerNote(100, false)
	}
	p := r.newBreakerPicker()
	exclude := map[uint64]bool{}
	if p.admit(100, exclude) || p.reopen(exclude) {
		t.Error("legacy bypass enabled by default")
	}
}
