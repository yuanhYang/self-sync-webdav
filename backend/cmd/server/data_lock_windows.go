package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func tryLockDataFile(file *os.File) error {
	var offset windows.Overlapped
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errDataDirectoryLocked
	}
	return err
}
