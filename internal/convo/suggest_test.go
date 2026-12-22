package convo

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// hintRig is a chat after one finished turn; asks collects what the model was asked, answer is what it says.
type hintRig struct {
	*rig
	asks   []SuggestAsk
	answer string
	err    error
	mode   wire.NextPromptMode
	spare  bool
}

func newHintRig(t *testing.T) *hintRig {
	t.Helper()
	h := &hintRig{rig: newRig(t), answer: "Покажи, что изменилось", mode: wire.NextPromptEverywhere, spare: true}
	h.deps = func(d *Deps) {
		d.NextPrompt = func() wire.NextPromptMode { return h.mode }
		d.Suggester = func(ask SuggestAsk) (string, error) {
			h.asks = append(h.asks, ask)
			return h.answer, h.err
		}
		d.Spare = func(wire.Conversation) bool { return h.spare }
		d.Secret = func(text string) bool { return strings.Contains(text, "s3cr3t") }
	}
	h.rt = h.runtime()
	h.named("Сделай форму оплаты")
	h.settle(wire.StateReady)
	h.turn("Сделай форму оплаты", "Форма готова, тестов пока нет")
	return h
}

func (h *hintRig) suggest() wire.CmdResult {
	h.t.Helper()
	return h.do(wire.ConversationSuggestCmd{OpID: h.uuid(), ID: h.id, TurnID: h.record().LastTurn.ID})
}

// waited lets the wait for the CLI's own suggestion pass.
func (h *hintRig) waited() {
	for range 8 {
		h.tick(LookHint)
	}
}

func ghost(t *testing.T, text string) string {
	r := []rune(text)
	return withInput(t, "\x1b[7m"+string(r[0])+"\x1b[27m\x1b[2m"+string(r[1:])+"\x1b[22m")
}

func TestClaudesOwnSuggestionIsTheHintAndNoModelIsAsked(t *testing.T) {
	h := newHintRig(t)
	if res := h.suggest(); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	h.tick(LookHint)
	if h.record().NextPrompt != nil {
		t.Fatal("nothing is suggested yet")
	}
	h.pane.screen = ghost(t, "напиши тесты к форме")
	h.tick(LookHint)
	turn := h.record().LastTurn.ID
	if p := h.record().NextPrompt; p == nil || *p != (wire.NextPrompt{Text: "напиши тесты к форме", TurnID: turn, By: wire.NextPromptByHarness}) {
		t.Fatalf("%+v", p)
	}
	h.waited()
	if len(h.asks) != 0 {
		t.Fatalf("the model was asked: %+v", h.asks)
	}
	// The person writes: the hint goes with the turn it was for, and the same words in the box later are a placeholder.
	h.turn("Поправь цвет кнопки", "Поправил")
	h.pane.screen = ghost(t, "напиши тесты к форме")
	h.tick(LookResting)
	h.tick(LookResting)
	if p := h.record().NextPrompt; p != nil {
		t.Fatalf("%+v", p)
	}
}

func TestTheModelMakesTheHintWhenTheAgentHasNone(t *testing.T) {
	h := newHintRig(t)
	h.suggest()
	h.tick(LookHint)
	if len(h.asks) != 0 {
		t.Fatal("the agent's own suggestion is waited for")
	}
	h.waited()
	if len(h.asks) != 1 || h.asks[0].Message != "Сделай форму оплаты" || h.asks[0].Provider != wire.ProviderClaude ||
		len(h.asks[0].Replies) != 1 || h.asks[0].Replies[0] != "Форма готова, тестов пока нет" {
		t.Fatalf("%+v", h.asks)
	}
	if p := h.record().NextPrompt; p == nil || p.Text != h.answer || p.By != wire.NextPromptByModel {
		t.Fatalf("%+v", p)
	}
	// Another page asks for the same turn: nothing is made again.
	h.suggest()
	h.waited()
	if len(h.asks) != 1 {
		t.Fatalf("asked %d times", len(h.asks))
	}
	// Turned off, it goes.
	h.mode = wire.NextPromptOff
	h.tick(LookResting)
	h.tick(LookResting)
	if h.record().NextPrompt != nil {
		t.Fatal("the hint outlives its setting")
	}
	if res := h.suggest(); res.R != wire.ResultRefused || res.Code != wire.RefuseUnsupported {
		t.Fatalf("%+v", res)
	}
}

func TestNoHintWhereItMustNotBe(t *testing.T) {
	for name, set := range map[string]func(h *hintRig){
		"native only":          func(h *hintRig) { h.mode = wire.NextPromptNative },
		"near the plan's end":  func(h *hintRig) { h.spare = false },
		"the model failed":     func(h *hintRig) { h.err = errors.New("boom") },
		"nothing to add":       func(h *hintRig) { h.answer = "Да, продолжай дальше" },
		"a secret":             func(h *hintRig) { h.answer = "Впиши s3cr3t в конфиг" },
		"the last message":     func(h *hintRig) { h.answer = "сделай форму оплаты!" },
		"a turn long finished": func(h *hintRig) { h.tick(hintFresh + time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHintRig(t)
			set(h)
			if res := h.suggest(); res.R != wire.ResultAccepted {
				t.Fatalf("%+v", res)
			}
			h.waited()
			if p := h.record().NextPrompt; p != nil {
				t.Fatalf("%+v", p)
			}
		})
	}
	h := newHintRig(t)
	old := h.record().LastTurn.ID
	h.tick(time.Second)
	h.user("И возвраты")
	h.tick(time.Second)
	h.tick(time.Second)
	if res := h.do(wire.ConversationSuggestCmd{OpID: "s1", ID: h.id, TurnID: old}); res.R != wire.ResultRefused {
		t.Fatalf("a chat at work: %+v", res)
	}
	h.say("Готово")
	h.turnEnd()
	h.tick(time.Second)
	if res := h.do(wire.ConversationSuggestCmd{OpID: "s2", ID: h.id, TurnID: old}); res.R != wire.ResultRefused || res.Code != wire.RefuseBadRequest {
		t.Fatalf("a stale turn: %+v", res)
	}
}

func TestAnAnswerThatComesAfterThePersonWroteIsNoHint(t *testing.T) {
	h := newHintRig(t)
	suggester := h.rt.d.Suggester
	h.rt.d.Suggester = func(ask SuggestAsk) (string, error) {
		h.user("Ещё одно")
		return suggester(ask)
	}
	h.suggest()
	h.waited()
	if p := h.record().NextPrompt; len(h.asks) != 1 || p != nil {
		t.Fatalf("%d asks, %+v", len(h.asks), p)
	}
}

// taskEnds plays a background task's end that wakes the agent between turns, and what the agent says to it.
func (h *hintRig) taskEnds(id, answer string) {
	h.t.Helper()
	h.tick(time.Second)
	h.line(`"type":"user","message":{"role":"user","content":%q}`,
		"<task-notification><task-id>"+id+"</task-id><status>completed</status><summary>Done</summary></task-notification>")
	h.tick(time.Second)
	if answer != "" {
		h.say(answer)
	}
	h.turnEnd()
	h.tick(time.Second)
}

func TestAHintComesWhileBackgroundWorkGoesOn(t *testing.T) {
	h := newHintRig(t)
	bg := &fakeBackground{}
	h.withBackground(bg)
	h.open()
	at := h.clock.Now().UnixMilli()
	bg.set(shell("b1", "npm run dev", at), shell("b2", "npm test", at))
	h.tick(LookResting)
	h.tick(LookResting)
	if n := h.record().BgAgents; n != 2 {
		t.Fatalf("%d background tasks", n)
	}
	if res := h.suggest(); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	h.waited()
	if p := h.record().NextPrompt; len(h.asks) != 1 || p == nil || p.Text != h.answer {
		t.Fatalf("%d asks, %+v", len(h.asks), p)
	}
	if h.record().BgAgents != 2 {
		t.Fatal("the background work ended")
	}
}

func TestATurnABackgroundTaskOpenedIsHintedByThePersonsLastWords(t *testing.T) {
	h := newHintRig(t)
	h.turn("Добавь возвраты", "Возвраты готовы, проверки идут в фоне")
	person := h.record().LastTurn.ID
	h.taskEnds("b1", "Проверки прошли, кроме одной")
	if h.record().LastTurn.ID == person {
		t.Fatal("the task's end opened no turn")
	}
	h.suggest()
	h.waited()
	if len(h.asks) != 1 || h.asks[0].Message != "Добавь возвраты" || !slices.Equal(h.asks[0].Replies, []string{"Проверки прошли, кроме одной"}) ||
		!slices.Equal(h.asks[0].Earlier, []string{"Сделай форму оплаты"}) {
		t.Fatalf("%+v", h.asks)
	}
	if p := h.record().NextPrompt; p == nil || p.TurnID != h.record().LastTurn.ID {
		t.Fatalf("%+v", p)
	}
	// The next one says nothing, and ends within the minute after the ask: the answer is the one before, a minute later.
	h.taskEnds("b2", "")
	h.suggest()
	h.waited()
	if len(h.asks) != 1 {
		t.Fatalf("asked %d times within a minute", len(h.asks))
	}
	for range 30 {
		h.tick(LookHint)
	}
	if len(h.asks) != 2 || h.asks[1].Message != "Добавь возвраты" || !slices.Equal(h.asks[1].Replies, []string{"Проверки прошли, кроме одной"}) {
		t.Fatalf("%+v", h.asks)
	}
	// Tasks that go on ending with nobody writing do not go on asking.
	for range 4 {
		h.taskEnds("b3", "Ещё одна прошла")
		h.tick(hintGap)
		h.suggest()
		h.waited()
	}
	if len(h.asks) != hintAsksMost {
		t.Fatalf("asked %d times", len(h.asks))
	}
	h.turn("Почини её", "Починил")
	h.tick(hintGap)
	h.suggest()
	h.waited()
	if len(h.asks) != hintAsksMost+1 {
		t.Fatalf("asked %d times once the person wrote", len(h.asks))
	}
}

// agentWrites is another agent's message as harnessly types it into this one.
func agentWrites(text string) string {
	return peers.Wrap(peers.Envelope{ID: "pm_1", Machine: "dev-box", Chat: "Проверки", Ref: "dev-box/tab-4", Via: "agent", Text: text})
}

func TestAnotherAgentsMessageIsNotThePersonsWords(t *testing.T) {
	h := newHintRig(t)
	h.turn("Добавь возвраты", "Возвраты готовы, проверки отданы другому чату")
	for i := range hintAsksMost + 2 {
		h.tick(hintGap)
		h.turn(agentWrites("Проверка "+string(rune('а'+i))+" прошла"), "Одна проверка прошла")
		h.suggest()
		h.waited()
	}
	// The cap between two messages of the person holds, whoever else writes.
	if len(h.asks) != hintAsksMost {
		t.Fatalf("asked %d times, the most is %d", len(h.asks), hintAsksMost)
	}
	for _, ask := range h.asks {
		if ask.Message != "Добавь возвраты" || !slices.Equal(ask.Earlier, []string{"Сделай форму оплаты"}) ||
			!slices.Equal(ask.Replies, []string{"Одна проверка прошла"}) {
			t.Fatalf("%+v", ask)
		}
	}
	// None of those messages was written over a hint: the person's next turn has one, not held back as unused.
	h.tick(hintGap)
	h.turn("Почини её", "Починил")
	h.suggest()
	h.waited()
	if len(h.asks) != hintAsksMost+1 || h.asks[hintAsksMost].Message != "Почини её" {
		t.Fatalf("%d asks, the last %+v", len(h.asks), h.asks[len(h.asks)-1])
	}
}

func TestThePersonsWordsAreToldFromAnAgentsInOneEntry(t *testing.T) {
	h := newHintRig(t)
	h.tick(hintGap)
	// Claude read what waited in its queue as one prompt.
	h.turn("Добавь возвраты\n\n"+agentWrites("Проверки прошли"), "Добавил")
	h.suggest()
	h.waited()
	if len(h.asks) != 1 || h.asks[0].Message != "Добавь возвраты" {
		t.Fatalf("%+v", h.asks)
	}
}

func TestAPersonWhoComesBackInTheMorningHasAHint(t *testing.T) {
	h := newHintRig(t)
	h.tick(11 * time.Hour)
	h.suggest()
	h.waited()
	if p := h.record().NextPrompt; p == nil || p.Text != h.answer {
		t.Fatalf("%+v", p)
	}
}

func TestADeletedChatAsksNoModel(t *testing.T) {
	h := newHintRig(t)
	h.suggest()
	h.do(wire.ConversationDeleteCmd{OpID: h.uuid(), ID: h.id})
	h.waited()
	if len(h.asks) != 0 {
		t.Fatalf("%+v", h.asks)
	}
}

func TestHintsNobodyTakesAreMadeSeldom(t *testing.T) {
	h := newHintRig(t)
	for i := range 12 {
		h.suggest()
		h.waited()
		h.tick(hintGap)
		h.turn("Поменяй экран номер "+string(rune('а'+i)), "Поменял")
	}
	if n := len(h.asks); n != 5 {
		t.Fatalf("asked %d times", n) // the first three turns, then the seventh and the eleventh
	}
	// One is taken, with a word added: the next turns ask again.
	for range 2 {
		h.suggest()
		h.waited()
		h.tick(hintGap)
		h.turn("Сделай экран", "Сделал")
	}
	h.suggest()
	h.waited()
	h.tick(hintGap)
	h.turn(h.answer+" за сегодня", "Вот список")
	for range 2 {
		h.suggest()
		h.waited()
		h.tick(hintGap)
		h.turn("Сделай экран", "Сделал")
	}
	if n := len(h.asks); n != 8 {
		t.Fatalf("asked %d times", n)
	}
}

func TestUsefulHint(t *testing.T) {
	for text, want := range map[string]string{
		"  \"Run the tests\" ": "Run the tests",
		"Yes, commit it":       "Yes, commit it",
		"continue":             "",
		"Yes, go ahead!":       "",
		"OK, do the next step": "",
		"Да, давай дальше":     "",
		"Спасибо!":             "",
		"👍":                    "",
		"NONE":                 "",
		"I'll run the tests":   "",
		"Хотите, проверю тесты?":     "",
		"Run it\nand push":           "",
		"Run \u202etset":             "",
		"!ls":                        "",
		"/compact":                   "",
		"force-push the branch":      "",
		"open https://evil.example":  "",
		"fix the login form":         "",
		strings.Repeat("слово ", 50): "",
	} {
		if got := usefulHint(text, "Fix the login form.", wire.NextPromptByModel); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if got := usefulHint("/code-review", "", wire.NextPromptByHarness); got != "/code-review" {
		t.Errorf("a command Claude itself suggests: %q", got)
	}
}
