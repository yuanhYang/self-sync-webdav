package storage

// MaintenanceGate lets an operator take a consistent snapshot of the data
// directory without stopping the process.
//
// A hot backup needs the database and the attachments to agree on a point in
// time. Reads can continue throughout: WebDAV GET, PROPFIND and the dashboard do
// not change files. Only writes have to stop, and only until the ones already
// running have finished.
//
// The state machine is active -> draining -> maintenance, and back:
//
//   - Begin stops admitting new writers, then waits for in-flight ones to finish.
//     Writers already past the gate run to completion, so a 300 MB upload is not
//     cut off; it simply delays the snapshot.
//   - While maintenance is held, new writers are refused with ErrMaintenance so
//     the HTTP layer can answer 503 plus Retry-After.
//   - End returns to active and releases the waiters.
//
// A writer that arrives during draining is refused rather than queued: letting
// it in would let an unbounded stream of new uploads postpone the snapshot
// indefinitely.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// ErrMaintenance reports that writes are paused for a backup or upgrade.
var ErrMaintenance = errors.New("storage is in maintenance mode")

type GateState int32

const (
	// StateActive accepts writes.
	StateActive GateState = iota
	// StateDraining refuses new writes and waits for the running ones.
	StateDraining
	// StateMaintenance refuses writes and holds the snapshot window.
	StateMaintenance
)

func (s GateState) String() string {
	switch s {
	case StateActive:
		return "active"
	case StateDraining:
		return "draining"
	case StateMaintenance:
		return "maintenance"
	}
	return "unknown"
}

type MaintenanceGate struct {
	state atomic.Int32

	mu sync.Mutex
	// inflight counts writers that passed the gate and have not returned.
	inflight int
	// drained is closed when inflight reaches zero during a drain.
	drained chan struct{}

	snapshot bool // the backup owns this window until its copy finishes
	// snapshotTimeout bounds how long Begin waits for writers to finish.
	snapshotTimeout time.Duration
}

// defaultDrainTimeout bounds how long a snapshot waits for writers when the
// caller supplies no timeout.
const defaultDrainTimeout = 30 * time.Second

// NewMaintenanceGate returns a gate that waits at most timeout for in-flight
// writers before giving up. A non-positive timeout takes the default: a zero
// duration would make Begin time out immediately, which reads as "the backup
// always fails".
func NewMaintenanceGate(timeout time.Duration) *MaintenanceGate {
	if timeout <= 0 {
		timeout = defaultDrainTimeout
	}
	return &MaintenanceGate{snapshotTimeout: timeout}
}

// State reports the current phase.
func (g *MaintenanceGate) State() GateState { return GateState(g.state.Load()) }

// InMaintenance reports whether writes are currently refused.
func (g *MaintenanceGate) InMaintenance() bool { return g.State() != StateActive }

// Enter admits one writer. The returned function must be called when the write
// finishes, including on error.
func (g *MaintenanceGate) Enter() (func(), error) {
	g.mu.Lock()
	if GateState(g.state.Load()) != StateActive {
		g.mu.Unlock()
		return nil, ErrMaintenance
	}
	g.inflight++
	g.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			g.inflight--
			// A drain that is waiting for exactly this writer can proceed.
			if g.inflight == 0 && g.drained != nil {
				close(g.drained)
				g.drained = nil
			}
			g.mu.Unlock()
		})
	}, nil
}

// Begin refuses new writers and waits for the running ones to finish. On success
// the gate is in maintenance and End must be called.
func (g *MaintenanceGate) Begin(ctx context.Context) error {
	return g.begin(ctx, false)
}

func (g *MaintenanceGate) begin(ctx context.Context, snapshot bool) error {
	g.mu.Lock()
	if err := ctx.Err(); err != nil {
		g.mu.Unlock()
		return err
	}
	if GateState(g.state.Load()) != StateActive {
		g.mu.Unlock()
		return ErrMaintenance
	}
	g.snapshot = snapshot
	g.state.Store(int32(StateDraining))
	if g.inflight == 0 {
		g.state.Store(int32(StateMaintenance))
		g.mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	g.drained = done
	g.mu.Unlock()

	timeout := time.NewTimer(g.snapshotTimeout)
	defer timeout.Stop()
	select {
	case <-done:
		g.mu.Lock()
		g.state.Store(int32(StateMaintenance))
		g.mu.Unlock()
		return nil
	case <-timeout.C:
		// Give up and reopen writes: leaving the store draining would refuse
		// every upload until someone intervened, which is worse than a skipped
		// backup.
		g.mu.Lock()
		g.state.Store(int32(StateActive))
		g.drained = nil
		g.snapshot = false
		g.mu.Unlock()
		return errors.New("timed out waiting for in-flight writes to drain")
	case <-ctx.Done():
		g.mu.Lock()
		g.state.Store(int32(StateActive))
		g.drained = nil
		g.snapshot = false
		g.mu.Unlock()
		return ctx.Err()
	}
}

// End returns the gate to active.
func (g *MaintenanceGate) End() error {
	return g.end(false)
}

func (g *MaintenanceGate) end(snapshot bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.State() == StateDraining || (g.State() == StateMaintenance && g.snapshot != snapshot) {
		return ErrMaintenance
	}
	g.snapshot = false
	g.state.Store(int32(StateActive))
	return nil
}

type admittedStoreKey struct{}

// AdmitWrite covers a complete account operation, including nested filesystem
// mutations. Its context is valid only until the returned release is called.
func (s *Store) AdmitWrite(ctx context.Context) (context.Context, func(), error) {
	if s == nil || s.gate == nil {
		return ctx, nil, ErrStoreClosed
	}
	if ctx.Value(admittedStoreKey{}) == s {
		return ctx, func() {}, nil
	}
	leave, err := s.gate.Enter()
	if err != nil {
		return ctx, nil, err
	}
	return context.WithValue(ctx, admittedStoreKey{}, s), leave, nil
}
