package convo

import (
	"bytes"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/attach"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/msgindex"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/transcript"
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
	// Ignored marks a prompt preview or a name explicitly replaced by retitle.
	// Remember it so reading the same session again cannot put the old name back.
	Ignored bool `json:"ignored,omitempty"`
	// A restored Codex index can predate the /rename we already saw. Keep the
	// newest dated row across parking and restarts, scoped to its session.
	IndexSession string    `json:"indexSession,omitempty"`
	IndexAt      time.Time `json:"indexAt,omitzero"`
	// If even a bounded read of the head did not identify the first prompt,
	// wait for the person to page back or for the name to change.
	deferredName string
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

// A chat can be opened empty. Give its first prompt the same treatment as
// conversation.create with first, including prompts typed directly in the terminal.
func (c *conv) firstTitle(text string) {
	if c.rec.TitleSource != wire.TitleFromFirstMessage || c.rec.Title != "" {
		return
	}
	if title := ruleTitle(firstMessageTitle(attach.Strip(text))); title != "" {
		c.rec.Title = title
		c.touch()
	}
}

// titleResult publishes exactly one upsert and hands the new title to the store
// before answering. A different command may have run while a retitle was away.
func (c *conv) titleResult(now time.Time) wire.CmdResult {
	c.markConvs = 0
	result := c.recResult(now)
	c.save(now, true)
	return result
}

// The session index has no provenance field. Only recognise a whole prompt or
// one of its known previews, never an arbitrary prefix the person might have typed.
func codexPromptTitle(name, prompt string) bool {
	raw := prompt
	name, prompt = strings.TrimSpace(name), strings.TrimSpace(prompt)
	if name == "" || prompt == "" {
		return false
	}
	if name == prompt || name == titleOf(prompt) || name == strings.TrimSpace(jscompat.Slice(raw, 80)) {
		return true
	}
	// Thread previews are 60 characters; the legacy hook takes 80 UTF-16 units.
	flat := strings.Join(strings.Fields(prompt), " ")
	for _, s := range []string{prompt, flat} {
		for _, n := range []int{60, 80} {
			preview := strings.TrimSpace(cutRunes(s, n))
			// Some versions count the ellipsis as the last character of the preview.
			ellipsized := preview != s && (name == preview+"…" ||
				name == strings.TrimSpace(cutRunes(s, n-1))+"…" ||
				name == strings.TrimSpace(jscompat.Slice(s, n-1))+"…")
			if name == preview || name == strings.TrimSpace(jscompat.Slice(s, n)) || ellipsized {
				return true
			}
		}
	}
	return false
}

func (c *conv) codexPreview(name string) bool {
	if c.rec.TitleSource == wire.TitleFromFirstMessage && name == c.rec.Title {
		return true
	}
	if c.fd.HasOlderEntries() {
		return false
	}
	var first string
	c.fd.Held(func(e wire.Entry) {
		if first == "" && e.T == wire.EntryUser {
			first = strings.TrimSpace(attach.Strip(e.Text))
		}
	})
	return codexPromptTitle(name, first)
}

// Called off the actor only for an unseen name in a long conversation. Never
// read the whole rollout or treat a clipped line as a complete first message.
func codexFirstPrompt(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const maxHead = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxHead+1))
	if err != nil {
		return ""
	}
	if len(raw) > maxHead {
		raw = raw[:bytes.LastIndexByte(raw[:maxHead], '\n')+1]
	}
	for _, entry := range transcript.ParseCodexContent(string(raw), transcript.CodexOptions{}) {
		if entry.String("type") == "user-message" {
			return strings.TrimSpace(attach.Strip(entry.String("text")))
		}
	}
	return ""
}

// nativeTitle takes the title the agent itself gave the session, when it is not the one seen before: person says it is
// the person's own word (/rename), which stands whatever the setting is. Reports whether the record changed.
func (c *conv) nativeTitle(text string, person bool) bool {
	return c.applyNativeTitle(text, person, "")
}

func (c *conv) applyNativeTitle(text string, person bool, first string) bool {
	title := titleOf(strings.TrimSpace(text))
	if title == "" || title == c.titles.Native && (c.titles.Ignored || person == c.titles.Person) {
		return false
	}
	if c.titles.Person && !person {
		return false
	}
	// The name may have arrived after the feed was released. Without its first
	// prompt we cannot tell an index preview from /rename. A later poll can.
	if c.rec.Provider == wire.ProviderCodex && c.fd.Released() {
		return false
	}
	if c.rec.TitleSource == wire.TitleFromUser {
		// Remember what was underneath the manual name, without pinning a
		// native name we did not apply. Explicit retitle may replace the manual one.
		c.titles.Native, c.titles.Person, c.titles.Ignored, c.dirty = title, false, true, true
		return false
	}
	if c.rec.Provider == wire.ProviderCodex && c.fd.HasOlderEntries() && first == "" {
		return false
	}
	if c.rec.Provider == wire.ProviderCodex && (codexPromptTitle(title, first) || c.codexPreview(title)) {
		if !c.titles.Person {
			c.titles.Native, c.titles.Ignored, c.dirty = title, true, true
		}
		return false
	}
	if c.titles.Native == "" && !person && len(c.legs) > 0 {
		// An agent the chat was moved to names its session after the words that handed it the chat.
		c.titles.Native, c.titles.Person, c.titles.Ignored, c.dirty = title, false, true, true
		return false
	}
	// The agent's first title, come after the chat was named here or taken over with a name: a second change of the
	// name for the same talk.
	late := c.titles.Native == "" && !person && c.rec.TitleSource == wire.TitleFromAgent && (c.titles.At != 0 || c.rec.Origin != nil)
	c.titles.Native, c.titles.Person, c.titles.Ignored, c.dirty = title, person, false, true
	if late || !person && !c.autoTitles() {
		return false
	}
	if person {
		c.titleEdits++
		if c.lastWroteAt != 0 {
			c.titled()
		}
	}
	return c.setAgentTitle(title)
}

// Codex also writes an automatic session name into the same index as
// /rename. Match the complete prompt or a truncated preview, never just
// a few common opening words of a different name.
func promptTitle(title, prompt string) bool {
	title = strings.Join(strings.Fields(title), " ")
	prompt = strings.Join(strings.Fields(prompt), " ")
	if title == "" || prompt == "" {
		return false
	}
	if title == prompt {
		return true
	}
	prefix := strings.TrimSpace(strings.TrimSuffix(title, "…"))
	return prefix != "" && strings.HasPrefix(prompt, prefix) && (strings.HasSuffix(title, "…") || len([]rune(title)) == 80)
}

// Recover old records on use, without waking every parked chat on restart.
// Only replace an agent label when the transcript confirms its provenance.
func (c *conv) recoverPromptTitle() {
	if c.rec.TitleSource != wire.TitleFromAgent || c.titles.At != 0 || c.rec.Origin != nil || c.rec.Test || c.fd == nil {
		return
	}
	first, _ := c.firstExchange()
	if first == "" {
		return
	}
	if c.titles.Person && (c.rec.Provider != wire.ProviderCodex || !promptTitle(c.titles.Native, first)) {
		return
	}
	matches := c.rec.Title == "" || promptTitle(c.rec.Title, first)
	if !matches && c.rec.Provider == wire.ProviderCodex {
		_, recent := c.personWords(0)
		if len(recent) == 0 {
			for _, doc := range c.archivedTitleMessages() {
				if doc.Role == msgindex.RoleUser {
					recent = append(recent, doc.Text)
				}
			}
		}
		for _, msg := range recent {
			if promptTitle(c.rec.Title, msg) {
				matches = true
				break
			}
		}
	}
	if !matches {
		return
	}
	c.titles.Native, c.titles.Person = "", false
	c.rec.Title, c.rec.TitleSource = ruleTitle(firstMessageTitle(first)), wire.TitleFromFirstMessage
	c.touch()
}

func greetingOnly(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for greetingRE.MatchString(s) {
		s = strings.TrimSpace(greetingRE.ReplaceAllString(s, ""))
	}
	return s == ""
}

// nameEvery is how often the name an agent keeps beside the transcript is asked for.
const nameEvery = 15 * time.Second

// watchName reads, off the actor, the name the agent keeps of the session outside the transcript (Codex's /rename). It
// can also be the automatic preview of the first message.
func (c *conv) watchName(now time.Time) {
	if c.d.SessionName == nil || c.rec.Provider != wire.ProviderCodex || c.rec.AgentSessionID == "" || c.deletedAt != 0 ||
		c.nameReading || now.Sub(c.nameAt) < nameEvery || c.asleep() || c.fd.Released() {
		return
	}
	c.nameReading, c.nameAt = true, now
	name, rec := c.d.SessionName, c.rec
	truncated, known, deferred := c.fd.HasOlderEntries(), c.titles.Native, c.titles.deferredName
	type reading struct {
		text  string
		at    time.Time
		first string
	}
	c.spawn(func() any {
		text, at := name(rec)
		result := reading{text: text, at: at}
		if title := titleOf(strings.TrimSpace(text)); truncated && title != "" && title != known && title != deferred {
			result.first = codexFirstPrompt(rec.TranscriptPath)
		}
		return result
	}, func(r any) {
		c.nameReading = false
		got, ok := r.(reading)
		if !ok || c.deletedAt != 0 || c.fd == nil || c.fd.Released() || c.rec.AgentSessionID != rec.AgentSessionID || c.rec.TranscriptPath != rec.TranscriptPath {
			return
		}
		same := c.titles.IndexSession == rec.AgentSessionID
		if same && got.at.Before(c.titles.IndexAt) {
			return
		}
		if !got.at.IsZero() && (!same || got.at.After(c.titles.IndexAt)) {
			c.titles.IndexSession, c.titles.IndexAt, c.dirty = rec.AgentSessionID, got.at, true
		}
		if truncated && c.fd.HasOlderEntries() && got.first == "" {
			c.titles.deferredName = titleOf(strings.TrimSpace(got.text))
		} else {
			c.titles.deferredName = ""
		}
		if c.applyNativeTitle(got.text, true, got.first) {
			c.titleResult(c.d.Clock.Now())
		}
	})
}

// armTitle runs on a live turn or the first opening of an old chat. A
// restart alone never schedules a burst of model calls.
func (c *conv) armTitle(now time.Time) {
	if c.d.Titler == nil || c.titleTries >= titleMaxTries || !c.titleDueAt.IsZero() || !c.autoTitles() || c.deletedAt != 0 || c.rec.Test {
		return
	}
	c.recoverPromptTitle()
	// Older runtimes marked a session preview as /rename. Repair it only on a
	// live turn with matching prompt evidence, never by scanning idle chats at startup.
	if c.rec.Origin == nil && c.fd != nil && c.rec.Provider == wire.ProviderCodex && c.rec.TitleSource == wire.TitleFromAgent && c.titles.At == 0 &&
		(c.titles.Native == "" || c.titles.Person && c.titles.Native == c.rec.Title) && c.codexPreview(c.rec.Title) {
		c.titles.Person, c.titles.Ignored = false, c.titles.Native != ""
		c.rec.TitleSource = wire.TitleFromFirstMessage
		c.touch()
	}
	if c.rec.TitleSource != wire.TitleFromFirstMessage {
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
		c.titleDueAt = time.Time{}
		return
	}
	if c.titles.Native != "" && !c.titles.Ignored {
		// The agent named it while the setting was off.
		c.titleDueAt, c.titleTries = time.Time{}, titleMaxTries
		if c.setAgentTitle(c.titles.Native) {
			c.titleResult(now)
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
	if greetingOnly(first) {
		_, recent := c.personWords(0)
		for _, msg := range recent {
			if !greetingOnly(msg) {
				first = msg
				answer = c.latestAnswer()
				break
			}
		}
		if greetingOnly(first) {
			c.titleDueAt = time.Time{}
			return
		}
	}
	if first == "" || answer == "" {
		if c.rec.LastTurn != nil && c.rec.LastTurn.Status == wire.TurnDone {
			c.titleDueAt = time.Time{}
			return
		}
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
		if c.deletedAt == 0 && c.autoTitles() && !greetingOnly(t) && c.rec.TitleSource == wire.TitleFromFirstMessage && c.setAgentTitle(t) {
			c.titleTries = titleMaxTries
			c.titled()
			c.titleResult(now)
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
	edits := c.titleEdits
	made := make(chan retitleDone, 1)
	safego.Go("convo title", func() {
		defer close(made) // a failed worker must not leave the late waiter blocked
		t, err := titler(ask)
		made <- retitleDone{t, err}
	})
	stale := func() wire.RefuseCode {
		if c.deletedAt != 0 {
			return wire.RefuseNotFound
		}
		if c.titleEdits != edits {
			return wire.RefuseConflict
		}
		return ""
	}
	apply := func(r retitleDone) wire.CmdResult {
		c.titling = false
		if code := stale(); code != "" {
			return wire.Refused(code)
		}
		if r.err != nil || strings.TrimSpace(r.title) == "" {
			if r.err != nil {
				c.d.Log.Warn("chat title not made", "conv", c.rec.ID, "err", r.err)
			}
			return wire.Refused(wire.RefuseInternal)
		}
		c.rec.Title, c.rec.TitleSource = titleOf(strings.TrimSpace(r.title)), wire.TitleFromAgent
		if c.titles.Person {
			c.titles.Person, c.titles.Ignored = false, true // they asked for another
		}
		c.titled()
		return c.titleResult(c.d.Clock.Now())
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
			finish(apply(r))
			return
		}
		// Slow: the person has the answer, the title follows on the record.
		if code := stale(); code != "" {
			c.titling = false
			finish(wire.Refused(code))
			return
		}
		c.markConvs = 0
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

// A CLI can age out an old transcript before the chat disappears from
// the sidebar. Use only this chat's existing search documents, never a
// deleted or rewound record, and never replace a present transcript.
func (c *conv) archivedTitleMessages() []msgindex.Doc {
	if c.deletedAt != 0 || len(c.rec.Rewinds) > 0 || c.rec.LastTurn == nil || c.rec.LastTurn.Status != wire.TurnDone ||
		c.d.Index == nil || c.d.Index.Loading() || c.rec.TranscriptPath == "" {
		return nil
	}
	if _, err := os.Stat(c.rec.TranscriptPath); !os.IsNotExist(err) {
		return nil
	}
	return c.d.Index.Messages(c.rec.ID)
}

// firstExchange is the first message of the chat and the first thing the agent said back.
func (c *conv) firstExchange() (message, answer string) {
	_, entries, _ := c.fd.Snapshot(1 << 20)
	if len(entries) == 0 {
		for _, doc := range c.archivedTitleMessages() {
			if doc.Role == msgindex.RoleUser && (message == "" || greetingOnly(message)) {
				message = strings.TrimSpace(doc.Text)
			} else if doc.Role == msgindex.RoleAgent && message != "" && !greetingOnly(message) {
				return message, strings.TrimSpace(doc.Text)
			}
		}
	}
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
