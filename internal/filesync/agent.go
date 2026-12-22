// Package filesync keeps one machine's folder in step with a collection of the store (internal/filestore): local
// edits go up with the revision they were made on, other machines' edits come down and land atomically, and an edit
// made on a stale copy is kept (revision.go) instead of being lost. It is the agent of design-sync, carried into
// harnessly: a runtime runs one for its Sinopia library.
package filesync

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/user"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/filestore"
)

// Config is one folder.
type Config struct {
	Root     string // the folder: a Sinopia library
	StateDir string // where the sync keeps what it knows, outside the folder's synced paths
	// Store is the collection the folder syncs with.
	Store   *Client
	Machine string // shown in what a lost write leaves behind
	Policy  filestore.Policy
	Codec   Codec
	// TmpDir is where downloads are staged before the rename (relative to Root, same filesystem).
	TmpDir string
	// ConflictDir, when set, takes a losing local edit (relative to Root, never synced) instead of the handling by
	// revision (revision.go).
	ConflictDir string
	// AdoptRemote: on the very first sync, a local file the collection does not have goes to ConflictDir instead of
	// up. That is joining a collection whose truth lives on another machine: what only this machine had is kept
	// aside, not spread.
	AdoptRemote bool
	// KeepUnseen: a file the store stops showing this machine stays in the folder (a folder several runtimes share,
	// where another runtime's person may still have a role in it); otherwise an unedited one is removed.
	KeepUnseen bool
	// RefusalGroup, when set, names what a refused write says about other paths: the store refuses every path of the
	// same non-empty group (a project none of the machine's people may edit) until what it shows the machine changes,
	// so after one refusal the others are not asked about. "" is a path refused on its own.
	RefusalGroup func(rel string) string
	// Announces, when set, names the files that go to a store that holds (Changes.Holds) whatever its list says: the
	// owner file of a design project, which is how the hub learns the project and decides where it lives.
	Announces func(rel string) bool
	// OnApplied is called after another machine's revision lands (outside the agent's lock).
	OnApplied func(rel string)
	// Log is where the sync says what it did (nil: slog's default).
	Log *slog.Logger
}

// Agent syncs one folder.
type Agent struct {
	cfg      Config
	root     *os.Root
	state    *state
	hub      *Client
	log      *slog.Logger
	policy   filestore.Policy
	codec    Codec
	tmp      string
	adopting bool
	applied  []string
	pending  map[string]bool
	// refusedGroups are the groups (Config.RefusalGroup) the store refused a write of, since it last changed what it
	// shows this machine.
	refusedGroups map[string]bool
	// holds and sends are the store's word on what this machine may send (Changes.Holds, Changes.Sends; HRN-1775):
	// holding, a top folder outside sends stays here, contents included. Under sendsMu, not mu: a full scan holds mu for
	// its whole walk, and the library's pictures ask Sends meanwhile.
	sendsMu sync.RWMutex
	holds   bool
	sends   map[string]bool
	// askRefused: what the store shows this machine changed, so the next full scan offers the refused files again;
	// asking is that scan running.
	askRefused, asking bool
	// scanKnown is what the state knew of every file when the running full scan began, and scanSeen the files that
	// scan found on the disk; both nil outside ScanAll. a.mu is held for the whole scan, so nothing else writes the
	// state meanwhile.
	scanKnown map[string]known
	scanSeen  map[string]bool

	// fetched are the contents downloaded ahead of their apply: blob sha → file in tmp (parallel.go). Under mu.
	fetched map[string]string

	mu    sync.Mutex // one file operation at a time: a download and a scan of the same path must not interleave
	users map[uint32]string
	now   func() time.Time
}

// New opens the folder and the agent's state.
func New(cfg Config) (*Agent, error) {
	root, err := os.OpenRoot(cfg.Root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, err
	}
	st, err := openState(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	if cfg.Store == nil {
		root.Close()
		st.db.Close()
		return nil, errors.New("filesync: no store")
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	a := &Agent{cfg: cfg, root: root, state: st, hub: cfg.Store,
		// A collection with files it announces (the design library) sends nothing before the store said what.
		holds: cfg.Announces != nil,
		log:   log.With("collection", cfg.Store.Collection()), users: map[uint32]string{}, now: time.Now,
		policy: cfg.Policy, codec: cfg.Codec, tmp: cfg.TmpDir, pending: map[string]bool{}}
	if a.policy == nil {
		a.policy = filestore.Design{}
	}
	if a.codec == nil {
		a.codec = Plain{}
	}
	if a.tmp == "" {
		a.tmp = filestore.TmpDir
	}
	if err := a.root.MkdirAll(a.tmp, 0o700); err != nil {
		return nil, err
	}
	a.cleanTmp()
	return a, nil
}

// Close releases the folder and the state.
func (a *Agent) Close() {
	a.root.Close()
	a.state.db.Close()
}

func (a *Agent) cleanTmp() {
	entries, err := fs.ReadDir(a.root.FS(), a.tmp)
	if err != nil {
		return
	}
	for _, e := range entries {
		_ = a.root.Remove(path.Join(a.tmp, e.Name()))
	}
}

func sha(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func mtime(fi fs.FileInfo) int64 { return fi.ModTime().UnixNano() }

// author is the owner of the file: on a shared machine that is whose agent wrote it.
func (a *Agent) author(fi fs.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	if name, ok := a.users[st.Uid]; ok {
		return name
	}
	name := strconv.FormatUint(uint64(st.Uid), 10)
	if u, err := user.LookupId(name); err == nil {
		name = u.Username
	}
	a.users[st.Uid] = name
	return name
}

// readRegular reads a regular file without following a symlink at its place.
func (a *Agent) readRegular(rel string) ([]byte, fs.FileInfo, error) {
	f, err := a.root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, errNotRegular
	}
	if fi.Size() > filestore.MaxFileSize {
		return nil, nil, errTooBig
	}
	data, err := io.ReadAll(io.LimitReader(f, filestore.MaxFileSize+1))
	if err != nil {
		return nil, nil, err
	}
	return data, fi, nil
}

var (
	errNotRegular = errors.New("not a regular file")
	errTooBig     = errors.New("bigger than the sync limit")
)

// Scan looks at one path (a file, a folder or something gone) and sends what changed to the hub.
func (a *Agent) Scan(ctx context.Context, rel string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.scan(ctx, rel)
}

// HeadUnder is the newest revision of the room the local folder holds under the folder rel: equal to the room's own
// newest under it, the local copy is the room's.
func (a *Agent) HeadUnder(rel string) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state.headUnder(rel)
}

func (a *Agent) scan(ctx context.Context, rel string) error {
	fi, err := a.root.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return a.scanGone(ctx, rel)
	case err != nil:
		return err
	case fi.IsDir():
		return a.scanDir(ctx, rel)
	case !fi.Mode().IsRegular() || !a.policy.Synced(rel):
		return nil
	}
	return a.scanFile(ctx, rel, fi)
}

// scanGone handles a path that is not there: the file was deleted, or a folder moved away with everything in it.
func (a *Agent) scanGone(ctx context.Context, rel string) error {
	paths, err := a.state.live(rel)
	if err != nil {
		return err
	}
	if k, err := a.state.get(rel); err == nil && k != nil && !k.Deleted {
		paths = append(paths, rel)
	}
	for _, p := range paths {
		if a.scanSeen[p] {
			// The full scan running now has just found this file on the disk: it is not gone.
			continue
		}
		if !a.policy.Synced(p) {
			// The policy stopped syncing this path after it was synced: forget it here, the room keeps its last
			// revision. The hub refuses the path now, so a delete would only fail forever.
			if err := a.state.forget(p); err != nil {
				return err
			}
			a.log.Info("no longer synced, forgotten", "path", p)
			continue
		}
		if _, err := a.root.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := a.pushDelete(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) scanDir(ctx context.Context, rel string) error {
	if a.policy.SkippedDir(rel) {
		return nil
	}
	var batch []*outgoing
	held := 0
	err := fs.WalkDir(a.root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			// The sync is stopping: the rest of the folder is left to the next scan instead of failing file by file.
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != "." && a.policy.SkippedDir(p) || p == a.tmp {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !a.policy.Synced(p) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if a.scanSeen != nil {
			a.scanSeen[p] = true
		}
		out, err := a.prepare(p, fi)
		if err != nil {
			a.log.Warn("scan", "path", p, "err", err)
		}
		if out != nil {
			batch = append(batch, out)
			held += len(out.data) + len(out.canon) + len(out.blob)
			if len(batch) >= sendBatchFiles || held >= sendBatchBytes {
				a.sendBatch(ctx, batch)
				batch, held = nil, 0
			}
		}
		return nil
	})
	a.sendBatch(ctx, batch)
	return err
}

// A folder's changed files are sent in batches: the store is asked once which of a batch's contents it lacks, instead
// of once per file. A batch is at most sendBatchFiles files and about sendBatchBytes held in memory.
const (
	sendBatchFiles = 100
	sendBatchBytes = 48 << 20
)

// outgoing is a changed local file read and sealed, ready to be uploaded and committed.
type outgoing struct {
	rel               string
	fi                fs.FileInfo
	data, canon, blob []byte
	tag, sum          string
	base              int64
}

// sendBatch uploads what the store lacks of a batch and commits each file. A file that fails is said and left for the
// next scan.
func (a *Agent) sendBatch(ctx context.Context, batch []*outgoing) {
	var missing map[string]bool
	if len(batch) > 1 {
		sums := make([]string, 0, len(batch))
		for _, o := range batch {
			if !a.groupRefused(o.rel) && !a.held(o.rel) {
				sums = append(sums, o.sum)
			}
		}
		if len(sums) > 1 {
			if m, err := a.hub.MissingBlobs(ctx, sums); err == nil {
				missing = m
			} else {
				a.log.Warn("scan: the batch look at the store's contents failed, each file asks on its own", "err", err)
			}
		}
	}
	// Groups small enough that a refusal learnt from one commit spares the contents of the groups after it.
	for len(batch) > 0 {
		group := batch[:min(len(batch), max(1, 2*transferWorkers))]
		batch = batch[len(group):]
		if ctx.Err() != nil {
			return
		}
		var failed map[string]error
		if missing != nil {
			failed = a.uploadGroup(ctx, group, missing)
		}
		for _, o := range group {
			if ctx.Err() != nil {
				return
			}
			var err error
			switch {
			case a.groupRefused(o.rel), a.held(o.rel):
			case missing == nil:
				err = a.upload(ctx, o.sum, o.blob)
			default:
				err = failed[o.sum]
			}
			if err == nil {
				err = a.send(ctx, o, 0)
			}
			if err != nil {
				a.log.Warn("scan", "path", o.rel, "err", err)
			}
		}
	}
}

func (a *Agent) scanFile(ctx context.Context, rel string, fi fs.FileInfo) error {
	return a.scanFileDepth(ctx, rel, fi, 0)
}

func (a *Agent) scanFileDepth(ctx context.Context, rel string, fi fs.FileInfo, depth int) error {
	o, err := a.prepare(rel, fi)
	if err != nil || o == nil {
		return err
	}
	if !a.groupRefused(rel) && !a.held(rel) {
		if err := a.upload(ctx, o.sum, o.blob); err != nil {
			return err
		}
	}
	return a.send(ctx, o, depth)
}

// prepare reads a file and answers what is to be sent of it, nil when nothing is: it is as the agent knows it, or it
// is set aside.
func (a *Agent) prepare(rel string, fi fs.FileInfo) (*outgoing, error) {
	if a.unchangedAtScanStart(rel, fi) {
		return nil, nil
	}
	k, err := a.state.get(rel)
	if err != nil {
		return nil, err
	}
	again := a.asking && isRefused(k)
	if k != nil && !k.Deleted && k.Size == fi.Size() && k.Mtime == mtime(fi) && !again {
		return nil, nil
	}
	data, fi, err := a.readRegular(rel)
	if errors.Is(err, errTooBig) || errors.Is(err, errNotRegular) || errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	canon := a.codec.Canonical(rel, data)
	tag := a.codec.Tag(canon)
	if k != nil && !k.Deleted && (k.Sha == tag || k.Sha == refusedPrefix+tag && !again) {
		// Only the time moved: the contents are the ones the agent knew, sent or refused.
		k.Size, k.Mtime = fi.Size(), mtime(fi)
		return nil, a.state.put(rel, *k)
	}
	if a.adopting && k == nil {
		return nil, a.setAside(rel, data, "not in the room when this machine joined")
	}
	var base int64
	if k != nil {
		base = k.Rev
	}
	blob, err := a.codec.Seal(rel, canon)
	if err != nil {
		return nil, err
	}
	return &outgoing{rel: rel, fi: fi, data: data, canon: canon, blob: blob, tag: tag, sum: sha(blob), base: base}, nil
}

// unchangedAtScanStart: a full scan runs and its snapshot of the state already shows this file at this size and mtime,
// so it is unchanged without a SQLite lookup. Anything else (no snapshot, a new, deleted or refused file, another
// size or time) is looked up in the state itself, so a row written for this path during the scan is never missed.
func (a *Agent) unchangedAtScanStart(rel string, fi fs.FileInfo) bool {
	k, ok := a.scanKnown[rel]
	return ok && !k.Deleted && k.Size == fi.Size() && k.Mtime == mtime(fi) && !(a.asking && isRefused(&k))
}

// send commits a prepared file whose contents the store holds.
func (a *Agent) send(ctx context.Context, o *outgoing, depth int) error {
	rel, fi := o.rel, o.fi
	if a.groupRefused(rel) || a.held(rel) {
		// Held: remembered as refused, so a list that names its folder later (a new scope) offers it again.
		return a.refused(rel, o.base, o.tag, fi)
	}
	resp, err := a.hub.Commit(ctx, filestore.CommitRequest{Path: rel, Base: o.base, Sha: o.sum, Tag: o.tag, Size: int64(len(o.canon)),
		Exec: fi.Mode()&0o100 != 0, Author: a.author(fi)})
	if errors.Is(err, ErrRefused) {
		a.noteRefusal(rel)
		return a.refused(rel, o.base, o.tag, fi)
	}
	if err != nil {
		return err
	}
	if resp.Conflict {
		return a.resolve(ctx, rel, o.data, o.canon, *resp.Entry, depth)
	}
	a.log.Info("sent", "path", rel, "rev", resp.Entry.Rev)
	if err := a.keepBase(rel, o.canon); err != nil {
		return err
	}
	return a.state.put(rel, known{Rev: resp.Entry.Rev, Sha: o.tag, Size: fi.Size(), Mtime: mtime(fi)})
}

// refused remembers a local file the store does not take from this machine (a project none of its people may edit,
// HRN-880): it is not sent again until it changes, and a newer revision from the store replaces it as usual.
func (a *Agent) refused(rel string, base int64, tag string, fi fs.FileInfo) error {
	a.log.Info("not sent: none of this machine's people may edit it", "path", rel)
	return a.state.put(rel, known{Rev: base, Sha: refusedPrefix + tag, Size: fi.Size(), Mtime: mtime(fi)})
}

// noteRefusal remembers the group of a refused path, so the rest of the group is not asked about.
func (a *Agent) noteRefusal(rel string) {
	if a.cfg.RefusalGroup == nil {
		return
	}
	if g := a.cfg.RefusalGroup(rel); g != "" {
		if a.refusedGroups == nil {
			a.refusedGroups = map[string]bool{}
		}
		a.refusedGroups[g] = true
	}
}

// groupRefused: the store has refused a write of this path's group since it last changed what it shows the machine.
func (a *Agent) groupRefused(rel string) bool {
	if a.cfg.RefusalGroup == nil || len(a.refusedGroups) == 0 {
		return false
	}
	g := a.cfg.RefusalGroup(rel)
	return g != "" && a.refusedGroups[g]
}

// learnSends keeps what the store's changes say this machine may send.
func (a *Agent) learnSends(ch filestore.Changes) {
	a.sendsMu.Lock()
	defer a.sendsMu.Unlock()
	a.holds = ch.Holds
	a.sends = make(map[string]bool, len(ch.Sends))
	for _, top := range ch.Sends {
		a.sends[top] = true
	}
}

// held: the store holds and rel is under a top folder it does not list, so nothing of it is sent, contents included
// A hidden top folder (the library's shelves) and the files Config.Announces names are not held.
func (a *Agent) held(rel string) bool {
	a.sendsMu.RLock()
	defer a.sendsMu.RUnlock()
	if !a.holds {
		return false
	}
	top, _, nested := strings.Cut(rel, "/")
	if !nested || strings.HasPrefix(top, ".") || a.sends[top] {
		return false
	}
	return a.cfg.Announces == nil || !a.cfg.Announces(rel)
}

// Sends says whether a file under the top folder may go to the store now: it does not hold, or lists the folder
// The library's pictures ask it before they are put.
func (a *Agent) Sends(top string) bool {
	a.sendsMu.RLock()
	defer a.sendsMu.RUnlock()
	return !a.holds || a.sends[top]
}

// refusedPrefix marks what the agent knows of a file the store did not take: it is not the store's revision, so it is
// never treated as an unedited copy (a newer revision keeps it aside, a lost role does not delete it).
const refusedPrefix = "refused:"

func isRefused(k *known) bool { return k != nil && strings.HasPrefix(k.Sha, refusedPrefix) }

// keepBase remembers the last synced canonical contents of a file the codec merges: the base of a three-way merge.
func (a *Agent) keepBase(rel string, canon []byte) error {
	if m, ok := a.codec.(interface{ Mergeable(string) bool }); ok && m.Mergeable(rel) {
		return a.state.putBase(rel, canon)
	}
	return nil
}

// fetch downloads and opens a revision's canonical contents.
func (a *Agent) fetch(ctx context.Context, e filestore.Entry) ([]byte, error) {
	if canon, ok := a.localCopy(e); ok {
		return canon, nil
	}
	blob, ok := a.ahead(e.Sha)
	if !ok {
		var buf bytes.Buffer
		if err := a.hub.GetBlob(ctx, e.Sha, &limitWriter{w: &buf, n: filestore.MaxFileSize + 1024}); err != nil {
			return nil, err
		}
		if sha(buf.Bytes()) != e.Sha {
			return nil, fmt.Errorf("download of %s does not hash to %s", e.Path, e.Sha)
		}
		blob = buf.Bytes()
	}
	canon, err := a.codec.Open(e.Path, blob)
	if err != nil {
		return nil, err
	}
	if !e.Same(a.codec.Tag(canon)) {
		return nil, fmt.Errorf("contents of %s rev %d do not match their fingerprint", e.Path, e.Rev)
	}
	return canon, nil
}

// localCopy finds a revision's contents in the folder itself: another file the agent knows with the same fingerprint
// (the same file under another kit version, a copy, a rename) that has not been edited since. Such a revision is not
// downloaded. The contents are read and their fingerprint checked again, so a file that changed behind the agent's
// back is never taken for them.
func (a *Agent) localCopy(e filestore.Entry) ([]byte, bool) {
	tag := e.Tag
	if tag == "" {
		tag = e.Sha
	}
	paths, err := a.state.withSha(tag, 4)
	if err != nil {
		return nil, false
	}
	for _, p := range paths {
		k, err := a.state.get(p)
		if err != nil || k == nil || k.Deleted {
			continue
		}
		fi, err := a.root.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || k.Size != fi.Size() || k.Mtime != mtime(fi) {
			continue
		}
		data, _, err := a.readRegular(p)
		if err != nil {
			continue
		}
		if canon := a.codec.Canonical(p, data); a.codec.Tag(canon) == tag {
			return canon, true
		}
	}
	return nil, false
}

type limitWriter struct {
	w io.Writer
	n int64
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.n {
		return 0, errTooBig
	}
	l.n -= int64(len(p))
	return l.w.Write(p)
}

// merge tries a three-way merge of a local edit with another machine's revision. On success the merged file is in
// place and the agent's record says "at the remote revision, with local changes", so the next scan sends the merge
// on top of it.
func (a *Agent) merge(ctx context.Context, rel string, local, canon []byte, remote filestore.Entry, localNewer bool, depth int) (bool, error) {
	m, ok := a.codec.(interface{ Mergeable(string) bool })
	if !ok || !m.Mergeable(rel) || remote.Deleted || depth > 2 {
		return false, nil
	}
	base, err := a.state.getBase(rel)
	if err != nil || base == nil {
		return false, err
	}
	theirs, err := a.fetch(ctx, remote)
	if err != nil {
		return false, err
	}
	merged, ok := a.codec.Merge(rel, base, canon, theirs, localNewer)
	if !ok {
		return false, nil
	}
	if err := a.place(rel, bytes.NewReader(a.codec.Local(rel, merged, local)), false); err != nil {
		return false, err
	}
	if err := a.state.putBase(rel, theirs); err != nil {
		return false, err
	}
	if err := a.state.put(rel, known{Rev: remote.Rev, Sha: a.codec.Tag(theirs), Size: -1}); err != nil {
		return false, err
	}
	a.log.Info("merged", "path", rel, "with", remote.Rev, "by", remote.Author+"@"+remote.Machine)
	fi, err := a.root.Lstat(rel)
	if err != nil {
		return true, err
	}
	return true, a.scanFileDepth(ctx, rel, fi, depth+1)
}

func (a *Agent) upload(ctx context.Context, sum string, data []byte) error {
	ok, err := a.hub.HasBlob(ctx, sum)
	if err != nil || ok {
		return err
	}
	return a.hub.PutBlob(ctx, sum, data)
}

func (a *Agent) pushDelete(ctx context.Context, rel string) error {
	k, err := a.state.get(rel)
	if err != nil || k == nil || k.Deleted {
		return err
	}
	if a.groupRefused(rel) {
		a.log.Info("delete not taken: none of this machine's people may edit it", "path", rel)
		return a.state.forget(rel)
	}
	resp, err := a.hub.Commit(ctx, filestore.CommitRequest{Path: rel, Base: k.Rev, Deleted: true})
	if errors.Is(err, ErrRefused) {
		a.noteRefusal(rel)
		a.log.Info("delete not taken: none of this machine's people may edit it", "path", rel)
		return a.state.forget(rel)
	}
	if err != nil {
		return err
	}
	if resp.Conflict {
		// Someone changed the file after our copy: their version wins over our delete, nothing is lost.
		a.log.Info("delete refused, file changed elsewhere", "path", rel, "rev", resp.Entry.Rev)
		return a.apply(ctx, *resp.Entry)
	}
	a.log.Info("sent delete", "path", rel, "rev", resp.Entry.Rev)
	return a.state.put(rel, known{Rev: resp.Entry.Rev, Deleted: true})
}

// resolve handles a local edit made on top of a stale copy: a file the codec merges is merged; otherwise the local
// contents go aside and the file takes the hub's current revision: in a room with a quarantine (ConflictDir) into it,
// in the design library by revision (revision.go: kept with a notice, a bigger edit of a board also as a variant
// project), in an older room as a conflict copy beside the file (keepConflict).
func (a *Agent) resolve(ctx context.Context, rel string, data, canon []byte, current filestore.Entry, depth int) error {
	if !current.Deleted && current.Same(a.codec.Tag(canon)) {
		fi, err := a.root.Lstat(rel)
		if err != nil {
			return err
		}
		if err := a.keepBase(rel, canon); err != nil {
			return err
		}
		return a.state.put(rel, known{Rev: current.Rev, Sha: a.codec.Tag(canon), Size: fi.Size(), Mtime: mtime(fi)})
	}
	if ok, err := a.merge(ctx, rel, data, canon, current, true, depth); ok || err != nil {
		return err
	}
	if a.cfg.ConflictDir == "" {
		return a.byRevision(ctx, rel, data, current)
	}
	copyRel, beside, err := a.keepConflict(rel, data)
	if err != nil {
		return err
	}
	a.log.Warn("conflict: local edit kept aside", "path", rel, "copy", copyRel, "current", current.Rev, "by", current.Author+"@"+current.Machine)
	if err := a.apply(ctx, current); err != nil {
		return err
	}
	if !beside {
		return nil
	}
	fi, err := a.root.Lstat(copyRel)
	if err != nil {
		return err
	}
	return a.scanFile(ctx, copyRel, fi)
}

// ConflictName is where a conflicting local edit of rel is kept: `Main (конфликт vm-b 2026-10-18 2141).dc.html`,
// a board of its own in the same project, so the person and the agents see it.
func ConflictName(rel, machine string, at time.Time) string {
	dir, file := path.Split(rel)
	stem, ext := file, ""
	for _, e := range []string{".dc.html", ".tar.gz"} {
		if strings.HasSuffix(file, e) && len(file) > len(e) {
			stem, ext = strings.TrimSuffix(file, e), e
			break
		}
	}
	if ext == "" {
		if i := strings.LastIndex(file, "."); i > 0 {
			stem, ext = file[:i], file[i:]
		}
	}
	return dir + fmt.Sprintf("%s (конфликт %s %s)%s", stem, machine, at.Format("2006-01-02 1504"), ext)
}

// keepConflict puts a losing local edit aside: into the quarantine when the room has one, otherwise beside the file
// as a copy of its own that syncs (beside = true).
func (a *Agent) keepConflict(rel string, data []byte) (string, bool, error) {
	if a.cfg.ConflictDir != "" {
		q := path.Join(a.cfg.ConflictDir, rel+"."+a.cfg.Machine+"."+a.now().UTC().Format("20060102-150405"))
		return q, false, a.place(q, bytes.NewReader(data), false)
	}
	name := ConflictName(rel, a.cfg.Machine, a.now())
	candidate := name
	for i := 2; ; i++ {
		if _, err := a.root.Lstat(candidate); errors.Is(err, fs.ErrNotExist) {
			break
		}
		ext := path.Ext(name)
		if strings.HasSuffix(name, ".dc.html") {
			ext = ".dc.html"
		}
		candidate = strings.TrimSuffix(name, ext) + " " + strconv.Itoa(i) + ext
	}
	return candidate, true, a.place(candidate, bytes.NewReader(data), false)
}

// setAside moves a local-only file into the quarantine (AdoptRemote): kept, not spread, out of the way.
func (a *Agent) setAside(rel string, data []byte, why string) error {
	if a.cfg.ConflictDir == "" {
		return nil
	}
	q, _, err := a.keepConflict(rel, data)
	if err != nil {
		return err
	}
	if err := a.root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	a.pruneEmpty(path.Dir(rel))
	a.log.Info("set aside", "path", rel, "to", q, "why", why)
	return nil
}

// place writes contents into rel atomically: a staging file in the agent's own tmp folder, fsync, rename. The rename
// keeps readers (the library server, Claude reading its settings) from ever seeing half a file.
func (a *Agent) place(rel string, r io.Reader, exec bool) error {
	if dir := path.Dir(rel); dir != "." {
		if err := a.root.MkdirAll(dir, 0o777); err != nil {
			return err
		}
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmp := path.Join(a.tmp, hex.EncodeToString(rnd[:]))
	mode := os.FileMode(0o666)
	if exec {
		mode = 0o777
	}
	f, err := a.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(r, filestore.MaxFileSize+1))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = a.root.Rename(tmp, rel)
	}
	if err != nil {
		_ = a.root.Remove(tmp)
	}
	return err
}

// Apply brings one revision from the hub into the folder.
func (a *Agent) Apply(ctx context.Context, e filestore.Entry) error {
	a.mu.Lock()
	err := a.applyRemote(ctx, e)
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, errTooBig) {
		// A local file without rights, or grown over the limit, must not stop the whole queue: set it aside, say so, go on.
		a.log.Warn("quarantined: the local file cannot be read or replaced", "path", e.Path, "rev", e.Rev, "err", err)
		if qerr := a.state.quarantine(e.Path, e.Rev, err.Error(), a.now()); qerr != nil {
			err = qerr
		} else {
			err = nil
		}
	} else if err == nil {
		_ = a.state.release(e.Path)
	}
	applied := a.applied
	a.applied = nil
	a.mu.Unlock()
	if a.cfg.OnApplied != nil {
		for _, rel := range applied {
			a.cfg.OnApplied(rel)
		}
	}
	return err
}

// Quarantined lists the files set aside because the agent could not apply their revision.
func (a *Agent) Quarantined() ([]Quarantined, error) { return a.state.quarantined() }

// RetryQuarantine tries the files in quarantine again, once what stopped them may be over: it reads the hub's history
// from the oldest revision set aside and applies the latest one of each such file. A file that still fails stays.
func (a *Agent) RetryQuarantine(ctx context.Context) error {
	q, err := a.state.quarantined()
	if err != nil || len(q) == 0 {
		return err
	}
	want := make(map[string]bool, len(q))
	since := q[0].Rev
	for _, f := range q {
		want[f.Path] = true
		since = min(since, f.Rev)
	}
	latest := map[string]filestore.Entry{}
	for since--; ; {
		ch, err := a.hub.Changes(ctx, since, 0)
		if err != nil {
			return err
		}
		for _, e := range ch.Entries {
			if want[e.Path] {
				latest[e.Path] = e
			}
		}
		if !ch.More || ch.Rev <= since {
			break
		}
		since = ch.Rev
	}
	var failed error
	for _, f := range q {
		e, ok := latest[f.Path]
		if !ok {
			// The hub forgot it (gc): nothing to bring back.
			_ = a.state.release(f.Path)
			continue
		}
		if err := a.Apply(ctx, e); err != nil {
			// The others get their turn; this one stays for the next.
			failed = errors.Join(failed, fmt.Errorf("%s: %w", f.Path, err))
		}
	}
	return failed
}

// applyRemote takes another machine's revision. A local edit that has not reached the hub yet is not overwritten:
// it is merged (a file the codec merges) or put aside first.
func (a *Agent) applyRemote(ctx context.Context, e filestore.Entry) error {
	if !a.policy.Synced(e.Path) {
		return nil
	}
	k, err := a.state.get(e.Path)
	if err != nil {
		return err
	}
	if k != nil && k.Rev >= e.Rev {
		return nil
	}
	fi, err := a.root.Lstat(e.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if e.Deleted {
			return a.state.put(e.Path, known{Rev: e.Rev, Deleted: true})
		}
		return a.apply(ctx, e)
	case err != nil:
		return err
	case !fi.Mode().IsRegular():
		a.log.Warn("not a regular file locally, skipped", "path", e.Path)
		return nil
	}
	clean := k != nil && !k.Deleted && k.Size == fi.Size() && k.Mtime == mtime(fi) && !isRefused(k)
	if !clean {
		data, _, err := a.readRegular(e.Path)
		if err != nil {
			return err
		}
		canon := a.codec.Canonical(e.Path, data)
		tag := a.codec.Tag(canon)
		switch {
		case !e.Deleted && e.Same(tag):
			if err := a.keepBase(e.Path, canon); err != nil {
				return err
			}
			return a.state.put(e.Path, known{Rev: e.Rev, Sha: tag, Size: fi.Size(), Mtime: mtime(fi)})
		case k != nil && !k.Deleted && tag == k.Sha:
			// Only the mtime moved: the contents are what the agent already knew.
		default:
			localNewer := fi.ModTime().UnixMilli() > e.At
			if ok, err := a.merge(ctx, e.Path, data, canon, e, localNewer, 0); ok || err != nil {
				return err
			}
			if a.cfg.ConflictDir == "" {
				return a.byRevision(ctx, e.Path, data, e)
			}
			copyRel, beside, err := a.keepConflict(e.Path, data)
			if err != nil {
				return err
			}
			a.log.Warn("conflict: unsent local edit kept aside", "path", e.Path, "copy", copyRel, "incoming", e.Rev)
			if err := a.apply(ctx, e); err != nil {
				return err
			}
			if !beside {
				return nil
			}
			cfi, err := a.root.Lstat(copyRel)
			if err != nil {
				return err
			}
			return a.scanFile(ctx, copyRel, cfi)
		}
	}
	return a.apply(ctx, e)
}

// apply makes the local file be revision e, whatever is there now.
func (a *Agent) apply(ctx context.Context, e filestore.Entry) error {
	if e.Deleted {
		if fi, err := a.root.Lstat(e.Path); err == nil && fi.Mode().IsRegular() {
			if err := a.root.Remove(e.Path); err != nil {
				return err
			}
			a.pruneEmpty(path.Dir(e.Path))
		}
		a.log.Info("removed", "path", e.Path, "rev", e.Rev, "by", e.Author+"@"+e.Machine)
		a.applied = append(a.applied, e.Path)
		return a.state.put(e.Path, known{Rev: e.Rev, Deleted: true})
	}
	canon, err := a.fetch(ctx, e)
	if err != nil {
		return err
	}
	var current []byte
	if data, _, err := a.readRegular(e.Path); err == nil {
		current = data
	}
	if err := a.place(e.Path, bytes.NewReader(a.codec.Local(e.Path, canon, current)), e.Exec); err != nil {
		return err
	}
	fi, err := a.root.Lstat(e.Path)
	if err != nil {
		return err
	}
	a.log.Info("received", "path", e.Path, "rev", e.Rev, "by", e.Author+"@"+e.Machine)
	if err := a.keepBase(e.Path, canon); err != nil {
		return err
	}
	a.applied = append(a.applied, e.Path)
	return a.state.put(e.Path, known{Rev: e.Rev, Sha: a.codec.Tag(canon), Size: fi.Size(), Mtime: mtime(fi)})
}

// pruneEmpty removes folders left empty by a delete, up to and including the project folder: a project whose last
// file went away should not stay behind as an empty card in the library. A folder that still holds anything (even
// a file that does not sync) stays.
func (a *Agent) pruneEmpty(dir string) {
	for dir != "." && dir != "" && dir != "/" {
		if err := a.root.Remove(dir); err != nil {
			return
		}
		dir = path.Dir(dir)
	}
}

// Pull asks the hub for everything after the agent's cursor and applies it; with wait, it holds until something
// changes or the wait passes. It returns whether the hub had more.
func (a *Agent) Pull(ctx context.Context, wait time.Duration) (bool, error) {
	since, err := a.state.cursor()
	if err != nil {
		return false, err
	}
	ch, err := a.hub.Changes(ctx, since, wait)
	if err != nil {
		return false, err
	}
	if ch.Rev < since {
		a.log.Warn("hub is behind the agent's cursor, catching up from the start", "cursor", since, "hub", ch.Rev)
		return true, a.state.setCursor(0)
	}
	if was, err := a.state.scope(); err != nil {
		return false, err
	} else if was != ch.Scope {
		return true, a.rescope(ctx, was, ch.Scope)
	}
	a.learnSends(ch)
	if err := a.applyAll(ctx, ch.Entries, func(e filestore.Entry, err error) error {
		if err != nil {
			// Keep the cursor before this entry: the next pull tries it again.
			a.log.Warn("apply", "path", e.Path, "rev", e.Rev, "err", err)
			if e.Rev-1 > since {
				_ = a.state.setCursor(e.Rev - 1)
			}
		}
		return err
	}); err != nil {
		return false, err
	}
	return ch.More, a.state.setCursor(ch.Rev)
}

// rescope follows a change of what the store shows this machine (a role given or taken on a project): the
// room is read again from the start, so a project that became visible arrives whole, and a file the agent knew that
// the store no longer shows it is removed when it was not edited here (an edit stays, unsynced). The first scope a
// store names (was "") only reads the room again.
func (a *Agent) rescope(ctx context.Context, was, now string) error {
	// A role may have been given: what was refused is asked about again.
	a.mu.Lock()
	a.refusedGroups, a.askRefused = nil, true
	a.mu.Unlock()
	seen := map[string]bool{}
	var since int64
	for {
		ch, err := a.hub.Changes(ctx, since, 0)
		if err != nil {
			return err
		}
		if ch.Scope != now {
			// It moved again while it was read: the next pull starts over.
			return nil
		}
		if since == 0 {
			a.learnSends(ch)
		}
		if err := a.applyAll(ctx, ch.Entries, func(e filestore.Entry, err error) error {
			seen[e.Path] = true
			if err == nil {
				return nil
			}
			a.log.Warn("apply", "path", e.Path, "rev", e.Rev, "err", err)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// The cursor goes past this entry, so nothing would bring it again: the quarantine is tried on every rescan.
			return a.state.quarantine(e.Path, e.Rev, err.Error(), a.now())
		}); err != nil {
			return err // the scope is not saved: the next pull reads the room again
		}
		if !ch.More || ch.Rev <= since {
			since = ch.Rev
			break
		}
		since = ch.Rev
	}
	if was != "" && !a.cfg.KeepUnseen {
		if err := a.dropUnseen(seen); err != nil {
			return err
		}
	}
	a.log.Info("what the store shows this machine changed, read again", "rev", since)
	if err := a.state.setCursor(since); err != nil {
		return err
	}
	return a.state.setScope(now)
}

// dropUnseen removes the files the agent knew that the store no longer shows this machine.
func (a *Agent) dropUnseen(seen map[string]bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	paths, err := a.state.live("")
	if err != nil {
		return err
	}
	for _, p := range paths {
		if seen[p] {
			continue
		}
		k, err := a.state.get(p)
		if err != nil || k == nil {
			continue
		}
		if fi, err := a.root.Lstat(p); err == nil && fi.Mode().IsRegular() && k.Size == fi.Size() && k.Mtime == mtime(fi) && !isRefused(k) {
			if err := a.root.Remove(p); err == nil {
				a.pruneEmpty(path.Dir(p))
			}
		}
		if err := a.state.forget(p); err != nil {
			return err
		}
		a.log.Info("no longer shown to this machine, removed", "path", p)
	}
	return nil
}

// ScanAll walks the whole folder and every file the agent believes in: catches edits made while it was not running
// and events the watcher missed.
func (a *Agent) ScanAll(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asking, a.askRefused = a.askRefused, false
	defer func() { a.asking = false }()
	all, err := a.state.all()
	if err != nil {
		return err
	}
	a.scanKnown, a.scanSeen = all, make(map[string]bool, len(all))
	defer func() { a.scanKnown, a.scanSeen = nil, nil }()
	if err := a.scanDir(ctx, "."); err != nil {
		return err
	}
	return a.scanGone(ctx, "")
}

// SyncOnce pulls everything, then sends everything local: what the agent does at start.
func (a *Agent) SyncOnce(ctx context.Context) error {
	if !a.codec.Ready() {
		return errNoKey
	}
	first := false
	if cur, err := a.state.cursor(); err == nil && cur == 0 && a.cfg.AdoptRemote {
		if n, err := a.state.count(); err == nil && n == 0 {
			first = true
		}
	}
	for {
		more, err := a.Pull(ctx, 0)
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}
	a.mu.Lock()
	a.adopting = first
	a.mu.Unlock()
	err := a.ScanAll(ctx)
	a.mu.Lock()
	a.adopting = false
	a.mu.Unlock()
	return err
}

var errNoKey = errors.New("the collection's key is not here yet")
