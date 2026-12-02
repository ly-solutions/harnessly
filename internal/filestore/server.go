package filestore

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// MaxWait is the longest a changes request is held open when there is nothing new.
const MaxWait = 25 * time.Second

// DefaultRoom is the design library of a store that serves one place only (a runtime's own store, a design-sync
// hub): its revisions are in hub.db and its blobs in blobs/ at the top of the data folder.
const DefaultRoom = KindDesign

var (
	// ErrOutdated is a client the room cannot serve as it is (it does not keep to Changes.Sends): 426.
	ErrOutdated = errors.New("the client must be updated for this collection")
	// ErrUnauthorized is a request whose caller is not known.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrUnknownCollection is a collection the store does not serve.
	ErrUnknownCollection = errors.New("unknown collection")
)

// Access is what the authorizer decided about a request: the member written into the revisions and leases it makes,
// and the room that holds the collection it asked for.
type Access struct {
	Member string
	Room   string
	// Holder, when set, is the caller's identity no other caller shares (a member's name may be shared by two): the
	// contents it has sent and its uploads are kept under it (proofs.go).
	Holder string
	// Sees, when set, is which paths of the room the caller may read: the others are left out of its changes and
	// answer 404 (a machine gets only the design projects its people have a role in). Nil: the whole room.
	Sees func(path string) bool
	// Writes, when set, is which paths the caller may change; a commit outside them is 403. Nil: whatever it sees.
	Writes func(path string) bool
	// Scope names what Sees lets through and changes whenever that does, so the caller knows to read the room again.
	Scope string
	// Holds and Sends go into the caller's changes (Changes.Holds, Changes.Sends): what of its folder it may send.
	Holds bool
	Sends []string
	// Nudge, when set, gives a channel closed when what the caller may see could have changed (a role given or taken,
	// on this replica or another); Rescope then names the scope as it is now. A held changes request that hears it and
	// finds another scope answers at once, so a machine gets a project within a round trip of the grant (GitHub #193).
	Nudge   func() <-chan struct{}
	Rescope func(ctx context.Context) string
	// Committed, when set, hears every revision the caller's commit made, before the answer goes back.
	Committed func(ctx context.Context, e Entry)
	// Admits, when set, judges a commit whole (its path and size) after Writes; an error refuses it with 403.
	Admits func(req CommitRequest) error
	// Leases, when set, is what the caller may do with the lease on a key. Nil: everything in a room the caller reads
	// and writes whole, nothing in one whose paths are filtered (a key is not a path, so no path rule speaks for it).
	Leases func(key string) LeaseRight
}

// LeaseRight is what a caller may do with the lease on one key: see it listed, take, renew or release it as its own,
// force another's off.
type LeaseRight struct{ See, Take, Force bool }

func (a Access) lease(key string) LeaseRight {
	if a.Leases != nil {
		return a.Leases(key)
	}
	all := a.Sees == nil && a.Writes == nil
	return LeaseRight{See: all, Take: all, Force: all}
}

func (a Access) sees(p string) bool { return a.Sees == nil || a.Sees(p) }

func (a Access) writes(p string) bool {
	if a.Writes != nil {
		return a.Writes(p)
	}
	return a.sees(p)
}

// Authorizer decides who a request comes from and which room the collection it names is for that caller. It returns
// ErrUnauthorized, ErrForbidden or ErrUnknownCollection for a request it refuses.
type Authorizer func(r *http.Request, collection string) (Access, error)

// Server is the store's HTTP API. Who the caller is and which room a collection is come from the Authorizer, never
// from the request's body.
type Server struct {
	meta      MetaStore
	blobs     BlobStore
	authorize Authorizer
	// owned: Close closes the drivers.
	owned bool

	mu    sync.Mutex
	rooms map[string]*Store
	// observe hears of the commits of every room (ObserveRooms).
	observe func(room, path string, deleted bool)

	// Uploads in parts (uploads.go): the biggest one (0: no limit), when the expired ones were last removed, the
	// size of a part and how long a complete waits before it answers 202 (zero: PartSize, finishWait).
	maxUpload  atomic.Int64
	lastSweep  atomic.Int64
	now        func() time.Time
	partSize   int64
	finishWait time.Duration
	// uploadMu serialises the requests of one upload (by its id's hash).
	uploadMu [64]sync.Mutex
}

// NewServer builds the API over opened drivers; the caller keeps them and closes them.
func NewServer(meta MetaStore, blobs BlobStore, authorize Authorizer) *Server {
	return &Server{meta: meta, blobs: blobs, authorize: authorize, rooms: map[string]*Store{}}
}

// OpenFolder opens (creating) a store in a data folder, SQLite next to blobs/: the layout of a store that lives inside
// one runtime, and of a design-sync hub. The server owns the drivers.
func OpenFolder(dir string, authorize Authorizer) (*Server, error) {
	meta, err := openSQLiteMeta(dir)
	if err != nil {
		return nil, err
	}
	blobs, err := NewFileBlobs(dir)
	if err != nil {
		meta.Close()
		return nil, err
	}
	s := NewServer(meta, blobs, authorize)
	s.owned = true
	return s, nil
}

// OpenURLs opens a store on the drivers two URLs name (OpenMetaStore, OpenBlobStore), with blobs in a folder of
// its own when blobsURL is empty and SQLite in dir when dbURL is: a runtime on its own whose metadata lives in Postgres (RUNTIME_STORE_DB). The
// server owns the drivers.
func OpenURLs(ctx context.Context, dbURL, blobsURL, dir string, authorize Authorizer) (*Server, error) {
	var meta MetaStore
	var err error
	if dbURL != "" {
		meta, err = OpenMetaStore(ctx, dbURL)
	} else {
		meta, err = openSQLiteMeta(dir)
	}
	if err != nil {
		return nil, err
	}
	var blobs BlobStore
	if blobsURL != "" {
		blobs, err = OpenBlobStore(blobsURL)
	} else {
		blobs, err = NewFileBlobs(dir)
	}
	if err != nil {
		meta.Close()
		return nil, err
	}
	s := NewServer(meta, blobs, authorize)
	s.owned = true
	return s, nil
}

// ObserveRooms makes fn hear of every committed write in every room the server opens from now on (and, when set before
// the first request, in all of them): the room, the path and whether it was deleted. See Store.Observe.
func (s *Server) ObserveRooms(fn func(room, path string, deleted bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observe = fn
	for room, st := range s.rooms {
		if fn == nil {
			st.Observe(nil)
			continue
		}
		st.Observe(func(path string, deleted bool) { fn(room, path, deleted) })
	}
}

// Meta and Blobs are the drivers (backup, gc, migrate run on them).
func (s *Server) Meta() MetaStore            { return s.meta }
func (s *Server) Blobs() BlobStore           { return s.blobs }
func (s *Server) SetAuthorizer(a Authorizer) { s.authorize = a }

// Close closes the drivers when the server opened them itself.
func (s *Server) Close() {
	if !s.owned {
		return
	}
	s.meta.Close()
	s.blobs.Close()
}

// Room opens a room's store, creating it the first time.
func (s *Server) Room(ctx context.Context, room string) (*Store, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.rooms[room]; ok {
		return st, nil
	}
	if !ValidRoom(room) {
		return nil, os.ErrNotExist
	}
	rm, err := s.meta.Room(ctx, room)
	if err != nil {
		return nil, err
	}
	st := NewStore(room, rm, s.blobs, PolicyFor(room))
	if f := s.observe; f != nil {
		st.Observe(func(path string, deleted bool) { f(room, path, deleted) })
	}
	s.rooms[room] = st
	return st, nil
}

type caller struct {
	member string
	room   string
	store  *Store
	acc    Access
}

// Handler routes the API: /v1/collections/{collection}/… for every collection kind.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	const prefix = "/v1/collections/{collection}"
	mux.HandleFunc("GET "+prefix+"/health", s.room(func(w http.ResponseWriter, r *http.Request, c caller) {
		writeJSON(w, 200, map[string]string{"ok": "true"})
	}))
	mux.HandleFunc("HEAD "+prefix+"/blobs/{sha}", s.room(s.headBlob))
	mux.HandleFunc("GET "+prefix+"/blobs/{sha}", s.room(s.getBlob))
	mux.HandleFunc("PUT "+prefix+"/blobs/{sha}", s.room(s.putBlob))
	mux.HandleFunc("POST "+prefix+"/blobs/missing", s.room(s.missingBlobs))
	mux.HandleFunc("POST "+prefix+"/commit", s.room(s.commit))
	mux.HandleFunc("GET "+prefix+"/changes", s.room(s.changes))
	mux.HandleFunc("GET "+prefix+"/current", s.room(s.current))
	mux.HandleFunc("GET "+prefix+"/history", s.room(s.history))
	mux.HandleFunc("GET "+prefix+"/snapshot", s.room(s.snapshot))
	mux.HandleFunc("GET "+prefix+"/leases", s.room(s.leases))
	mux.HandleFunc("POST "+prefix+"/leases", s.room(s.leaseTake))
	mux.HandleFunc("POST "+prefix+"/leases/release", s.room(s.leaseRelease))
	mux.HandleFunc("GET "+prefix+"/keys", s.room(s.keys))
	mux.HandleFunc("GET "+prefix+"/uploads", s.room(s.uploadLimits))
	mux.HandleFunc("POST "+prefix+"/uploads", s.room(s.uploadOpen))
	mux.HandleFunc("GET "+prefix+"/uploads/{id}", s.room(s.uploadGet))
	mux.HandleFunc("PUT "+prefix+"/uploads/{id}/parts/{n}", s.room(s.uploadPart))
	mux.HandleFunc("POST "+prefix+"/uploads/{id}/complete", s.room(s.uploadComplete))
	mux.HandleFunc("DELETE "+prefix+"/uploads/{id}", s.room(s.uploadCancel))
	return mux
}

// room authenticates the caller and opens the room of the collection it asks for.
func (s *Server) room(h func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		coll := r.PathValue("collection")
		if !KnownKind(coll) {
			http.Error(w, "unknown collection", http.StatusNotFound)
			return
		}
		if s.authorize == nil {
			http.Error(w, "the store takes no requests", http.StatusUnauthorized)
			return
		}
		if acceptsGzip(r) {
			w.Header().Set("Accept-Encoding", "gzip")
		}
		acc, err := s.authorize(r, coll)
		switch {
		case errors.Is(err, ErrUnauthorized):
			http.Error(w, "unknown caller", http.StatusUnauthorized)
			return
		case errors.Is(err, ErrForbidden):
			http.Error(w, "this caller may not open collection "+coll, http.StatusForbidden)
			return
		case errors.Is(err, ErrUnknownCollection):
			http.Error(w, "unknown collection", http.StatusNotFound)
			return
		case errors.Is(err, ErrOutdated):
			http.Error(w, err.Error(), http.StatusUpgradeRequired)
			return
		case err != nil:
			slog.Error("store authorize", "collection", coll, "err", err)
			http.Error(w, "cannot authorize", http.StatusInternalServerError)
			return
		case acc.Member == "" || !ValidRoom(acc.Room):
			http.Error(w, "unknown caller", http.StatusUnauthorized)
			return
		}
		st, err := s.Room(r.Context(), acc.Room)
		if err != nil {
			slog.Error("open room", "room", acc.Room, "err", err)
			http.Error(w, "cannot open the collection", http.StatusInternalServerError)
			return
		}
		h(w, r, caller{member: acc.Member, room: acc.Room, store: st, acc: acc})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) headBlob(w http.ResponseWriter, r *http.Request, c caller) {
	sha := r.PathValue("sha")
	ok, err := c.store.HasBlob(r.Context(), sha)
	if err == nil && ok {
		ok, err = c.holds(r.Context(), sha)
	}
	switch {
	case err != nil:
		slog.Error("head blob", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
	case !ok:
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusOK)
	}
}

// missingBlobs answers a batch of the question headBlob answers for one: the same caller, the same room, the same
// knowledge (whether the room holds contents with a hash), and nothing of what is in them.
func (s *Server) missingBlobs(w http.ResponseWriter, r *http.Request, c caller) {
	var req MissingBlobsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	missing, err := c.store.MissingBlobs(r.Context(), req.Shas)
	if err == nil {
		missing, err = c.andNotHeld(r.Context(), req.Shas, missing)
	}
	switch {
	case errors.Is(err, ErrBadRequest):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		slog.Error("missing blobs", "err", err)
		http.Error(w, "cannot read", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, MissingBlobsResponse{Missing: missing})
	}
}

func (s *Server) getBlob(w http.ResponseWriter, r *http.Request, c caller) {
	sha := r.PathValue("sha")
	held, err := c.holds(r.Context(), sha)
	if err != nil {
		slog.Error("get blob", "err", err)
		http.Error(w, "cannot read", http.StatusInternalServerError)
		return
	}
	if !held {
		http.NotFound(w, r)
		return
	}
	f, err := c.store.OpenBlob(r.Context(), sha)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("get blob", "err", err)
		http.Error(w, "cannot read", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	// A hash names the same bytes forever.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	sendBlob(w, r, sha, f)
}

func (s *Server) putBlob(w http.ResponseWriter, r *http.Request, c caller) {
	body, err := blobBody(w, r, MaxFileSize+1024)
	if err != nil {
		http.Error(w, "not a gzip body", http.StatusBadRequest)
		return
	}
	sha := r.PathValue("sha")
	sent := newChecked(body)
	err = c.store.PutBlob(r.Context(), sha, sent)
	if err == nil {
		err = sent.is(sha)
	}
	if err == nil {
		err = c.prove(r.Context(), sha)
	}
	if errors.Is(err, gzip.ErrChecksum) || errors.Is(err, gzip.ErrHeader) {
		http.Error(w, "not a gzip body", http.StatusBadRequest)
		return
	}
	if errors.Is(err, ErrBadRequest) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		http.Error(w, "bigger than the store takes", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		slog.Error("put blob", "err", err)
		http.Error(w, "cannot store", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) commit(w http.ResponseWriter, r *http.Request, c caller) {
	var req CommitRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if !c.acc.writes(req.Path) {
		http.Error(w, "this caller may not change "+req.Path, http.StatusForbidden)
		return
	}
	if c.acc.Admits != nil {
		if err := c.acc.Admits(req); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
	}
	// Contents the caller may not have are, to it, contents the room does not hold: it sends them (428).
	if !req.Deleted && ValidSha(req.Sha) {
		held, err := c.holds(r.Context(), req.Sha)
		if err != nil {
			slog.Error("commit", "path", req.Path, "err", err)
			http.Error(w, "cannot commit", http.StatusInternalServerError)
			return
		}
		if !held {
			http.Error(w, ErrNoBlob.Error(), http.StatusPreconditionRequired)
			return
		}
	}
	e, conflict, err := c.store.Commit(r.Context(), req, c.member)
	switch {
	case errors.Is(err, ErrBadRequest):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrNoBlob):
		http.Error(w, err.Error(), http.StatusPreconditionRequired)
	case errors.Is(err, ErrSealed):
		// 403 is what the agent knows as "not taken from this machine": it keeps the file, does not spread it and tries again on
		// its next pass (the seal may just be early).
		http.Error(w, err.Error(), http.StatusForbidden)
	case err != nil:
		slog.Error("commit", "path", req.Path, "err", err)
		http.Error(w, "cannot commit", http.StatusInternalServerError)
	case conflict:
		slog.Info("store conflict", "room", c.room, "path", req.Path, "member", c.member, "base", req.Base, "current", e.Rev)
		writeJSON(w, http.StatusConflict, CommitResponse{Entry: e, Conflict: true})
	default:
		if e.Rev > req.Base {
			slog.Debug("store commit", "room", c.room, "path", e.Path, "rev", e.Rev, "deleted", e.Deleted, "member", c.member)
			if c.acc.Committed != nil {
				c.acc.Committed(r.Context(), *e)
			}
		}
		writeJSON(w, http.StatusOK, CommitResponse{Entry: e})
	}
}

// changes answers at once when something changed after `since`, otherwise holds the request until a write lands or
// `wait` seconds pass: a machine learns about another machine's edit within a round trip.
func (s *Server) changes(w http.ResponseWriter, r *http.Request, c caller) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	wait := time.Duration(0)
	if v, err := strconv.Atoi(r.URL.Query().Get("wait")); err == nil && v > 0 {
		wait = min(time.Duration(v)*time.Second, MaxWait)
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	nudge := c.acc.nudge()
	for {
		wake := c.store.Wake()
		if closed(nudge) {
			if scope, moved := c.acc.rescoped(r.Context()); moved {
				// The cursor stays: the new scope makes the caller read the room again, which brings what it may now see.
				writeJSON(w, http.StatusOK, Changes{Rev: since, Scope: scope})
				return
			}
			nudge = c.acc.nudge()
		}
		out, err := c.store.Changes(r.Context(), since, 2000)
		if err != nil {
			slog.Error("changes", "err", err)
			http.Error(w, "cannot read", http.StatusInternalServerError)
			return
		}
		seen := len(out.Entries) > 0
		out = c.acc.filter(out)
		if seen || wait == 0 || out.Rev < since {
			writeJSON(w, http.StatusOK, out)
			return
		}
		select {
		case <-wake:
		case <-nudge:
		case <-deadline.C:
			writeJSON(w, http.StatusOK, c.acc.filter(out))
			return
		case <-r.Context().Done():
			return
		}
	}
}

func closed(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// nudge is the channel that tells a held request the caller's scope may have changed; nil (never ready) without one.
// The first one an Access gives is the one it held when it was built, so a grant made in between is not missed.
func (a Access) nudge() <-chan struct{} {
	if a.Nudge == nil {
		return nil
	}
	return a.Nudge()
}

// rescoped is the caller's scope now and whether it is no longer the one its request started with.
func (a Access) rescoped(ctx context.Context) (string, bool) {
	if a.Rescope == nil || a.Nudge == nil {
		return a.Scope, false
	}
	now := a.Rescope(ctx)
	return now, now != a.Scope
}

// filter leaves out of changes what the caller does not see; the cursor still moves past it.
func (a Access) filter(out Changes) Changes {
	out.Scope = a.Scope
	out.Holds, out.Sends = a.Holds, a.Sends
	if a.Sees == nil {
		return out
	}
	kept := out.Entries[:0:0]
	for _, e := range out.Entries {
		if a.Sees(e.Path) {
			kept = append(kept, e)
		}
	}
	out.Entries = kept
	return out
}

// current is the latest revision of one path: 404 when the path never existed.
func (s *Server) current(w http.ResponseWriter, r *http.Request, c caller) {
	p := r.URL.Query().Get("path")
	if !c.store.policy.Synced(p) {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	if !c.acc.sees(p) {
		http.NotFound(w, r)
		return
	}
	e, err := c.store.Current(r.Context(), p)
	if err != nil {
		http.Error(w, "cannot read", http.StatusInternalServerError)
		return
	}
	if e == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request, c caller) {
	if q := r.URL.Query(); q.Has("prefix") {
		s.historyUnder(w, r, c, q.Get("prefix"))
		return
	}
	p := r.URL.Query().Get("path")
	if !c.store.policy.Synced(p) {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	if !c.acc.sees(p) {
		http.NotFound(w, r)
		return
	}
	out, err := c.store.History(r.Context(), p, 200)
	if err != nil {
		http.Error(w, "cannot read", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// historyUnder is ?prefix=<folder>/ (or "" for the room): the newest revisions of the paths under it, up to ?limit.
func (s *Server) historyUnder(w http.ResponseWriter, r *http.Request, c caller, prefix string) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	out, err := c.store.HistoryUnder(r.Context(), prefix, limit)
	if errors.Is(err, ErrBadRequest) {
		http.Error(w, "prefix must be a folder ending in /", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "cannot read", http.StatusInternalServerError)
		return
	}
	kept := out[:0:0]
	for _, e := range out {
		if c.acc.sees(e.Path) {
			kept = append(kept, e)
		}
	}
	writeJSON(w, http.StatusOK, kept)
}

// snapshot is a folder as it was at a revision (?prefix=<folder>/&at=<rev>): what a design's history shows and what
// a link pinned to a version serves.
func (s *Server) snapshot(w http.ResponseWriter, r *http.Request, c caller) {
	prefix := r.URL.Query().Get("prefix")
	at, _ := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
	out, err := c.store.Snapshot(r.Context(), prefix, at)
	if errors.Is(err, ErrBadRequest) {
		http.Error(w, "prefix (a folder ending in /) and at are required", http.StatusBadRequest)
		return
	}
	if err != nil {
		slog.Error("snapshot", "prefix", prefix, "err", err)
		http.Error(w, "cannot read", http.StatusInternalServerError)
		return
	}
	kept := out.Entries[:0:0]
	for _, e := range out.Entries {
		if c.acc.sees(e.Path) {
			kept = append(kept, e)
		}
	}
	out.Entries = kept
	writeJSON(w, http.StatusOK, out)
}

// keys lists the room key as wrapped for each member of a profile room (design-sync's machines): a machine of
// the person that still has a design-sync identity opens the one wrapped for it and keeps the key in the hub's safe.
// Each is sealed to its member's age identity, so the list gives nothing to anyone else.
func (s *Server) keys(w http.ResponseWriter, r *http.Request, c caller) {
	if r.PathValue("collection") != KindProfile {
		http.NotFound(w, r)
		return
	}
	ms, err := c.store.meta.Members(r.Context())
	if err != nil {
		http.Error(w, "cannot read members", http.StatusInternalServerError)
		return
	}
	out := WrappedKeys{Keys: []WrappedKey{}}
	for _, m := range ms {
		if !m.HasKey {
			continue
		}
		k, err := c.store.meta.Key(r.Context(), m.Name)
		if err != nil {
			http.Error(w, "cannot read keys", http.StatusInternalServerError)
			return
		}
		if k != "" {
			out.Keys = append(out.Keys, WrappedKey{Member: m.Name, Wrapped: k})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// leases lists the live leases of the room that the caller may see.
func (s *Server) leases(w http.ResponseWriter, r *http.Request, c caller) {
	ls, err := c.store.meta.Leases(r.Context(), time.Now().UnixMilli())
	if err != nil {
		slog.Error("leases", "err", err)
		http.Error(w, "cannot read leases", http.StatusInternalServerError)
		return
	}
	seen := ls[:0:0]
	for _, l := range ls {
		if c.acc.lease(l.Key).See {
			seen = append(seen, l)
		}
	}
	if seen == nil {
		seen = []Lease{}
	}
	writeJSON(w, http.StatusOK, Leases{Leases: seen})
}

// leaseTake gives the caller's chat the lease on a key, or answers 409 with the live holder. The machine is the one
// the caller is, whatever the body says.
func (s *Server) leaseTake(w http.ResponseWriter, r *http.Request, c caller) {
	var req LeaseRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&req); err != nil || req.Key == "" || req.Chat == "" || len(req.Key) > 512 {
		http.Error(w, "bad json: key and chat are required", http.StatusBadRequest)
		return
	}
	if !c.acc.lease(req.Key).Take {
		http.Error(w, "this caller may not take the lease on "+req.Key, http.StatusForbidden)
		return
	}
	l, held, err := c.store.meta.LeaseTake(r.Context(), req, c.member, time.Now().UnixMilli())
	switch {
	case err != nil:
		slog.Error("lease", "key", req.Key, "err", err)
		http.Error(w, "cannot take the lease", http.StatusInternalServerError)
	case held:
		writeJSON(w, http.StatusConflict, LeaseResponse{Lease: l, Held: true})
	default:
		writeJSON(w, http.StatusOK, LeaseResponse{Lease: l})
	}
}

// leaseRelease lets go of the caller's lease, or (force) of anyone's: the person said the chat holding it is hung.
func (s *Server) leaseRelease(w http.ResponseWriter, r *http.Request, c caller) {
	var req LeaseRelease
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&req); err != nil || req.Key == "" {
		http.Error(w, "bad json: key is required", http.StatusBadRequest)
		return
	}
	if right := c.acc.lease(req.Key); req.Force && !right.Force || !req.Force && !right.Take {
		http.Error(w, "this caller may not release the lease on "+req.Key, http.StatusForbidden)
		return
	}
	dropped, err := c.store.meta.LeaseDrop(r.Context(), req, c.member, time.Now().UnixMilli())
	if err != nil {
		slog.Error("lease release", "key", req.Key, "err", err)
		http.Error(w, "cannot release the lease", http.StatusInternalServerError)
		return
	}
	if dropped != nil && req.Force {
		slog.Warn("lease forced off", "room", c.room, "key", req.Key, "by", c.member, "holder", dropped.Machine+"/"+dropped.Chat)
	}
	writeJSON(w, http.StatusOK, map[string]any{"dropped": dropped})
}
