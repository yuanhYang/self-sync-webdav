//go:build !linux && !windows

package storage

import "errors"

func AvailableBytes(string) (uint64, error) {
	return 0, errors.New("disk availability checks are supported on Linux and Windows")
}
