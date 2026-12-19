package storage

import (
	"slices"
	"strings"
)

// AccountUsage reports an account's quota and committed attachment bytes.
type AccountUsage struct {
	Username   string
	QuotaBytes uint64
	UsedBytes  uint64
}

// UsageSnapshot reports attachment usage and reservations at one point in time.
type UsageSnapshot struct {
	TotalQuotaBytes      uint64
	UsedBytes            uint64
	ReservedBytes        uint64
	RemainingBudgetBytes uint64
	Accounts             []AccountUsage
}

// Usage takes one snapshot of the account and global attachment counters.
func (s *Store) Usage() UsageSnapshot {
	s.mu.Lock()
	snapshot := UsageSnapshot{
		TotalQuotaBytes:      s.totalLimit,
		UsedBytes:            s.committed,
		ReservedBytes:        s.reserved,
		RemainingBudgetBytes: remaining(remaining(s.totalLimit, s.committed), s.reserved),
		Accounts:             make([]AccountUsage, 0, len(s.accounts)),
	}
	for name, account := range s.accounts {
		snapshot.Accounts = append(snapshot.Accounts, AccountUsage{
			Username:   name,
			QuotaBytes: account.limit,
			UsedBytes:  account.used,
		})
	}
	s.mu.Unlock()
	slices.SortFunc(snapshot.Accounts, func(a, b AccountUsage) int {
		return strings.Compare(a.Username, b.Username)
	})
	return snapshot
}
