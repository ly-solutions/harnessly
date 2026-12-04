package design

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A read of a design's comments waits for the next change of them: a comment written here (any kind:
// a board's, a slide's, a video's), or one a sync brought from the hub, wakes every read of that design at once.

const commentsWaitMax = 25 * time.Second

var commentWaiters = struct {
	mu sync.Mutex
	m  map[string]map[chan struct{}]bool
}{m: map[string]map[chan struct{}]bool{}}

func (l *Library) commentsKey(id string) string { return l.Root() + "\x00" + id }

// commentsChanged wakes the reads waiting on a design's comments.
func (l *Library) commentsChanged(id string) {
	key := l.commentsKey(id)
	commentWaiters.mu.Lock()
	defer commentWaiters.mu.Unlock()
	for ch := range commentWaiters.m[key] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// waitComments waits up to max for a change of the design's comments; true when one came.
func (l *Library) waitComments(ctx context.Context, id string, max time.Duration) bool {
	key := l.commentsKey(id)
	ch := make(chan struct{}, 1)
	commentWaiters.mu.Lock()
	if commentWaiters.m[key] == nil {
		commentWaiters.m[key] = map[chan struct{}]bool{}
	}
	commentWaiters.m[key][ch] = true
	commentWaiters.mu.Unlock()
	defer func() {
		commentWaiters.mu.Lock()
		delete(commentWaiters.m[key], ch)
		if len(commentWaiters.m[key]) == 0 {
			delete(commentWaiters.m, key)
		}
		commentWaiters.mu.Unlock()
	}()
	// A file written by someone else (the sync of the hub's revision) is heard through the library's watcher.
	dir := id + "/" + DeckCommentsDir + "/"
	stop, _ := l.Subscribe(func(rel string) {
		if strings.HasPrefix(filepath.ToSlash(rel), dir) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	})
	defer stop()
	t := time.NewTimer(max)
	defer t.Stop()
	select {
	case <-ch:
		// Writes come in bursts (a file and its rename): the read after them sees them all.
		time.Sleep(60 * time.Millisecond)
		return true
	case <-t.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// commentsSig names a list of comments as a read answers it: the same list, the same name.
func commentsSig(list []SiteComment) string {
	return commentsSigWithGuests(list, nil)
}

func commentsSigWithGuests(list []SiteComment, guestResolved []string) string {
	h := fnv.New64a()
	b, _ := json.Marshal(list)
	_, _ = h.Write(b)
	if len(guestResolved) > 0 {
		g, _ := json.Marshal(guestResolved)
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(g)
	}
	return strconv.FormatUint(h.Sum64(), 36)
}
