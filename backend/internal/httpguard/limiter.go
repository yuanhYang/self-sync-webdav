package httpguard

import (
	"net/netip"
	"sync"
	"time"
)

const (
	maxClients     = 4096
	clientIdleTime = 5 * time.Minute
	pruneInterval  = time.Minute
)

// Each token is represented by its refill duration to track fractional refills.
type bucket struct {
	credit time.Duration
	seen   time.Time
}

type Limiter struct {
	mu        sync.Mutex
	clients   map[netip.Addr]bucket
	overflow  bucket
	pruneAt   time.Time
	refill    time.Duration
	maxCredit time.Duration
}

func newLimiter(burst int, refill time.Duration) *Limiter {
	return &Limiter{clients: make(map[netip.Addr]bucket), refill: refill, maxCredit: time.Duration(burst) * refill}
}

// RetryAfter consumes one token and returns zero when the request may proceed.
func (l *Limiter) RetryAfter(ip netip.Addr) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.take(ip, time.Now())
}

func (l *Limiter) take(ip netip.Addr, now time.Time) time.Duration {
	retry, _ := l.tryTake(ip, now, nil)
	return retry
}

// tryTake consumes credit only when the caller can actually start work.
// The caller holds mu; admit must be nonblocking.
func (l *Limiter) tryTake(ip netip.Addr, now time.Time, admit func() bool) (time.Duration, bool) {
	if !now.Before(l.pruneAt) {
		for address, b := range l.clients {
			if now.Sub(b.seen) >= clientIdleTime {
				delete(l.clients, address)
			}
		}
		l.pruneAt = now.Add(pruneInterval)
	}
	b, found := l.clients[ip]
	overflow := !found && len(l.clients) == maxClients
	if overflow {
		b = l.overflow
	}
	credit := l.maxCredit
	if !b.seen.IsZero() {
		credit = b.credit + min(l.maxCredit-b.credit, now.Sub(b.seen))
	}
	if credit < l.refill {
		return l.refill - credit, false
	}
	if admit != nil && !admit() {
		return 0, false
	}
	b = bucket{credit: credit - l.refill, seen: now}
	if overflow {
		l.overflow = b
	} else {
		l.clients[ip] = b
	}
	return 0, true
}
