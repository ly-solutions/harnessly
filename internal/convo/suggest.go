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
	// hintFresh: no hint is made for a turn that ended longer ago. A day: a person comes back to the answer after a
	// notification, a meeting or a night, and an ask costs the same then (it is a small one of its own, not of the
	// chat's cache). The page keeps the same (web/app/next/bindings/next-prompt.ts, FRESH_MS).
	hintFresh = 24 * time.Hour
	// hintGap is the least time between two asks of the model in a chat.
	hintGap = time.Minute
	// After hintUnusedMost made hints in a row that the person wrote something else over, only every hintSkips+1st
	// turn asks for one.
	hintUnusedMost = 3
	hintSkips      = 3
	// hintAsksMost is how many times the model is asked between two messages of the person: background work that ends
	// piece by piece opens a turn each time, with nobody writing.
	hintAsksMost = 3
	// hintEarlier is how many of the person's messages before the turn's own the model is shown.
	hintEarlier = 3
)

// SuggestAsk is what a hint is made of: the person's last words, the agent's last answer to them, and what the person
// asked before.
type SuggestAsk struct {
	Provider wire.Provider
	Model    *wire.Model
	Message  string
	Replies  []string
	Earlier  []string
}

// hintMemo is what the actor keeps of its hints; nothing of it outlives the actor.
type hintMemo struct {
	asked   string    // the turn a hint was asked for last
	until   time.Time // the CLI's own is waited for until then; zero when it is not
	misses  int       // the turns in a row the CLI had none for
	missed  string    // the last of them
	madeAt  time.Time // the last ask of the model
	asks    int       // the asks of the model since the person wrote last
	text    string    // the made hint the person has not answered yet
	unused  int       // the made hints in a row they did not take
	skipped int
	ghost   string // the last suggestion read off the box, and the turn it was read after
	ghostOf string
}

func (c *conv) hintMode() wire.NextPromptMode {
	if c.d.NextPrompt == nil {
		return wire.NextPromptOff
	}
	return c.d.NextPrompt()
}

// suggest asks for a hint after the last turn. The answer is accepted at once and promises nothing.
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
	if !c.hintStands(turnID) {
		return wire.Refused(wire.RefuseConflict)
	}
	accepted := wire.Accepted(wire.ChannelConvs, c.convsSeq())
	ended := now.Sub(time.UnixMilli(*t.EndedAt))
	if c.rec.NextPrompt != nil || c.hint.asked == turnID || ended > hintFresh || !c.hintWorth() {
		return accepted
	}
	c.hint.asked = turnID
	if !native || c.rec.State.K == wire.StateStopped {
		c.makeHint(now)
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

// hintStands says whether a hint made for a turn fits the chat as it is: the turn is the last one and done, the person
// wrote nothing after it, and the agent is at rest: it does not work, ask or hold a queue. Background work that still
// runs is no hindrance: the agent has answered and the person may write.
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
	return c.rec.Gate == nil && c.rec.Queue.Count == 0 && c.rec.Limited == nil && c.rec.TerminalFailure == nil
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
	if c.rec.NextPrompt == nil && c.hintStands(c.hint.asked) {
		if c.hint.missed != c.hint.asked {
			c.hint.misses++
			c.hint.missed = c.hint.asked
		}
		c.makeHint(now)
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
	c.touch()
}

// ghostOnScreen takes the suggestion Claude draws in its box, whoever looked and whenever: it costs nothing.
func (c *conv) ghostOnScreen(text string, now time.Time) {
	t := c.rec.LastTurn
	if text == "" || t == nil || c.rec.NextPrompt != nil || c.hintMode() == wire.NextPromptOff || !c.hintStands(t.ID) || !c.hintWorth() {
		return
	}
	if text == c.hint.ghost && c.hint.ghostOf != t.ID {
		return // the same after another turn: a placeholder of the box, not a suggestion
	}
	c.hint.ghost, c.hint.ghostOf = text, t.ID
	c.hint.until, c.hint.misses = time.Time{}, 0
	c.setHint(t.ID, text, wire.NextPromptByHarness, now)
}

// makeHint asks the model, if the setting, the plan and the pace let it.
func (c *conv) makeHint(now time.Time) {
	if c.d.Suggester == nil || c.hintMode() != wire.NextPromptEverywhere || !c.hintStands(c.hint.asked) || c.hint.asks >= hintAsksMost {
		return
	}
	if next := c.hint.madeAt.Add(hintGap); !c.hint.madeAt.IsZero() && now.Before(next) {
		c.hint.until = next // a turn that background work opened comes right after the last ask: it waits for its minute
		return
	}
	if c.d.Spare != nil && !c.d.Spare(c.rec) {
		return
	}
	if c.hint.unused >= hintUnusedMost && c.hint.skipped < hintSkips {
		c.hint.skipped++
		return
	}
	turnID := c.hint.asked
	message, replies, at := c.hintTexts(turnID)
	if message == "" || len(replies) == 0 {
		return
	}
	earlier, _ := c.personWords(at - 1)
	ask := SuggestAsk{Provider: c.rec.Provider, Model: c.rec.Model, Message: message, Replies: replies, Earlier: lastOf(earlier, hintEarlier)}
	c.hint.madeAt, c.hint.skipped = now, 0
	c.hint.asks++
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
		if c.rec.NextPrompt == nil && c.hintMode() == wire.NextPromptEverywhere && c.hintStands(turnID) {
			c.setHint(turnID, text, wire.NextPromptByModel, c.d.Clock.Now())
		}
	})
}

// hintTexts are the person's last words, when they came, and the agent's last answer to them. They are the turn's own;
// a turn that the end of a background task or another agent's message opened has none of the person's, so there they
// are the last ones before it, and an answer it lacks is the one of the turn before.
func (c *conv) hintTexts(turnID string) (message string, replies []string, at wire.Ms) {
	if message, replies = c.turnTexts(turnID); message != "" {
		return message, replies, c.rec.LastTurn.StartedAt
	}
	_, entries, _ := c.fd.Snapshot(1 << 20)
	answered := ""
	for _, e := range entries {
		switch e.T {
		case wire.EntryUser:
			if text := strings.TrimSpace(attach.Strip(e.Text)); text != "" {
				message, replies, at, answered = text, nil, e.At, ""
			}
		case wire.EntrySay:
			md := strings.TrimSpace(e.MD)
			if md == "" || e.TurnID == nil {
				continue
			}
			if *e.TurnID != answered {
				replies, answered = nil, *e.TurnID
			}
			replies = append(replies, md)
		}
	}
	return message, replies, at
}

// setHint puts a hint on the record if it says something.
func (c *conv) setHint(turnID, text string, by wire.NextPromptBy, now time.Time) {
	message, _, _ := c.hintTexts(turnID)
	text = usefulHint(text, message, by)
	if text == "" || c.d.Secret != nil && c.d.Secret(text) {
		return
	}
	if by == wire.NextPromptByModel {
		c.hint.text = text
	}
	c.rec.NextPrompt = &wire.NextPrompt{Text: text, TurnID: turnID, By: by}
	c.touch()
	c.flush(now, true)
}

// hintAnswered counts whether the person took the hint they had: a message that begins with it did, edited or not.
func (c *conv) hintAnswered(message string) {
	c.hint.asks = 0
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
