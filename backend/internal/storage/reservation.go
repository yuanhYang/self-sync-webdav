package storage

import (
	"context"
	"fmt"
	"os"
)

type reservation struct {
	store          *Store
	account        *account
	oldSize        uint64
	expectedLength int64
	size           uint64 // reserved staging bytes, including bytes already written
	written        uint64
	// accountGrowth is how much of this upload's net growth is currently counted
	// in account.reserved. It is tracked separately from size because the quota
	// check is on net growth, not on staging bytes.
	accountGrowth uint64
	released      bool
}

var (
	ErrAccountQuota = fmt.Errorf("account quota: %w", ErrQuota)
	ErrGlobalQuota  = fmt.Errorf("global quota: %w", ErrQuota)
	ErrDiskReserve  = fmt.Errorf("disk reserve: %w", ErrQuota)
)

func (u *reservation) reserve(size uint64) error {
	s := u.store
	// Keep the free-space sample and outstanding disk promises consistent.
	// Usage readers and commits do not need the capacity lock.
	s.spaceMu.Lock()
	defer s.spaceMu.Unlock()
	available, err := s.availableBytes()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recoveryRequired {
		return ErrRecoveryRequired
	}

	growth := remaining(size, u.oldSize)
	// The account limit is checked against committed usage plus what other
	// in-flight uploads of this account have already promised. Without the second
	// term two concurrent uploads of different files each pass the check on their
	// own and together exceed the quota.
	if growth > remaining(remaining(u.account.limit, u.account.used), u.account.reserved-u.accountGrowth) {
		return ErrAccountQuota
	}
	extra := size - u.size
	if extra > remaining(remaining(s.totalLimit, s.committed), s.reserved) {
		return ErrGlobalQuota
	}

	if err != nil {
		return fmt.Errorf("check filesystem capacity: %w", err)
	}
	// The filesystem's free-space reading already excludes staged bytes
	// written so far. Subtract only the promises not yet written.
	if extra > remaining(remaining(available, s.minFree), s.unwritten) {
		return ErrDiskReserve
	}

	s.reserved += extra
	s.unwritten += extra
	// Move this upload's account reservation from its previous growth to the new
	// one. A shrinking file lowers it; growing raises it.
	if growth > u.accountGrowth {
		u.account.reserved += growth - u.accountGrowth
	} else {
		u.account.reserved -= u.accountGrowth - growth
	}
	u.accountGrowth = growth
	u.size = size
	return nil
}

func (u *reservation) recordBytes(written uint64) {
	u.store.spaceMu.Lock()
	defer u.store.spaceMu.Unlock()
	u.written += written
	u.store.unwritten -= written
}

// release returns this upload's reservation to the budget. It is idempotent, and
// the guard is checked under the locks rather than before taking them: the field
// it reads is written by releaseLocked under store.mu, so an unlocked fast-path
// check would let two concurrent callers both proceed and subtract twice.
func (u *reservation) release() {
	u.store.spaceMu.Lock()
	defer u.store.spaceMu.Unlock()
	u.store.mu.Lock()
	defer u.store.mu.Unlock()
	if u.released {
		return
	}
	u.store.unwritten -= u.size - u.written
	u.releaseLocked()
}

func (u *reservation) releaseLocked() {
	u.store.reserved -= u.size
	// The promise is gone whether the upload committed or failed.
	u.account.reserved -= u.accountGrowth
	u.accountGrowth = 0
	u.released = true
}

// commit replaces the target and updates both counters under the same lock.
func (u *reservation) commit(ctx context.Context, temp, target string) error {
	s := u.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recoveryRequired {
		return ErrRecoveryRequired
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Both subtractions must be covered by their counters. An overwrite whose
	// oldSize exceeds the tracked usage happens after a crash between rename and
	// accounting, or when the counters drifted; without this guard the unsigned
	// value wraps and every later upload is refused by the quota check.
	if u.oldSize > u.account.used || u.oldSize > s.committed {
		s.recoveryRequired = true
		return fmt.Errorf("%w: previous size %d exceeds tracked usage",
			ErrRecoveryRequired, u.oldSize)
	}
	if err := u.account.root.Rename(temp, target); err != nil {
		return fmt.Errorf("replace attachment: %w", err)
	}
	u.account.used = u.account.used - u.oldSize + u.written
	s.committed = s.committed - u.oldSize + u.written
	u.releaseLocked()
	return nil
}

func remaining(capacity, used uint64) uint64 {
	if used >= capacity {
		return 0
	}
	return capacity - used
}

type uploadWriter struct {
	ctx         context.Context
	file        *os.File
	reservation *reservation
}

func (w *uploadWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	u := w.reservation
	if uint64(len(p)) > ^uint64(0)-u.written {
		return 0, ErrSize
	}
	size := u.written + uint64(len(p))
	if u.expectedLength >= 0 && size > uint64(u.expectedLength) {
		return 0, ErrSize
	}
	if size > u.size {
		if err := u.reserve(size); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	if n > 0 {
		u.recordBytes(uint64(n))
	}
	return n, err
}
