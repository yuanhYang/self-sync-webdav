package storage

import "os"

// Windows supports local development tests. Production uses a Linux data volume,
// where open directory handles can be synced for rename durability.
func syncUploadDirectories(_ *os.Root) error { return nil }

func syncDirectory(_ *os.Root, _ string) error { return nil }
