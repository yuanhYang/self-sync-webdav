package storage

// Reclaiming the attachment bytes of an account that is no longer in use.
//
// A disabled account keeps its files, which is deliberate: a temporary suspension
// must not destroy a library. Reclaiming is therefore a separate, explicit act.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
)

// ErrAccountActive refuses a purge of an account that is still enabled. The
// caller must disable it first, so a live Zotero client cannot have its library
// deleted underneath it.
var ErrAccountActive = errors.New("account is still active")

// PurgeAccount deletes every attachment of one account and releases the bytes
// from the global budget.
//
// It takes the account's write hold, so no upload or delete of that account can
// run while the directory is emptied. Other accounts are unaffected.
//
// checkDisabled, when supplied, is called while that hold is held. The caller
// checks the account's enabled state from the database; re-checking it here closes
// the window between that read and the deletion, during which an account could be
// re-enabled.
//
// The account row and its directory are kept: the name remains reserved, the quota
// stays configured, and re-enabling the account simply starts from an empty
// library. Removing the row is a separate decision.
func (s *Store) PurgeAccount(ctx context.Context, owner string, checkDisabled func(context.Context) error) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	_, leave, err := s.AdmitWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer leave()

	user, ok := s.account(owner)
	if !ok {
		return 0, fs.ErrNotExist
	}

	user.writeMu.Lock()
	defer user.writeMu.Unlock()

	if checkDisabled != nil {
		if err := checkDisabled(ctx); err != nil {
			return 0, err
		}
	}

	s.mu.Lock()
	if s.recoveryRequired {
		s.mu.Unlock()
		return 0, ErrRecoveryRequired
	}
	s.mu.Unlock()

	released, purgeErr := s.purgeCollection(ctx, user, owner)
	s.mu.Lock()
	previous := user.used
	if purgeErr == nil {
		user.used = 0
	} else {
		user.used = remaining(previous, released)
	}
	s.committed = remaining(s.committed, previous-user.used)
	used := user.used
	s.mu.Unlock()
	if s.saveUsage != nil {
		if err := s.saveUsage(context.WithoutCancel(ctx), owner, used); err != nil {
			slog.Warn("persist purged usage", "account", owner, "error", err)
		}
	}
	if purgeErr != nil {
		return released, fmt.Errorf("purge %q removed %d bytes with errors: %w", owner, released, purgeErr)
	}
	return released, nil
}

func (s *Store) purgeCollection(ctx context.Context, user *account, owner string) (uint64, error) {
	collection, err := openExistingDirectory(user.root, attachmentDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("open collection for %q: %w", owner, err)
	}
	entries, readErr := fs.ReadDir(collection.FS(), ".")
	if readErr != nil {
		collection.Close()
		return 0, fmt.Errorf("list collection for %q: %w", owner, readErr)
	}

	var released uint64
	var failures []error
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if !entry.Type().IsRegular() {
			failures = append(failures, fmt.Errorf("unexpected non-regular entry %q", entry.Name()))
			continue
		}
		info, err := entry.Info()
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if err := collection.Remove(entry.Name()); err != nil {
			failures = append(failures, fmt.Errorf("remove %q: %w", entry.Name(), err))
			continue
		}
		released += uint64(info.Size())
	}
	if err := collection.Close(); err != nil {
		failures = append(failures, err)
	}
	if err := syncDirectory(user.root, attachmentDir); err != nil {
		s.requireRecovery()
		failures = append(failures, err)
	}

	return released, errors.Join(failures...)
}
