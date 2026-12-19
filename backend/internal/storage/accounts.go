package storage

// Runtime account management. Accounts could previously only be opened at
// startup from a static map; these methods let an administrator add an account
// and change a quota without restarting the service.
//
// Lock order is unchanged: an account's writeMu may be held while taking mu, and
// mu never guards another account's mutex.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
)

var accountNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidAccountName applies the naming rules for newly provisioned accounts.
func ValidAccountName(name string) bool {
	return accountNamePattern.MatchString(name) && ValidName(name)
}

// CheckNewAccountPath rejects orphaned data before a public signup can become
// a durable account that startup reconciliation would otherwise open.
func (s *Store) CheckNewAccountPath(owner string) error {
	if !ValidAccountName(owner) {
		return ErrInvalidName
	}
	s.mu.Lock()
	root := s.dataRoot
	s.mu.Unlock()
	if root == nil {
		return ErrStoreClosed
	}
	_, err := root.Lstat(owner)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err == nil:
		return ErrAccountExists
	default:
		return err
	}
}

// AddAccount creates an account directory and registers it with the store.
//
// The directory is prepared before taking mu so a slow disk never blocks
// unrelated uploads. If the account turns out to be registered already, or the
// store entered recovery meanwhile, the just-opened root is closed again.
func (s *Store) AddAccount(ctx context.Context, owner string, limit uint64) error {
	return s.addAccount(ctx, owner, limit, false)
}

// AddNewAccount creates a fresh directory for a self-service signup.
func (s *Store) AddNewAccount(ctx context.Context, owner string, limit uint64) error {
	return s.addAccount(ctx, owner, limit, true)
}

func (s *Store) addAccount(ctx context.Context, owner string, limit uint64, fresh bool) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ValidName(owner) {
		return ErrInvalidName
	}
	if limit == 0 {
		return ErrInvalidQuota
	}
	_, leave, err := s.AdmitWrite(ctx)
	if err != nil {
		return err
	}
	defer leave()

	s.mu.Lock()
	dataRoot := s.dataRoot
	_, exists := s.accounts[owner]
	recovering := s.recoveryRequired
	s.mu.Unlock()

	if exists {
		return ErrAccountExists
	}
	if recovering {
		return ErrRecoveryRequired
	}
	if dataRoot == nil {
		return ErrStoreClosed
	}

	// Administrative creation can open an existing directory. Public signup
	// must claim a fresh path in a single filesystem operation.
	if fresh {
		if err := dataRoot.Mkdir(owner, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return ErrAccountExists
			}
			return fmt.Errorf("create account directory %q: %w", owner, err)
		}
		defer func() {
			if err != nil {
				_ = dataRoot.Remove(owner)
			}
		}()
	}
	root, err := openDirectory(dataRoot, owner)
	if err != nil {
		return fmt.Errorf("create account directory %q: %w", owner, err)
	}
	defer func() {
		if err != nil {
			if fresh {
				_ = root.Remove(stagingDir)
				_ = root.Remove(attachmentDir)
			}
			_ = root.Close()
		}
	}()
	// Build the collection and staging directories the DAV handlers expect, so
	// the first request does not race with their creation. openDirectory returns
	// an open *os.Root, so each is closed immediately: keeping them open would
	// leak two directory handles per account, and on Windows a held directory
	// handle also blocks removal of the account directory.
	for _, sub := range []string{attachmentDir, stagingDir} {
		created, err := openDirectory(root, sub)
		if err != nil {
			return fmt.Errorf("create %s directory for %q: %w", sub, owner, err)
		}
		if err := created.Close(); err != nil {
			return fmt.Errorf("close %s directory for %q: %w", sub, owner, err)
		}
	}

	s.mu.Lock()
	switch {
	case s.recoveryRequired:
		s.mu.Unlock()
		return ErrRecoveryRequired
	case s.accounts[owner] != nil:
		s.mu.Unlock()
		return ErrAccountExists
	}
	s.accounts[owner] = &account{root: root, limit: limit}
	s.mu.Unlock()
	return nil
}

// UpdateQuota changes an account's limit after confirming it is not below what
// the account has already committed.
//
// persist runs while the account's write lock is held, so no upload can commit a
// new used value between the check and the durable write. A persist failure
// leaves the in-memory limit untouched.
func (s *Store) UpdateQuota(ctx context.Context, owner string, newLimit uint64, persist func(context.Context) error) error {
	return s.UpdateAccount(ctx, owner, &newLimit, persist)
}

// UpdateAccount serializes status changes with purges, including patches that
// leave the quota untouched.
func (s *Store) UpdateAccount(ctx context.Context, owner string, newLimit *uint64, persist func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if newLimit != nil && *newLimit == 0 {
		return ErrInvalidQuota
	}
	_, leave, err := s.AdmitWrite(ctx)
	if err != nil {
		return err
	}
	defer leave()
	user, ok := s.account(owner)
	if !ok {
		return fs.ErrNotExist
	}

	// A write hold: the quota must not change while an upload is committing a new
	// used value, which is exactly what excludes every writer of this account.
	user.writeMu.Lock()
	defer user.writeMu.Unlock()

	s.mu.Lock()
	if s.recoveryRequired {
		s.mu.Unlock()
		return ErrRecoveryRequired
	}
	used := user.used
	s.mu.Unlock()

	if newLimit != nil && *newLimit < used {
		return fmt.Errorf("%w: limit %d is below %d committed bytes", ErrQuotaBelowUsage, *newLimit, used)
	}

	if persist != nil {
		if err := persist(ctx); err != nil {
			return err
		}
	}

	if newLimit != nil {
		s.mu.Lock()
		user.limit = *newLimit
		s.mu.Unlock()
	}
	return nil
}

// ReconcileAll re-measures every account against the filesystem and corrects the
// in-memory counters. It runs periodically as a drift check.
//
// Only one account is locked at a time, so a sweep never stalls transfers on
// other accounts. Because PutConditional holds writeMu across the whole upload
// and its accounting, holding writeMu here proves the account has no upload in
// flight and its staging directory is safe to clear.
//
// The reconciled value corrects used bytes only. A quota is an administrator's
// business boundary, never adjusted to match the disk; usage above the quota is
// reported and left to fail the next upload with 507.
//
// A sweep is a disk reader, but it rewrites the usage accounting, which is part
// of what a snapshot captures. It therefore enters the maintenance gate and is
// refused while a backup window is open, so VACUUM INTO never races a counter
// update.
func (s *Store) ReconcileAll(ctx context.Context) error {
	_, leave, err := s.AdmitWrite(ctx)
	if err != nil {
		return err
	}
	defer leave()

	names := s.snapshotAccounts()
	var errs []error
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if err := s.reconcileAccount(ctx, name); err != nil {
			errs = append(errs, fmt.Errorf("reconcile %q: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Store) reconcileAccount(ctx context.Context, owner string) error {
	user, ok := s.account(owner)
	if !ok {
		// Removed between the snapshot and now; nothing to correct.
		return nil
	}

	user.writeMu.Lock()
	defer user.writeMu.Unlock()

	s.mu.Lock()
	recovering := s.recoveryRequired
	limit := user.limit
	s.mu.Unlock()
	if recovering {
		return ErrRecoveryRequired
	}

	measured, err := reconcile(ctx, user.root)
	if err != nil {
		return err
	}

	s.mu.Lock()
	previous := user.used
	// Recompute the global total by delta, taking care not to underflow when the
	// disk holds fewer bytes than the counters believed.
	if measured >= previous {
		growth := measured - previous
		if ^uint64(0)-s.committed < growth {
			s.mu.Unlock()
			return errors.New("total usage exceeds the accounting range")
		}
		s.committed += growth
	} else {
		shrink := previous - measured
		if shrink > s.committed {
			s.committed = 0
		} else {
			s.committed -= shrink
		}
	}
	user.used = measured
	s.mu.Unlock()

	if measured != previous {
		slog.Warn("reconciled attachment usage drifted from the in-memory counter",
			"account", owner, "previous", previous, "measured", measured)
	}
	if measured > limit {
		// Reported, not corrected: the administrator set this boundary.
		slog.Warn("account exceeds its quota after reconciliation",
			"account", owner, "used", measured, "quota", limit)
	}

	if s.saveUsage != nil {
		// A failed cache write is cosmetic: the filesystem stays authoritative and
		// the next sweep retries. It must not push the store into recovery, which
		// is reserved for cases where files and accounting actually diverged
		// mid-commit.
		if err := s.saveUsage(context.WithoutCancel(ctx), owner, measured); err != nil {
			slog.Warn("persist reconciled usage", "account", owner, "error", err)
		}
	}
	return nil
}
