// Package docshare turns a file of the workspace into a document of the cluster's catalog and keeps the two
// bound: every save of a linked file, by the person in the editor or by an agent, becomes a new version of the document,
// no more often than once in Debounce. The file stays the working copy; the document is private to its owner until the
// person opens it (the access dialog, or the artifact CLI). The way to the cluster is the machine agent's
// loopback route /docs/publish (internal/agent/docrelay.go).
package docshare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/locale"
)

const (
	// FileName is the registry of sources in the data directory.
	FileName = "doc-shares.json"
	// MaxBytes is the biggest document: what the editor opens.
	MaxBytes = 1_000_000

	defaultDebounce = 30 * time.Second
	defaultPoll     = 5 * time.Second
	callTimeout     = 90 * time.Second
	// retryMost is the longest wait between two tries of a version the catalog did not take.
	retryMost = 10 * time.Minute
	// stampSettled: a file changed less than this ago is read whatever its size and time say, since two saves may share
	// a timestamp.
	stampSettled = 2 * time.Second
)

// stamp is what a look at a file costs nothing to compare: while it stays, the content is the one last read.
type stamp struct {
	size int64
	mod  time.Time
}

// Source is a file and the document made of it.
type Source struct {
	Path         string    `json:"path"`
	Slug         string    `json:"slug"`
	Title        string    `json:"title"`
	Conversation string    `json:"conversation,omitempty"`
	Hash         string    `json:"hash"`
	Version      int       `json:"version"`
	Linked       bool      `json:"linked"`
	PublishedAt  time.Time `json:"publishedAt"`
	// RefusedHash is the content a republish was refused for (a secret), so it is not tried again until the file changes.
	RefusedHash string `json:"refusedHash,omitempty"`
	// RefusedLine is the line of the secret in RefusedHash.
	RefusedLine int `json:"refusedLine,omitempty"`
	// Trashed: the document is in the catalog's trash and opens for nobody, so the file counts as not shared. Sharing it
	// again continues the document if it was taken out since, and makes a new one if not.
	Trashed bool `json:"trashed,omitempty"`
}

// State is what the page shows for a file.
type State struct {
	Shared  bool   `json:"shared"`
	Slug    string `json:"slug,omitempty"`
	Linked  bool   `json:"linked"`
	Version int    `json:"version,omitempty"`
	// Pending: the file has changed since the document was made; the next version waits for the debounce.
	Pending bool `json:"pending,omitempty"`
	// RefusedLine: the newest content holds a secret on this line and is not published.
	RefusedLine int `json:"refusedLine,omitempty"`
}

// Failure is a refusal with the status the page gets.
type Failure struct {
	Status int
	Text   string
	// Line is the first line of a secret, when that is the reason.
	Line int
	Kind string
}

func (f *Failure) Error() string { return f.Text }

// Config is the service's setting.
type Config struct {
	DataDir          string
	AgentTokenHeader string
	HTTP             *http.Client
	Now              func() time.Time
	Debounce         time.Duration
	Poll             time.Duration
	// Call posts to the machine agent; the default is agent.CallLocal. Tests put their own.
	Call func(route string, body any) (int, []byte, error)
	// Publisher, when set, publishes instead of the machine agent: the runtime sets it when a documents adapter is
	// declared, so a shared file becomes a document of that service, bound to its conversation (GitHub issue 26).
	Publisher Publisher
}

// Publisher publishes one version of a file and answers its version and slug.
type Publisher func(p Publication) (version int, slug string, fail *Failure)

// Publication is one version of a file to publish.
type Publication struct {
	Title, Format, Content, Slug, Path, Conversation, Note string
}

// Service keeps the registry and watches the linked files.
type Service struct {
	cfg     Config
	mu      sync.Mutex
	sources map[string]*Source
	loaded  bool
	// busy: paths being published now, so the watcher and a click do not make two versions at once.
	busy map[string]bool
	// same: the size and time each file had when its content was last found published (or refused), so an unchanged
	// file is not read again every poll.
	same map[string]stamp
	// fails and retryAt hold back a version the catalog did not take: each failure doubles the wait.
	fails   map[string]int
	retryAt map[string]time.Time
	// wake ends Run's wait for a first linked file.
	wake chan struct{}
}

// New prepares a service.
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Debounce <= 0 {
		cfg.Debounce = defaultDebounce
	}
	if cfg.Poll <= 0 {
		cfg.Poll = defaultPoll
	}
	s := &Service{cfg: cfg, sources: map[string]*Source{}, busy: map[string]bool{}, same: map[string]stamp{},
		fails: map[string]int{}, retryAt: map[string]time.Time{}, wake: make(chan struct{}, 1)}
	if s.cfg.Call == nil {
		s.cfg.Call = func(route string, body any) (int, []byte, error) {
			return agent.CallLocal(cfg.HTTP, cfg.DataDir, cfg.AgentTokenHeader, route, body, callTimeout)
		}
	}
	return s
}

var formats = map[string]string{".md": "md", ".markdown": "md", ".html": "html", ".htm": "html"}

// FormatOf is "md" or "html" for a file name the first version takes, else "".
func FormatOf(path string) string { return formats[strings.ToLower(filepath.Ext(path))] }

func titleOf(path, content, format string) string {
	if format == "md" {
		for _, line := range strings.Split(content, "\n") {
			if t, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok && strings.TrimSpace(t) != "" {
				return clip(strings.TrimSpace(t), 300)
			}
		}
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	name = strings.NewReplacer("-", " ", "_", " ").Replace(name)
	if name = strings.TrimSpace(name); name != "" {
		r := []rune(name)
		return clip(strings.ToUpper(string(r[:1]))+string(r[1:]), 300)
	}
	return "Документ"
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func hashOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// readFile is the file's text, or a refusal in the words of the editor.
func readFile(path string) (string, *Failure) {
	gone := &Failure{Status: 404, Text: locale.Pick("The file no longer exists.", "Файл больше не существует.")}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return "", gone
	}
	f, err := os.Open(path)
	if err != nil {
		return "", gone
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", &Failure{Status: 415, Text: locale.Pick("Only regular text files can be shared.", "Поделиться можно только обычным текстовым файлом.")}
	}
	if st.Size() > MaxBytes {
		return "", &Failure{Status: 413, Text: locale.Pick("A document is at most 1 MB.", "Документ — не больше 1 МБ.")}
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(f); err != nil {
		return "", &Failure{Status: 500, Text: locale.Pick("Could not read the file.", "Не удалось прочитать файл.")}
	}
	if !utf8.Valid(buf.Bytes()) || bytes.IndexByte(buf.Bytes(), 0) >= 0 {
		return "", &Failure{Status: 415, Text: locale.Pick("This file is not UTF-8 text.", "Это не текст в UTF-8.")}
	}
	return buf.String(), nil
}

// Request is "Поделиться" for a file: the absolute, resolved path of a file already checked to lie in the person's project.
type Request struct {
	Path         string
	Conversation string
}

// Publish makes the document of a file, private. A file that is linked already answers with its document, unless that
// one is in the trash: then the file gets a new document.
func (s *Service) Publish(req Request) (State, *Failure) {
	format := FormatOf(req.Path)
	if format == "" {
		return State{}, &Failure{Status: 415, Text: locale.Pick("Markdown and HTML files can be shared for now.", "Пока можно делиться файлами Markdown и HTML.")}
	}
	s.mu.Lock()
	s.load()
	if cur := s.sources[req.Path]; cur != nil && cur.Linked {
		slug := cur.Slug
		s.mu.Unlock()
		gone := s.inTrash(slug)
		s.mu.Lock()
		if cur := s.sources[req.Path]; gone && cur != nil && cur.Slug == slug {
			s.trashed(cur)
		}
	}
	if cur := s.sources[req.Path]; cur != nil && cur.Linked {
		st := stateOf(cur, false)
		s.mu.Unlock()
		return st, nil
	}
	if s.busy[req.Path] {
		s.mu.Unlock()
		return State{}, &Failure{Status: 409, Text: locale.Pick("The file is being published.", "Файл уже публикуется.")}
	}
	s.busy[req.Path] = true
	prev := s.sources[req.Path]
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.busy, req.Path)
		s.mu.Unlock()
	}()

	content, fail := readFile(req.Path)
	if fail != nil {
		return State{}, fail
	}
	title := titleOf(req.Path, content, format)
	slug := ""
	if prev != nil {
		// Unlinked before: sharing again continues the same document.
		slug = prev.Slug
	}
	version, newSlug, fail := s.send(title, format, content, slug, req.Path, req.Conversation, "")
	if fail != nil && fail.Status == http.StatusGone && slug != "" {
		version, newSlug, fail = s.send(title, format, content, "", req.Path, req.Conversation, "")
	}
	if fail != nil {
		return State{}, fail
	}
	src := &Source{Path: req.Path, Slug: newSlug, Title: title, Conversation: req.Conversation, Hash: hashOf(content), Version: version, Linked: true, PublishedAt: s.cfg.Now()}
	s.mu.Lock()
	s.sources[req.Path] = src
	delete(s.same, req.Path)
	delete(s.fails, req.Path)
	delete(s.retryAt, req.Path)
	st := stateOf(src, false)
	s.save()
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return st, nil
}

// inTrash asks the hub whether a document is in the trash; without a clear answer it is not. The route changes nothing:
// a hub that has the document out of the trash answers that it knows no such setting.
func (s *Service) inTrash(slug string) bool {
	if s.cfg.Publisher != nil {
		return false
	}
	status, raw, err := s.cfg.Call("/docs/acl", map[string]any{"slug": slug, "method": "GET", "route": "/docs/" + slug + "/acl"})
	var answer struct {
		Status int `json:"status"`
	}
	return err == nil && status == 200 && json.Unmarshal(raw, &answer) == nil && answer.Status == http.StatusGone
}

// trashed stops the saves of a file whose document is in the trash; the caller holds the lock.
func (s *Service) trashed(src *Source) {
	src.Linked, src.Trashed = false, true
	src.RefusedHash, src.RefusedLine = "", 0
	delete(s.same, src.Path)
	delete(s.fails, src.Path)
	delete(s.retryAt, src.Path)
	s.save()
}

// send posts a document to the agent and returns its version and slug.
func (s *Service) send(title, format, content, slug, path, conversation, note string) (int, string, *Failure) {
	if s.cfg.Publisher != nil {
		return s.cfg.Publisher(Publication{Title: title, Format: format, Content: content, Slug: slug, Path: path, Conversation: conversation, Note: note})
	}
	body := map[string]any{
		"title": title, "format": format, "content": content, "visibility": "private",
		"source": map[string]string{"path": path, "conversation": conversation, "cwd": filepath.Dir(path)},
	}
	if slug != "" {
		body["slug"] = slug
	}
	if note != "" {
		body["note"] = note
	}
	status, raw, err := s.cfg.Call("/docs/publish", body)
	if err != nil {
		if errors.Is(err, agent.ErrNoAgent) {
			return 0, "", &Failure{Status: 503, Text: locale.Pick("This machine is not connected to the platform, so documents cannot be shared from it.", "Эта машина не подключена к платформе: поделиться отсюда нельзя.")}
		}
		return 0, "", &Failure{Status: 502, Text: locale.Pick("The platform did not answer.", "Платформа не ответила.")}
	}
	refused := locale.Pick("The platform refused the document.", "Платформа не приняла документ.")
	if status == 422 {
		var secret struct {
			Line int    `json:"line"`
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(raw, &secret)
		line := strconv.Itoa(secret.Line)
		return 0, "", &Failure{Status: 422, Line: secret.Line, Kind: secret.Kind, Text: locale.Pick(
			"The file holds a secret on line "+line+"; remove it to share the file.",
			"В файле секрет в строке "+line+": уберите его, чтобы поделиться.")}
	}
	if status != 200 {
		return 0, "", &Failure{Status: 502, Text: errorText(raw, refused)}
	}
	var answer struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return 0, "", &Failure{Status: 502, Text: locale.Pick("The platform answered unexpectedly.", "Платформа ответила неожиданно.")}
	}
	if answer.Status >= 400 {
		return 0, "", &Failure{Status: statusFor(answer.Status), Text: errorText(answer.Body, refused)}
	}
	var made struct {
		Slug    string  `json:"slug"`
		Version float64 `json:"version"`
	}
	if json.Unmarshal(answer.Body, &made) != nil || made.Slug == "" {
		return 0, "", &Failure{Status: 502, Text: locale.Pick("The platform answered unexpectedly.", "Платформа ответила неожиданно.")}
	}
	return int(made.Version), made.Slug, nil
}

func statusFor(upstream int) int {
	switch upstream {
	case 400, 403, 404, 409, 410, 413, 429:
		return upstream
	}
	return 502
}

func errorText(raw []byte, fallback string) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && strings.TrimSpace(e.Error) != "" {
		return clip(e.Error, 300)
	}
	return fallback
}

func stateOf(src *Source, pending bool) State {
	if src.Trashed {
		return State{}
	}
	return State{Shared: true, Slug: src.Slug, Linked: src.Linked, Version: src.Version, Pending: pending, RefusedLine: src.RefusedLine}
}

// State is the file's state; a file nobody shared answers {Shared: false}.
func (s *Service) State(path string) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	src := s.sources[path]
	if src == nil {
		return State{}
	}
	pending := false
	if src.Linked {
		if content, fail := readFile(path); fail == nil {
			pending = hashOf(content) != src.Hash
		}
	}
	return stateOf(src, pending)
}

// Unlink freezes the document: later saves of the file are not published. The document stays as it is.
func (s *Service) Unlink(path string) (State, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	src := s.sources[path]
	if src == nil {
		return State{}, false
	}
	src.Linked = false
	src.RefusedHash, src.RefusedLine = "", 0
	delete(s.same, path)
	delete(s.fails, path)
	delete(s.retryAt, path)
	s.save()
	return stateOf(src, false), true
}

// Run watches the linked files until ctx ends. With no linked file there is nothing to look at: it waits for the
// first one to be shared.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTimer(s.cfg.Poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s.Tick()
		if !s.anyLinked() {
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			}
		}
		tick.Reset(s.cfg.Poll)
	}
}

func (s *Service) anyLinked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for _, src := range s.sources {
		if src.Linked {
			return true
		}
	}
	return false
}

// retryWait is how long a version waits after its n-th failure in a row: the debounce doubled each time, spread, and
// never longer than retryMost.
func (s *Service) retryWait(n int) time.Duration {
	wait := s.cfg.Debounce
	for i := 1; i < n && wait < retryMost; i++ {
		wait *= 2
	}
	if wait > retryMost {
		wait = retryMost
	}
	return wait + rand.N(wait/4+1)
}

// Tick looks at every linked file once: a changed one, with its last version older than the debounce, becomes a new
// version.
func (s *Service) Tick() {
	s.mu.Lock()
	s.load()
	var due []Source
	for _, src := range s.sources {
		if src.Linked && !s.busy[src.Path] && s.cfg.Now().Sub(src.PublishedAt) >= s.cfg.Debounce && !s.cfg.Now().Before(s.retryAt[src.Path]) {
			due = append(due, *src)
		}
	}
	s.mu.Unlock()
	sort.Slice(due, func(i, j int) bool { return due[i].Path < due[j].Path })
	for _, src := range due {
		s.republish(src)
	}
}

func (s *Service) republish(src Source) {
	var at stamp
	settled := false
	if info, err := os.Stat(src.Path); err == nil {
		at = stamp{size: info.Size(), mod: info.ModTime()}
		settled = time.Since(at.mod) >= stampSettled
	}
	if settled {
		s.mu.Lock()
		seen, ok := s.same[src.Path]
		s.mu.Unlock()
		if ok && seen == at {
			return
		}
	}
	content, fail := readFile(src.Path)
	if fail != nil {
		return // the file is gone or unreadable for now: the document keeps its last version
	}
	h := hashOf(content)
	if h == src.Hash || h == src.RefusedHash {
		if settled {
			s.mu.Lock()
			s.same[src.Path] = at
			s.mu.Unlock()
		}
		if h == src.Hash && src.RefusedHash != "" {
			// The secret was taken out by going back to the published text.
			s.mu.Lock()
			if cur := s.sources[src.Path]; cur != nil && cur.RefusedHash == src.RefusedHash {
				cur.RefusedHash, cur.RefusedLine = "", 0
				s.save()
			}
			s.mu.Unlock()
		}
		return
	}
	s.mu.Lock()
	if s.busy[src.Path] {
		s.mu.Unlock()
		return
	}
	s.busy[src.Path] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.busy, src.Path)
		s.mu.Unlock()
	}()
	format := FormatOf(src.Path)
	version, _, fail := s.send(titleOf(src.Path, content, format), format, content, src.Slug, src.Path, src.Conversation, locale.Pick("File saved", "Файл сохранён"))
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.sources[src.Path]
	if cur == nil || !cur.Linked {
		return
	}
	if fail != nil {
		if fail.Status == http.StatusGone {
			s.trashed(cur)
			return
		}
		if fail.Status == 422 {
			cur.RefusedHash, cur.RefusedLine = h, fail.Line
			s.save()
			return
		}
		// Any other failure is tried again, each time after a longer wait.
		s.fails[src.Path]++
		s.retryAt[src.Path] = s.cfg.Now().Add(s.retryWait(s.fails[src.Path]))
		return
	}
	delete(s.fails, src.Path)
	delete(s.retryAt, src.Path)
	cur.Hash, cur.Version, cur.PublishedAt = h, version, s.cfg.Now()
	cur.RefusedHash, cur.RefusedLine = "", 0
	s.save()
}

func (s *Service) file() string { return filepath.Join(s.cfg.DataDir, FileName) }

// load reads the registry once; the caller holds the lock.
func (s *Service) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	raw, err := os.ReadFile(s.file())
	if err != nil {
		return
	}
	var list []*Source
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, src := range list {
		if src != nil && src.Path != "" && src.Slug != "" {
			s.sources[src.Path] = src
		}
	}
}

// save writes the registry whole and atomically; the caller holds the lock.
func (s *Service) save() {
	list := make([]*Source, 0, len(s.sources))
	for _, src := range s.sources {
		list = append(list, src)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	tmp := s.file() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) != nil {
		return
	}
	if os.Rename(tmp, s.file()) != nil {
		_ = os.Remove(tmp)
	}
}
