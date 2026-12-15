package design

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// What the open previews of designs report and are told, in memory: the live log a page's script writes (errors,
// long tasks, slow loads, read by agents), what each page shows, and the commands an agent sends to the open pages.

// LiveLogEntry is one report of a page.
type LiveLogEntry struct {
	At      int64  `json:"at"`
	Kind    string `json:"kind"`
	Page    string `json:"page"`
	Message string `json:"message"`
}

// DesignState is what a page last said it shows.
type DesignState struct {
	At    int64 `json:"at"`
	State any   `json:"state"`
}

// Control is a command for the open pages of a design.
type Control struct {
	Board string          `json:"board,omitempty"`
	View  string          `json:"view,omitempty"`
	Panel string          `json:"panel,omitempty"`
	Props *jsvalue.Object `json:"props,omitempty"`
}

type liveState struct {
	mu        sync.Mutex
	logs      map[string][]LiveLogEntry
	states    map[string]DesignState
	listeners map[string]map[int]func(Control)
	next      int
	// pending is a command for a design no page showed when it came: the page that opens it within
	// PendingControlFor gets it, once.
	pending map[string]pendingControl
}

type pendingControl struct {
	c  Control
	at time.Time
}

// PendingControlFor is how long a command waits for a page of its design; PendingControlDelay lets the page that
// came list its boards before it is told which to show.
const (
	PendingControlFor   = 10 * time.Minute
	PendingControlDelay = 1500 * time.Millisecond
)

func (s *liveState) init() {
	s.logs = map[string][]LiveLogEntry{}
	s.states = map[string]DesignState{}
	s.listeners = map[string]map[int]func(Control){}
	s.pending = map[string]pendingControl{}
}

// QueueControl keeps a command for the next page of the design that opens (the pane asked to show it a moment ago).
func (l *Library) QueueControl(ref string, c Control) {
	s := &l.live
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = map[string]pendingControl{}
	}
	now := time.Now()
	for key, pending := range s.pending {
		if now.Sub(pending.at) >= PendingControlFor {
			delete(s.pending, key)
		}
	}
	s.pending[ref] = pendingControl{c: c, at: now}
}

var liveLogKinds = map[string]bool{"error": true, "rejection": true, "longtask": true, "slow": true}

var liveControls = regexp.MustCompile("[\x00-\x08\x0b-\x1f\x7f]+")

func clipLive(v *string) string {
	if v == nil {
		return ""
	}
	return jscompat.Slice(liveControls.ReplaceAllString(*v, " "), 600)
}

// nowMs is the clock of the library's records; tests set it.
var nowMs = func() int64 { return time.Now().UnixMilli() }

// RecordLiveLog keeps a page's report: the newest 200 of each design.
func (l *Library) RecordLiveLog(artifact string, kind, page, message *string) bool {
	if kind == nil || !liveLogKinds[*kind] || message == nil || *message == "" {
		return false
	}
	s := &l.live
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := append(s.logs[artifact], LiveLogEntry{At: nowMs(), Kind: *kind, Page: clipLive(page), Message: clipLive(message)})
	if len(entries) > 200 {
		entries = append([]LiveLogEntry{}, entries[len(entries)-200:]...)
	}
	s.logs[artifact] = entries
	return true
}

func (l *Library) LiveLog(artifact string) []LiveLogEntry {
	s := &l.live
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]LiveLogEntry{}, s.logs[artifact]...)
}

const stateMax = 64 << 10

// RecordState keeps what a page says it shows (JSON of at most stateMax).
func (l *Library) RecordState(ref string, raw *string) bool {
	return l.recordPageState([]string{ref}, raw)
}

func (l *Library) recordPageState(keys []string, raw *string) bool {
	if raw == nil || *raw == "" || len(*raw) > stateMax {
		return false
	}
	v, err := jsvalue.Parse([]byte(*raw))
	if err != nil {
		return false
	}
	s := &l.live
	s.mu.Lock()
	defer s.mu.Unlock()
	st := DesignState{At: nowMs(), State: v}
	for i, key := range keys {
		if i == 0 || len(s.listeners[key]) > 0 {
			s.states[key] = st
		}
	}
	return true
}

// State is nil before any page of the design reported.
func (l *Library) State(ref string) *DesignState {
	s := &l.live
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[ref]
	if !ok {
		return nil
	}
	return &st
}

var controlPanels = map[string]bool{"show": true, "hide": true, "fold": true, "unfold": true}

// ParseControl keeps only the known fields of the known shapes of an agent's command; nil when nothing is left.
func ParseControl(raw any) *Control {
	in, ok := raw.(*jsvalue.Object)
	if !ok {
		return nil
	}
	c := &Control{}
	if b, ok := get(in, "board").(string); ok && b != "" {
		c.Board = jscompat.Slice(b, 300)
	}
	if v, ok := get(in, "view").(string); ok && (v == "desktop" || v == "phone") {
		c.View = v
	}
	if p, ok := get(in, "panel").(string); ok && controlPanels[p] {
		c.Panel = p
	}
	if props := in.Object("props"); props != nil {
		out := jsvalue.NewObject()
		keys := props.Keys()
		if len(keys) > 40 {
			keys = keys[:40]
		}
		for _, k := range keys {
			switch v := get(props, k).(type) {
			case string, float64, bool:
				out.Set(jscompat.Slice(k, 80), v)
			}
		}
		if out.Len() > 0 {
			c.Props = out
		}
	}
	if c.Board == "" && c.View == "" && c.Panel == "" && c.Props == nil {
		return nil
	}
	return c
}

// Project changes are shared. A pane subscribes separately to commands
// addressed to its chat and to its current board within that chat.
func controlKey(ref, chat, board string) string {
	if chat == "" {
		return ref
	}
	return ref + "\x00" + chat + "\x00" + board
}

func controlKeys(ref, chat, board string) []string {
	keys := []string{ref}
	if sessionRe.MatchString(chat) {
		keys = append(keys, controlKey(ref, chat, ""))
		if board != "" && len(board) <= 1024 {
			keys = append(keys, controlKey(ref, chat, board))
		}
	}
	return keys
}

// OnControl hears the commands for a design's pages until the returned func is called.
func (l *Library) OnControl(ref string, fn func(Control)) func() {
	s := &l.live
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	id := s.next
	if s.listeners[ref] == nil {
		s.listeners[ref] = map[int]func(Control){}
	}
	s.listeners[ref][id] = fn
	if p, ok := s.pending[ref]; ok {
		delete(s.pending, ref)
		if time.Since(p.at) < PendingControlFor {
			time.AfterFunc(PendingControlDelay, func() {
				s.mu.Lock()
				_, still := s.listeners[ref][id]
				s.mu.Unlock()
				if still {
					fn(p.c)
				}
			})
		}
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.listeners[ref], id)
		if len(s.listeners[ref]) == 0 {
			delete(s.listeners, ref)
			if strings.ContainsRune(ref, 0) {
				delete(s.states, ref)
			}
		}
	}
}

// SendControl sends a command to every open page of the design; the number of pages it reached.
func (l *Library) SendControl(ref string, c Control) int {
	s := &l.live
	s.mu.Lock()
	fns := make([]func(Control), 0, len(s.listeners[ref]))
	for _, fn := range s.listeners[ref] {
		fns = append(fns, fn)
	}
	s.mu.Unlock()
	for _, fn := range fns {
		fn(c)
	}
	return len(fns)
}

// controlJSON is a command as the page reads it: the fields in the order the command was built.
func controlJSON(c Control) []byte {
	o := jsvalue.NewObject()
	if c.Board != "" {
		o.Set("board", c.Board)
	}
	if c.View != "" {
		o.Set("view", c.View)
	}
	if c.Panel != "" {
		o.Set("panel", c.Panel)
	}
	if c.Props != nil {
		o.Set("props", c.Props)
	}
	return jsvalue.Stringify(o, "")
}

// HasPages says whether a page of the design is open now (it hears the agents' commands).
func (l *Library) HasPages(ref string) bool {
	s := &l.live
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.listeners[ref]) > 0
}

// The wait for the person's page to say what it shows after a command.
const (
	confirmWait = 4 * time.Second
	confirmLook = 100 * time.Millisecond
)

// ConfirmControl waits until a page reports, after since, that it shows the settings of a command. answered is whether
// any page reported at all; notSet are the settings no report has at the asked value.
func (l *Library) ConfirmControl(ref string, c Control, since int64) (answered bool, notSet []string) {
	for end := time.Now().Add(confirmWait); ; time.Sleep(confirmLook) {
		if st := l.State(ref); st != nil && st.At > since {
			if c.Panel == "show" && !visibleBoard(st.State, ref) {
				continue
			}
			answered = true
			notSet = settingsMissing(st.State, c.Props)
			if len(notSet) == 0 {
				return true, nil
			}
		}
		if time.Now().After(end) {
			return answered, notSet
		}
	}
}

// Only a fresh report from the requested visible board can confirm a show.
func visibleBoard(state any, key string) bool {
	o, ok := state.(*jsvalue.Object)
	if !ok {
		return false
	}
	open, _ := o.Get("open")
	if open != true {
		return false
	}
	board := o.Object("board")
	if board == nil || board.String("path") == "" {
		return false
	}
	parts := strings.Split(key, "\x00")
	return len(parts) < 3 || parts[2] == "" || board.String("path") == parts[2]
}

func settingsMissing(state any, props *jsvalue.Object) []string {
	if props == nil {
		return nil
	}
	var shown struct {
		Controls []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"controls"`
		Rest string `json:"rest"`
	}
	if json.Unmarshal(jsvalue.Stringify(state, ""), &shown) != nil {
		return props.Keys()
	}
	has := map[string]string{}
	for _, v := range shown.Controls {
		has[v.Name] = jscompat.String(v.Value)
	}
	var out []string
	for _, k := range props.Keys() {
		v, ok := has[k]
		// A short report names only the settings that differ from the board's own.
		if ok && v != jscompat.String(get(props, k)) || !ok && shown.Rest == "" {
			out = append(out, k)
		}
	}
	return out
}
