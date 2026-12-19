package dav

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"self-sync-webdav/backend/internal/httpguard"
)

const verificationTTL = 2 * time.Minute

var errPasswordCheckBusy = errors.New("password verification capacity exhausted")

type passwordCheck struct {
	done  chan struct{}
	valid bool
}

// verifiedPassword caches a success and merges identical in-flight checks per DAV user.
type verifiedPassword struct {
	mu       sync.Mutex
	tag      [sha256.Size]byte
	expires  time.Time
	inFlight map[[sha256.Size]byte]*passwordCheck
}

func credentialTag(key *[sha256.Size]byte, hash, password string) (tag [sha256.Size]byte) {
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(hash))
	mac.Write([]byte{0})
	mac.Write([]byte(password))
	mac.Sum(tag[:0])
	return tag
}

func (c *verifiedPassword) matches(tag [sha256.Size]byte, now time.Time) bool {
	return now.Before(c.expires) && hmac.Equal(tag[:], c.tag[:])
}

func (c *verifiedPassword) verify(ctx context.Context, key *[sha256.Size]byte, guard *httpguard.Guard, ip netip.Addr, hash, password string) (bool, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	// The hash comes from the repository for this request. A rotation or
	// disabled account cannot reuse a result derived from the previous hash.
	tag := credentialTag(key, hash, password)
	c.mu.Lock()
	if c.matches(tag, time.Now()) {
		c.mu.Unlock()
		return true, 0, nil
	}
	if check := c.inFlight[tag]; check != nil {
		c.mu.Unlock()
		select {
		case <-check.done:
			return check.valid, 0, nil
		case <-ctx.Done():
			return false, 0, ctx.Err()
		}
	}
	retry, started := guard.StartDAVPasswordCheck(ip)
	if !started {
		c.mu.Unlock()
		if retry > 0 {
			return false, retry, nil
		}
		return false, 0, errPasswordCheckBusy
	}
	// Only checks holding a bcrypt slot enter the map, so its size is bounded.
	check := &passwordCheck{done: make(chan struct{})}
	if c.inFlight == nil {
		c.inFlight = make(map[[sha256.Size]byte]*passwordCheck)
	}
	c.inFlight[tag] = check
	c.mu.Unlock()

	valid := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	c.mu.Lock()
	if valid {
		c.tag = tag
		c.expires = time.Now().Add(verificationTTL)
	}
	check.valid = valid
	delete(c.inFlight, tag)
	guard.FinishPasswordCheck()
	close(check.done)
	c.mu.Unlock()
	return valid, 0, nil
}
