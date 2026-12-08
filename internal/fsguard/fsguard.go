// Package fsguard bounds filesystem calls against potentially unresponsive network mounts (e.g. hard-NFS).
// It enforces a per-directory concurrency cap (semaphore), a wall-clock timeout, and a circuit breaker so an
// unreachable project directory fails fast instead of piling up OS threads in uninterruptible sleep.
package fsguard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ErrDirUnavailable is returned when a filesystem call times out or its directory's circuit breaker is open.
var ErrDirUnavailable = errors.New("project folder is unavailable (filesystem timed out)")

const (
	defaultTimeout       = 3 * time.Second
	defaultCooldown      = time.Minute
	defaultFailThreshold = 2
	defaultMaxInflight   = 4
)

// Guard protects filesystem calls with bounded concurrency, timeout, and per-directory circuit breaking.
type Guard struct {
	Timeout       time.Duration
	Cooldown      time.Duration
	FailThreshold int
	MaxInflight   int
	Now           func() time.Time
	StatFn        func(string) (fs.FileInfo, error)
	ReadDirFn     func(string) ([]fs.DirEntry, error)

	mu   sync.Mutex
	dirs map[string]*dirState
}

type dirState struct {
	sem       chan struct{}
	failures  int
	openUntil time.Time
}

// Default is the process-wide guard used by package-level helpers.
var Default = &Guard{}

func (g *Guard) timeout() time.Duration {
	if g.Timeout > 0 {
		return g.Timeout
	}
	return defaultTimeout
}

func (g *Guard) cooldown() time.Duration {
	if g.Cooldown > 0 {
		return g.Cooldown
	}
	return defaultCooldown
}

func (g *Guard) threshold() int {
	if g.FailThreshold > 0 {
		return g.FailThreshold
	}
	return defaultFailThreshold
}

func (g *Guard) maxInflight() int {
	if g.MaxInflight > 0 {
		return g.MaxInflight
	}
	return defaultMaxInflight
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Guard) keyFor(path string) string {
	clean := filepath.Clean(path)
	if filepath.Base(clean) == ".git" {
		return filepath.Dir(clean)
	}
	return clean
}

func (g *Guard) state(key string) *dirState {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.dirs == nil {
		g.dirs = map[string]*dirState{}
	}
	ds := g.dirs[key]
	if ds == nil {
		ds = &dirState{sem: make(chan struct{}, g.maxInflight())}
		g.dirs[key] = ds
	}
	return ds
}

func (g *Guard) checkOpen(ds *dirState) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !ds.openUntil.IsZero() && g.now().Before(ds.openUntil)
}

func (g *Guard) recordSuccess(ds *dirState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ds.failures = 0
	ds.openUntil = time.Time{}
}

func (g *Guard) recordTimeout(ds *dirState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ds.failures++
	if ds.failures >= g.threshold() {
		ds.openUntil = g.now().Add(g.cooldown())
	}
}

func runBounded[T any](g *Guard, path string, fn func() (T, error)) (T, error) {
	var zero T
	ds := g.state(g.keyFor(path))
	if g.checkOpen(ds) {
		return zero, ErrDirUnavailable
	}
	// Acquire a slot without blocking forever if previous calls are stuck in D-state.
	select {
	case ds.sem <- struct{}{}:
	default:
		return zero, ErrDirUnavailable
	}
	type res struct {
		val T
		err error
	}
	ch := make(chan res, 1)
	go func() {
		defer func() { <-ds.sem }()
		v, err := fn()
		ch <- res{val: v, err: err}
	}()
	timer := time.NewTimer(g.timeout())
	defer timer.Stop()
	select {
	case r := <-ch:
		g.recordSuccess(ds)
		return r.val, r.err
	case <-timer.C:
		g.recordTimeout(ds)
		return zero, ErrDirUnavailable
	}
}

// Stat runs os.Stat under timeout, concurrency cap, and circuit breaker protection.
func (g *Guard) Stat(path string) (fs.FileInfo, error) {
	fn := g.StatFn
	if fn == nil {
		fn = os.Stat
	}
	return runBounded(g, path, func() (fs.FileInfo, error) { return fn(path) })
}

// ReadDir runs os.ReadDir under timeout, concurrency cap, and circuit breaker protection.
func (g *Guard) ReadDir(path string) ([]fs.DirEntry, error) {
	fn := g.ReadDirFn
	if fn == nil {
		fn = os.ReadDir
	}
	return runBounded(g, path, func() ([]fs.DirEntry, error) { return fn(path) })
}

// Stat runs os.Stat using the default Guard.
func Stat(path string) (fs.FileInfo, error) { return Default.Stat(path) }

// ReadDir runs os.ReadDir using the default Guard.
func ReadDir(path string) ([]fs.DirEntry, error) { return Default.ReadDir(path) }
