//go:build !linux && !windows

package main

import (
	"errors"
	"os"
)

func tryLockDataFile(*os.File) error {
	return errors.New("data directory locking is supported on Linux and Windows")
}
