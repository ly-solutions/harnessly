package delegation

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/terminalfailure"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// What the tools answer is text for an agent: short, the facts first, the chat's own words last.

const (
	// ReadDefault and ReadMax bound how many entries a read gives.
	ReadDefault = 40
	ReadMax     = 200
	// AnswerMax is the longest answer a wait or a wake-up carries; read_conversation gives the rest.
	AnswerMax = 6000
	// PageMax is the longest page of a read, in bytes: what the agents' CLIs take whole from one call. Codex cuts the
	// middle out of an answer over 10 000 tokens, which it counts as four bytes each.
	PageMax = 36_000
	// textMax and toolOutputMax bound one message and one failed tool's output in a read.
	textMax       = 12_000
	toolOutputMax = 600
)

func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + fmt.Sprintf("… [%d more characters]", len(rs)-max)
}

// Head is the chat's line: its id, title, agent and state.
func Head(c wire.Conversation) string {
	model := "default model"
	if c.Model != nil {
		if model = c.Model.ID; c.Model.Profile != "" {
			model = c.Model.Profile + "/" + model
		}
		if c.Model.Effort != nil {
			model += " · " + string(*c.Model.Effort)
		}
	}
	return fmt.Sprintf("%s «%s» · %s %s · %s", c.ID, c.Title, c.Provider, model, stateWords(c))
}

func stateWords(c wire.Conversation) string {
	s := string(c.State.K)
	if c.Queue.Count > 0 {
		s += fmt.Sprintf(", %d queued", c.Queue.Count)
	}
	if c.Queue.Paused != nil {
		s += ", queue paused"
	}
	return s
}

func person(text string) string {
	// Several agents' messages typed as one are a line each.
	if all := peers.ParseAll(text); len(all) > 0 {
		lines := make([]string, len(all))
		for i, e := range all {
			from := e.Chat
			if from == "" {
				from = e.Person
			}
			lines[i] = "[agent of «" + from + "»] " + clip(e.Text, textMax)
		}
		return strings.Join(lines, "\n")
	}
	return "[person] " + clip(text, textMax)
}

// transcript is the entries of a snapshot as lines, the last limit of them, with the cursor to read on from.
func transcript(c wire.Conversation, snap wire.ConvSnapshot, limit int) string {
	if limit <= 0 {
		limit = ReadDefault
	}
	limit = min(limit, ReadMax)
	entries := snap.Entries
	skipped := 0
	if len(entries) > limit {
		skipped = len(entries) - limit
		entries = entries[skipped:]
	}
	var b strings.Builder
	b.WriteString(Head(c) + "\n")
	if skipped > 0 {
		fmt.Fprintf(&b, "(%d earlier entries left out)\n", skipped)
	}
	for _, e := range entries {
		if line := entryLine(e); line != "" {
			b.WriteString("\n" + line + "\n")
		}
	}
	b.WriteString(queuedIn(snap))
	if len(snap.Entries) > 0 {
		fmt.Fprintf(&b, "\nnext: %s (pass it as since to read only what comes after)\n", snap.Entries[len(snap.Entries)-1].ID)
	}
	return b.String()
}

// queuedIn is the messages that wait in the chat's line, a line each.
func queuedIn(snap wire.ConvSnapshot) string {
	queued := map[string]bool{}
	for _, id := range snap.Queue.Items {
		queued[id] = true
	}
	var b strings.Builder
	for _, m := range snap.Messages {
		if queued[m.ClientID] {
			b.WriteString("\n[queued] " + clip(person(m.Text), 300) + "\n")
		}
	}
	return b.String()
}

// page is a part of a chat of this machine: its entries, oldest first, more when there are others before them.
type page struct {
	entries []wire.Entry
	more    bool
	// since is the entry the reader has already: nothing up to it is given.
	since  string
	queued string
}

// text is the page as lines, no longer than PageMax: what does not fit is left to the page before it. It ends with
// where to read on from, back to the start of the chat and forward to what is not written yet.
func (p page) text(c wire.Conversation) string {
	entries, more, met := p.entries, p.more, false
	if i := slices.IndexFunc(entries, func(e wire.Entry) bool { return p.since != "" && e.ID == p.since }); i >= 0 {
		entries, more, met = entries[i+1:], false, true
	}
	var lines []string
	size, from := 0, len(entries)
	for ; from > 0; from-- {
		line := entryLine(entries[from-1])
		if line == "" {
			continue
		}
		if size += len(line) + 2; size > PageMax && len(lines) > 0 {
			more = true
			break
		}
		lines = append(lines, "\n"+line+"\n")
	}
	slices.Reverse(lines)
	var b strings.Builder
	b.WriteString(Head(c) + "\n" + strings.Join(lines, "") + p.queued + "\n")
	switch {
	case more:
		fmt.Fprintf(&b, "older: %s (there is more before this; pass it as before to read it)\n", entries[from].ID)
	case met:
		fmt.Fprintf(&b, "(this is everything after %s)\n", p.since)
	case p.since != "":
		fmt.Fprintf(&b, "(this is the start of the chat: it has no entry %s)\n", p.since)
	default:
		b.WriteString("(this is the start of the chat)\n")
	}
	switch {
	case len(entries) > 0:
		fmt.Fprintf(&b, "next: %s (pass it as since to read only what comes after)\n", entries[len(entries)-1].ID)
	case met:
		fmt.Fprintf(&b, "next: %s (pass it as since to read only what comes after)\n", p.since)
	}
	return b.String()
}

// Transcript is the compact, safe-to-pass-to-an-agent rendering of a stored conversation page.
func Transcript(c wire.Conversation, snap wire.ConvSnapshot, limit int) string {
	return transcript(c, snap, limit)
}

func entryLine(e wire.Entry) string {
	switch e.T {
	case wire.EntryUser:
		if handoff.IsTakeover(e.Text) {
			// Its instructions are for the agent that took the chat over, not for whoever reads it.
			return "[the chat went to another agent here]"
		}
		return person(e.Text)
	case wire.EntrySay:
		return "[agent] " + clip(e.MD, textMax)
	case wire.EntryTool:
		line := "[tool " + e.Tool + "] " + clip(e.Summary, 200)
		switch {
		case e.OK == nil:
			line += " (running)"
		case !*e.OK:
			line += " (failed)"
			if e.Output != nil && e.Output.Text != "" {
				line += "\n  " + strings.ReplaceAll(clip(e.Output.Text, toolOutputMax), "\n", "\n  ")
			}
		}
		return line
	case wire.EntrySubagent:
		return "[subagent " + e.AgentType + "] " + clip(e.Description, 200) + " (" + string(e.Status) + ")"
	case wire.EntryAnswers:
		parts := make([]string, len(e.Pairs))
		for i, p := range e.Pairs {
			parts[i] = p.Q + " → " + p.A
		}
		return "[person answered] " + clip(strings.Join(parts, "; "), textMax)
	case wire.EntryPeer:
		return person(e.Text)
	case wire.EntryCompaction:
		return "[context compacted]"
	case wire.EntryInterrupt:
		return "[interrupted]"
	case wire.EntryNotice:
		if e.Detail != nil {
			return "[notice] " + clip(*e.Detail, 300)
		}
		return "[notice] " + e.Code
	}
	return ""
}

// Markers end the final message of a delegated chat: [[done]] when the task is complete, [[question]] when the agent
// waits for its parent's answer. A turn that ends without one is a pause, not an answer.
const (
	MarkDone     = "[[done]]"
	MarkQuestion = "[[question]]"
)

// Rules are added to the task of a delegated chat: what it must do so that its parent gets an answer and not a status.
const Rules = "\n\n---\nYou work as a delegated chat of another agent; your last message is what it receives.\n" +
	"- Work until the task is done. Do not end a turn with a status (\"looking at X…\", \"next I will do Y once Z\"): the work stops there until someone pushes you.\n" +
	"- Wait for background commands in the foreground (a loop that polls until the condition holds), not by ending the turn.\n" +
	"- If you need a decision from your parent, end the turn with the question itself; do not pause.\n" +
	"- End your final message with the line " + MarkDone + " when the task is complete, or " + MarkQuestion + " when you wait for your parent's answer. " +
	"A turn that ends without one is taken for a pause, and you will be told to go on."

// TeamRules tell a delegated chat about its team: it may write to its parent and to the chats
// delegated beside it in the middle of its turn, and take tasks off the team's list.
const TeamRules = "\n- You can write to your parent at any moment with send_to_conversation (id \"parent\"), and to the chats delegated " +
	"beside you (list_children names them): a short message when something they rely on changes (a contract, a shared file) " +
	"or a question you cannot go on without; when your part must match another chat's (an API it writes), agree on it with that chat by message instead of guessing. It reaches them at their next step. Do not chat back and forth; the result goes in your final answer.\n" +
	"- If your team keeps a task list (task_list), take tasks with task_claim, report each with task_done and give back what you cannot do with task_release."

// NudgeText is what a delegated chat is told when its turn ended on a pause; n of max reminders.
func NudgeText(n, max int) string {
	return fmt.Sprintf("[automatic reminder %d of %d] Your last message was not a final answer. If the task is complete, answer with the result and end with the line %s. "+
		"If you need your parent's decision, ask it and end with %s. Otherwise carry on with the work now and do not end the turn on a status; "+
		"wait for background work in a foreground loop.", n, max, MarkDone, MarkQuestion)
}

// ServicePrefix starts every message the platform types into a delegated chat by itself: a reminder (NudgeText), a
// restart (RestartText). The person did not write it, so what is told once per person's turn is not spent on it.
const ServicePrefix = "[automatic"

// IsService says whether a message of a chat is one the platform typed by itself (ServicePrefix).
func IsService(text string) bool { return strings.HasPrefix(strings.TrimSpace(text), ServicePrefix) }

// RestartText is what a delegated chat is told when its session ended in the middle of a turn.
const RestartText = "[automatic] Your session ended in the middle of a turn (a restart). Carry on from where you stopped; when the task is complete, answer with the result and end with the line " + MarkDone + "."

// markerOf is the marker a message ends with ("" for none) and the message without it.
func markerOf(answer string) (string, string) {
	trimmed := strings.TrimRight(answer, " \t\r\n")
	line := trimmed
	if i := strings.LastIndex(trimmed, "\n"); i >= 0 {
		line = trimmed[i+1:]
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case MarkDone:
		return MarkDone, strings.TrimRight(trimmed[:len(trimmed)-len(line)], " \t\r\n")
	case MarkQuestion:
		return MarkQuestion, strings.TrimRight(trimmed[:len(trimmed)-len(line)], " \t\r\n")
	}
	return "", answer
}

// fullAnswer is the agent's last answer in a snapshot, whole: the answer entry of its last turn that has one, else its
// last words.
func fullAnswer(snap wire.ConvSnapshot) string {
	byID := make(map[string]wire.Entry, len(snap.Entries))
	for _, e := range snap.Entries {
		byID[e.ID] = e
	}
	for i := len(snap.Turns) - 1; i >= 0; i-- {
		if a := snap.Turns[i].AnswerEntryID; a != nil {
			if e, ok := byID[*a]; ok && e.MD != "" {
				return e.MD
			}
		}
	}
	for i := len(snap.Entries) - 1; i >= 0; i-- {
		if e := snap.Entries[i]; e.T == wire.EntrySay && e.MD != "" {
			return e.MD
		}
	}
	return ""
}

// lastAnswer is the agent's last answer without its marker, as long as a report may be.
func lastAnswer(snap wire.ConvSnapshot) string {
	_, body := markerOf(fullAnswer(snap))
	return clip(body, AnswerMax)
}

// ResultText is a wait's answer.
func ResultText(r Result) string {
	var b strings.Builder
	b.WriteString(Head(r.Conv) + "\n")
	switch r.Outcome {
	case Done:
		switch {
		case r.Marker == MarkQuestion:
			b.WriteString("outcome: done — the agent asks you a question (last answer); answer it with send_to_conversation\n")
		case r.GaveUp:
			b.WriteString("outcome: done — the agent stopped without a final answer after " + fmt.Sprint(MaxNudges) + " reminders; its last words are below\n")
		case r.Held:
			b.WriteString("outcome: done — the agent ended its turn, but background work of its own is still running\n")
		default:
			b.WriteString("outcome: done — the agent finished and waits for the next message\n")
		}
	case NeedsPerson:
		if r.Gate != "" {
			b.WriteString("outcome: needs-person — the agent stands still on a permission or a question\n" + r.Gate + "\n")
			break
		}
		b.WriteString("outcome: needs-person — the agent waits for the person (" + needsWhy(r.Conv) + "); tell the person, or wait again. " +
			"A message you send waits in its queue meanwhile\n")
	case Limited:
		b.WriteString("outcome: limited — the chat hit its plan's usage limit" + untilReset(r.Conv) + "; tell the person, and move the " +
			"work to another model only when they say so\n")
	case Failed:
		b.WriteString("outcome: failed — asking again would fail the same way, so no reminder was sent; tell the person the reason, or give the work to " +
			"another entry of the standing mix and say so\n")
	case Ended:
		if r.Conv.State.K == wire.StateLaunchFailed {
			b.WriteString("outcome: ended — the agent did not start (" + r.Conv.State.Reason + "); tell the person\n")
			break
		}
		b.WriteString("outcome: ended — the agent is not running; send_to_conversation starts it again\n")
	case Timeout:
		b.WriteString("outcome: timeout — the agent still works; wait again, or read_conversation to see how far it got\n")
	}
	b.WriteString(modelNews(r))
	if r.Answer != "" {
		b.WriteString("\nlast answer:\n" + r.Answer + "\n")
	}
	return b.String()
}

// untilReset is when the chat's limit resets and whether the chat goes on by itself then: one on a vendor's plan does
// not, nor one whose person turned that off.
func untilReset(c wire.Conversation) string {
	if c.Limited == nil {
		return ""
	}
	out := ""
	if at := c.Limited.ResetsAt; at != nil {
		out = ", which resets at " + time.UnixMilli(int64(*at)).UTC().Format("2006-01-02 15:04 UTC")
	}
	if c.Limited.ContinueAt != nil {
		return out + ", and goes on by itself then"
	}
	return out + "; it does not go on by itself, send_to_conversation starts it again after the reset"
}

// switchedSince says whether the chat's model was changed after its last turn began: the last answer is then the old
// model's, and rightly so.
func switchedSince(c wire.Conversation) bool {
	for _, sw := range c.ModelLog {
		if sw.Refused == nil && (c.LastTurn == nil || sw.At >= c.LastTurn.StartedAt) {
			return true
		}
	}
	return false
}

// modelNews is what went wrong with the chat's model, a line each: its last turn failed, or another model answered.
func modelNews(r Result) string {
	news := ""
	if r.Failure != "" {
		news += "its last turn failed: " + r.Failure + "\n"
	}
	if r.AnsweredBy != "" {
		news += "its last answer came from the model " + r.AnsweredBy + ", not from " + r.Conv.Model.ID + " it was started on; tell the person\n"
	}
	return news
}

// failureOf is why the chat's last turn failed, "" when it did not.
func failureOf(snap wire.ConvSnapshot) string {
	if len(snap.Turns) == 0 {
		return ""
	}
	t := snap.Turns[len(snap.Turns)-1]
	if t.Status != wire.TurnFailed || t.Failure == nil {
		return ""
	}
	if t.Failure.Detail != nil && *t.Failure.Detail != "" {
		return string(t.Failure.Code) + " — " + clip(*t.Failure.Detail, 300)
	}
	return string(t.Failure.Code)
}

// lastingFailure says whether the chat's last turn failed for a reason that asking again does not change. A used-up limit is
// not one: while it holds, the chat is held on it (Conversation.Limited), and once it reset the work can go on.
func lastingFailure(snap wire.ConvSnapshot) bool {
	if len(snap.Turns) == 0 {
		return false
	}
	t := snap.Turns[len(snap.Turns)-1]
	return t.Status == wire.TurnFailed && t.Failure != nil && t.Failure.Code != wire.TurnFailedRateLimit && t.Failure.Detail != nil &&
		terminalfailure.Lasting(*t.Failure.Detail)
}

// sameModel says whether the model an agent names in its transcript is the one a chat was started on: the CLIs and the
// vendors name one model by an alias, by a full id with a date or without the profile's prefix.
func sameModel(asked, said string) bool {
	if strings.Contains(said, "synthetic") {
		return true // no model's: Claude Code writes its own error lines so
	}
	a, b := words(strings.TrimSuffix(asked, "[1m]")), words(strings.TrimSuffix(said, "[1m]"))
	return holds(a, b) || holds(b, a)
}

// wakeText is the message a finished chat wakes its parent with.
func wakeText(r Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The chat you delegated, %s «%s», ", r.Conv.ID, r.Conv.Title)
	switch {
	case r.Outcome == Done && r.Marker == MarkQuestion:
		b.WriteString("finished its turn with a question for you.")
	case r.Outcome == Done && r.GaveUp:
		b.WriteString("stopped without a final answer, though it was reminded to go on " + fmt.Sprint(MaxNudges) + " times; treat what it wrote as a pause.")
	case r.Outcome == Done && r.Held:
		b.WriteString("finished its turn but background work of its own is still running.")
	case r.Outcome == Done:
		b.WriteString("finished its turn.")
	case r.Outcome == NeedsPerson:
		b.WriteString(standsStill(r))
	case r.Outcome == Failed:
		b.WriteString("cannot go on: its turn failed, and asking again would fail the same way, so it was not reminded.")
	case r.Outcome == Limited:
		b.WriteString("hit its plan's usage limit and stands still until it resets")
		if l := r.Conv.Limited; l != nil && l.ResetsAt != nil {
			b.WriteString(" (" + time.UnixMilli(int64(*l.ResetsAt)).UTC().Format("2006-01-02 15:04 UTC") + ")")
		}
		b.WriteString(". Give the work to another chat (another model or profile) if it cannot wait.")
	default:
		b.WriteString("stopped running (" + string(r.Conv.State.K) + ").")
	}
	if news := modelNews(r); news != "" {
		b.WriteString("\n\n" + strings.TrimSpace(news))
	}
	if r.Answer != "" {
		b.WriteString("\n\nIts last answer:\n" + r.Answer)
	}
	b.WriteString("\n\nread_conversation gives the whole chat; send_to_conversation gives it more work.")
	return b.String()
}

// standsStill says what a chat that needs an answer waits for, and what the one who is told can do about it.
func standsStill(r Result) string {
	if r.Gate == "" {
		return "stands still waiting for an answer: " + needsWhy(r.Conv) + ". Tell the person that it waits for them; a message you send it waits in its queue meanwhile."
	}
	if r.Again {
		return "still stands on the same card: nobody has answered it, and its agent's CLI will soon stop waiting. This is the last reminder.\n\n" + r.Gate
	}
	return "stands still until its card is answered.\n\n" + r.Gate
}

// needsWhy is what a chat waits for when its card cannot be read.
func needsWhy(c wire.Conversation) string {
	switch {
	case c.State.K == wire.StateWaitingQuestion:
		return "a question is open in it"
	case c.State.K == wire.StateWaitingPermission:
		return "a permission is open in it"
	case c.Queue.Paused != nil:
		return "its queue is paused"
	}
	return "it waits for an answer"
}

// rootText is what the root chat hears of a chat further down its delegation that needs an answer: the person reads the
// root, and the chat in between was told too.
func rootText(r Result, via wire.Conversation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "A chat further down your delegation, %s «%s» (delegated by your subchat %s «%s»), ", r.Conv.ID, r.Conv.Title, via.ID, via.Title)
	if r.Outcome == Limited {
		b.WriteString("hit its plan's usage limit and stands still until it resets")
		if l := r.Conv.Limited; l != nil && l.ResetsAt != nil {
			b.WriteString(" (" + time.UnixMilli(int64(*l.ResetsAt)).UTC().Format("2006-01-02 15:04 UTC") + ")")
		}
		b.WriteString(". Its parent was told and may give the work to another chat.")
	} else if r.Outcome == Failed {
		b.WriteString("cannot go on: its turn failed, and asking again would fail the same way: " + r.Failure + ". Its parent was told too. Tell the person: " +
			"the key, the plan or the model of that chat is theirs to change.")
	} else {
		b.WriteString(standsStill(r) + "\n\nIts parent was told too; the first answer counts. When it stays with the person, say in your answer that " +
			"this chat waits for them (they answer it in that chat).")
	}
	if r.Answer != "" {
		b.WriteString("\n\nIts last words:\n" + r.Answer)
	}
	return b.String()
}

// SentText is the answer of send_to_conversation: where the message went, in words the sender can act on.
func SentText(s Sent) string {
	var line string
	if s.How == DeliverInterrupt && s.Where != convo.PeerFailed {
		return "interrupted the running turn of " + Head(s.To) + " (its foreground command was stopped) and gave it the message: it reads it now.\nwait_conversation for its answer."
	}
	switch s.Where {
	case convo.PeerInTurn:
		line = "delivered into the running turn of " + Head(s.To) + ": the agent reads it at its next step."
		if s.How == DeliverNow {
			// The chord that hands the running tool over is not pressed for a CLI version the screen reading was not
			// checked against, so «at once» is not promised.
			line = "delivered into the running turn of " + Head(s.To) + ": the tool it runs is handed to the background so that it " +
				"reads the message now; where the agent's CLI does not allow that, it reads it at its next step."
		}
	case convo.PeerStarted:
		line = "delivered to " + Head(s.To) + ": the agent was free and works on it now."
	case convo.PeerFailed:
		line = "not delivered to " + Head(s.To) + ": the message did not stay in its queue; read_conversation before sending it again."
	default:
		line = "queued in " + Head(s.To) + ": " + queuedWhy(s.Reason) + " It is not lost and is typed once; do not send it again."
	}
	return line + "\nwait_conversation for its answer."
}

// queuedWhy says what a message waits for in the line.
func queuedWhy(r wire.QueueReason) string {
	switch r {
	case wire.QueuedBlockedMenu:
		return "the agent stands on a permission or a question, and the message goes in once that is answered (wait_conversation says what it asks and who may answer it; a message does not)."
	case wire.QueuedBlockedText:
		return "the agent's input box holds text someone is typing, and the message goes in when the box is free."
	case wire.QueuedLaunching, wire.QueuedResuming:
		return "the agent is starting, and the message goes in when it is up."
	case wire.QueuedPaused:
		return "the chat's queue is paused (the agent is not running, a usage limit, or the person stopped it)."
	case wire.QueuedStalled:
		return "an earlier message was not taken by the agent, and the person decides what to do with it."
	case wire.QueuedBehind:
		return "it waits behind the messages ahead of it."
	}
	return "the agent works, and the message goes in when it can take it (at the end of its turn at the latest)."
}

// ConversationRef is the chat id in a reference to it: the id itself (tab-…) or the link to the chat a person drops into
// another chat, so an agent reads that chat without the person's page session. A link is the hub's stable one
// (https://<hub>/agents/c/<id>), the chat's address in the interface — on the machine (https://<host>/c/<id>) or through
// the hub (https://<hub>/m/<machine>/c/<id>) — or a page opened with the chat beside it (…?chat=<id>).
func ConversationRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if u, err := url.Parse(ref); err == nil && u.Scheme != "" && u.Host != "" {
		p := strings.Split(strings.Trim(u.Path, "/"), "/")
		switch n := len(p); {
		case n >= 2 && p[n-2] == "c":
			ref = p[n-1]
		case u.Query().Get("chat") != "":
			ref = u.Query().Get("chat")
		default:
			return "", fmt.Errorf("not a link to a chat")
		}
	}
	if !strings.HasPrefix(ref, "tab-") || len(ref) > 200 || strings.ContainsAny(ref, "/?# ") {
		return "", fmt.Errorf("not a conversation id or hub conversation URL")
	}
	return ref, nil
}
