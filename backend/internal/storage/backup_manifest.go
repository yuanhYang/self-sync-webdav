package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const BackupManifestName = "manifest.sha256.json"
const backupDatabase = "database.sqlite"

type backupManifest struct {
	Version             int           `json:"version"`
	IncludesAttachments bool          `json:"includes_attachments"`
	Files               []backupEntry `json:"files"`
}

type backupEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type contextReader struct {
	ctx context.Context
	in  io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.in.Read(p)
}

func measureBackupFile(ctx context.Context, root *os.Root, name string) (backupEntry, error) {
	if _, err := regularFileInfo(root, name); err != nil {
		return backupEntry{}, err
	}
	f, err := root.Open(name)
	if err != nil {
		return backupEntry{}, err
	}
	defer f.Close()
	digest := sha256.New()
	size, err := io.Copy(digest, contextReader{ctx, f})
	return backupEntry{name, size, hex.EncodeToString(digest.Sum(nil))}, err
}

func publishBackupManifest(ctx context.Context, root *os.Root, manifest backupManifest) error {
	slices.SortFunc(manifest.Files, func(a, b backupEntry) int { return strings.Compare(a.Path, b.Path) })
	name := ".manifest-" + rand.Text()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	encoder := json.NewEncoder(f)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(manifest), f.Sync(), f.Close(), ctx.Err()); err != nil {
		return err
	}
	if err := root.Rename(name, BackupManifestName); err != nil {
		return err
	}
	if err := syncDirectory(root, "."); err != nil {
		return errors.Join(err, root.Remove(BackupManifestName))
	}
	return nil
}

func loadBackupManifest(root *os.Root) (backupManifest, error) {
	var manifest backupManifest
	if _, err := regularFileInfo(root, BackupManifestName); err != nil {
		return manifest, fmt.Errorf("open backup manifest: %w", err)
	}
	f, err := root.Open(BackupManifestName)
	if err != nil {
		return manifest, err
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	if err := decoder.Decode(&manifest); err != nil {
		return manifest, fmt.Errorf("decode backup manifest: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF || manifest.Version != 1 {
		return manifest, errors.New("invalid or unsupported backup manifest")
	}
	return manifest, nil
}

// VerifyBackup checks the original snapshot when restoredDir is empty. With
// restoredDir set, it uses the snapshot manifest to verify a complete,
// offline data volume before starting the application.
func VerifyBackup(ctx context.Context, backupDir, restoredDir string) (int, error) {
	snapshot, err := os.OpenRoot(backupDir)
	if err != nil {
		return 0, err
	}
	defer snapshot.Close()
	manifest, err := loadBackupManifest(snapshot)
	if err != nil {
		return 0, err
	}
	restored := restoredDir != ""
	if restored && !manifest.IncludesAttachments {
		return 0, errors.New("database-only backup cannot verify a complete restored volume")
	}
	expected := make(map[string]backupEntry, len(manifest.Files))
	hasDB := false
	for _, item := range manifest.Files {
		name := item.Path
		if name == backupDatabase {
			hasDB = true
			if restored {
				name = "accounts.sqlite"
			}
		} else {
			userPath, ok := strings.CutPrefix(name, "attachments/")
			parts := strings.Split(userPath, "/")
			if !ok || !manifest.IncludesAttachments || len(parts) != 3 ||
				!ValidName(parts[0]) || parts[1] != attachmentDir || !ValidName(parts[2]) {
				return 0, fmt.Errorf("invalid backup entry %q", name)
			}
			if restored {
				name = userPath
			}
		}
		raw, err := hex.DecodeString(item.SHA256)
		if err != nil || len(raw) != sha256.Size || item.Size < 0 {
			return 0, fmt.Errorf("invalid SHA-256 or size for %q", name)
		}
		if _, exists := expected[name]; exists {
			return 0, fmt.Errorf("duplicate backup entry %q", name)
		}
		expected[name] = item
	}
	if !hasDB {
		return 0, errors.New("backup manifest lacks the SQLite database")
	}
	root := snapshot
	if restored {
		root, err = os.OpenRoot(restoredDir)
		if err != nil {
			return 0, err
		}
		defer root.Close()
	}
	// Inspect the offline target as a whole. In a backup directory, unrelated
	// files next to the snapshot are allowed, but the attachment tree is exact.
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		item, listed := expected[name]
		if !restored && name == "attachments" && !manifest.IncludesAttachments {
			return errors.New("database-only backup contains an unexpected attachments entry")
		}
		if !restored && !listed && name != "attachments" && !strings.HasPrefix(name, "attachments/") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() && !listed {
			if !validBackupDirectory(name, restored) {
				return fmt.Errorf("unexpected backup directory %q", name)
			}
			return ctx.Err()
		}
		if !listed {
			return fmt.Errorf("unexpected backup file %q", name)
		}
		actual, err := measureBackupFile(ctx, root, filepath.FromSlash(name))
		if err != nil {
			return err
		}
		if actual.Size != item.Size || !strings.EqualFold(actual.SHA256, item.SHA256) {
			return fmt.Errorf("SHA-256 or size mismatch for %q", name)
		}
		delete(expected, name)
		return nil
	})
	if err != nil {
		return 0, err
	}
	for name := range expected {
		return 0, fmt.Errorf("missing backup file %q", name)
	}
	return len(manifest.Files), nil
}

func validBackupDirectory(name string, restored bool) bool {
	if !restored {
		if name == "attachments" {
			return true
		}
		name = strings.TrimPrefix(name, "attachments/")
	}
	user, child, _ := strings.Cut(name, "/")
	return ValidName(user) && (child == "" || child == attachmentDir)
}
