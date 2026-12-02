// Package assistant keeps the voice assistant's talk (docs/voice-assistant.md): one pinned conversation of
// the person's per machine data folder, the agent chats the assistant has under its control and the one in focus.
// The voice and the screen both write here through the runtime's routes; every change grows Rev, and a subscriber
// is told so the other tab or the voice re-reads.
//
// The whole talk is one small JSON file (<data>/assistant/talk.json), written whole and atomically: a crash leaves
// the old talk or the new one, never half of one.
package assistant

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Limits. Lines past MaxLines are dropped oldest first; a talk is a feed, not an archive. The text limits keep one
// bad caller (or a runaway agent reply written as a line) from making the file and every GET huge.
const (
	MaxLines   = 2000
	PageLines  = 300 // what GET returns without ?before
	MaxText    = 4000
	MaxDetail  = 20000
	MaxTitle   = 200
	MaxConvLen = 200
	MaxChats   = 100
	MaxBatch   = 50
)

// Roles of a line.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleEvent     = "event"
)

var kinds = map[string]bool{
	"created": true, "sent": true, "focused": true, "stopped": true, "done": true, "asked": true, "failed": true, "note": true,
}

// Line is one thing in the feed: what was said, or what the assistant did (role "event").
type Line struct {
	ID   string `json:"id"`
	At   int64  `json:"at"`
	Role string `json:"role"`
	Text string `json:"text"`
	Kind string `json:"kind,omitempty"`
	// Chat is the chat an event is about; Detail is its long part (the prompt sent to an agent), folded in the feed.
	Chat   string `json:"chat,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// NewLine is a line before it has an id and a time.
type NewLine struct {
	Role   string `json:"role"`
	Text   string `json:"text"`
	Kind   string `json:"kind,omitempty"`
	Chat   string `json:"chat,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Followed is a chat under the assistant's control.
type Followed struct {
	Conv  string `json:"conv"`
	Title string `json:"title"`
	Since int64  `json:"since"`
}

// Talk is the whole state.
type Talk struct {
	Rev   int64      `json:"rev"`
	Focus *string    `json:"focus"`
	Chats []Followed `json:"chats"`
	Lines []Line     `json:"lines"`
}

// Error is a refusal of bad input; the routes answer it with 400.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func bad(msg string) error { return &Error{Msg: msg} }

// IsBadInput says whether err is the caller's fault.
func IsBadInput(err error) bool {
	var e *Error
	return errors.As(err, &e)
}

// Service is the talk of one data folder.
type Service struct {
	mu   sync.Mutex
	path string
	talk Talk
	subs map[int]chan int64
	next int
	now  func() time.Time
}

// New opens the talk kept in dir (made on the first write). A talk file that cannot be read starts an empty talk:
// the voice must work, and the lines are a convenience, not the person's data.
func New(dir string) *Service {
	s := &Service{path: filepath.Join(dir, "talk.json"), subs: map[int]chan int64{}, now: time.Now}
	if raw, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(raw, &s.talk)
	}
	if s.talk.Chats == nil {
		s.talk.Chats = []Followed{}
	}
	if s.talk.Lines == nil {
		s.talk.Lines = []Line{}
	}
	if len(s.talk.Lines) > MaxLines {
		s.talk.Lines = s.talk.Lines[len(s.talk.Lines)-MaxLines:]
	}
	return s
}

func (t Talk) clone() Talk {
	c := t
	c.Chats = append([]Followed{}, t.Chats...)
	c.Lines = append([]Line{}, t.Lines...)
	if t.Focus != nil {
		f := *t.Focus
		c.Focus = &f
	}
	return c
}

// Get is the talk: the last PageLines lines, or the PageLines before the line `before` (none when it is not there
// any more: nothing older is kept).
func (s *Service) Get(before string) Talk {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.talk.clone()
	lines := t.Lines
	if before != "" {
		end := 0
		for i, l := range lines {
			if l.ID == before {
				end = i
				break
			}
		}
		lines = lines[:end]
	}
	if len(lines) > PageLines {
		lines = lines[len(lines)-PageLines:]
	}
	t.Lines = lines
	return t
}

// mutate applies fn to a copy and, when it changed something, grows Rev, writes the file and only then keeps the
// copy: a failed write leaves the talk as it was.
func (s *Service) mutate(fn func(t *Talk) (bool, error)) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.talk.clone()
	changed, err := fn(&c)
	if err != nil {
		return s.talk.Rev, err
	}
	if !changed {
		return s.talk.Rev, nil
	}
	c.Rev++
	if err := s.save(c); err != nil {
		return s.talk.Rev, err
	}
	s.talk = c
	for _, ch := range s.subs {
		select { // a slow subscriber keeps only the newest rev
		case <-ch:
		default:
		}
		ch <- c.Rev
	}
	return c.Rev, nil
}

// save writes the file through a temp file of the same folder, so the rename is atomic.
func (s *Service) save(t Talk) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".talk-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(raw)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Append adds lines at the end, giving each an id and the time.
func (s *Service) Append(in []NewLine) ([]Line, int64, error) {
	if len(in) == 0 || len(in) > MaxBatch {
		return nil, 0, bad("lines: 1 to 50 per call")
	}
	checked := make([]NewLine, len(in))
	for i, l := range in {
		c, err := checkLine(l)
		if err != nil {
			return nil, 0, err
		}
		checked[i] = c
	}
	var added []Line
	rev, err := s.mutate(func(t *Talk) (bool, error) {
		at := s.now().UnixMilli()
		for _, l := range checked {
			id, err := newID()
			if err != nil {
				return false, err
			}
			ln := Line{ID: id, At: at, Role: l.Role, Text: l.Text, Kind: l.Kind, Chat: l.Chat, Detail: l.Detail}
			t.Lines = append(t.Lines, ln)
			added = append(added, ln)
		}
		if n := len(t.Lines); n > MaxLines {
			t.Lines = append([]Line{}, t.Lines[n-MaxLines:]...)
		}
		return true, nil
	})
	if err != nil {
		return nil, 0, err
	}
	return added, rev, nil
}

func checkLine(l NewLine) (NewLine, error) {
	if l.Role != RoleUser && l.Role != RoleAssistant && l.Role != RoleEvent {
		return l, bad("role: user, assistant or event")
	}
	if l.Kind != "" && !kinds[l.Kind] {
		return l, bad("kind: unknown")
	}
	l.Text = strings.TrimSpace(l.Text)
	if l.Text == "" {
		return l, bad("text is empty")
	}
	l.Text = clip(l.Text, MaxText)
	l.Detail = clip(strings.TrimSpace(l.Detail), MaxDetail)
	l.Chat = strings.TrimSpace(l.Chat)
	if utf8.RuneCountInString(l.Chat) > MaxConvLen {
		return l, bad("chat: too long")
	}
	return l, nil
}

// Clear drops the history; the chats and the focus stay.
func (s *Service) Clear() (int64, error) {
	return s.mutate(func(t *Talk) (bool, error) {
		if len(t.Lines) == 0 {
			return false, nil
		}
		t.Lines = []Line{}
		return true, nil
	})
}

func checkConv(conv string) (string, error) {
	conv = strings.TrimSpace(conv)
	if conv == "" || utf8.RuneCountInString(conv) > MaxConvLen {
		return "", bad("conv: 1 to 200 characters")
	}
	return conv, nil
}

func (t *Talk) index(conv string) int {
	for i, c := range t.Chats {
		if c.Conv == conv {
			return i
		}
	}
	return -1
}

// follow takes conv under control, or renames it; a known chat with the same title is no change.
func (s *Service) follow(t *Talk, conv, title string) (bool, error) {
	title = clip(strings.TrimSpace(title), MaxTitle)
	if i := t.index(conv); i >= 0 {
		if title == "" || t.Chats[i].Title == title {
			return false, nil
		}
		t.Chats[i].Title = title
		return true, nil
	}
	if len(t.Chats) >= MaxChats {
		return false, bad("too many chats under control")
	}
	t.Chats = append(t.Chats, Followed{Conv: conv, Title: title, Since: s.now().UnixMilli()})
	return true, nil
}

// Follow takes a chat under the assistant's control (idempotent; a new title renames it).
func (s *Service) Follow(conv, title string) (int64, error) {
	conv, err := checkConv(conv)
	if err != nil {
		return 0, err
	}
	return s.mutate(func(t *Talk) (bool, error) { return s.follow(t, conv, title) })
}

// Unfollow lets a chat go; the focus is cleared when it was the chat.
func (s *Service) Unfollow(conv string) (int64, error) {
	conv, err := checkConv(conv)
	if err != nil {
		return 0, err
	}
	return s.mutate(func(t *Talk) (bool, error) {
		changed := false
		if i := t.index(conv); i >= 0 {
			t.Chats = append(t.Chats[:i], t.Chats[i+1:]...)
			changed = true
		}
		if t.Focus != nil && *t.Focus == conv {
			t.Focus = nil
			changed = true
		}
		return changed, nil
	})
}

// SetFocus makes conv the chat in focus; a chat not under control is taken under control by it. "" clears it.
func (s *Service) SetFocus(conv string) (int64, error) {
	conv = strings.TrimSpace(conv)
	if conv != "" {
		var err error
		if conv, err = checkConv(conv); err != nil {
			return 0, err
		}
	}
	return s.mutate(func(t *Talk) (bool, error) {
		if conv == "" {
			if t.Focus == nil {
				return false, nil
			}
			t.Focus = nil
			return true, nil
		}
		changed, err := s.follow(t, conv, "")
		if err != nil {
			return false, err
		}
		if t.Focus == nil || *t.Focus != conv {
			t.Focus = &conv
			changed = true
		}
		return changed, nil
	})
}

// Subscribe returns a channel of revs, one per change (a slow reader gets the newest only), and the stop.
func (s *Service) Subscribe() (<-chan int64, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan int64, 1)
	id := s.next
	s.next++
	s.subs[id] = ch
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}
}

func newID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "l" + hex.EncodeToString(b[:]), nil
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
