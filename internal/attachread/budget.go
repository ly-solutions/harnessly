package attachread

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The budget of the day for each owner: what reading their items cost since midnight UTC, kept in a small file of the
// owner's folder (numbers only: no names, no text). A call is reserved before it is made (its price estimated from the
// size) and settled after it with the price the provider reports, so parallel items cannot overshoot far.
type budget struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
}

func newBudget(dir string, now func() time.Time) *budget { return &budget{dir: dir, now: now} }

type ledger struct {
	Day   string             `json:"day"`
	USD   float64            `json:"usd"`
	Items int                `json:"items"`
	ByKnd map[string]float64 `json:"byKind,omitempty"`
}

func (b *budget) path(owner string) string {
	sum := mac([]byte("attach-budget"), owner)
	return filepath.Join(b.dir, "budget-"+hex.EncodeToString(sum)[:24]+".json")
}

func (b *budget) load(owner string) ledger {
	var l ledger
	if raw, err := os.ReadFile(b.path(owner)); err == nil {
		_ = json.Unmarshal(raw, &l)
	}
	if day := b.now().UTC().Format("2006-01-02"); l.Day != day {
		l = ledger{Day: day}
	}
	return l
}

func (b *budget) save(owner string, l ledger) {
	if b.dir == "" {
		return
	}
	_ = os.MkdirAll(b.dir, 0o700)
	raw, _ := json.Marshal(l)
	_ = os.WriteFile(b.path(owner), raw, 0o600)
}

func (b *budget) spent(owner string) float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.load(owner).USD
}

// reserve takes est of the day's limit; false when it would not fit.
func (b *budget) reserve(owner string, limit, est float64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.load(owner)
	if limit <= 0 || l.USD+est > limit {
		return false
	}
	l.USD += est
	b.save(owner, l)
	return true
}

// settle replaces the estimate of a call by its real price.
func (b *budget) settle(owner, kind string, est, real float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.load(owner)
	l.USD += real - est
	if l.USD < 0 {
		l.USD = 0
	}
	if l.ByKnd == nil {
		l.ByKnd = map[string]float64{}
	}
	l.ByKnd[kind] += real
	l.Items++
	b.save(owner, l)
}
