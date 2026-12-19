package main

// Tests for the periodic reconciliation scheduler.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReconcileIntervalParsing(t *testing.T) {
	for _, tc := range []struct {
		value   string
		want    time.Duration
		wantErr bool
	}{
		{"", defaultReconcileInterval, false},
		{"24h", 24 * time.Hour, false},
		{"90m", 90 * time.Minute, false},
		{"1h30m", 90 * time.Minute, false},
		// "0" and "off" disable the scheduler rather than erroring.
		{"0", 0, false},
		{"0s", 0, false},
		{"0m", 0, false},
		{"off", 0, false},
		{"-5m", 0, true},
		{"-1h", 0, true},
		{"abc", 0, true},
		{"600", 0, true},
	} {
		t.Setenv("RECONCILE_INTERVAL", tc.value)
		got, err := reconcileInterval()
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: expected an error", tc.value)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", tc.value, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%q: got %v, want %v", tc.value, got, tc.want)
		}
	}
}

// TestReconcileSchedulerRunsAndStops uses a short interval to confirm the sweep
// fires and that stop returns promptly.
func TestReconcileSchedulerRunsAndStops(t *testing.T) {
	dir := configureDAVTest(t, 64*mib, 64*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})

	// Plant a file the store has not counted, then let the scheduler find it.
	planted := filepath.Join(dir, "alice", "zotero", "PLANTED.zip")
	if err := os.WriteFile(planted, []byte("planted-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if used, err := app.store.UsedBytes("alice"); err != nil || used != 0 {
		t.Fatalf("precondition: usage = %d, %v", used, err)
	}

	stop := startReconcileScheduler(t.Context(), app.store, 20*time.Millisecond)
	defer stop()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if used, err := app.store.UsedBytes("alice"); err == nil && used == uint64(len("planted-bytes")) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	used, _ := app.store.UsedBytes("alice")
	t.Fatalf("scheduler never reconciled: usage = %d", used)
}

// TestReconcileSchedulerStopIsPrompt checks stop does not block on an idle timer.
func TestReconcileSchedulerStopIsPrompt(t *testing.T) {
	dir := configureDAVTest(t, 64*mib, 64*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	_ = dir
	stop := startReconcileScheduler(t.Context(), app.store, time.Hour)
	done := make(chan struct{})
	go func() {
		stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stop blocked on the long interval instead of cancelling")
	}
}

// TestReconcileDisabledByZeroConfig confirms the application can be started with
// the scheduler switched off.
func TestReconcileDisabledByZeroConfig(t *testing.T) {
	configureDAVTest(t, 64*mib, 64*mib)
	t.Setenv("RECONCILE_INTERVAL", "0")
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatalf("startup with RECONCILE_INTERVAL=0: %v", err)
	}
	if err := app.Close(); err != nil {
		t.Error(err)
	}
}
