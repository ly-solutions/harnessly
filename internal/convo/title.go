package convo

import (
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/attach"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// titleWait is how long the agent has, after the first answer, to write a title of its own before one is made for the
// chat: Claude writes its ai-title a moment after the answer, and the read of the transcript that finds it is every
// metaEvery.
const (
	titleWait     = 30 * time.Second
	titleMaxTries = 3
)

// TitleAsk is what a title is made from: texts of the chat, which are data for whoever makes it.
type TitleAsk struct {
	Provider wire.Provider
	// Model is the chat's: a chat on a backend profile is named on that profile, never on another account.
	Model *wire.Model
	// First is the person's first message, Answer what the agent said to it.
	First, Answer string
	// Now is set when a chat that has a title is asked about again, because its subject may have changed: the title it
	// has. Recent are the person's latest messages then, oldest first. A "" with no error keeps the title.
	Now    string
	Recent []string
}

// titleMemo is what the automatic titles remember of a conversation, kept in its file: without it a restart, or the
// next read of the transcript, would put an older title back.
type titleMemo struct {
	// Native is the agent's own title last seen. It is taken when it changes, not at every read.
	Native string `json:"native,omitempty"`
	// Person: the person gave that title in the agent (/rename). Nothing made here takes its place.
	Person bool `json:"person,omitempty"`
	// At is the person's latest message when the title was made or last looked at; 0 until then.
	At wire.Ms `json:"at,omitempty"`
	// LookedAt is when the chat's subject was last asked about, Looks how many times it was.
	LookedAt wire.Ms `json:"lookedAt,omitempty"`
	Looks    int     `json:"looks,omitempty"`
}

// autoTitles: the setting lets conversations be named by themselves.
func (c *conv) autoTitles() bool { return c.d.AutoTitles == nil || c.d.AutoTitles() }

// titled notes that the title now is of everything the person wrote so far.
func (c *conv) titled() {
	c.titles.At, c.titlePrompts, c.dirty = max(c.lastWroteAt, 1), 0, true
}

// nativeTitle takes the title the agent itself gave the session, when it is not the one seen before: person says it is
// the person's own word (/rename), which stands whatever the setting is. Reports whether the record changed.
func (c *conv) nativeTitle(text string, person bool) bool {
	title := titleOf(strings.TrimSpace(text))
	if title == "" || title == c.titles.Native && person == c.titles.Person {
		return false
	}
	// The agent's first title, come after the chat was named here or taken over with a name: a second change of the
	// name for the same talk.
	late := c.titles.Native == "" && !person && c.rec.TitleSource == wire.TitleFromAgent && (c.titles.At != 0 || c.rec.Origin != nil)
	c.titles.Native, c.titles.Person, c.dirty = title, person, true
	if late || !person && !c.autoTitles() {
		return false
	}
	return c.setAgentTitle(title)
}

// nameEvery is how often the name an agent keeps beside the transcript is asked for.
const nameEvery = 15 * time.Second

// watchName reads, off the actor, the name the agent keeps of the session outside the transcript (Codex's /rename). It
// is the person's: Codex names no session of its own by itself.
func (c *conv) watchName(now time.Time) {
	if c.d.SessionName == nil || c.rec.Provider != wire.ProviderCodex || c.rec.AgentSessionID == "" || c.deletedAt != 0 ||
		c.nameReading || now.Sub(c.nameAt) < nameEvery || c.asleep() {
		return
	}
	c.nameReading, c.nameAt = true, now
	name, rec := c.d.SessionName, c.rec
	c.spawn(func() any { return name(rec) }, func(r any) {
		c.nameReading = false
		if s, _ := r.(string); c.deletedAt == 0 && c.nativeTitle(s, true) {
			c.touch()
			c.flush(c.d.Clock.Now(), false)
		}
	})
}

// armTitle starts the wait for the agent's title when a turn ends in a chat still named by its first message. Only a
// turn that ended while we watched counts: a chat opened on a transcript that is over already is not named anew at
// every start of the runtime.
func (c *conv) armTitle(now time.Time) {
	if c.d.Titler == nil || c.titleTries >= titleMaxTries || !c.titleDueAt.IsZero() || c.rec.TitleSource != wire.TitleFromFirstMessage || !c.autoTitles() {
		return
	}
	if c.rec.Provider == wire.ProviderAntigravity || c.rec.Provider == wire.ProviderCodex {
		// Neither Antigravity nor Codex writes an ai-title to its transcript: name it right after the first answer.
		c.titleDueAt = now
		return
	}
	c.titleDueAt = now.Add(titleWait)
}

// watchTitle makes a title for a chat the agent wrote none for, off the actor, retrying on subsequent turns up to
// titleMaxTries if a transient failure occurs.
func (c *conv) watchTitle(now time.Time) {
	if c.titleDueAt.IsZero() || c.titling || now.Before(c.titleDueAt) || c.deletedAt != 0 {
		return
	}
	if c.rec.TitleSource != wire.TitleFromFirstMessage || !c.autoTitles() {
		c.titleDueAt, c.titleTries = time.Time{}, titleMaxTries // the agent or the person named it meanwhile
		return
	}
	if c.titles.Native != "" {
		// The agent named it while the setting was off.
		c.titleDueAt, c.titleTries = time.Time{}, titleMaxTries
		if c.setAgentTitle(c.titles.Native) {
			c.touch()
			c.flush(now, true)
		}
		return
	}
	if c.metaReading {
		// The transcript is being asked for the agent's title just now. Sooner than metaEvery: the next read would begin
		// on that very tick, and the title would wait for reads for good.
		c.titleDueAt = now.Add(metaEvery / 3)
		return
	}
	first, answer := c.firstExchange()
	if first == "" || answer == "" {
		c.titleDueAt = now.Add(titleWait) // the answer is not in the feed yet
		return
	}
	c.titling = true
	titler, ask := c.d.Titler, TitleAsk{Provider: c.rec.Provider, Model: c.rec.Model, First: first, Answer: answer}
	c.spawn(func() any {
		t, err := titler(ask)
		if err != nil {
			c.d.Log.Warn("chat title not made", "conv", c.rec.ID, "err", err)
			return ""
		}
		return t
	}, func(r any) {
		c.titling, c.titleDueAt = false, time.Time{}
		c.titleTries++
		t, _ := r.(string)
		now := c.d.Clock.Now()
		// The agent's own title, or a rename, may have come while the title was being made: then it is not needed.
		if c.rec.TitleSource == wire.TitleFromFirstMessage && c.setAgentTitle(t) {
			c.titleTries = titleMaxTries
			c.titled()
			c.touch()
			c.flush(now, true)
		}
	})
}

// retitleWait is how long a «name it anew» holds its answer for the title: a cheap model answers in a few seconds, and
// a slower one is answered as accepted, the title coming with the record when it is made.
const retitleWait = 8 * time.Second

// retitleDone is what the model made, or why it did not.
type retitleDone struct {
	title string
	err   error
}

// retitle names the conversation anew from its first message and the agent's latest answer, whatever named it before.
// The answer is the title's when it comes in time.
func (c *conv) retitle(finish func(wire.CmdResult), now time.Time) {
	c.mark, c.markConvs = 0, 0
	if c.deletedAt != 0 {
		finish(wire.Refused(wire.RefuseNotFound))
		return
	}
	if c.d.Titler == nil {
		finish(wire.Refused(wire.RefuseUnsupported))
		return
	}
	if c.titling {
		finish(wire.Refused(wire.RefuseConflict))
		return
	}
	first, answer := c.firstExchange()
	if latest := c.latestAnswer(); latest != "" {
		answer = latest
	}
	if first == "" || answer == "" {
		finish(wire.Refused(wire.RefuseBadRequest)) // nothing to name it from yet
		return
	}
	c.titling = true
	titler, ask := c.d.Titler, TitleAsk{Provider: c.rec.Provider, Model: c.rec.Model, First: first, Answer: answer}
	made := make(chan retitleDone, 1)
	safego.Go("convo title", func() {
		t, err := titler(ask)
		made <- retitleDone{t, err}
	})
	apply := func(r retitleDone) bool {
		c.titling = false
		if r.err != nil || strings.TrimSpace(r.title) == "" {
			if r.err != nil {
				c.d.Log.Warn("chat title not made", "conv", c.rec.ID, "err", r.err)
			}
			return false
		}
		c.rec.Title, c.rec.TitleSource = titleOf(r.title), wire.TitleFromAgent
		c.titles.Person = false // they asked for another
		c.titled()
		c.touch()
		c.flush(c.d.Clock.Now(), true)
		return true
	}
	c.spawn(func() any {
		select {
		case r := <-made:
			return r
		case <-time.After(retitleWait):
			return nil
		}
	}, func(v any) {
		if r, ok := v.(retitleDone); ok {
			if !apply(r) {
				finish(wire.Refused(wire.RefuseInternal))
				return
			}
			finish(c.recResult(c.d.Clock.Now()))
			return
		}
		// Slow: the person has the answer, the title follows on the record.
		finish(c.recResult(c.d.Clock.Now()))
		c.spawn(func() any { return <-made }, func(v any) {
			if r, ok := v.(retitleDone); ok {
				apply(r)
			}
		})
	})
}

// latestAnswer is the last thing the agent said in the chat.
func (c *conv) latestAnswer() string {
	_, entries, _ := c.fd.Snapshot(1 << 20)
	answer := ""
	for _, e := range entries {
		if e.T == wire.EntrySay {
			if md := strings.TrimSpace(e.MD); md != "" {
				answer = md
			}
		}
	}
	return answer
}

// firstExchange is the first message of the chat and the first thing the agent said back.
func (c *conv) firstExchange() (message, answer string) {
	_, entries, _ := c.fd.Snapshot(1 << 20)
	for _, e := range entries {
		switch {
		case e.T == wire.EntryUser && message == "":
			// The places attached to it are not what the chat is about.
			message = strings.TrimSpace(attach.Strip(e.Text))
		case e.T == wire.EntrySay && message != "" && answer == "":
			answer = strings.TrimSpace(e.MD)
		}
	}
	return message, answer
}
