package registration

import (
	"crypto/subtle"
	"sync"
	"time"
)

const (
	codeLifetime  = 10 * time.Minute
	resendWait    = time.Minute
	maxAttempts   = 5
	maxChallenges = 1024
)

type challenge struct {
	code     string
	expires  time.Time
	nextSend time.Time
	attempts int
	busy     bool
}

type challenges struct {
	mu      sync.Mutex
	entries map[string]*challenge
}

func (c *challenges) startSend(email string, now time.Time, mailRetryAfter func() time.Duration) (*challenge, time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for address, entry := range c.entries {
		if !entry.busy && !now.Before(entry.expires) && !now.Before(entry.nextSend) {
			delete(c.entries, address)
		}
	}
	entry := c.entries[email]
	if entry != nil && (entry.busy || now.Before(entry.nextSend)) {
		return nil, max(time.Second, entry.nextSend.Sub(now))
	}
	if entry == nil && len(c.entries) >= maxChallenges {
		return nil, resendWait
	}
	// Reserve the global send slot before starting an address-specific cooldown.
	if retry := mailRetryAfter(); retry > 0 {
		return nil, retry
	}
	if entry == nil {
		entry = &challenge{}
		c.entries[email] = entry
	}
	entry.busy = true
	entry.nextSend = now.Add(resendWait)
	return entry, 0
}

func (c *challenges) finishSend(entry *challenge, code string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if code != "" {
		entry.code = code
		entry.expires = time.Now().Add(codeLifetime)
		entry.attempts = 0
	}
	entry.busy = false
}

func (c *challenges) claim(email, code string, now time.Time) (*challenge, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[email]
	if entry == nil {
		return nil, false
	}
	// The busy check must precede the expiry check: while a send is in flight the
	// entry holds no code and therefore no expiry, so testing expiry first would
	// report "invalid code" for a request that simply arrived too early. That also
	// avoids spending an attempt on a send the caller has not received yet.
	if entry.busy {
		return nil, true
	}
	if !now.Before(entry.expires) || entry.attempts >= maxAttempts {
		return nil, false
	}
	if subtle.ConstantTimeCompare([]byte(entry.code), []byte(code)) != 1 {
		entry.attempts++
		return nil, false
	}
	entry.busy = true
	return entry, false
}

func (c *challenges) finishClaim(entry *challenge, consume bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if consume {
		entry.code = ""
		entry.attempts = maxAttempts
	}
	entry.busy = false
}
