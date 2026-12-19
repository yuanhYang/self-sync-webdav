package storage

// Consistent hot backup: pause writes, take the database and attachment tree at
// one point in time, then resume.
//
// The backup is performed through the gate rather than by stopping the process,
// so reads keep working: a WebDAV GET or a dashboard query is unaffected while
// writes are briefly refused.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// BackupRequest describes one snapshot run.
type BackupRequest struct {
	// Destination receives database.sqlite plus an attachments/ tree.
	Destination string
	// Vacuum serialises the live database into Destination. It is injected so the
	// storage package does not depend on database/sql or the repository schema.
	Vacuum func(ctx context.Context, target string) error
	// CopyAttachments controls whether the zotero/ trees are copied. Skipping is
	// useful when the attachment disk is snapshotted by the host instead.
	CopyAttachments bool
}

// BackupResult reports what the snapshot contains.
type BackupResult struct {
	// DatabasePath is the copied SQLite file.
	DatabasePath string
	// ManifestPath names the completion manifest for the snapshot.
	ManifestPath string
	// AttachmentBytes is the number of bytes copied from all accounts.
	AttachmentBytes int64
	// AttachmentFiles counts the files copied.
	AttachmentFiles int
	// Duration is the wall time spent, including the drain.
	Duration time.Duration
	// HoldDuration is how long writes were paused.
	HoldDuration time.Duration
}

// Snapshot pauses writes, copies the database and attachments, then resumes.
//
// reads continue throughout. If the drain times out the gate reopens and the
// backup fails rather than leaving the service refusing writes.
//
// The result is a named return so the deferred timing below can still reach the
// caller: a local variable mutated in a defer is invisible once the return values
// have been copied.
func (s *Store) Snapshot(ctx context.Context, request BackupRequest) (result BackupResult, err error) {
	if request.Destination == "" || request.Vacuum == nil {
		return result, errors.New("a destination and a vacuum function are required")
	}

	started := time.Now()
	if err := s.gate.begin(ctx, true); err != nil {
		return result, fmt.Errorf("drain writes: %w", err)
	}
	holdStart := time.Now()
	// End must run even if a copy fails, otherwise the service stays read-only.
	// The assignment to the named return is what makes the timings observable.
	defer func() {
		s.gate.end(true)
		result.HoldDuration = time.Since(holdStart)
		result.Duration = time.Since(started)
	}()

	if err := os.MkdirAll(request.Destination, 0o700); err != nil {
		return result, fmt.Errorf("create backup directory: %w", err)
	}
	root, err := os.OpenRoot(request.Destination)
	if err != nil {
		return result, err
	}
	defer root.Close()
	for _, name := range []string{BackupManifestName, "attachments"} {
		if _, err := root.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				return result, fmt.Errorf("snapshot destination contains %q: %w", name, fs.ErrExist)
			}
			return result, err
		}
	}
	dbTarget := filepath.Join(request.Destination, backupDatabase)
	if err := request.Vacuum(ctx, dbTarget); err != nil {
		return result, fmt.Errorf("vacuum database: %w", err)
	}
	result.DatabasePath = dbTarget

	dbEntry, err := measureBackupFile(ctx, root, backupDatabase)
	if err != nil {
		return result, err
	}
	manifest := backupManifest{
		Version: 1, IncludesAttachments: request.CopyAttachments,
		Files: []backupEntry{dbEntry},
	}
	if request.CopyAttachments {
		bytes, err := s.copyAttachments(ctx, root, &manifest.Files)
		if err != nil {
			return result, fmt.Errorf("copy attachments: %w", err)
		}
		result.AttachmentBytes = bytes
		result.AttachmentFiles = len(manifest.Files) - 1
	}
	if err := publishBackupManifest(ctx, root, manifest); err != nil {
		return result, err
	}
	result.ManifestPath = filepath.Join(request.Destination, BackupManifestName)
	return result, nil
}

// copyAttachments walks every account's zotero/ tree. It deliberately does not
// copy .staging/ or the lock file: staging holds partial uploads, which are
// meaningless in a backup, and the lock belongs to the running instance.
func (s *Store) copyAttachments(ctx context.Context, destination *os.Root, files *[]backupEntry) (int64, error) {
	if err := destination.Mkdir("attachments", 0o700); err != nil {
		return 0, err
	}
	names := s.snapshotAccounts()
	var total int64
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		user, ok := s.account(name)
		if !ok {
			continue
		}
		// Open the collection without creating it. openDirectory would Mkdir a
		// missing zotero/ and so mutate the data directory during a read-only
		// snapshot window; a backup must never write anything it is copying.
		collection, err := openExistingDirectory(user.root, attachmentDir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return total, err
		}
		copied, err := copyBackupCollection(ctx, collection, destination, name, files)
		if err := errors.Join(err, collection.Close()); err != nil {
			return total, err
		}
		total += copied
	}
	return total, syncDirectory(destination, "attachments")
}

func copyBackupCollection(ctx context.Context, collection, destination *os.Root, user string, files *[]backupEntry) (int64, error) {
	entries, err := fs.ReadDir(collection.FS(), ".")
	if err != nil {
		return 0, err
	}
	parent := filepath.Join("attachments", user)
	folder := filepath.Join(parent, attachmentDir)
	if err := destination.MkdirAll(folder, 0o700); err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		if !ValidName(name) {
			return total, fmt.Errorf("cannot back up invalid attachment name %q: %w", name, ErrInvalidName)
		}
		target := filepath.Join(folder, name)
		hash := sha256.New()
		copied, err := copyFromRoot(ctx, collection, name, destination, target, hash)
		if err != nil {
			return total, err
		}
		total += copied
		*files = append(*files, backupEntry{
			Path:   filepath.ToSlash(target),
			Size:   copied,
			SHA256: hex.EncodeToString(hash.Sum(nil)),
		})
	}
	// Publish the manifest only after the file and directory entries are durable.
	if err := syncDirectory(destination, folder); err != nil {
		return total, err
	}
	return total, syncDirectory(destination, parent)
}

// copyFromRoot copies one attachment out of an open collection root.
func copyFromRoot(ctx context.Context, collection *os.Root, name string, destination *os.Root, target string, digest io.Writer) (int64, error) {
	in, err := collection.Open(name)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	return writeSnapshotFile(destination, target, io.TeeReader(contextReader{ctx, in}, digest))
}

// writeSnapshotFile writes the reader into target and syncs it before reporting
// success: a backup that claims to be complete must be on stable storage.
func writeSnapshotFile(root *os.Root, target string, in io.Reader) (int64, error) {
	out, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(out, in)
	// Sync before reporting success: a backup that claims to be complete must be
	// on stable storage.
	syncErr := out.Sync()
	closeErr := out.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return written, err
	}
	return written, nil
}

// MaintenanceState exposes the gate's phase for the readiness endpoint and the
// operator API.
func (s *Store) MaintenanceState() GateState {
	if s.gate == nil {
		return StateActive
	}
	return s.gate.State()
}

// BeginMaintenance pauses writes. End must be called to resume them.
func (s *Store) BeginMaintenance(ctx context.Context) error {
	if s.gate == nil {
		return errors.New("maintenance is not configured")
	}
	return s.gate.Begin(ctx)
}

// EndMaintenance resumes writes after a maintenance window.
func (s *Store) EndMaintenance() error {
	if s.gate != nil {
		return s.gate.End()
	}
	return nil
}
