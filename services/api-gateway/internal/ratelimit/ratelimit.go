// Package ratelimit is an in-memory, per-key token-bucket rate limiter.
//
// Each key (a client IP) gets its own bucket that refills at `rate` tokens per
// second up to `burst`. One request costs one token. In-memory means each
// gateway replica counts separately; a shared limit across replicas would
// need Redis (a Week 2/3 option once Redis is in the stack).
package ratelimit

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

type entry struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

// Limiter tracks one bucket per key.
type Limiter struct {
	rate  rate.Limit
	burst int
	ttl   time.Duration

	mu      sync.Mutex
	buckets map[string]*entry
	sweptAt time.Time
	now     func() time.Time
}

// New returns a limiter allowing perSecond requests per key with the given burst.
func New(perSecond float64, burst int) *Limiter {
	return &Limiter{
		rate: rate.Limit(perSecond), burst: burst, ttl: 10 * time.Minute,
		buckets: map[string]*entry{}, now: time.Now,
	}
}

// Allow consumes a token for key. If none is left it returns false and how
// long until the next token, for the Retry-After header.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)

	e, ok := l.buckets[key]
	if !ok {
		e = &entry{lim: rate.NewLimiter(l.rate, l.burst)}
		l.buckets[key] = e
	}
	e.lastSeen = now
	r := e.lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now) // don't consume a token for a rejected request
		return false, d
	}
	return true, 0
}

// sweep drops buckets idle for longer than ttl so memory doesn't grow with
// every IP ever seen. Runs at most once per minute.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.sweptAt) < time.Minute {
		return
	}
	l.sweptAt = now
	for k, e := range l.buckets {
		if now.Sub(e.lastSeen) > l.ttl {
			delete(l.buckets, k)
		}
	}
}
