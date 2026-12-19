package storage

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const unlimitedFreeSpace = 1 << 30

func fixture(t *testing.T, total uint64, available func() (uint64, error)) (*Store, Config) {
	t.Helper()
	if available == nil {
		available = func() (uint64, error) { return unlimitedFreeSpace, nil }
	}
	config := Config{
		Directory:      t.TempDir(),
		TotalBytes:     total,
		MinFreeBytes:   2,
		AccountLimits:  map[string]uint64{"alice": 16, "alice2": 16},
		AvailableBytes: available,
	}
	store, err := Open(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store, config
}

func TestInterruptedOverwriteKeepsOldAttachment(t *testing.T) {
	for _, length := range []int64{8, -1} {
		name := "declared length"
		if length < 0 {
			name = "unknown length"
		}
		t.Run(name, func(t *testing.T) {
			store, config := fixture(t, 18, nil)
			putString(t, store, "alice", "ABCD1234.zip", "original")
			path := filepath.Join(config.Directory, "alice", attachmentDir, "ABCD1234.zip")
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}

			cut := errors.New("upload disconnected")
			body := io.MultiReader(strings.NewReader("new"), iotest.ErrReader(cut))
			result, err := store.Put(t.Context(), "alice", "ABCD1234.zip", body, length)
			if !errors.Is(err, cut) || result.Committed {
				t.Fatalf("interrupted Put = %+v, %v", result, err)
			}
			assertAttachment(t, store, "alice", "ABCD1234.zip", "original")
			after, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
				t.Error("interrupted upload replaced or modified the original attachment")
			}
			assertEmptyStage(t, config, "alice")
			assertUsage(t, store, "alice", 8)

			result = putString(t, store, "alice", "ABCD1234.zip", "second!!")
			if result.Created {
				t.Fatal("successful overwrite was reported as creation")
			}
			assertAttachment(t, store, "alice", "ABCD1234.zip", "second!!")
		})
	}
}

func TestStagingChecksumMismatchKeepsOriginal(t *testing.T) {
	store, config := fixture(t, 18, nil)
	const name = "ABCD1234.zip"
	putString(t, store, "alice", name, "original")
	stage := filepath.Join(config.Directory, "alice", stagingDir)
	// Alter the bytes after the upload is streamed but before the commit. The
	// incoming digest and the byte count still describe the original stream.
	result, err := store.PutConditional(t.Context(), "alice", name, strings.NewReader("second!!"), 8, PutChecks{
		Digest: func([sha256.Size]byte) error {
			entries, err := os.ReadDir(stage)
			if err != nil {
				return err
			}
			if len(entries) != 1 {
				t.Fatalf("staging has %d entries, want 1", len(entries))
			}
			return os.WriteFile(filepath.Join(stage, entries[0].Name()), []byte("corrupt!"), 0600)
		},
	})
	if !errors.Is(err, ErrUploadIntegrity) || result.Committed {
		t.Fatalf("corrupted Put = %+v, %v", result, err)
	}
	assertAttachment(t, store, "alice", name, "original")
	assertEmptyStage(t, config, "alice")
	assertUsage(t, store, "alice", 8)
	putString(t, store, "alice", name, "retry!!!")
}

func TestConcurrentUsersShareInFlightReservations(t *testing.T) {
	store, _ := fixture(t, 10, nil)
	reader, writer := io.Pipe()
	defer writer.Close()
	inFlight := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		result, err := store.Put(t.Context(), "alice", "ABCD1234.zip", &signalRead{
			Reader: reader,
			first:  inFlight,
		}, 8)
		if err == nil && !result.Committed {
			err = errors.New("alice upload was not committed")
		}
		done <- err
	}()

	select {
	case <-inFlight:
	case err := <-done:
		t.Fatalf("first upload never reached its body: %v", err)
	case <-t.Context().Done():
		t.Fatal("first upload never reserved space")
	}
	usage := store.Usage()
	if usage.TotalQuotaBytes != 10 || usage.UsedBytes != 0 || usage.ReservedBytes != 8 || usage.RemainingBudgetBytes != 2 {
		t.Fatalf("usage during upload = %+v", usage)
	}

	result, err := store.Put(t.Context(), "alice2", "ABCD1234.zip", strings.NewReader("12345678"), 8)
	if !errors.Is(err, ErrQuota) || result.Committed {
		t.Errorf("second Put = %+v, %v; want quota rejection", result, err)
	}

	if _, err := io.WriteString(writer, "12345678"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	assertUsage(t, store, "alice", 8)
	assertUsage(t, store, "alice2", 0)
	putString(t, store, "alice2", "ABCD1234.zip", "12")
}

func TestOverwriteUsesNetQuotaAndFullStagingBudget(t *testing.T) {
	store, _ := fixture(t, 30, nil)
	putString(t, store, "alice", "ABCD1234.zip", "1234567890")
	putString(t, store, "alice", "ABCD1234.zip", "abcdefghijklmnop")
	assertUsage(t, store, "alice", 16)

	data := strings.NewReader("123456789012345")
	if _, err := store.Put(t.Context(), "alice", "ABCD1234.zip", data, 15); !errors.Is(err, ErrQuota) {
		t.Fatalf("disk with only 14 staging bytes available accepted a 15-byte file: %v", err)
	}
	putString(t, store, "alice", "ABCD1234.zip", "small")
	assertUsage(t, store, "alice", 5)
}

func TestInFlightPhysicalSpaceBoundary(t *testing.T) {
	const mib = 1 << 20
	for _, scenario := range []struct {
		name     string
		declared int64
		staged   int
		abort    bool
	}{
		{"fixed size commit", 8 * mib, 3 * mib, false},
		{"fixed size abort", 8 * mib, 3 * mib, true},
		{"chunked commit", -1, 8 * mib, false},
		{"chunked abort", -1, 8 * mib, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := Open(t.Context(), Config{
				Directory:      dir,
				TotalBytes:     10 * mib,
				MinFreeBytes:   0,
				AccountLimits:  map[string]uint64{"alice": 16 * mib, "alice2": 16 * mib},
				AvailableBytes: func() (uint64, error) { return modeledFreeBytes(dir, 10*mib) },
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })

			reader, writer := io.Pipe()
			defer writer.Close()
			inFlight := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				body := io.MultiReader(bytes.NewReader(make([]byte, scenario.staged)),
					&signalRead{Reader: reader, first: inFlight})
				_, err := store.Put(t.Context(), "alice", "ABCD1234.zip", body, scenario.declared)
				done <- err
			}()
			select {
			case <-inFlight:
			case err := <-done:
				t.Fatalf("first upload failed before reaching the pause: %v", err)
			case <-t.Context().Done():
				t.Fatal("first upload did not reach the pause")
			}
			freeBytes, err := modeledFreeBytes(dir, 10*mib)
			if want := uint64(10*mib - scenario.staged); err != nil || freeBytes != want {
				t.Fatalf("modeled free bytes at pause = %d, %v; want %d", freeBytes, err, want)
			}

			for _, size := range []int{8 * mib, 3 * mib} {
				_, err := store.Put(t.Context(), "alice2", "WXYZ1234.zip", bytes.NewReader(make([]byte, size)), int64(size))
				if !errors.Is(err, ErrQuota) {
					t.Errorf("in-flight upload of %d bytes = %v, want quota rejection", size, err)
				}
			}
			putZeros(t, store, "control.zip", mib)

			if scenario.abort {
				cut := errors.New("upload disconnected")
				writer.CloseWithError(cut)
				if err := <-done; !errors.Is(err, cut) {
					t.Fatalf("first upload = %v, want disconnect", err)
				}
				assertEmptyStage(t, Config{Directory: dir}, "alice")
				assertUsage(t, store, "alice", 0)
				putZeros(t, store, "WXYZ1234.zip", 8*mib)
				return
			}

			if extra := 8*mib - scenario.staged; extra > 0 {
				if _, err := io.Copy(writer, bytes.NewReader(make([]byte, extra))); err != nil {
					t.Fatal(err)
				}
			}
			writer.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			assertUsage(t, store, "alice", 8*mib)
			// Only 1 MiB remains after the first commit and the 1 MiB control upload.
			putZeros(t, store, "WXYZ1234.zip", mib)
		})
	}
}

func modeledFreeBytes(dir string, capacity uint64) (uint64, error) {
	available := capacity
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		// Read size through an open handle. Directory listings on Windows can
		// report stale sizes while the uploader still has a write handle open.
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		info, statErr := file.Stat()
		if err := errors.Join(statErr, file.Close()); err != nil {
			return err
		}
		available = remaining(available, uint64(info.Size()))
		return nil
	})
	return available, err
}

func putZeros(t *testing.T, store *Store, name string, size int) {
	t.Helper()
	result, err := store.Put(t.Context(), "alice2", name, bytes.NewReader(make([]byte, size)), int64(size))
	if err != nil || !result.Committed || result.Size != uint64(size) {
		t.Fatalf("upload of %d bytes = %+v, %v", size, result, err)
	}
}

func TestChunkedCapacityAndDeclaredLength(t *testing.T) {
	store, config := fixture(t, 8, nil)
	putString(t, store, "alice", "ABCD1234.zip", "old")

	body := iotest.OneByteReader(strings.NewReader("abcdef"))
	_, err := store.Put(t.Context(), "alice", "ABCD1234.zip", body, -1)
	if !errors.Is(err, ErrQuota) {
		t.Fatalf("unknown-length upload = %v; want quota error", err)
	}
	for _, declared := range []int64{1, 4} {
		body := strings.NewReader("abc")
		_, err := store.Put(t.Context(), "alice", "ABCD1234.zip", body, declared)
		if !errors.Is(err, ErrSize) {
			t.Errorf("declared length %d = %v; want length mismatch", declared, err)
		}
	}
	assertAttachment(t, store, "alice", "ABCD1234.zip", "old")
	assertEmptyStage(t, config, "alice")
	putString(t, store, "alice", "ABCD1234.zip", "new")
}

func TestFilesystemFreeSpaceReservesHeadroom(t *testing.T) {
	store, _ := fixture(t, 30, func() (uint64, error) { return 8, nil })
	_, err := store.Put(t.Context(), "alice", "ABCD1234.zip", strings.NewReader("1234567"), 7)
	if !errors.Is(err, ErrQuota) {
		t.Fatalf("upload uses reserved filesystem headroom: %v", err)
	}
	putString(t, store, "alice", "ABCD1234.zip", "123456")
}

func TestStartupRecoversUsageAndRemovesStagedFiles(t *testing.T) {
	config := Config{
		Directory:      t.TempDir(),
		TotalBytes:     20,
		AccountLimits:  map[string]uint64{"alice": 16},
		AvailableBytes: func() (uint64, error) { return unlimitedFreeSpace, nil },
	}
	t.Run("initial write", func(t *testing.T) {
		store, err := Open(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		putString(t, store, "alice", "ABCD1234.zip", "12345")
	})
	if t.Failed() {
		return
	}
	stage := filepath.Join(config.Directory, "alice", stagingDir, temporaryPrefix+"orphan")
	if err := os.WriteFile(stage, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	restarted, err := Open(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	assertUsage(t, restarted, "alice", 5)
	assertAttachment(t, restarted, "alice", "ABCD1234.zip", "12345")
	assertEmptyStage(t, config, "alice")
}

func TestAccountAndAttachmentNamesAreConfined(t *testing.T) {
	store, _ := fixture(t, 30, nil)
	putString(t, store, "alice", "ABCD1234.zip", "alice's file")
	putString(t, store, "alice2", "ABCD1234.zip", "alice2's file")
	for _, name := range []string{"../alice2/zotero/ABCD1234.zip", "x\\y", ".", "file:stream"} {
		if _, err := store.OpenAttachment("alice", name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("open %q = %v; want invalid name", name, err)
		}
	}
	assertAttachment(t, store, "alice", "ABCD1234.zip", "alice's file")
	assertAttachment(t, store, "alice2", "ABCD1234.zip", "alice2's file")
}

type signalRead struct {
	io.Reader
	first chan struct{}
}

func (r *signalRead) Read(p []byte) (int, error) {
	if r.first != nil {
		close(r.first)
		r.first = nil
	}
	return r.Reader.Read(p)
}

func putString(t *testing.T, store *Store, owner, name, content string) PutResult {
	t.Helper()
	result, err := store.Put(t.Context(), owner, name, strings.NewReader(content), int64(len(content)))
	if err != nil || !result.Committed || result.Size != uint64(len(content)) {
		t.Fatalf("Put = %+v, %v", result, err)
	}
	return result
}

func assertAttachment(t *testing.T, store *Store, owner, name, content string) {
	t.Helper()
	file, err := store.OpenAttachment(owner, name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		t.Fatal(err)
	}
	expected := sha256.Sum256([]byte(content))
	if !bytes.Equal(hash.Sum(nil), expected[:]) {
		t.Errorf("%s/%s changed: SHA-256 = %x; want %x", owner, name, hash.Sum(nil), expected)
	}
}

func assertEmptyStage(t *testing.T, config Config, owner string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(config.Directory, owner, stagingDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging has %d entries; want empty", len(entries))
	}
}

func assertUsage(t *testing.T, store *Store, owner string, expected uint64) {
	t.Helper()
	actual, err := store.UsedBytes(owner)
	if err != nil || actual != expected {
		t.Errorf("UsedBytes(%q) = %d, %v; want %d", owner, actual, err, expected)
	}
}

func TestUsageAvailableDuringCapacityProbe(t *testing.T) {
	probing, resume := make(chan struct{}), make(chan struct{})
	store, _ := fixture(t, 16, func() (uint64, error) {
		close(probing)
		<-resume
		return unlimitedFreeSpace, nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := store.Put(t.Context(), "alice", "item.zip", strings.NewReader("a"), 1)
		done <- err
	}()
	defer func() {
		close(resume)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-probing:
	case <-time.After(3 * time.Second):
		t.Fatal("upload never checked capacity")
	}
	usage := make(chan UsageSnapshot, 1)
	go func() { usage <- store.Usage() }()
	select {
	case got := <-usage:
		if got.ReservedBytes != 0 {
			t.Errorf("reserved before capacity check: %d", got.ReservedBytes)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("capacity probe blocked Usage")
	}
}

func TestChunkedUploadLeavesRemainingCapacityForOtherAccounts(t *testing.T) {
	store, _ := fixture(t, 10, nil)
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := store.Put(t.Context(), "alice", "item.zip", reader, -1)
		reader.CloseWithError(err)
		done <- err
	}()
	defer func() {
		writer.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if _, err := io.WriteString(writer, "a"); err != nil {
		t.Fatal(err)
	}
	// Accepting a second pipe write proves the first chunk was staged.
	if _, err := io.WriteString(writer, ""); err != nil {
		t.Fatal(err)
	}
	if got := store.Usage().ReservedBytes; got != 1 {
		t.Fatalf("one staged byte reserved %d", got)
	}
	putString(t, store, "alice2", "item.zip", "123456789")
}
