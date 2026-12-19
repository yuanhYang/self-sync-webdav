// Package httpguard limits authentication requests and password-verification work.
package httpguard

import (
	"net/http"
	"net/netip"
	"runtime"
	"strconv"
	"time"
)

type Guard struct {
	Login            *Limiter
	DAV              *Limiter
	DAVPassword      *Limiter
	Registration     *Limiter
	registrationMail *Limiter

	trustProxy bool
	checks     chan struct{}
}

func New(trustProxy bool) *Guard {
	return &Guard{
		Login:            newLimiter(10, 15*time.Second),
		DAV:              newLimiter(120, time.Second/30),
		DAVPassword:      newLimiter(12, 2*time.Second),
		Registration:     newLimiter(12, 10*time.Second),
		registrationMail: newLimiter(10, 15*time.Second),
		trustProxy:       trustProxy,
		checks:           make(chan struct{}, min(4, runtime.GOMAXPROCS(0))),
	}
}

// RegistrationMailRetryAfter bounds SMTP traffic across all source addresses.
func (g *Guard) RegistrationMailRetryAfter() time.Duration {
	return g.registrationMail.RetryAfter(netip.Addr{})
}

// ClientIP uses the address overwritten by Caddy on the private proxy network.
func (g *Guard) ClientIP(r *http.Request) netip.Addr {
	if g.trustProxy {
		if address, err := netip.ParseAddr(r.Header.Get("X-Real-IP")); err == nil {
			return address.Unmap().WithZone("")
		}
	}
	if peer, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return peer.Addr().Unmap().WithZone("")
	}
	address, _ := netip.ParseAddr(r.RemoteAddr)
	return address.Unmap().WithZone("")
}

func (g *Guard) IsHTTPS(r *http.Request) bool {
	return r.TLS != nil || (g.trustProxy && r.Header.Get("X-Forwarded-Proto") == "https")
}

// TryStartPasswordCheck acquires one of the shared bcrypt slots without waiting.
func (g *Guard) TryStartPasswordCheck() bool {
	select {
	case g.checks <- struct{}{}:
		return true
	default:
		return false
	}
}

// StartDAVPasswordCheck checks the IP budget before acquiring a bcrypt slot.
func (g *Guard) StartDAVPasswordCheck(ip netip.Addr) (time.Duration, bool) {
	l := g.DAVPassword
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.tryTake(ip, time.Now(), g.TryStartPasswordCheck)
}

func (g *Guard) FinishPasswordCheck() { <-g.checks }

func SetRetryAfter(w http.ResponseWriter, retry time.Duration) {
	seconds := max(0, retry) / time.Second
	if retry%time.Second > 0 {
		seconds++
	}
	w.Header().Set("Retry-After", strconv.FormatInt(int64(seconds), 10))
	w.Header().Set("Cache-Control", "no-store")
}
