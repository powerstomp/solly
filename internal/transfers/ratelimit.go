package transfers

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// RateLimiter implements a thread-safe token-bucket rate limiter in bytes/sec.
// A limit of 0 disables throttling.
type RateLimiter struct {
	mu        sync.Mutex
	bps       uint64
	bpsAtomic atomic.Uint64
	tokens    float64
	maxBurst  float64
	lastTime  time.Time
}

// NewRateLimiter creates a rate limiter with the given bytes/sec limit (0 = unlimited).
func NewRateLimiter(bps uint64) *RateLimiter {
	rl := &RateLimiter{
		lastTime: time.Now(),
	}
	rl.SetLimit(bps)
	return rl
}

// SetLimit updates the bytes/sec limit dynamically.
func (r *RateLimiter) SetLimit(bps uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bps = bps
	r.bpsAtomic.Store(bps)
	if bps == 0 {
		r.tokens = 0
		r.maxBurst = 0
		return
	}
	burst := float64(bps) / 4.0
	if burst < 32*1024 {
		burst = 32 * 1024
	}
	r.maxBurst = burst
	if r.tokens > r.maxBurst {
		r.tokens = r.maxBurst
	} else if r.tokens == 0 {
		r.tokens = r.maxBurst
	}
}

// Limit returns the configured bytes/sec limit.
func (r *RateLimiter) Limit() uint64 {
	return r.bpsAtomic.Load()
}

// Return refunds unused bytes from a prior Wait grant back to the token bucket.
func (r *RateLimiter) Return(unused int) {
	if unused <= 0 || r.bpsAtomic.Load() == 0 {
		return
	}
	r.mu.Lock()
	if r.bps > 0 {
		r.tokens = min(r.tokens+float64(unused), r.maxBurst)
	}
	r.mu.Unlock()
}

// Wait blocks until up to n bytes are permitted (or ctx is canceled) and returns
// the allowed chunk size (at least 1 byte when n > 0).
func (r *RateLimiter) Wait(ctx context.Context, n int) (int, error) {
	if n <= 0 {
		return 0, nil
	}
	if r.bpsAtomic.Load() == 0 {
		return n, nil
	}

	for {
		r.mu.Lock()
		bps := r.bps
		if bps == 0 {
			r.mu.Unlock()
			return n, nil
		}

		now := time.Now()
		elapsed := now.Sub(r.lastTime).Seconds()
		r.lastTime = now
		if elapsed > 0 {
			r.tokens += elapsed * float64(bps)
			if r.tokens > r.maxBurst {
				r.tokens = r.maxBurst
			}
		}

		allowed := n
		if float64(allowed) > r.maxBurst {
			allowed = int(r.maxBurst)
		}
		if allowed < 1 {
			allowed = 1
		}

		if r.tokens >= float64(allowed) {
			r.tokens -= float64(allowed)
			r.mu.Unlock()
			return allowed, nil
		}

		if r.tokens >= 1024 {
			take := min(int(r.tokens), n)
			r.tokens -= float64(take)
			r.mu.Unlock()
			return take, nil
		}

		deficit := float64(allowed) - r.tokens
		waitDur := min(max(time.Duration((deficit/float64(bps))*float64(time.Second)), time.Millisecond), 100*time.Millisecond)
		r.mu.Unlock()

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, ctx.Err()
		case <-timer.C:
		}
	}
}
