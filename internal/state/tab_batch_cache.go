package state

import (
	"crypto/sha256"
	"io"
	"os"
	"slices"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// A hot chat changes a few fields in a large layout. Only the status writer
// reuses these private trees, under the workspace lock. Check the contents
// on every use: a cluster update or an external edit can preserve both
// size and timestamp. Never retain the serialized file alongside the tree.
type batchLayout struct {
	wsID      string
	size      int
	sum       [sha256.Size]byte
	layout    *jsvalue.Object
	bySession map[string]*jsvalue.Object
}

const (
	maxBatchLayouts     = 4
	maxBatchLayoutBytes = 16 << 20 // aggregate JSON size, not a limit on accepted layouts
	batchLayoutIdle     = 10 * time.Second
)

type cachedBatchLayout struct {
	*batchLayout
	timer *time.Timer
}

// takeBatchLayout detaches the tree before any mutation. Called with cacheMu.
func (s *Store) takeBatchLayout(wsID string) *batchLayout {
	for i, entry := range s.batchLayouts {
		if entry.wsID == wsID {
			entry.timer.Stop()
			s.batchLayouts = slices.Delete(s.batchLayouts, i, i+1)
			return entry.batchLayout
		}
	}
	return nil
}

func (entry *batchLayout) matches(file string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, int64(entry.size)+1))
	return err == nil && n == int64(entry.size) && entry.sum == [sha256.Size]byte(h.Sum(nil))
}

func (s *Store) readBatchLayout(wsID string) *batchLayout {
	s.cacheMu.Lock()
	cached := s.takeBatchLayout(wsID)
	s.cacheMu.Unlock()
	file := s.layoutFile(wsID)
	if cached != nil && cached.matches(file) {
		return cached
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	v, _ := parseJSON(file, raw)
	layout, _ := v.(*jsvalue.Object)
	if layout == nil {
		return nil
	}
	tabs := allTabs(root(layout))
	bySession := make(map[string]*jsvalue.Object, len(tabs))
	for _, tab := range tabs {
		if name := tab.String("sessionName"); name != "" && bySession[name] == nil {
			bySession[name] = tab
		}
	}
	return &batchLayout{wsID: wsID, size: len(raw), sum: sha256.Sum256(raw), layout: layout, bySession: bySession}
}

func (s *Store) keepBatchLayout(entry *batchLayout) {
	if entry.size > maxBatchLayoutBytes {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	size := entry.size
	for _, old := range s.batchLayouts {
		size += old.size
	}
	for len(s.batchLayouts) >= maxBatchLayouts || size > maxBatchLayoutBytes {
		size -= s.batchLayouts[0].size
		s.batchLayouts[0].timer.Stop()
		s.batchLayouts = slices.Delete(s.batchLayouts, 0, 1)
	}
	slot := &cachedBatchLayout{batchLayout: entry}
	// A timer that already fired may be waiting on cacheMu. It may
	// release only this slot, never a newer use of the same workspace.
	slot.timer = time.AfterFunc(batchLayoutIdle, func() {
		s.cacheMu.Lock()
		defer s.cacheMu.Unlock()
		if i := slices.Index(s.batchLayouts, slot); i >= 0 {
			s.batchLayouts = slices.Delete(s.batchLayouts, i, i+1)
		}
	})
	s.batchLayouts = append(s.batchLayouts, slot)
}

// The batch compares changed tab fields itself. No need to serialize the
// whole layout twice more for writeLayout's general-purpose content key.
func (s *Store) writeBatchLayout(entry *batchLayout) error {
	raw := jsvalue.Stringify(entry.layout, "  ")
	if err := writeAtomicBytes(s.layoutFile(entry.wsID), raw); err != nil {
		return err
	}
	entry.size, entry.sum = len(raw), sha256.Sum256(raw)
	s.clearLayoutCache(entry.wsID)
	s.keepBatchLayout(entry)
	s.announceLayout(entry.wsID, entry.layout)
	return nil
}
