package main

import (
	"errors"
	"fmt"
	"os"
)

var errDataDirectoryLocked = errors.New("DATA_DIR is already in use by another instance")

// Keep the lock file on disk so every instance locks the same file.
func lockDataDirectory(directory string) (*os.File, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	file, openErr := root.OpenFile(".self-sync-webdav.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err := errors.Join(openErr, root.Close()); err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, err
	}
	if err := tryLockDataFile(file); err != nil {
		return nil, errors.Join(fmt.Errorf("acquire data directory lock: %w", err), file.Close())
	}
	return file, nil
}
