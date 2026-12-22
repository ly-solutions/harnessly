package feed

import (
	"strings"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// hookFailedCode is the notice of a hook of the person's that failed while the agent went on: its detail is the hook's
// name («PreToolUse:Bash») and, from the second line, what it printed.
const hookFailedCode = "hook-failed"

// hookFailed adds the notice once per hook in a turn: one that fails on every call would bury the turn's work.
func (b *builder) hookFailed(s *step, e wire.Entry, offset int64) {
	hook, _, _ := strings.Cut(*e.Detail, "\n")
	if t := b.cur(); t != nil {
		for _, id := range t.entries {
			i, ok := b.byID[id]
			if !ok || b.entries[i].Code != hookFailedCode || b.entries[i].Detail == nil || b.entries[i].ID == e.ID {
				continue
			}
			if said, _, _ := strings.Cut(*b.entries[i].Detail, "\n"); said == hook {
				return
			}
		}
	}
	b.push(s, e, offset)
}

// lastSaid is the last entry of a turn that is the agent's: a Stop hook that failed after the agent's refusal must not
// hide how the turn ended.
func (f *Feed) lastSaid(t *turn) (wire.Entry, bool) {
	for i := len(t.entries) - 1; i >= 0; i-- {
		e, ok := f.Entry(t.entries[i])
		if !ok {
			return wire.Entry{}, false
		}
		if e.T != wire.EntryNotice || e.Code != hookFailedCode {
			return e, true
		}
	}
	return wire.Entry{}, false
}
