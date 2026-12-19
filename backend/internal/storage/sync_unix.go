//go:build !windows

package storage

import (
	"errors"
	"os"
)

func syncUploadDirectories(root *os.Root) error {
	return errors.Join(syncDirectory(root, attachmentDir), syncDirectory(root, stagingDir))
}

func syncDirectory(root *os.Root, name string) error {
	dir, err := root.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
