// Package audit defines the data retained for an authenticated WebDAV request.
package audit

type SyncEvent struct {
	RequestID string
	Username  string
	Method    string
	Path      string
	FileSize  int64
	Status    int
	Aborted   bool
	LatencyMS int64
	ClientIP  string
}
