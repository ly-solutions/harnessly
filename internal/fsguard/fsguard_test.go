package fsguard

import (
	"errors"
	"io/fs"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestGuardNormalStat(t *testing.T) {
	dir := t.TempDir()
	g := &Guard{Timeout: time.Second}
	st, err := g.Stat(dir)
	if err != nil || !st.IsDir() {
		t.Fatalf("Stat(%q) = %v, %v", dir, st, err)
	}
}

func TestGuardTimeoutBreakerAndRecovery(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	unblock := make(chan struct{})
	closed := false
	defer func() {
		if !closed {
			close(unblock)
		}
	}()

	hung := atomic.Bool{}
	hung.Store(true)
	g := &Guard{
		Timeout:       20 * time.Millisecond,
		Cooldown:      time.Minute,
		FailThreshold: 2,
		MaxInflight:   2,
		Now:           func() time.Time { return now },
		StatFn: func(p string) (fs.FileInfo, error) {
			calls.Add(1)
			if hung.Load() {
				<-unblock
			}
			return os.Stat(p)
		},
	}

	dir := t.TempDir()
	// Two timeouts trip the breaker.
	for i := 0; i < 2; i++ {
		if _, err := g.Stat(dir); !errors.Is(err, ErrDirUnavailable) {
			t.Fatalf("attempt %d: got %v, want ErrDirUnavailable", i+1, err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}

	// While breaker is open, calls fail immediately without invoking StatFn.
	if _, err := g.Stat(dir); !errors.Is(err, ErrDirUnavailable) {
		t.Fatalf("while open: got %v, want ErrDirUnavailable", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("breaker did not short-circuit: calls = %d, want 2", calls.Load())
	}

	// Simulate mount recovery after cooldown: release stuck goroutines first so slots free up.
	hung.Store(false)
	closed = true
	close(unblock)
	time.Sleep(10 * time.Millisecond)

	now = now.Add(2 * time.Minute)
	if st, err := g.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("after recovery: %v, %v", st, err)
	}
}
