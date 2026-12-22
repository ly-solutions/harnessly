package convo

import (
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
// its own request, so nothing harnessly could ask is better or cheaper. Where the CLI has none, a small model of the
// chat's own provider is asked, when a page shows the chat with an empty composer and asks for it, once a turn.

const (
	// hintNativeWait is how long the CLI's own suggestion is waited for before the model is asked; hintNativeShort, once
	// hintMissesMost turns in a row brought none (it is off there, or its cache is cold).
	hintNativeWait  = 12 * time.Second
	hintNativeShort = 4 * time.Second
	hintMissesMost  = 2
	// LookHint is how often the box is looked at meanwhile.
	LookHint = 2 * time.Second
	// hintFresh: no hint is made for a turn that ended longer ago; its subject has left the person's head, and the
	// provider's cache.
	hintFresh = 30 * time.Minute
	// hintGap is the least time between two asks of the model in a chat.
	hintGap = time.Minute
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

// SuggestAsk is what a hint is made of: the chat title, the current turn (done or running), and recent earlier turns.
type SuggestAsk struct {
	Provider wire.Provider
	Model    *wire.Model
	Title    string
	Working  bool
	Message  string
	Replies  []string
	History  []SuggestTurn
	Earlier  []string
}

// hintMemo is what the actor keeps of its hints; nothing of it outlives the actor.
type hintMemo struct {
	asked      string    // the turn a hint was asked for last
	askedDone  bool      // whether a hint was already asked after this turn finished
	forWorking bool      // whether the current NextPrompt was made while the turn was still running
	until      time.Time // the CLI's own is waited for until then; zero when it is not
	misses     int       // the turns in a row the CLI had none for
	madeAt     time.Time // the last ask of the model
	text       string    // the made hint the person has not answered yet
	unused     int       // the made hints in a row they did not take
	skipped    int
	ghost      string // the last suggestion read off the box, and the turn it was read after
	ghostOf    string
}

func (c *conv) hintMode() wire.NextPromptMode {
	if c.d.NextPrompt == nil {
		return wire.NextPromptOff
	}
	return c.d.NextPrompt()
}

// suggest asks for a hint for the last turn (while running or after it finished). The answer is accepted at once and
// promises nothing.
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
	if t == nil || t.ID != turnID || (t.Status != wire.TurnDone && t.Status != wire.TurnLive) || (t.Status == wire.TurnDone && t.EndedAt == nil) {
		return wire.Refused(wire.RefuseBadRequest)
	}
	if !c.hintStands(turnID) {
		return wire.Refused(wire.RefuseConflict)
	}
	accepted := wire.Accepted(wire.ChannelConvs, c.convsSeq())
	if !c.hintWorth() {
		return accepted
	}
	if t.Status == wire.TurnLive {
		if c.hint.asked == turnID || mode != wire.NextPromptEverywhere {
			return accepted
		}
		c.hint.asked, c.hint.askedDone = turnID, false
		c.makeHint(now, true, false)
		return accepted
	}
	ended := now.Sub(time.UnixMilli(*t.EndedAt))
	if (c.rec.NextPrompt != nil && !c.hint.forWorking) || (c.hint.asked == turnID && c.hint.askedDone) || ended > hintFresh {
		return accepted
	}
	upgrade := c.hint.asked == turnID && !c.hint.askedDone
	c.hint.asked, c.hint.askedDone = turnID, true
	if !native || c.rec.State.K == wire.StateStopped {
		c.makeHint(now, false, upgrade)
		return accepted
	}
	wait := hintNativeWait
	if c.hint.misses >= hintMissesMost || ended > hintNativeWait {
		wait = hintNativeShort
	}
	c.hint.until = now.Add(wait)
	c.observe(now)
	return accepted
}

// hintStands says whether a hint made for a turn fits the chat as it is: the turn is the last one (either done with
// nothing written after it, or currently running), and nothing asks or waits in the queue.
func (c *conv) hintStands(turnID string) bool {
	t := c.rec.LastTurn
	if c.deletedAt != 0 || t == nil || t.ID != turnID {
		return false
	}
	if c.rec.Gate != nil || c.rec.Queue.Count > 0 || c.rec.Limited != nil || c.rec.TerminalFailure != nil {
		return false
	}
	switch t.Status {
	case wire.TurnLive:
		return c.rec.State.K == wire.StateWorking
	case wire.TurnDone:
		if t.EndedAt == nil || c.lastWroteAt > *t.EndedAt || c.rec.BgAgents > 0 {
			return false
		}
		switch c.rec.State.K {
		case wire.StateIdle, wire.StateReady, wire.StateStopped:
			return true
		}
	}
	return false
}

// hintWorth: somebody writes in this chat. A delegated one hears from its parent, a test one from nobody.
func (c *conv) hintWorth() bool { return c.rec.ParentID == nil && !c.rec.Test }

// watchHint is the clock's turn: a hint that no longer fits goes, and the wait for the CLI's own ends in the model.
func (c *conv) watchHint(now time.Time) {
	c.dropHint()
	if c.hint.until.IsZero() || now.Before(c.hint.until) {
		return
	}
	c.hint.until = time.Time{}
	if (c.rec.NextPrompt == nil || c.hint.forWorking) && c.hintStands(c.hint.asked) && c.rec.LastTurn != nil && c.rec.LastTurn.Status == wire.TurnDone {
		c.hint.misses++
		c.makeHint(now, false, c.hint.forWorking)
	}
}

func (c *conv) dropHint() {
	h := c.rec.NextPrompt
	if h == nil {
		return
	}
	mode := c.hintMode()
	if c.hintStands(h.TurnID) && mode != wire.NextPromptOff && (mode == wire.NextPromptEverywhere || h.By == wire.NextPromptByHarness) {
		return
	}
	c.rec.NextPrompt = nil
	c.hint.forWorking = false
	c.touch()
}

// ghostOnScreen takes the suggestion Claude draws in its box, whoever looked and whenever: it costs nothing.
func (c *conv) ghostOnScreen(text string, now time.Time) {
	t := c.rec.LastTurn
	if text == "" || t == nil || t.Status != wire.TurnDone || (c.rec.NextPrompt != nil && !c.hint.forWorking) || c.hintMode() == wire.NextPromptOff || !c.hintStands(t.ID) || !c.hintWorth() {
		return
	}
	if text == c.hint.ghost && c.hint.ghostOf != t.ID {
		return // the same after another turn: a placeholder of the box, not a suggestion
	}
	c.hint.ghost, c.hint.ghostOf = text, t.ID
	c.hint.until, c.hint.misses = time.Time{}, 0
	c.setHint(t.ID, text, wire.NextPromptByHarness, now, false)
}

// makeHint asks the model, if the setting, the plan and the pace let it.
func (c *conv) makeHint(now time.Time, working, upgrade bool) {
	if c.d.Suggester == nil || c.hintMode() != wire.NextPromptEverywhere || !c.hintStands(c.hint.asked) ||
		(!upgrade && !c.hint.madeAt.IsZero() && now.Sub(c.hint.madeAt) < hintGap) || c.d.Spare != nil && !c.d.Spare(c.rec) {
		return
	}
	if !upgrade && c.hint.unused >= hintUnusedMost && c.hint.skipped < hintSkips {
		c.hint.skipped++
		return
	}
	turnID := c.hint.asked
	message, replies := c.turnTexts(turnID)
	if message == "" || (!working && len(replies) == 0) {
		return
	}
	history := c.recentTurnsBefore(turnID, hintEarlierTurns)
	earlier := make([]string, 0, len(history))
	for _, h := range history {
		earlier = append(earlier, h.Message)
	}
	ask := SuggestAsk{
		Provider: c.rec.Provider,
		Model:    c.rec.Model,
		Title:    c.rec.Title,
		Working:  working,
		Message:  message,
		Replies:  replies,
		History:  history,
		Earlier:  earlier,
	}
	c.hint.madeAt, c.hint.skipped = now, 0
	suggester := c.d.Suggester
	c.spawn(func() any {
		text, err := suggester(ask)
		if err != nil {
			return err
		}
		return text
	}, func(v any) {
		text, ok := v.(string)
		if !ok {
			c.d.Log.Warn("next prompt not made", "conv", c.rec.ID, "err", v)
			return
		}
		if c.hintMode() != wire.NextPromptEverywhere || !c.hintStands(turnID) {
			return
		}
		if working {
			if c.rec.NextPrompt == nil && c.rec.LastTurn != nil && c.rec.LastTurn.Status == wire.TurnLive {
				c.setHint(turnID, text, wire.NextPromptByModel, c.d.Clock.Now(), true)
			}
			return
		}
		if (c.rec.NextPrompt == nil || c.hint.forWorking) && c.rec.LastTurn != nil && c.rec.LastTurn.Status == wire.TurnDone {
			c.setHint(turnID, text, wire.NextPromptByModel, c.d.Clock.Now(), false)
		}
	})
}

// recentTurnsBefore returns up to n earlier turns before turnID, oldest first, with each turn's user message and replies.
func (c *conv) recentTurnsBefore(turnID string, n int) []SuggestTurn {
	_, entries, _ := c.fd.Snapshot(1 << 20)
	var turns []SuggestTurn
	index := map[string]int{}
	for _, e := range entries {
		if e.ID == turnID || (e.TurnID != nil && *e.TurnID == turnID) {
			break
		}
		switch e.T {
		case wire.EntryUser:
			if msg := strings.TrimSpace(attach.Strip(e.Text)); msg != "" {
				index[e.ID] = len(turns)
				turns = append(turns, SuggestTurn{Message: msg})
			}
		case wire.EntrySay:
			md := strings.TrimSpace(e.MD)
			if md == "" || len(turns) == 0 {
				continue
			}
			i := len(turns) - 1
			if e.TurnID != nil {
				if at, ok := index[*e.TurnID]; ok {
					i = at
				}
			}
			turns[i].Replies = append(turns[i].Replies, md)
		}
	}
	if len(turns) > n {
		turns = turns[len(turns)-n:]
	}
	return turns
}

// setHint puts a hint on the record if it says something.
func (c *conv) setHint(turnID, text string, by wire.NextPromptBy, now time.Time, forWorking bool) {
	message, _ := c.turnTexts(turnID)
	text = usefulHint(text, message, by)
	if text == "" || c.d.Secret != nil && c.d.Secret(text) {
		return
	}
	if by == wire.NextPromptByModel {
		c.hint.text = text
	}
	c.hint.forWorking = forWorking
	c.rec.NextPrompt = &wire.NextPrompt{Text: text, TurnID: turnID, By: by}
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
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) && r != '\u200d' || r == unicode.ReplacementChar {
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
	if !told || by == wire.NextPromptByModel && (strings.HasPrefix(text, "/") || assistantRE.MatchString(text) || riskyRE.MatchString(text)) {
		return ""
	}
	return text
}

// bareWords are the words of a text and nothing else, in lower case.
func bareWords(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}
