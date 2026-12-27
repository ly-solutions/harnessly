package panel

import (
	"crypto/rand"
	"fmt"
	"sync"
	"time"
)

const (
	rateLimit    = 12
	rateWindowMs = 60_000
)

// Limiter bounds how often an agent may command the pane of its tab.
type Limiter struct {
	Now func() time.Time

	mu     sync.Mutex
	stamps map[string][]int64
}

// NewLimiter is a limiter with no command counted yet.
func NewLimiter() *Limiter { return &Limiter{Now: time.Now, stamps: map[string][]int64{}} }

// RateAllowed counts a command of the tab against its limit (12 a minute); a refused one is not counted.
func (l *Limiter) RateAllowed(tabID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	ok, stamps := RateDecision(l.stamps[tabID], l.Now().UnixMilli(), rateLimit, rateWindowMs)
	l.stamps[tabID] = stamps
	return ok
}

// UUID is a random version-4 UUID in lowercase.
func UUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
