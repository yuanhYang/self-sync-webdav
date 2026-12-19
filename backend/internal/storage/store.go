// Package storage manages committed Zotero attachments and in-flight disk reservations.
package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	attachmentDir   = "zotero"
	stagingDir      = ".staging"
	temporaryPrefix = ".tmp-"
)

var (
	ErrQuota            = errors.New("insufficient storage")
	ErrSize             = errors.New("upload length does not match declared length")
	ErrUploadIntegrity  = errors.New("staged attachment SHA-256 mismatch")
	ErrInvalidName      = errors.New("invalid attachment or account name")
	ErrRecoveryRequired = errors.New("storage requires reconciliation")
	ErrAccountExists    = errors.New("account already exists")
	ErrQuotaBelowUsage  = errors.New("quota is below the account's committed usage")
	ErrStoreClosed      = errors.New("storage is closed or uninitialized")
	ErrInvalidQuota     = errors.New("quota must be positive")
)

type Config struct {
	Directory     string
	TotalBytes    uint64
	MinFreeBytes  uint64
	AccountLimits map[string]uint64
	// AvailableBytes returns the filesystem's currently available bytes.
	// It must refer to the same filesystem as Directory.
	AvailableBytes func() (uint64, error)
	// SaveUsage optionally persists an account's reconciled or committed byte count.
	SaveUsage func(context.Context, string, uint64) error
	// DrainTimeout bounds how long a maintenance snapshot waits for in-flight
	// writes. Zero uses a default.
	DrainTimeout time.Duration
}

// Store manages committed attachments for every configured account.
//
// Acquire account locks and spaceMu before mu. Rename and unlink are serialized
// with their accounting updates; capacity probes and directory fsync run outside mu.
type Store struct {
	// dataRoot stays open for the store's lifetime so accounts can be added at
	// runtime. It is closed by Close after every per-account root.
	dataRoot       *os.Root
	directory      string
	accounts       map[string]*account
	availableBytes func() (uint64, error)
	saveUsage      func(context.Context, string, uint64) error
	totalLimit     uint64
	minFree        uint64
	// gate pauses writes for a consistent snapshot.
	gate *MaintenanceGate

	mu               sync.Mutex
	committed        uint64
	reserved         uint64
	spaceMu          sync.Mutex // guards unwritten and serializes free-space samples
	unwritten        uint64
	recoveryRequired bool
}

// account holds one Zotero library.
//
// Concurrency is two-level. writeMu is an RWMutex: ordinary writes take it for
// reading, so different attachments upload concurrently; a reconcile or a purge
// takes it for writing and excludes every write while it scans. Same-name
// contention is handled separately by target(), which serializes only writers
// aiming at one attachment.
//
// This replaced an account-wide exclusive lock, which made a 300 MB upload block
// an unrelated 4-byte .prop write for its whole duration.
type account struct {
	root *os.Root
	// writeMu is read-held by writers and write-held by operations that need a
	// quiescent account.
	writeMu   sync.RWMutex
	persistMu sync.Mutex // orders usage cache writes from concurrent uploads and deletes
	// targetsMu guards the per-name lock table.
	targetsMu sync.Mutex
	targets   map[string]*targetLock
	limit     uint64
	used      uint64 // guarded by Store.mu
	// reserved is the net growth promised by this account's in-flight uploads.
	// Guarded by Store.mu. Without it, concurrent uploads of different names each
	// pass the quota check alone and together overshoot the limit.
	reserved uint64
}

// targetLock serializes writers of one attachment name. refs keeps the table
// from growing without bound: an entry disappears when its last writer leaves.
type targetLock struct {
	mu   sync.Mutex
	refs int
}

// lockTarget serializes writes to one attachment name and returns the release
// function. Different names in the same account do not contend.
func (a *account) lockTarget(name string) func() {
	a.targetsMu.Lock()
	if a.targets == nil {
		a.targets = make(map[string]*targetLock)
	}
	entry := a.targets[name]
	if entry == nil {
		entry = &targetLock{}
		a.targets[name] = entry
	}
	entry.refs++
	a.targetsMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		a.targetsMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(a.targets, name)
		}
		a.targetsMu.Unlock()
	}
}

// account returns the account for owner. The caller must not hold s.mu.
func (s *Store) account(owner string) (*account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.accounts[owner]
	return user, ok
}

// snapshotAccounts returns the account names currently managed by the store.
func (s *Store) snapshotAccounts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.accounts))
	for name := range s.accounts {
		names = append(names, name)
	}
	return names
}

// Chunked uploads reserve exactly the bytes read. A larger reusable read buffer
// reduces capacity probes for fast streams without holding space for a slow one.
var streamBuffers = sync.Pool{New: func() any { return new([256 << 10]byte) }}

type PutResult struct {
	Created   bool
	Committed bool
	Size      uint64
	Info      fs.FileInfo // committed metadata for the WebDAV validator
}

// Open reconciles the configured account directories before returning the store.
func Open(ctx context.Context, config Config) (_ *Store, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if config.AvailableBytes == nil || config.TotalBytes == 0 {
		return nil, errors.New("storage budget and free-space reader are required")
	}
	data, err := os.OpenRoot(config.Directory)
	if err != nil {
		return nil, fmt.Errorf("open data directory: %w", err)
	}
	// The store keeps dataRoot open for its lifetime. Capture it locally so the
	// cleanup below does not read a named return that an explicit
	// "return nil, err" has already reset to nil.
	store := &Store{
		dataRoot:       data,
		directory:      config.Directory,
		accounts:       make(map[string]*account, len(config.AccountLimits)),
		availableBytes: config.AvailableBytes,
		saveUsage:      config.SaveUsage,
		totalLimit:     config.TotalBytes,
		minFree:        config.MinFreeBytes,
		gate:           NewMaintenanceGate(config.DrainTimeout),
	}
	// Every failure below must release the handles opened so far.
	defer func() {
		if err != nil {
			err = errors.Join(err, store.Close())
		}
	}()
	for name, limit := range config.AccountLimits {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if limit == 0 {
			return nil, fmt.Errorf("account %q: %w", name, ErrInvalidQuota)
		}
		if !ValidName(name) {
			return nil, ErrInvalidName
		}
		root, err := openDirectory(data, name)
		if err != nil {
			return nil, fmt.Errorf("open account %q: %w", name, err)
		}
		user := &account{root: root, limit: limit}
		store.accounts[name] = user
		user.used, err = reconcile(ctx, root)
		if err != nil {
			return nil, fmt.Errorf("reconcile account %q: %w", name, err)
		}
		if ^uint64(0)-store.committed < user.used {
			return nil, errors.New("total usage exceeds the accounting range")
		}
		store.committed += user.used
		if store.saveUsage != nil {
			if err := store.saveUsage(ctx, name, user.used); err != nil {
				return nil, fmt.Errorf("cache reconciled usage for %q: %w", name, err)
			}
		}
	}
	return store, nil
}

// Close releases the directory handles after active requests have stopped.
//
// It is idempotent: the account map is drained, so a second call closes nothing.
func (s *Store) Close() error {
	s.mu.Lock()
	accounts := make([]*account, 0, len(s.accounts))
	for _, user := range s.accounts {
		accounts = append(accounts, user)
	}
	clear(s.accounts)
	dataRoot := s.dataRoot
	s.dataRoot = nil
	s.mu.Unlock()

	var err error
	for _, user := range accounts {
		err = errors.Join(err, user.root.Close())
	}
	// Close the data root last: account roots were opened through it.
	if dataRoot != nil {
		err = errors.Join(err, dataRoot.Close())
	}
	return err
}

func (s *Store) UsedBytes(owner string) (uint64, error) {
	user, ok := s.account(owner)
	if !ok {
		return 0, fs.ErrNotExist
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return user.used, nil
}

// OpenAttachment opens an attachment from the caller's already authenticated account.
func (s *Store) OpenAttachment(owner, name string) (*os.File, error) {
	user, target, err := s.target(owner, name)
	if err != nil {
		return nil, err
	}
	if _, err := regularFileInfo(user.root, target); err != nil {
		return nil, err
	}
	return user.root.Open(target)
}

// Put stages an upload without modifying the previous version until commit.
// expectedLength is -1 when the request body has no declared length.
func (s *Store) Put(ctx context.Context, owner, name string, body io.Reader, expectedLength int64) (PutResult, error) {
	return s.PutConditional(ctx, owner, name, body, expectedLength, PutChecks{})
}

type PutChecks struct {
	Previous func(fs.FileInfo) error
	Digest   func([sha256.Size]byte) error
}

// PutConditional checks the previous version under the same lock as the upload.
// Previous receives nil for a new attachment. Digest runs after the complete
// body is read, when a caller can also check HTTP trailers.
func (s *Store) PutConditional(ctx context.Context, owner, name string, body io.Reader, expectedLength int64, checks PutChecks) (result PutResult, err error) {
	if expectedLength < -1 {
		return result, ErrSize
	}
	// Enter the gate before touching the target so a maintenance snapshot sees
	// this upload either fully included or not started. The leave function runs
	// on every exit path, including failures.
	_, leave, err := s.AdmitWrite(ctx)
	if err != nil {
		return result, err
	}
	defer leave()
	user, target, err := s.target(owner, name)
	if err != nil {
		return result, err
	}
	// A read hold lets other attachments of the same account upload while this
	// one streams; a reconcile waits for a write hold and so excludes all of them.
	user.writeMu.RLock()
	defer user.writeMu.RUnlock()
	// Only writers aiming at this same name queue behind each other.
	releaseTarget := user.lockTarget(name)
	defer releaseTarget()
	if err := ctx.Err(); err != nil {
		return result, err
	}

	info, err := regularFileInfo(user.root, target)
	created := errors.Is(err, fs.ErrNotExist)
	if err != nil && !created {
		return result, err
	}
	if checks.Previous != nil {
		if err := checks.Previous(info); err != nil {
			return result, err
		}
	}
	var oldSize uint64
	if info != nil {
		oldSize = uint64(info.Size())
	}
	upload := &reservation{store: s, account: user, oldSize: oldSize, expectedLength: expectedLength}
	initial := uint64(max(0, expectedLength))
	if err := upload.reserve(initial); err != nil {
		return result, err
	}
	defer upload.release()

	temp := filepath.Join(stagingDir, temporaryPrefix+rand.Text())
	file, err := user.root.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, fmt.Errorf("create temporary attachment: %w", err)
	}
	defer func() {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		if !result.Committed {
			if removeErr := user.root.Remove(temp); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				s.requireRecovery()
				err = errors.Join(err, fmt.Errorf("remove temporary attachment: %w", removeErr))
			}
		}
	}()

	writer := &uploadWriter{ctx: ctx, file: file, reservation: upload}
	digest := sha256.New()
	body = io.TeeReader(body, digest)
	buf := streamBuffers.Get().(*[256 << 10]byte)
	defer streamBuffers.Put(buf)
	_, err = io.CopyBuffer(writer, body, buf[:])
	if err != nil {
		return result, fmt.Errorf("receive attachment: %w", err)
	}
	if expectedLength >= 0 && upload.written != uint64(expectedLength) {
		return result, ErrSize
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	incoming := [sha256.Size]byte(digest.Sum(nil))
	if checks.Digest != nil {
		if err := checks.Digest(incoming); err != nil {
			return result, err
		}
	}
	if err := file.Sync(); err != nil {
		return result, fmt.Errorf("sync temporary attachment: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return result, fmt.Errorf("rewind temporary attachment: %w", err)
	}
	digest.Reset()
	verified, verifyErr := io.CopyBuffer(digest, contextReader{ctx, file}, buf[:])
	if verifyErr != nil {
		return result, fmt.Errorf("verify temporary attachment: %w", verifyErr)
	}
	if uint64(verified) != upload.written || [sha256.Size]byte(digest.Sum(nil)) != incoming {
		return result, ErrUploadIntegrity
	}
	closeErr := file.Close()
	file = nil
	if closeErr != nil {
		return result, fmt.Errorf("close temporary attachment: %w", closeErr)
	}

	if err := upload.commit(ctx, temp, target); err != nil {
		return result, err
	}
	result.Committed = true
	result.Created = created
	result.Size = upload.written
	if err := syncUploadDirectories(user.root); err != nil {
		s.requireRecovery()
		return result, fmt.Errorf("sync committed attachment directories: %w", err)
	}
	// The target lock still protects this version. Read after close for Windows.
	result.Info, _ = user.root.Stat(target)
	return result, s.cacheCommittedUsage(ctx, owner, user)
}

// Serialize the read and persistence per account, without holding the global
// accounting lock during database I/O.
func (s *Store) cacheCommittedUsage(ctx context.Context, owner string, user *account) error {
	if s.saveUsage != nil {
		user.persistMu.Lock()
		defer user.persistMu.Unlock()
		s.mu.Lock()
		used := user.used
		s.mu.Unlock()
		// Once the file change is durable, finish accounting even if the client left.
		if err := s.saveUsage(context.WithoutCancel(ctx), owner, used); err != nil {
			s.requireRecovery()
			return fmt.Errorf("%w: cache committed usage for %q: %w", ErrRecoveryRequired, owner, err)
		}
	}
	return nil
}

func (s *Store) target(owner, name string) (*account, string, error) {
	if !ValidName(name) {
		return nil, "", ErrInvalidName
	}
	user, ok := s.account(owner)
	if !ok {
		return nil, "", fs.ErrNotExist
	}
	return user, filepath.Join(attachmentDir, name), nil
}

func (s *Store) requireRecovery() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recoveryRequired = true
}

// RecoveryRequired reports whether storage has stopped accepting mutations.
func (s *Store) RecoveryRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recoveryRequired
}

func ValidName(name string) bool {
	return name != "." && fs.ValidPath(name) && filepath.IsLocal(name) &&
		!strings.ContainsAny(name, `/\:`) && !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ")
}

func regularFileInfo(root *os.Root, path string) (fs.FileInfo, error) {
	info, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular attachment: %w", path, fs.ErrPermission)
	}
	return info, nil
}

// openExistingDirectory opens a subdirectory that must already exist. Unlike
// openDirectory it never creates anything, which is what a read-only operation
// such as a backup needs.
func openExistingDirectory(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", name)
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		child.Close()
		return nil, fmt.Errorf("directory %q changed during open", name)
	}
	return child, nil
}

func openDirectory(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", name)
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		child.Close()
		return nil, fmt.Errorf("directory %q changed during open", name)
	}
	return child, nil
}

func reconcile(ctx context.Context, root *os.Root) (uint64, error) {
	staging, err := openDirectory(root, stagingDir)
	if err != nil {
		return 0, err
	}
	defer staging.Close()
	entries, err := fs.ReadDir(staging.FS(), ".")
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !strings.HasPrefix(entry.Name(), temporaryPrefix) || entry.IsDir() {
			return 0, fmt.Errorf("unexpected entry in staging directory: %q", entry.Name())
		}
		if err := staging.Remove(entry.Name()); err != nil {
			return 0, err
		}
	}

	attachments, err := openDirectory(root, attachmentDir)
	if err != nil {
		return 0, err
	}
	defer attachments.Close()
	entries, err = fs.ReadDir(attachments.FS(), ".")
	if err != nil {
		return 0, err
	}
	var usage uint64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		info, err := regularFileInfo(attachments, entry.Name())
		if err != nil {
			return 0, err
		}
		size := uint64(info.Size())
		if ^uint64(0)-usage < size {
			return 0, errors.New("account usage exceeds the accounting range")
		}
		usage += size
	}
	return usage, nil
}
