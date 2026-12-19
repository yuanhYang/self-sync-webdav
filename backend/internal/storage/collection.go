package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
)

func (s *Store) OpenDAVHome(owner string) (*os.File, fs.FileInfo, error) {
	user, ok := s.account(owner)
	if !ok {
		return nil, nil, fs.ErrNotExist
	}
	info, err := user.root.Lstat(attachmentDir)
	if errors.Is(err, fs.ErrNotExist) {
		info = nil
	} else if err != nil {
		return nil, nil, err
	} else if !info.IsDir() {
		return nil, nil, fs.ErrPermission
	}
	file, err := user.root.Open(".")
	return file, info, err
}

func (s *Store) OpenCollection(owner string) (*os.File, error) {
	user, ok := s.account(owner)
	if !ok {
		return nil, fs.ErrNotExist
	}
	info, err := user.root.Lstat(attachmentDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrPermission
	}
	return user.root.Open(attachmentDir)
}

func (s *Store) MakeCollection(ctx context.Context, owner string) error {
	_, leave, err := s.AdmitWrite(ctx)
	if err != nil {
		return err
	}
	defer leave()
	user, ok := s.account(owner)
	if !ok {
		return fs.ErrNotExist
	}
	user.writeMu.Lock()
	defer user.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.RecoveryRequired() {
		return ErrRecoveryRequired
	}
	if err := user.root.Mkdir(attachmentDir, 0700); err != nil {
		return err
	}
	if err := syncDirectory(user.root, "."); err != nil {
		s.requireRecovery()
		return err
	}
	return nil
}

func (s *Store) Delete(ctx context.Context, owner, name string) error {
	_, leave, err := s.AdmitWrite(ctx)
	if err != nil {
		return err
	}
	defer leave()
	user, target, err := s.target(owner, name)
	if err != nil {
		return err
	}
	// A delete is an ordinary write: it may run beside other attachments but must
	// not overlap a PUT of the same name, or the two could interleave removal and
	// rename of one path.
	user.writeMu.RLock()
	defer user.writeMu.RUnlock()
	releaseTarget := user.lockTarget(name)
	defer releaseTarget()
	if err := ctx.Err(); err != nil {
		return err
	}

	info, err := regularFileInfo(user.root, target)
	if err != nil {
		return err
	}
	size := uint64(info.Size())
	if err := s.removeAttachment(user, target, size); err != nil {
		return err
	}
	if err := syncDirectory(user.root, attachmentDir); err != nil {
		s.requireRecovery()
		return err
	}
	return s.cacheCommittedUsage(ctx, owner, user)
}

// removeAttachment deletes the target and accounts for its bytes.
func (s *Store) removeAttachment(user *account, target string, size uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Both counters must cover the removal. Checking only user.used would let
	// s.committed wrap when it had drifted below the account total, and a wrapped
	// total rejects every upload until the next restart.
	if s.recoveryRequired || size > user.used || size > s.committed {
		s.recoveryRequired = true
		return ErrRecoveryRequired
	}
	if err := user.root.Remove(target); err != nil {
		return err
	}
	user.used -= size
	s.committed -= size
	return nil
}
