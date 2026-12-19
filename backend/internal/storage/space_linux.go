package storage

import "golang.org/x/sys/unix"

func AvailableBytes(directory string) (uint64, error) {
	var statistics unix.Statfs_t
	if err := unix.Statfs(directory, &statistics); err != nil {
		return 0, err
	}
	return uint64(statistics.Bavail) * uint64(statistics.Bsize), nil
}
