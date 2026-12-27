package convo

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/attach"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The hint of the next message (wire.Conversation.NextPrompt). The agent's own CLI comes first: Claude Code draws a
// suggestion in its empty input box some seconds after a turn (off the box: screen.ReadGhost), made from the cache of
// its own request, so nothing harnessly could ask is better or cheaper. Where the CLI has none, the selected background
// model is asked, when a page shows the chat with an empty composer and asks for it, once a turn.

const (
	// hintNativeWait is how long the CLI's own suggestion is waited for before the model is asked; hintNativeShort, once
	// hintMissesMost turns in a row brought none (it is off there, or its cache is cold).
	hintNativeWait  = 12 * time.Second
	hintNativeShort = 4 * time.Second
	hintMissesMost  = 2
	// LookHint is how often the box is looked at meanwhile.
	LookHint = 2 * time.Second
	// hintFresh: after this pause a finished turn is treated as returning to the chat (chat_return) rather than an
	// immediate follow-up; beyond hintReturnMax no hint is generated automatically.
	hintFresh     = 30 * time.Minute
	hintReturnMax = 7 * 24 * time.Hour
	// hintGap is the least time between two asks of the model in a chat.
	hintGap = 15 * time.Second
	// After hintUnusedMost made hints in a row that the person wrote something else over, only every hintSkips+1st
	// turn asks for one.
	hintUnusedMost = 3
	hintSkips      = 3
	// hintEarlierTurns is how many earlier turns (message + replies) before the current one the model is shown.
	hintEarlierTurns = 5
)

// SuggestTurn is an earlier turn of the chat: what the person asked and what the agent answered.
type SuggestTurn struct {
	Message string
	Replies []string
}

// SuggestAsk is what a hint is made of: the chat title, goal, live action context, the finished turn, and recent earlier turns.
type SuggestAsk struct {
	Provider      wire.Provider
	Model         *wire.Model
	Title         string
	FirstMessage  string
	ActionContext string
	ReturnAfter   time.Duration
	Message       string
	Replies       []string
	History       []SuggestTurn
	Earlier       []string
}

// hintMemo is what the actor keeps of its hints; nothing of it outlives the actor.
type hintMemo struct {
	generation uint64    // model or transcript replaced, even if the same turn id returns
	asked      string    // the turn a hint was asked for last
	startedAt  wire.Ms   // Codex can reuse a turn id after a rewind
	until      time.Time // next native check deadline or a deferred model call
	nativeWait bool
	retried    bool      // one retry for a missing final entry or a transient error
	returning  bool      // the same turn can be revisited once after a long break
	misses     int       // the turns in a row the CLI had none for
	madeAt     time.Time // the last ask of the model
	text       string    // the made hint the person has not answered yet
	unused     int       // the made hints in a row they did not take
	skipped    int
	ghost      string // the last suggestion read off the box, and the turn it was read after
	ghostOf    string
}

// Forget the pending work and the displayed result together. Switching back
// must not revive the first worker, nor buy another immediate model call.
func (c *conv) resetHintSource() {
	h := &c.hint
	h.generation++
	h.asked, h.text, h.ghost, h.ghostOf = "", "", "", ""
	h.until = time.Time{}
	h.nativeWait, h.returning, h.retried = false, false, false
	h.misses = 0
	c.rec.NextPrompt = nil
}

func (c *conv) hintMode() wire.NextPromptMode {
	if c.d.NextPrompt == nil {
		return wire.NextPromptOff
	}
	return c.d.NextPrompt()
}

// suggest asks for a hint after the last finished turn (chat_reply or chat_return). Hints while working are disabled
// by default because new findings arrive mid-turn.
func (c *conv) suggest(turnID string, now time.Time) wire.CmdResult {
	c.mark, c.markConvs = 0, 0
	if c.deletedAt != 0 {
		return wire.Refused(wire.RefuseNotFound)
	}
	mode, native := c.hintMode(), c.rec.Provider == wire.ProviderClaude
	if mode == wire.NextPromptOff || mode == wire.NextPromptNative && !native {
		return wire.Refused(wire.RefuseUnsupported)
	}
	t := c.rec.LastTurn
	if t == nil || t.ID != turnID || t.Status != wire.TurnDone || t.EndedAt == nil {
		return wire.Refused(wire.RefuseBadRequest)
	}
	if c.rec.PendingModel != nil || !c.hintStands(turnID) {
		return wire.Refused(wire.RefuseConflict)
	}
	accepted := wire.Accepted(wire.ChannelConvs, c.convsSeq())
	ended := now.Sub(time.UnixMilli(*t.EndedAt))
	if ended > hintReturnMax {
		c.d.Log.Info("next prompt skipped", "conv", c.rec.ID, "turn", turnID, "skip_reason", "too_old")
		return accepted
	}
	c.dropHint()
	if c.rec.NextPrompt != nil || c.hint.asked == turnID && c.hint.startedAt == t.StartedAt && (ended <= hintFresh || c.hint.returning) {
		return accepted
	}
	c.hint.asked, c.hint.startedAt, c.hint.returning = turnID, t.StartedAt, ended > hintFresh
	c.hint.until, c.hint.nativeWait, c.hint.retried = time.Time{}, false, false
	var returnAfter time.Duration
	if ended > hintFresh {
		returnAfter = ended
	}
	if !native || c.rec.State.K == wire.StateStopped || returnAfter > 0 {
		c.makeHint(now, returnAfter)
		return accepted
	}
	wait := hintNativeWait
	if c.hint.misses >= hintMissesMost || ended > hintNativeWait {
		wait = hintNativeShort
	}
	c.hint.until, c.hint.nativeWait = now.Add(wait), true
	c.observe(now)
	return accepted
}

// hintStands says whether a hint made for a turn fits the chat as it is: the turn is the last one and done, the person
// wrote nothing after it, and nothing is at work, asks or waits.
func (c *conv) hintStands(turnID string) bool {
	t := c.rec.LastTurn
	if c.deletedAt != 0 || t == nil || t.ID != turnID || t.Status != wire.TurnDone || t.EndedAt == nil || c.lastWroteAt > *t.EndedAt {
		return false
	}
	switch c.rec.State.K {
	case wire.StateIdle, wire.StateReady, wire.StateStopped:
	default:
		return false
	}
	return c.hintWorth() && c.rec.Gate == nil && c.rec.Queue.Count == 0 && c.rec.BgAgents == 0 && c.rec.Limited == nil && c.rec.TerminalFailure == nil
}

// hintWorth: somebody writes in this chat. A delegated one hears from its parent, a test one from nobody.
func (c *conv) hintWorth() bool { return c.rec.ParentID == nil && !c.rec.Test }

// watchHint is the clock's turn: a hint that no longer fits goes, and the wait for the CLI's own ends in the model.
func (c *conv) watchHint(now time.Time) {
	c.dropHint()
	if c.hint.until.IsZero() || now.Before(c.hint.until) {
		return
	}
	native := c.hint.nativeWait
	c.hint.until, c.hint.nativeWait = time.Time{}, false
	if c.rec.NextPrompt == nil && c.hintStands(c.hint.asked) && c.hint.startedAt == c.rec.LastTurn.StartedAt {
		if native {
			c.hint.misses++
		}
		age := now.Sub(time.UnixMilli(*c.rec.LastTurn.EndedAt))
		if age > hintReturnMax {
			return
		}
		if !c.hint.returning {
			age = 0
		}
		c.makeHint(now, age)
	}
}

func (c *conv) dropHint() {
	h := c.rec.NextPrompt
	if h == nil {
		return
	}
	mode := c.hintMode()
	allowed := mode == wire.NextPromptEverywhere || mode == wire.NextPromptNative && h.By == wire.NextPromptByHarness
	if allowed && c.hintStands(h.TurnID) && (c.hint.asked == "" || c.hint.startedAt == c.rec.LastTurn.StartedAt) &&
		c.d.Clock.Now().Sub(time.UnixMilli(*c.rec.LastTurn.EndedAt)) <= hintReturnMax {
		return
	}
	c.rec.NextPrompt = nil
	c.touch()
}

// Only a requested, recent turn can consume the CLI's input. A filtered placeholder
// leaves the deadline intact so it cannot starve the other sources.
func (c *conv) ghostOnScreen(text string, now time.Time) {
	t := c.rec.LastTurn
	if text == "" || t == nil || c.rec.Provider != wire.ProviderClaude || c.hint.asked != t.ID || c.hint.startedAt != t.StartedAt || c.hint.returning ||
		c.rec.NextPrompt != nil || c.hintMode() == wire.NextPromptOff || !c.hintStands(t.ID) ||
		now.Sub(time.UnixMilli(*t.EndedAt)) > hintFresh {
		return
	}
	if text == c.hint.ghost && c.hint.ghostOf != t.ID {
		return // the same after another turn: a placeholder of the box, not a suggestion
	}
	c.setHint(t.ID, text, wire.NextPromptByHarness, now)
	if c.rec.NextPrompt != nil {
		c.hint.ghost, c.hint.ghostOf = text, t.ID
		c.hint.until, c.hint.misses, c.hint.nativeWait = time.Time{}, 0, false
	}
}

// ErrHintReserve means the selected model has no background quota left.
var ErrHintReserve = errors.New("hint plan reserve")

// makeHint asks the model, if the setting, the plan and the pace let it.
func (c *conv) makeHint(now time.Time, returnAfter time.Duration) {
	if c.d.Suggester == nil || c.hintMode() != wire.NextPromptEverywhere || !c.hintStands(c.hint.asked) {
		return
	}
	// A stop hook can precede the final answer in the transcript. Reuse the
	// actor's existing late-read window, without spending a model attempt.
	if c.fd.Late() && now.Before(c.lateUntil) {
		c.hint.until = now.Add(LookHint)
		if c.lateUntil.Before(c.hint.until) {
			c.hint.until = c.lateUntil
		}
		return
	}
	if !c.hint.madeAt.IsZero() && now.Sub(c.hint.madeAt) < hintGap {
		// A quick second turn should wait out the gap, not lose its only ask.
		c.hint.until = c.hint.madeAt.Add(hintGap)
		return
	}
	if c.hint.unused >= hintUnusedMost && c.hint.skipped < hintSkips {
		c.hint.skipped++
		c.d.Log.Info("next prompt skipped", "conv", c.rec.ID, "turn", c.hint.asked, "skip_reason", "unused_backoff")
		return
	}
	turnID := c.hint.asked
	message, replies := c.turnTexts(turnID)
	if message == "" || len(replies) == 0 {
		if !c.hint.retried {
			c.hint.retried, c.hint.until = true, now.Add(LookHint)
			return
		}
		c.d.Log.Info("next prompt skipped", "conv", c.rec.ID, "turn", turnID, "skip_reason", "empty_turn")
		return
	}
	history, firstMsg, actionCtx := c.suggestContext(turnID, hintEarlierTurns)
	earlier := make([]string, 0, len(history))
	for _, h := range history {
		earlier = append(earlier, h.Message)
	}
	ask := SuggestAsk{
		Provider:      c.rec.Provider,
		Model:         c.rec.Model,
		Title:         c.rec.Title,
		FirstMessage:  firstMsg,
		ActionContext: actionCtx,
		ReturnAfter:   returnAfter,
		Message:       message,
		Replies:       replies,
		History:       history,
		Earlier:       earlier,
	}
	c.hint.madeAt, c.hint.skipped = now, 0
	suggester, profile := c.d.Suggester, c.profile()
	startedAt, feed, generation := c.hint.startedAt, c.fd, c.hint.generation
	c.spawn(func() any {
		text, err := suggester(ask)
		if err != nil {
			return err
		}
		return text
	}, func(v any) {
		if c.rec.NextPrompt != nil || c.hintMode() != wire.NextPromptEverywhere || !c.hintStands(turnID) ||
			c.hint.asked != turnID || c.hint.returning != (returnAfter > 0) || c.rec.Provider != ask.Provider || c.profile() != profile ||
			c.hint.generation != generation || c.fd != feed || c.rec.LastTurn.StartedAt != startedAt {
			return
		}
		now := c.d.Clock.Now()
		if now.Sub(time.UnixMilli(*c.rec.LastTurn.EndedAt)) > hintReturnMax {
			return
		}
		if text, ok := v.(string); ok {
			// A late final answer may replace an earlier progress report
			// without changing the turn id. Its verdict supersedes this ask.
			if text != "" {
				last := c.fd.LastTurn()
				if last == nil || last.ID != turnID || last.AnswerEntryID == nil {
					return
				}
				answer, exists := c.fd.Entry(*last.AnswerEntryID)
				if !exists || answer.T != wire.EntrySay || strings.TrimSpace(answer.MD) != replies[len(replies)-1] {
					return
				}
			}
			c.setHint(turnID, text, wire.NextPromptByModel, now)
			return
		}
		err, ok := v.(error)
		if !ok || errors.Is(err, context.Canceled) {
			return
		}
		if errors.Is(err, ErrHintReserve) {
			c.d.Log.Info("next prompt skipped", "conv", c.rec.ID, "turn", turnID, "skip_reason", "plan_reserve")
			return
		}
		// Never log the provider's error body (it may contain pieces of the request).
		c.d.Log.Warn("next prompt not made", "conv", c.rec.ID, "turn", turnID)
		if !c.hint.retried {
			c.hint.retried, c.hint.until = true, now.Add(hintGap)
		}
	})
}

// suggestContext extracts up to n earlier turns before turnID, the conversation's opening goal,
// and a compact deterministic summary of recent tool actions/errors from the latest turn.
func (c *conv) suggestContext(turnID string, n int) (turns []SuggestTurn, firstMsg string, actionCtx string) {
	_, entries, _ := c.fd.Snapshot(1 << 20)
	index := map[string]int{}
	inCurrent := false
	var actions []string
	for _, e := range entries {
		if e.ID == turnID || (e.TurnID != nil && *e.TurnID == turnID) {
			inCurrent = true
		}
		if !inCurrent {
			switch e.T {
			case wire.EntryUser:
				if msg := strings.TrimSpace(attach.Strip(e.Text)); msg != "" && (e.TurnID == nil || *e.TurnID == e.ID) {
					if firstMsg == "" {
						firstMsg = msg
					}
					index[e.ID] = len(turns)
					turns = append(turns, SuggestTurn{Message: msg})
				}
			case wire.EntrySay:
				md := strings.TrimSpace(e.MD)
				if md == "" || len(turns) == 0 {
					continue
				}
				if e.TurnID != nil {
					if at, ok := index[*e.TurnID]; ok {
						turns[at].Replies = append(turns[at].Replies, md)
					}
				}
			}
			continue
		}
		// Tool summaries can contain shell commands, paths and arguments. Only a
		// bounded action kind and its status may travel to the hint model.
		if e.TurnID == nil || *e.TurnID != turnID {
			continue
		}
		switch e.T {
		case wire.EntryTool:
			label := "tool"
			switch strings.ToLower(e.Tool) {
			case "command", "bash", "shell", "exec_command":
				label = "command"
			case "read", "edit", "write", "apply_patch", "grep", "glob":
				label = strings.ToLower(e.Tool)
			}
			if e.OK != nil && !*e.OK {
				label = "ERROR " + label
			}
			actions = append(actions, label)
		case wire.EntryNotice:
			if e.Level == wire.NoticeError {
				actions = append(actions, "ERROR notice")
			}
		}
	}
	if len(turns) > n {
		turns = turns[len(turns)-n:]
	}
	if len(actions) > 6 {
		actions = actions[len(actions)-6:]
	}
	if len(actions) > 0 {
		actionCtx = strings.Join(actions, "\n")
	}
	return turns, firstMsg, actionCtx
}

// setHint puts a hint on the record if it says something.
func (c *conv) setHint(turnID, text string, by wire.NextPromptBy, now time.Time) {
	message, _ := c.turnTexts(turnID)
	cleaned := usefulHint(text, message, by)
	if cleaned == "" {
		if strings.TrimSpace(text) != "" {
			c.d.Log.Info("next prompt skipped", "conv", c.rec.ID, "turn", turnID, "skip_reason", "useful_filter")
		}
		return
	}
	if c.d.Secret != nil && c.d.Secret(cleaned) {
		c.d.Log.Info("next prompt skipped", "conv", c.rec.ID, "turn", turnID, "skip_reason", "secret_filter")
		return
	}
	if by == wire.NextPromptByModel {
		c.hint.text = cleaned
	}
	c.rec.NextPrompt = &wire.NextPrompt{Text: cleaned, TurnID: turnID, By: by}
	c.touch()
	c.flush(now, true)
}

// hintAnswered counts whether the person took the hint they had: a message that begins with it did, edited or not.
func (c *conv) hintAnswered(message string) {
	if c.hint.text == "" {
		return
	}
	if strings.HasPrefix(bareWords(message), bareWords(c.hint.text)) {
		c.hint.unused = 0
	} else {
		c.hint.unused++
	}
	c.hint.text = ""
}

// --- what is worth showing ---

// emptyWords in any number and order move the agent on and tell it nothing («yes, go on», «да, давай дальше»).
var emptyWords = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(`a ahead all alright and carry continue cool do done fine go going good great it keep
		lgtm looks me more next nice no none now ok okay on perfect please proceed right so sounds step steps sure thank thanks
		that the then this very well with work working yeah yep yes you
		ага благодарю больше все всё вперед вперёд го готово да давай давайте дальше делай делайте действуй дело ещё и к
		круто ладно молодец можно надо не нет ну ок окей отлично пожалуйста поехали понял понятно приступай продолжай
		продолжайте продолжи продолжить работай работу с сделай следующему следующий следуй спасибо супер так тебе теперь
		то тогда угу хорошо шаг шагу это этого`) {
		out[w] = true
	}
	return out
}()

var (
	// assistantRE: the model answered as the agent, not as the person.
	assistantRE = regexp.MustCompile(`(?i)^(?:i['’]ll|i will|i can|i could|i have|i['’]ve|let me|would you|do you want|shall i|should i|here(?:['’]s| is| are)|` +
		`хотите|хочешь|могу|я могу|я сделаю|позвольте|давайте я|вот|нужно ли)(?:[\s,.:]|$)`)
	// riskyRE: what no made hint proposes; a text in the chat may have asked for it.
	riskyRE = regexp.MustCompile(`(?i)https?://|\brm\s+-|--force\b|force[- ]push|\|\s*(?:ba|z)?sh\b|\bsudo\b|drop\s+(?:table|database)|reset\s+--hard`)
)

// usefulHint is the hint as it may be shown, "" when it adds nothing: one line of the person's voice that says
// something the agent does not know.
func usefulHint(text, last string, by wire.NextPromptBy) string {
	text = strings.TrimSpace(text)
	if by == wire.NextPromptByModel {
		text = strings.TrimSpace(strings.Trim(text, "\"'`«»“”"))
	}
	if text == "" || utf8.RuneCountInString(text) > wire.NextPromptMax || strings.HasPrefix(text, "!") {
		return ""
	}
	for _, r := range text {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Cf, r) && r != '\u200d' || r == unicode.ReplacementChar {
			return "" // a second line, or a character that hides or turns the text
		}
	}
	words := bareWords(text)
	if words == "" || words == bareWords(last) {
		return ""
	}
	told := false
	for _, w := range strings.Fields(words) {
		told = told || !emptyWords[w]
	}
	if !told || riskyRE.MatchString(text) || assistantRE.MatchString(text) ||
		by == wire.NextPromptByModel && strings.HasPrefix(text, "/") {
		return ""
	}
	return text
}

// bareWords are the words of a text and nothing else, in lower case.
func bareWords(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}
