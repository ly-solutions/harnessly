// Package memsync keeps a person's Claude Code memory the same on all of the person's machines (docs/hub/memory-sync.md).
//
// Only the memory notes sync: <projects>/<entry>/memory/*.md, nothing else of the project. A project is known on every
// machine by the same id, its git remote (the folder differs from machine to machine). A folder without a remote syncs
// only when its person asks for it: by a key file in the folder (KeyFile) or, with LocalFolders on, by the folder's path. The hub keeps the notes of the machine's person; which person that is, the hub decides, not this package.
//
// A sync is pull, then push, by the version of each note the machine saw last (kept in .harnessly-sync.json beside the
// notes). A note changed on both sides is a conflict: the local note stays as it is and the other version lands beside
// it as <name>.conflict-<version>.md, so both are kept; until the copy is gone the note is neither sent nor replaced. A
// failure leaves the local notes as they are.
package memsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Client is the way to the person's memory in the hub: the agent of this machine (HTTPClient), or any service that
// speaks the same two calls (docs/hub/memory-sync.md).
type Client interface {
	// Pull is for a person (For.Person, "" when nobody can say who): a machine that is another's by then is refused.
	Pull(ctx context.Context, person string, projects []string) ([]hubproto.MemoryNote, error)
	Put(ctx context.Context, put hubproto.MemoryPut) (hubproto.MemoryPutResult, error)
}

// Lister is a Client that also names the projects the hub keeps notes of. ErrNoList: this one, or its hub, cannot.
type Lister interface {
	Projects(ctx context.Context, person string) ([]hubproto.MemoryProject, error)
}

var (
	// ErrNoList: the hub or the machine's agent is of before the list of projects (or the hub keeps no memory at all:
	// the next pull tells).
	ErrNoList = errors.New("the hub does not name the projects it keeps notes of")
	// ErrNotKept: the hub keeps no memory.
	ErrNotKept = errors.New("the hub does not keep memory")
)

// StatusError is a refusal of the relay, with its words.
type StatusError struct {
	Code int
	Text string
}

func (e *StatusError) Error() string { return e.Text }

// notServed says whether the call is not there: the relay says 501 for a hub without it, a relay of before answers 404
// to a call it does not know, and one a little older passes the hub's own 404 on in words.
func notServed(err error) bool {
	var e *StatusError
	return errors.As(err, &e) && (e.Code == http.StatusNotFound || e.Code == http.StatusNotImplemented ||
		e.Code == http.StatusBadGateway && strings.HasSuffix(e.Text, "(HTTP 404)"))
}

// HTTPClient calls POST <URL>/pull, <URL>/put and <URL>/projects, signed with the runtime's secret for the agent's memory relay.
type HTTPClient struct {
	URL    string
	Secret []byte
	HTTP   *http.Client
}

func (c *HTTPClient) do(ctx context.Context, path string, body, out any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+agent.SignPayload(c.Secret, agent.MemoryRelayAudience, map[string]any{}, time.Minute))
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("the memory relay did not answer: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(res.Body).Decode(&e)
		if e.Error == "" {
			e.Error = res.Status
		}
		return &StatusError{Code: res.StatusCode, Text: e.Error}
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// kept is an error of a call every hub with memory serves.
func kept(err error) error {
	if notServed(err) {
		return fmt.Errorf("%w: %w", ErrNotKept, err)
	}
	return err
}

func (c *HTTPClient) Projects(ctx context.Context, person string) ([]hubproto.MemoryProject, error) {
	var out hubproto.MemoryProjects
	err := c.do(ctx, "/projects", hubproto.MemoryFor{Person: person}, &out)
	if notServed(err) {
		return nil, ErrNoList
	}
	return out.Projects, err
}

func (c *HTTPClient) Pull(ctx context.Context, person string, projects []string) ([]hubproto.MemoryNote, error) {
	var out hubproto.MemoryNotes
	err := c.do(ctx, "/pull", hubproto.MemoryPull{Projects: projects, MemoryFor: hubproto.MemoryFor{Person: person}}, &out)
	return out.Notes, kept(err)
}

func (c *HTTPClient) Put(ctx context.Context, put hubproto.MemoryPut) (hubproto.MemoryPutResult, error) {
	var out hubproto.MemoryPutResult
	err := c.do(ctx, "/put", put, &out)
	return out, kept(err)
}

// StateFile is the file beside the notes that keeps the project id and the version of each note seen last.
const StateFile = ".harnessly-sync.json"

// TrashDir keeps a copy of each note a sync removed because another machine deleted it.
const TrashDir = ".harnessly-sync-trash"

type state struct {
	Project string            `json:"project"`
	Seen    map[string]string `json:"seen"`
	// Person is whose memory the folder was synced with last (the hub's tag), "" when the hub could not say. Foreign: the
	// notes were here when the machine became somebody else's.
	Person  string `json:"person,omitempty"`
	Foreign bool   `json:"foreign,omitempty"`
}

// Held says whether a folder has the notes of somebody who is not person ("": the hub cannot say who the owner is).
func Held(dir, person string) bool { return readState(dir).heldFor(person) }

// heldFor says whether the folder has another person's notes: they do not go into this one's memory by themselves.
func (st state) heldFor(person string) bool {
	return st.Foreign || st.Person != "" && person != "" && st.Person != person
}

// Project is a memory folder and the id it syncs under.
type Project struct {
	ID  string `json:"id"`
	Dir string `json:"dir"`
}

// Conflict is a note changed on this machine and elsewhere: Copy is the file the other version was written to.
type Conflict struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Copy    string `json:"copy"`
	Machine string `json:"machine,omitempty"`
}

// Report is what a sync did.
type Report struct {
	At        time.Time  `json:"at"`
	Projects  int        `json:"projects"`
	Pulled    []string   `json:"pulled"`
	Pushed    []string   `json:"pushed"`
	Deleted   []string   `json:"deleted"`
	Conflicts []Conflict `json:"conflicts"`
	// Errors are the failures; the local notes they touch are as they were.
	Errors []string `json:"errors"`
	// Held are the projects whose folder has the notes of the machine's previous owner: nothing went or came.
	Held []string `json:"held,omitempty"`

	err error
}

// Err is the first failure of a call to the hub, nil when the hub answered them all.
func (r Report) Err() error { return r.err }

// Add takes what another sync did into the report.
func (r *Report) Add(o Report) {
	r.At, r.Projects = o.At, r.Projects+o.Projects
	r.Pulled, r.Pushed, r.Deleted = append(r.Pulled, o.Pulled...), append(r.Pushed, o.Pushed...), append(r.Deleted, o.Deleted...)
	r.Conflicts, r.Errors, r.Held = append(r.Conflicts, o.Conflicts...), append(r.Errors, o.Errors...), append(r.Held, o.Held...)
	if r.err == nil {
		r.err = o.err
	}
}

// NewReport is a report of nothing yet.
func NewReport(now time.Time) Report {
	return Report{At: now, Pulled: []string{}, Pushed: []string{}, Deleted: []string{}, Conflicts: []Conflict{}, Errors: []string{}}
}

// EntryName is Claude Code's folder name for a project in cwd: every character but a letter or a digit is a dash.
func EntryName(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

var scpRemote = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

// NormalizeRemote is a git remote as a project id: host and path, lower case, without the user, the scheme, the port
// and .git. git@example.com:acme/app.git and https://example.com/acme/app are both git:example.com/acme/app.
func NormalizeRemote(remote string) string {
	r := strings.TrimSpace(remote)
	if r == "" {
		return ""
	}
	var host, path string
	if i := strings.Index(r, "://"); i >= 0 {
		rest := r[i+3:]
		if at := strings.LastIndex(strings.SplitN(rest, "/", 2)[0], "@"); at >= 0 {
			rest = rest[at+1:]
		}
		host, path, _ = strings.Cut(rest, "/")
		if h, _, ok := strings.Cut(host, ":"); ok {
			host = h
		}
	} else if m := scpRemote.FindStringSubmatch(r); m != nil {
		host, path = m[1], m[2]
	} else {
		return ""
	}
	path = strings.Trim(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if host == "" || path == "" {
		return ""
	}
	return "git:" + strings.ToLower(host+"/"+path)
}

// KeyFile is the file in a folder whose first line names the folder's project, whatever its remote or path:
// `dir:<key>` is the id. The same key in folders of different machines is one project.
const KeyFile = ".harnessly-memory-project"

var keyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// FolderKey is the project id a folder names for itself in its KeyFile ("dir:<key>"), "" without a valid one.
func FolderKey(cwd string) string {
	raw, err := os.ReadFile(filepath.Join(cwd, KeyFile))
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(raw), "\n")
	if k := strings.TrimSpace(line); keyRe.MatchString(k) {
		return "dir:" + k
	}
	return ""
}

// PathID is the id of a folder without a remote, by its absolute path ("dir:<path>"); "" for a path that is no id (a
// space in it) or for a relative one. Machines that keep the folder at the same path share the project.
func PathID(cwd string) string {
	if !filepath.IsAbs(cwd) {
		return ""
	}
	id := "dir:" + filepath.ToSlash(filepath.Clean(cwd))
	if !hubproto.MemoryProjectOK(id) {
		return ""
	}
	return id
}

// FolderID is the id of the project in cwd: its KeyFile, else its git remote; with localFolders a folder that has
// neither is known by its path. "" when the folder has no id and does not sync.
func FolderID(ctx context.Context, cwd string, localFolders bool) string {
	if id := FolderKey(cwd); id != "" {
		return id
	}
	if id := ProjectID(ctx, cwd); id != "" {
		return id
	}
	if localFolders {
		return PathID(cwd)
	}
	return ""
}

// ProjectID is the id of the project in cwd: its git remote (origin, else the first one); "" without a remote.
func ProjectID(ctx context.Context, cwd string) string {
	run := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	if u := run("remote", "get-url", "origin"); u != "" {
		return NormalizeRemote(u)
	}
	if names := strings.Fields(run("remote")); len(names) > 0 {
		return NormalizeRemote(run("remote", "get-url", names[0]))
	}
	return ""
}

func readState(dir string) state {
	var st state
	if raw, err := os.ReadFile(filepath.Join(dir, StateFile)); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	if st.Seen == nil {
		st.Seen = map[string]string{}
	}
	return st
}

func writeState(dir string, st state) error {
	raw, _ := json.MarshalIndent(st, "", "  ")
	return writeFile(filepath.Join(dir, StateFile), raw)
}

// writeFile replaces path at once (a temporary file renamed over it): a reader never sees half a note.
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sync-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

var errNotRegular = errors.New("not a regular file, not synced")

// localNotes are the notes of a memory folder, by name, with their text. held are the ones that are there but cannot
// sync now, and why: they are not deleted notes.
func localNotes(dir string) (notes map[string]string, held map[string]error, err error) {
	notes, held = map[string]string{}, map[string]error{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return notes, held, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if !hubproto.MemoryNameOK(name) || IsConflictCopy(name) {
			continue
		}
		if !e.Type().IsRegular() {
			held[name] = errNotRegular
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		switch {
		case errors.Is(err, os.ErrNotExist): // deleted meanwhile
		case err != nil:
			held[name] = err
		case len(raw) > hubproto.MemoryMaxNote:
			held[name] = fmt.Errorf("bigger than %d KiB, not synced", hubproto.MemoryMaxNote>>10)
		default:
			notes[name] = string(raw)
		}
	}
	return notes, held, nil
}

// conflictName is the file the other version of name goes to.
func conflictName(name, version string) string {
	v := version
	if len(v) > 8 {
		v = v[:8]
	}
	return strings.TrimSuffix(name, ".md") + ".conflict-" + v + ".md"
}

// copyOf is the note a conflict copy is of, and the start of the version it holds.
func copyOf(name string) (note, version string) {
	i := strings.LastIndex(name, ".conflict-")
	if i < 0 {
		return "", ""
	}
	return name[:i] + ".md", strings.TrimSuffix(name[i+len(".conflict-"):], ".md")
}

// unmerged are the conflict copies of a folder that wait to be merged, by note: the note was seen last at the version
// the copy holds. A copy somebody left lying after its note went on holds nothing.
func unmerged(dir string, st state) map[string]string {
	entries, _ := os.ReadDir(dir)
	out := map[string]string{}
	for _, e := range entries {
		if !e.Type().IsRegular() || !IsConflictCopy(e.Name()) {
			continue
		}
		if note, v := copyOf(e.Name()); v != "" && strings.HasPrefix(st.Seen[note], v) {
			out[note] = e.Name()
		}
	}
	return out
}

// Unmerged are the conflicts of a project's folder that nobody merged yet.
func Unmerged(p Project) []Conflict {
	var out []Conflict
	st := readState(p.Dir)
	for note, cp := range unmerged(p.Dir, st) {
		if raw, err := os.ReadFile(filepath.Join(p.Dir, note)); err == nil && hubproto.MemoryVersion(string(raw)) == st.Seen[note] {
			// The note is the hub's own: the copy only repeats it.
			continue
		}
		out = append(out, Conflict{Project: p.ID, Name: note, Copy: cp})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Look is what a folder holds now: how many notes, and a mark that changes when a note or a conflict copy does. It
// reads no note.
func Look(dir string) (notes int, mark string) {
	entries, _ := os.ReadDir(dir)
	var b strings.Builder
	for _, e := range entries {
		if !e.Type().IsRegular() || !hubproto.MemoryNameOK(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if !IsConflictCopy(e.Name()) {
			notes++
		}
		fmt.Fprintf(&b, "%s %d %d\n", e.Name(), info.Size(), info.ModTime().UnixNano())
	}
	return notes, hubproto.MemoryVersion(b.String())
}

// IsConflictCopy says whether name is a copy a sync made of the other version of a note.
func IsConflictCopy(name string) bool { return strings.Contains(name, ".conflict-") }

// Syncer syncs memory folders through a Client; one sync of a folder at a time.
type Syncer struct {
	Client Client
	Now    func() time.Time
	// Refuse says why a note's text must not leave the machine; nil: every note may.
	Refuse func(body string) error

	mu   sync.Mutex
	busy map[string]chan struct{}
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// hold waits for a folder until ctx ends; the answer lets it go.
func (s *Syncer) hold(ctx context.Context, dir string) (func(), error) {
	s.mu.Lock()
	if s.busy == nil {
		s.busy = map[string]chan struct{}{}
	}
	c := s.busy[dir]
	if c == nil {
		c = make(chan struct{}, 1)
		s.busy[dir] = c
	}
	s.mu.Unlock()
	select {
	case c <- struct{}{}:
		return func() { <-c }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("another sync of this folder is on its way: %w", ctx.Err())
	}
}

// For is whose memory a sync is of.
type For struct {
	// Person is the hub's tag of the machine's owner; "" when it cannot say.
	Person string
	// Claim: the person asked for this very folder, so the notes a previous owner left in it go into their memory.
	Claim bool
}

// Sync pulls and pushes the notes of the projects. A project whose pull fails is left as it is.
func (s *Syncer) Sync(ctx context.Context, projects []Project) Report {
	return s.SyncFor(ctx, projects, For{})
}

// SyncFor is Sync for a known person: a folder with another person's notes is left alone, unless it is claimed.
func (s *Syncer) SyncFor(ctx context.Context, projects []Project, who For) Report {
	rep := NewReport(s.now())
	byID := map[string][]Project{}
	ids := []string{}
	for _, p := range projects {
		if p.ID == "" || !hubproto.MemoryProjectOK(p.ID) {
			continue
		}
		if !who.Claim && readState(p.Dir).heldFor(who.Person) {
			rep.Held = append(rep.Held, p.ID)
			continue
		}
		if _, ok := byID[p.ID]; !ok {
			ids = append(ids, p.ID)
		}
		byID[p.ID] = append(byID[p.ID], p)
	}
	sort.Strings(ids)
	if len(ids) > hubproto.MemoryMaxProjects {
		ids = ids[:hubproto.MemoryMaxProjects]
	}
	rep.Projects = len(ids)
	if len(ids) == 0 {
		return rep
	}
	// The folders are held from before the pull: what it brings is not older than what another sync did meanwhile.
	for _, id := range ids {
		var free []Project
		for _, p := range byID[id] {
			release, err := s.hold(ctx, p.Dir)
			if err != nil {
				rep.fail(p.ID, err)
				continue
			}
			defer release()
			free = append(free, p)
		}
		byID[id] = free
	}
	if rep.err != nil {
		return rep
	}
	notes, err := s.Client.Pull(ctx, who.Person, ids)
	if err != nil {
		rep.fail("pull", err)
		return rep
	}
	remote := byProject(notes)
	for _, id := range ids {
		for _, p := range byID[id] {
			s.syncDir(ctx, p, who, remote[id], &rep)
		}
	}
	return rep
}

// byProject are notes by their project and name.
func byProject(notes []hubproto.MemoryNote) map[string]map[string]hubproto.MemoryNote {
	out := map[string]map[string]hubproto.MemoryNote{}
	for _, n := range notes {
		if out[n.Project] == nil {
			out[n.Project] = map[string]hubproto.MemoryNote{}
		}
		out[n.Project][n.Name] = n
	}
	return out
}

func (r *Report) fail(what string, err error) {
	r.Errors = append(r.Errors, what+": "+err.Error())
	if r.err == nil {
		r.err = err
	}
}

// Disown marks every memory folder under projectsDir that is not of person's memory: the machine is theirs now, the
// notes in it are the previous owner's. Two kinds of folders are theirs: one that was synced with their memory before the
// folders kept whose it is (the hub has what the folder saw last), and one that was theirs before the machine was
// somebody else's, when nothing in it changed meanwhile.
func (s *Syncer) Disown(ctx context.Context, projectsDir, person string) error {
	dirs, _ := filepath.Glob(filepath.Join(projectsDir, "*", "memory"))
	unsaid := map[string]bool{}
	for _, dir := range dirs {
		if st := readState(dir); st.unsaid() {
			unsaid[st.Project] = true
		}
	}
	ids := make([]string, 0, len(unsaid))
	for id := range unsaid {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	remote := map[string]map[string]hubproto.MemoryNote{}
	for len(ids) > 0 {
		n := min(len(ids), hubproto.MemoryMaxProjects)
		notes, err := s.Client.Pull(ctx, person, ids[:n])
		if err != nil {
			return err
		}
		for id, of := range byProject(notes) {
			remote[id] = of
		}
		ids = ids[n:]
	}
	for _, dir := range dirs {
		release, err := s.hold(ctx, dir)
		if err != nil {
			return err
		}
		err = func() error {
			defer release()
			st := readState(dir)
			notes, _ := Look(dir)
			switch {
			case st.Person != "" && st.Person == person:
				if !st.Foreign || !st.untouched(dir) {
					return nil
				}
				st.Foreign = false
			case st.Foreign || notes == 0 && st.Project == "":
				return nil
			case st.unsaid() && st.keptIn(remote[st.Project]):
				st.Person = person
			default:
				st.Foreign = true
			}
			return writeState(dir, st)
		}()
		if err != nil {
			return err
		}
	}
	return nil
}

// unsaid: the folder was synced, and nothing says with whose memory.
func (st state) unsaid() bool {
	return !st.Foreign && st.Person == "" && st.Project != "" && len(st.Seen) > 0
}

// keptIn says whether a person's memory has what the folder saw last: every note by its name, and at least half of them
// as they were then. Others may have changed on another machine since.
func (st state) keptIn(remote map[string]hubproto.MemoryNote) bool {
	same := 0
	for name, version := range st.Seen {
		n, ok := remote[name]
		if !ok {
			return false
		}
		if n.Version == version && !n.Deleted {
			same++
		}
	}
	return same > 0 && 2*same >= len(st.Seen)
}

// untouched says whether the folder has exactly the notes of its last sync.
func (st state) untouched(dir string) bool {
	local, odd, err := localNotes(dir)
	if err != nil || len(odd) > 0 {
		return false
	}
	for name, body := range local {
		if st.Seen[name] != hubproto.MemoryVersion(body) {
			return false
		}
	}
	for name, version := range st.Seen {
		if _, here := local[name]; !here && version != hubproto.MemoryTombstone {
			return false
		}
	}
	return true
}

func (s *Syncer) syncDir(ctx context.Context, p Project, who For, remote map[string]hubproto.MemoryNote, rep *Report) {
	label := func(name string) string { return p.ID + " " + name }
	fail := func(name string, err error) { rep.Errors = append(rep.Errors, label(name)+": "+err.Error()) }
	if _, err := os.Stat(p.Dir); errors.Is(err, os.ErrNotExist) {
		live := false
		for _, n := range remote {
			live = live || !n.Deleted
		}
		if !live {
			// No notes on either side: no folder is made for them.
			return
		}
	}
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		fail("", err)
		return
	}
	local, odd, err := localNotes(p.Dir)
	if err != nil {
		fail("", err)
		return
	}
	st := readState(p.Dir)
	if st.Project != "" && st.Project != p.ID {
		// The folder now belongs to another project (a new remote): what it saw of the old one says nothing.
		st.Seen = map[string]string{}
	}
	if st.heldFor(who.Person) {
		// Claimed: what was seen of the other person's memory says nothing of this one's.
		st.Seen, st.Foreign, st.Person = map[string]string{}, false, ""
	}
	st.Project = p.ID
	if who.Person != "" {
		st.Person = who.Person
	}
	waits := unmerged(p.Dir, st)
	names := map[string]bool{}
	for n := range local {
		names[n] = true
	}
	for n := range odd {
		names[n] = true
	}
	for n := range remote {
		if !IsConflictCopy(n) {
			names[n] = true
		}
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)

	conflict := func(name string, other hubproto.MemoryNote) {
		cp := conflictName(name, other.Version)
		path := filepath.Join(p.Dir, cp)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if err := writeFile(path, []byte(other.Body)); err != nil {
				fail(name, err)
				return
			}
		}
		st.Seen[name] = other.Version
		rep.Conflicts = append(rep.Conflicts, Conflict{Project: p.ID, Name: name, Copy: cp, Machine: other.Machine})
	}
	// pushHeld stops the pushes after the first one that failed: the hub is away or asked for a pause, and a note per
	// request would only hammer it. What is left stays unsynced and goes with the next sync.
	pushHeld := false
	push := func(name string, put hubproto.MemoryPut) {
		if pushHeld {
			return
		}
		if s.Refuse != nil && !put.Delete {
			if err := s.Refuse(put.Body); err != nil {
				fail(name, err)
				return
			}
		}
		put.Project, put.Name, put.Person = p.ID, name, who.Person
		res, err := s.Client.Put(ctx, put)
		switch {
		case err != nil:
			pushHeld = true
			rep.fail(label(name), err)
		case res.Conflict != nil:
			if res.Conflict.Deleted {
				// Deleted elsewhere while edited here: the edit wins over the delete next time.
				st.Seen[name] = res.Conflict.Version
				return
			}
			conflict(name, *res.Conflict)
		case res.Note != nil:
			st.Seen[name] = res.Note.Version
			if put.Delete {
				rep.Deleted = append(rep.Deleted, label(name)+" (hub)")
			} else {
				rep.Pushed = append(rep.Pushed, label(name))
			}
		}
	}
	for _, name := range sorted {
		if ctx.Err() != nil {
			rep.fail(label(name), ctx.Err())
			break
		}
		if err := odd[name]; err != nil {
			// Neither deleted here nor replaced by the other version: it stays until it can sync again.
			if _, known := remote[name]; known || !errors.Is(err, errNotRegular) {
				fail(name, err)
			}
			continue
		}
		body, here := local[name]
		h := ""
		if here {
			h = hubproto.MemoryVersion(body)
		}
		base := st.Seen[name]
		r, there := remote[name]
		if cp, ok := waits[name]; ok && !(here && there && h == r.Version) {
			// Nobody merged the two versions yet: neither side is given the other's.
			k := Conflict{Project: p.ID, Name: name, Copy: cp}
			if r.Version == base {
				k.Machine = r.Machine
			}
			rep.Conflicts = append(rep.Conflicts, k)
			continue
		}
		switch {
		case !here && !there:
			delete(st.Seen, name)
		case !here && r.Deleted:
			st.Seen[name] = r.Version
		case !here:
			if base != "" && base == r.Version {
				// Deleted here since the last sync: delete it in the hub too.
				push(name, hubproto.MemoryPut{Delete: true, Base: base})
				continue
			}
			if err := writeFile(filepath.Join(p.Dir, name), []byte(r.Body)); err != nil {
				fail(name, err)
				continue
			}
			st.Seen[name] = r.Version
			rep.Pulled = append(rep.Pulled, label(name))
		case h == r.Version && there:
			st.Seen[name] = h
		case !there:
			push(name, hubproto.MemoryPut{Body: body, Base: ""})
		case r.Deleted:
			if h == base {
				// Deleted on another machine and not changed here: put it away, a copy stays in the trash.
				if err := s.trash(p.Dir, name, body); err != nil {
					fail(name, err)
					continue
				}
				st.Seen[name] = r.Version
				rep.Deleted = append(rep.Deleted, label(name))
				continue
			}
			push(name, hubproto.MemoryPut{Body: body, Base: r.Version})
		case h == base:
			// Unchanged here, changed elsewhere.
			if err := writeFile(filepath.Join(p.Dir, name), []byte(r.Body)); err != nil {
				fail(name, err)
				continue
			}
			st.Seen[name] = r.Version
			rep.Pulled = append(rep.Pulled, label(name))
		case r.Version == base:
			push(name, hubproto.MemoryPut{Body: body, Base: base})
		default:
			conflict(name, r)
		}
	}
	if err := writeState(p.Dir, st); err != nil {
		fail(StateFile, err)
	}
}

func (s *Syncer) trash(dir, name, body string) error {
	t := filepath.Join(dir, TrashDir)
	if err := os.MkdirAll(t, 0o700); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(t, s.now().UTC().Format("20060102T150405")+"-"+name), []byte(body)); err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, name))
}

// Known are the memory folders under Claude Code's projects folder that synced before (they keep their project id).
func Known(projectsDir string) []Project {
	matches, _ := filepath.Glob(filepath.Join(projectsDir, "*", "memory", StateFile))
	out := []Project{}
	for _, m := range matches {
		dir := filepath.Dir(m)
		if st := readState(dir); st.Project != "" {
			out = append(out, Project{ID: st.Project, Dir: dir})
		}
	}
	return out
}

// MemoryDir is Claude Code's memory folder of the project in cwd.
func MemoryDir(projectsDir, cwd string) string {
	return filepath.Join(projectsDir, EntryName(cwd), "memory")
}

// AutoMemoryDir reads autoMemoryDirectory from Claude Code's settings.json under claudeDir, expanding a leading "~/".
// Returns "" when unset, unreadable, or not an absolute path.
func AutoMemoryDir(claudeDir, home string) string {
	if claudeDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	if err != nil {
		return ""
	}
	var cfg struct {
		Dir string `json:"autoMemoryDirectory"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return ""
	}
	dir := strings.TrimSpace(cfg.Dir)
	if dir == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(dir, "~/"); ok {
		if home == "" {
			return ""
		}
		dir = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Clean(dir)
}

// ResolveMemoryDir returns Claude Code's effective memory folder for cwd: autoMemoryDirectory from settings.json when
// set, otherwise the per-project folder under <claudeDir>/projects/<entry>/memory.
func ResolveMemoryDir(claudeDir, home, cwd string) string {
	if dir := AutoMemoryDir(claudeDir, home); dir != "" {
		return dir
	}
	return MemoryDir(filepath.Join(claudeDir, "projects"), cwd)
}
