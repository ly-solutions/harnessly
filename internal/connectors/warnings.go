package connectors

import (
	"sort"
	"strings"
	"sync"
)

// A source may have several things to tell at once (a calendar not read, notes not taken) while a connection shows one
// warning: WarnOf and Unwarn keep them by kind, so a condition that is over takes back only its own words. A warning
// new to this process also gets a line in the developer trace.
var warnedBy = struct {
	sync.Mutex
	by     map[string]map[string]string // connection → kind → text
	synced map[string]bool              // connections whose kept warning this process has spoken over
}{by: map[string]map[string]string{}, synced: map[string]bool{}}

// WarnOf tells the person (and the trace) that something of this kind was not read or not kept.
func WarnOf(in Instance, kind, msg string, data map[string]any) {
	warnedBy.Lock()
	m := warnedBy.by[in.ID]
	if m == nil {
		m = map[string]string{}
		warnedBy.by[in.ID] = m
	}
	same := m[kind] == msg
	m[kind] = msg
	warnedBy.synced[in.ID] = true
	text := joinWarnings(m)
	warnedBy.Unlock()
	if same {
		return
	}
	Trace.Add(in.ID, "source", TraceWarn, msg, data)
	if in.Warn != nil {
		in.Warn(text)
	}
}

// Unwarn takes back the warning of this kind. The first call of a process also takes back what the source said before
// a restart: what still holds is said again.
func Unwarn(in Instance, kind string) {
	warnedBy.Lock()
	m := warnedBy.by[in.ID]
	_, had := m[kind]
	first := !warnedBy.synced[in.ID]
	if !had && !first {
		warnedBy.Unlock()
		return
	}
	delete(m, kind)
	warnedBy.synced[in.ID] = true
	text := joinWarnings(m)
	warnedBy.Unlock()
	if in.Warn != nil {
		in.Warn(text)
	}
}

func joinWarnings(m map[string]string) string {
	parts := make([]string, 0, len(m))
	for _, v := range m {
		parts = append(parts, v)
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}
