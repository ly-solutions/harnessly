package checkpoints

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/jscompat"
)

// Changes answers the question a person waits on before a rewind: which files would it change. It is DiffTo without
// what the question does not need: no patch and no line counts, no blob or tree written, and no wait for the
// repository's lock, which a turn's snapshot holds for as long as a first index or a hand-over to the pool takes. It
// reads the index and the refs as git leaves them (both are replaced by a rename), hashes only the files whose stat
// differs from the index, stops with its context, and callers asking the same thing at once share one run.

// ErrTooManyFiles: the folder holds more files than a snapshot takes, so it can be neither compared nor returned.
var ErrTooManyFiles = errTooManyFiles

// ErrNoCheckpoint: there is no such snapshot (any more).
var ErrNoCheckpoint = errors.New("no such checkpoint")

// Change is a file a rewind would change: Status "A" (comes back), "D" (is removed) or "M", as DiffTo names them.
type Change struct{ Path, Status string }

const (
	// hashers is how many files are read at once: enough to hide a slow disk, too few to take it from the chats.
	hashers = 4
	// retryRead is the pause before the repository is read again: its packs may have been on their way to the pool.
	retryRead  = 150 * time.Millisecond
	readTries  = 3
	takePoll   = 50 * time.Millisecond
	pinMark    = ".pin-"
	pinKept    = 10 * time.Minute
	modeLink   = "120000"
	modeExec   = "100755"
	modeNormal = "100644"
)

// flight is one run of Changes and those who wait for it; the last to leave stops it.
type flight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	out     []Change
	err     error
}

var (
	flightsMu sync.Mutex
	flights   = map[string]*flight{}
	// comparing counts the runs begun, for the tests.
	comparing atomic.Int64
)

// Changes is what returning the folder to the snapshot id would change, in the order of the paths.
func (sc *Scope) Changes(ctx context.Context, id string) ([]Change, error) {
	key := sc.Dir + "\x00" + id
	flightsMu.Lock()
	f := flights[key]
	if f == nil {
		run, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight{done: make(chan struct{}), cancel: cancel}
		flights[key] = f
		go func() {
			defer cancel()
			defer func() {
				if p := recover(); p != nil {
					f.out, f.err = nil, fmt.Errorf("compare panicked: %v", p)
				}
				flightsMu.Lock()
				if flights[key] == f {
					delete(flights, key)
				}
				flightsMu.Unlock()
				close(f.done)
			}()
			f.out, f.err = sc.changes(run, id)
		}()
	}
	f.waiters++
	flightsMu.Unlock()
	select {
	case <-f.done:
		return f.out, f.err
	case <-ctx.Done():
	}
	flightsMu.Lock()
	if f.waiters--; f.waiters == 0 {
		if flights[key] == f {
			delete(flights, key)
		}
		f.cancel()
	}
	flightsMu.Unlock()
	return nil, ctx.Err()
}

// Find is the newest snapshot ok accepts. One that is not there may be the one being taken now: then Find waits for
// it, as long as ctx allows.
func (sc *Scope) Find(ctx context.Context, ok func(Checkpoint) bool) (Checkpoint, bool, error) {
	for {
		idle := sc.idle()
		list, err := sc.listOpen(ctx)
		if err != nil {
			return Checkpoint{}, false, err
		}
		for _, c := range list {
			if ok(c) {
				return c, true, nil
			}
		}
		if idle {
			return Checkpoint{}, false, nil
		}
		if err := sleep(ctx, takePoll); err != nil {
			return Checkpoint{}, false, err
		}
	}
}

// idle is whether nobody works on the repository now.
func (sc *Scope) idle() bool {
	m := lockOf(sc.Dir)
	if !m.TryLock() {
		return false
	}
	m.Unlock()
	return true
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// listOpen is the checkpoints read without the repository's lock.
func (sc *Scope) listOpen(ctx context.Context) ([]Checkpoint, error) {
	var out []Checkpoint
	err := readAgain(ctx, func() (err error) { out, err = sc.listCtx(ctx); return err })
	return out, err
}

// readAgain runs a read of the repository once more when it fails: while packs move into the pool an object can be
// missing for a moment.
func readAgain(ctx context.Context, read func() error) error {
	for n := 1; ; n++ {
		err := read()
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil, n == readTries, errors.Is(err, errTooManyFiles), errors.Is(err, context.DeadlineExceeded):
			return err
		}
		if err := sleep(ctx, retryRead); err != nil {
			return err
		}
	}
}

func (sc *Scope) changes(ctx context.Context, id string) ([]Change, error) {
	comparing.Add(1)
	if !ValidID(id) {
		return nil, ErrNoCheckpoint
	}
	list, err := sc.listOpen(ctx)
	if err != nil {
		return nil, err
	}
	tree := ""
	for _, c := range list {
		if c.ID == id {
			tree = c.Tree
		}
	}
	if tree == "" {
		return nil, ErrNoCheckpoint
	}
	index, drop := sc.pinIndex()
	defer drop()
	var out []Change
	err = readAgain(ctx, func() (err error) { out, err = sc.compare(ctx, tree, index); return err })
	return out, err
}

// pinIndex is the shadow index as it is now under a name of its own, so the reads of one comparison see one index
// while a snapshot replaces it. A link keeps the file's time, which git reads the index by.
func (sc *Scope) pinIndex() (path string, drop func()) {
	index := filepath.Join(sc.Dir, "index")
	now := time.Now()
	// The pins of a process that was killed.
	old, _ := filepath.Glob(index + pinMark + "*")
	for _, p := range old {
		at, _, _ := strings.Cut(strings.TrimPrefix(p, index+pinMark), "-")
		if ms, err := strconv.ParseInt(at, 10, 64); err == nil && now.Sub(time.UnixMilli(ms)) > pinKept {
			_ = os.Remove(p)
		}
	}
	pin := index + pinMark + strconv.FormatInt(now.UnixMilli(), 10) + "-" + randomHex()
	if os.Link(index, pin) != nil {
		return index, func() {}
	}
	return pin, func() { _ = os.Remove(pin) }
}

// compare lists what differs between the working folder, as a snapshot would take it, and tree.
func (sc *Scope) compare(ctx context.Context, tree, index string) ([]Change, error) {
	var listed, ignoredNames, rawTokens []string
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var errs [3]error
	var wg sync.WaitGroup
	read := func(i int, out *[]string, args ...string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			text, err := sc.gitCtx(ctx, index, nil, args...)
			if err != nil {
				errs[i] = err
				cancel() // the comparison is lost: the others need not go on
				return
			}
			*out = splitNul(jscompat.DecodeUTF8(text))
		}()
	}
	read(0, &listed, "ls-files", "-z", "-t", "--cached", "--others", "--exclude-standard")
	read(1, &ignoredNames, "ls-files", "-z", "--cached", "--ignored", "--exclude-standard")
	// The old side is the snapshot, the new one the folder; a file whose stat is not the index's has no hash there.
	read(2, &rawTokens, "diff-index", "-z", "--raw", "--no-abbrev", "--no-renames", tree)
	wg.Wait()
	for _, e := range errs {
		if e != nil && !errors.Is(e, context.Canceled) {
			return nil, e
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cached, other := map[string]bool{}, map[string]bool{}
	for _, line := range listed {
		tag, name, ok := strings.Cut(line, " ")
		switch {
		case !ok:
		case tag == "?":
			if !strings.HasSuffix(name, "/") {
				other[name] = true
			}
		default:
			cached[name] = true
		}
	}
	ignored := map[string]bool{}
	for _, n := range ignoredNames {
		ignored[n] = true
	}
	if len(cached)-len(ignored)+len(other) > sc.Limits.MaxFiles && sc.tooMany(ctx, cached, other, ignored) {
		return nil, errTooManyFiles
	}
	raw := parseRaw(rawTokens)
	differ := make(map[string]rawChange, len(raw))
	for _, c := range raw {
		differ[c.path] = c
	}

	var out []Change
	var check []check
	for _, c := range raw {
		if ignored[c.path] {
			if c.status != "A" { // the snapshot holds it, a new one would not
				out = append(out, Change{c.path, "A"})
			}
			continue
		}
		if c.status == "D" && !other[c.path] {
			out = append(out, Change{c.path, "A"})
			continue
		}
		mode, ok := sc.kept(c.path)
		switch {
		case !ok && c.status != "A":
			out = append(out, Change{c.path, "A"})
		case !ok:
		case c.status == "A":
			out = append(out, Change{c.path, "D"})
		case strings.Trim(c.newSha, "0") != "" && c.status != "D":
			if c.newSha != c.oldSha || c.newMode != c.oldMode {
				out = append(out, Change{c.path, "M"})
			}
		case mode != c.oldMode:
			out = append(out, Change{c.path, "M"})
		default:
			check = append(check, checkOf(c))
		}
	}
	// An ignored file of the index with no difference is the snapshot's own, or is in neither the snapshot nor the
	// folder: only the snapshot's list tells.
	quiet := false
	for n := range ignored {
		_, d := differ[n]
		quiet = quiet || !d
	}
	if quiet {
		text, err := sc.gitCtx(ctx, index, nil, "ls-tree", "-r", "-z", "--name-only", "--full-tree", tree)
		if err != nil {
			return nil, err
		}
		for _, n := range splitNul(jscompat.DecodeUTF8(text)) {
			if _, d := differ[n]; ignored[n] && !d {
				out = append(out, Change{n, "A"})
			}
		}
	}
	for n := range other {
		if _, known := differ[n]; known {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := sc.kept(n); ok {
			out = append(out, Change{n, "D"})
		}
	}
	changed, err := sc.hashAll(ctx, check)
	if err != nil {
		return nil, err
	}
	out = append(out, changed...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// tooMany counts what a snapshot would hold, file by file: the names alone are too many, but some of them may be big,
// gone or no files.
func (sc *Scope) tooMany(ctx context.Context, cached, other, ignored map[string]bool) bool {
	n := 0
	for _, names := range []map[string]bool{cached, other} {
		for name := range names {
			if ignored[name] {
				continue
			}
			if _, ok := sc.kept(name); ok {
				n++
			}
			if n > sc.Limits.MaxFiles || ctx.Err() != nil {
				return n > sc.Limits.MaxFiles
			}
		}
	}
	return false
}

func splitNul(text string) []string {
	var out []string
	for _, s := range strings.Split(text, "\x00") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// kept is whether a snapshot takes the file, and its mode as git writes it: the rule of snapshotTree.
func (sc *Scope) kept(name string) (mode string, ok bool) {
	if !IsSafeRelPath(name) {
		return "", false
	}
	st, err := os.Lstat(filepath.Join(sc.Root, name))
	switch {
	case err != nil:
		return "", false
	case st.Mode()&os.ModeSymlink != 0:
		return modeLink, true
	case !st.Mode().IsRegular() || st.Size() > sc.Limits.MaxFileBytes:
		return "", false
	case st.Mode()&0o100 != 0:
		return modeExec, true
	}
	return modeNormal, true
}

// check is a file whose content says whether it changed.
type check struct {
	path, sha string
	link      bool
}

func checkOf(c rawChange) check { return check{c.path, c.oldSha, c.oldMode == modeLink} }

// hashAll is the files of list whose content is not the snapshot's.
func (sc *Scope) hashAll(ctx context.Context, list []check) ([]Change, error) {
	var mu sync.Mutex
	var out []Change
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(hashers, runtime.GOMAXPROCS(0), len(list)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(list) {
					return
				}
				c := list[i]
				if sha := shaOf(filepath.Join(sc.Root, c.path), c.link); sha != c.sha {
					status := "M"
					if sha == "" {
						status = "A" // gone, or not readable, since the folder was listed
					}
					mu.Lock()
					out = append(out, Change{c.path, status})
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return out, ctx.Err()
}

// shaOf is the file's blob id, "" when it cannot be read.
func shaOf(path string, link bool) string {
	if link {
		target, err := os.Readlink(path)
		if err != nil {
			return ""
		}
		return blobSha([]byte(target))
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	h := sha1.New()
	_, _ = io.WriteString(h, "blob "+strconv.FormatInt(st.Size(), 10)+"\x00")
	if n, err := io.Copy(h, f); err != nil || n != st.Size() {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
