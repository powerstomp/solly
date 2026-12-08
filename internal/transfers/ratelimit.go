package transfers

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// RateLimiter implements a thread-safe FIFO virtual-clock rate limiter in bytes/sec.
// A limit of 0 disables throttling.
type RateLimiter struct {
	mu        sync.Mutex
	bpsAtomic atomic.Uint64
	maxBurst  float64
	burstDur  time.Duration
	nextFree  time.Time
}

// NewRateLimiter creates a rate limiter with the given bytes/sec limit (0 = unlimited).
func NewRateLimiter(bps uint64) *RateLimiter {
	rl := &RateLimiter{}
	rl.SetLimit(bps)
	return rl
}

// SetLimit updates the bytes/sec limit dynamically.
func (r *RateLimiter) SetLimit(bps uint64) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bpsAtomic.Store(bps)
	if bps == 0 {
		r.maxBurst = 0
		r.burstDur = 0
		r.nextFree = time.Time{}
		return
	}
	burst := float64(bps) / 4.0
	if burst < 32*1024 {
		burst = 32 * 1024
	}
	r.maxBurst = burst
	r.burstDur = durationForBytes(int64(burst), bps)
	minFree := now.Add(-r.burstDur)
	switch {
	case r.nextFree.IsZero(), r.nextFree.Before(minFree):
		r.nextFree = minFree
	case r.nextFree.After(now):
		// Clear old-limit queue debt when reconfiguring without gifting an extra burst.
		r.nextFree = now
	}
}

// Limit returns the configured bytes/sec limit.
func (r *RateLimiter) Limit() uint64 {
	return r.bpsAtomic.Load()
}

// Return refunds unused bytes from a prior Wait grant back to the virtual clock.
func (r *RateLimiter) Return(unused int) {
	if unused <= 0 || r.bpsAtomic.Load() == 0 {
		return
	}
	now := time.Now()
	r.mu.Lock()
	if bps := r.bpsAtomic.Load(); bps > 0 {
		r.refundLocked(now, durationForBytes(int64(unused), bps), bps)
	}
	r.mu.Unlock()
}

// Wait reserves up to n bytes in FIFO order, sleeps until their scheduled slot
// (or until ctx is canceled), and returns the granted byte count.
func (r *RateLimiter) Wait(ctx context.Context, n int) (int, error) {
	if n <= 0 {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if r.bpsAtomic.Load() == 0 {
		return n, nil
	}

	r.mu.Lock()
	bps := r.bpsAtomic.Load()
	if bps == 0 {
		r.mu.Unlock()
		return n, nil
	}

	now := time.Now()
	minFree := now.Add(-r.burstDur)
	if r.nextFree.IsZero() || r.nextFree.Before(minFree) {
		r.nextFree = minFree
	}

	waitUntil := r.nextFree
	allowed := n
	if float64(allowed) > r.maxBurst {
		allowed = int(r.maxBurst)
	}
	slice := max(int(min(bps/10, uint64(allowed))), 1024)
	if !waitUntil.Before(now) {
		allowed = min(allowed, slice)
	} else {
		avail := max(bytesForDuration(now.Sub(waitUntil), bps), slice)
		allowed = min(allowed, avail)
	}
	allowed = max(allowed, 1)

	cost := durationForBytes(int64(allowed), bps)
	r.nextFree = waitUntil.Add(cost)
	r.mu.Unlock()

	delay := waitUntil.Sub(now)
	if delay <= 0 {
		return allowed, nil
	}

	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		timer.Stop()
		refundNow := time.Now()
		r.mu.Lock()
		if cur := r.bpsAtomic.Load(); cur == bps {
			r.refundLocked(refundNow, cost, cur)
		}
		r.mu.Unlock()
		return 0, ctx.Err()
	case <-timer.C:
		return allowed, nil
	}
}

func (r *RateLimiter) refundLocked(now time.Time, d time.Duration, bps uint64) {
	if d <= 0 || bps == 0 {
		return
	}
	minFree := now.Add(-r.burstDur)
	r.nextFree = r.nextFree.Add(-d)
	if r.nextFree.Before(minFree) {
		r.nextFree = minFree
	}
}

func durationForBytes(n int64, bps uint64) time.Duration {
	if n <= 0 || bps == 0 {
		return 0
	}
	d := time.Duration(math.Ceil((float64(n) / float64(bps)) * float64(time.Second)))
	return max(d, 1)
}

func bytesForDuration(d time.Duration, bps uint64) int {
	if d <= 0 || bps == 0 {
		return 0
	}
	return int((float64(d) / float64(time.Second)) * float64(bps))
}
