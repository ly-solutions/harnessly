package convo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
			if !h.spare {
				return "", ErrHintReserve
			}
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
		"native only":         func(h *hintRig) { h.mode = wire.NextPromptNative },
		"near the plan's end": func(h *hintRig) { h.spare = false },
		"the model failed":    func(h *hintRig) { h.err = errors.New("boom") },
		"nothing to add":      func(h *hintRig) { h.answer = "Да, продолжай дальше" },
		"a secret":            func(h *hintRig) { h.answer = "Впиши s3cr3t в конфиг" },
		"the last message":    func(h *hintRig) { h.answer = "сделай форму оплаты!" },
		"a turn too old":      func(h *hintRig) { h.tick(hintReturnMax + time.Hour) },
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
		strings.Repeat("слово ", 80): "",
	} {
		if got := usefulHint(text, "Fix the login form.", wire.NextPromptByModel); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if got := usefulHint("/code-review", "", wire.NextPromptByHarness); got != "/code-review" {
		t.Errorf("a command Claude itself suggests: %q", got)
	}
	long := "Проверь, что при выборе другой машины вложения загружаются туда же, и добавь тест на переключение провайдера в форме"
	if got := usefulHint(long, "Почини вложения", wire.NextPromptByModel); got != long {
		t.Errorf("longer concrete hint rejected: %q", got)
	}
}

func TestWorkingTurnRefusesSuggestAndReturnChatUsesReturnAfter(t *testing.T) {
	h := newHintRig(t)
	h.tick(time.Second)
	h.user("Добавь поддержку возвратов")
	h.tick(time.Second)
	// Running turn: working hints are disabled by default.
	if res := h.suggest(); res.R != wire.ResultRefused || res.Code != wire.RefuseBadRequest {
		t.Fatalf("expected working suggest refused, got %+v", res)
	}
	if len(h.asks) != 0 {
		t.Fatalf("expected no model calls while working, got %+v", h.asks)
	}
	h.say("Возвраты готовы, но вебхук пока не проверял")
	h.turnEnd()
	// Returning to the chat after >30 min generates a chat_return hint scoped to this chat's work.
	h.tick(hintFresh + 15*time.Minute)
	h.answer = "Проверь обработку вебхука возврата и напиши тест"
	if res := h.suggest(); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	h.tick(time.Second)
	if len(h.asks) != 1 || h.asks[0].ReturnAfter <= hintFresh || h.asks[0].FirstMessage != "Сделай форму оплаты" {
		t.Fatalf("expected chat_return ask with goal and ReturnAfter, got %+v", h.asks)
	}
	if p := h.record().NextPrompt; p == nil || p.Text != h.answer {
		t.Fatalf("return hint not set: %+v", p)
	}
}

func TestHintRetryOnceAndOnlyWhileCurrent(t *testing.T) {
	for _, mode := range []string{"success", "failure", "stale"} {
		t.Run(mode, func(t *testing.T) {
			h := newHintRig(t)
			h.err = errors.New("timeout")
			h.suggest()
			h.waited()
			if len(h.asks) != 1 {
				t.Fatal(len(h.asks))
			}
			if mode == "success" {
				h.err = nil
			}
			if mode == "stale" {
				h.user("Другой вопрос")
				h.tick(time.Second)
			}
			h.tick(hintGap + time.Second)
			h.tick(hintGap + time.Second)
			want := 2
			if mode == "stale" {
				want = 1
			}
			if len(h.asks) != want || (h.record().NextPrompt != nil) != (mode == "success") {
				t.Fatalf("calls=%d hint=%v", len(h.asks), h.record().NextPrompt)
			}
		})
	}
}

func TestHintFallbackAfterAnUnusableNativeLine(t *testing.T) {
	h := newHintRig(t)
	h.poke(func(c *conv) {
		c.ghostOnScreen("Run a check", h.clock.Now())
		if c.rec.NextPrompt != nil {
			t.Fatal("terminal observation without a page request")
		}
	})
	h.suggest()
	h.poke(func(c *conv) {
		for _, bad := range []string{"Продолжай", "Use s3cr3t here", "sudo command"} {
			c.ghostOnScreen(bad, h.clock.Now())
		}
		if c.rec.NextPrompt != nil || c.hint.until.IsZero() {
			t.Fatal("a filtered native line consumed the request")
		}
	})
	h.waited()
	if len(h.asks) != 1 || h.record().NextPrompt == nil || h.record().NextPrompt.By != wire.NextPromptByModel {
		t.Fatalf("model calls = %d, hint = %+v", len(h.asks), h.record().NextPrompt)
	}
}

func TestHintEverywherePreservesTheProviderAndProfile(t *testing.T) {
	for _, provider := range []wire.Provider{wire.ProviderCodex, wire.ProviderAntigravity, wire.ProviderClaude} {
		t.Run(string(provider), func(t *testing.T) {
			h := newHintRig(t)
			model := &wire.Model{ID: "selected", Profile: "account"}
			h.poke(func(c *conv) {
				// Keep the fixture transcript and vary just the routing of the finished turn.
				c.rec.Provider, c.rec.Model = provider, model
			})
			h.suggest()
			h.suggest()
			h.waited()
			if len(h.asks) != 1 || h.asks[0].Provider != provider || h.asks[0].Model != model {
				t.Fatalf("routing or deduplication: %+v", h.asks)
			}
			if p := h.record().NextPrompt; p == nil || p.Text != h.answer || p.By != wire.NextPromptByModel {
				t.Fatalf("hint = %+v", p)
			}
		})
	}
}

func TestHintRetriesADeadlineOnceAndKeepsTheGap(t *testing.T) {
	h := newHintRig(t)
	h.err = context.DeadlineExceeded
	h.suggest()
	h.waited()
	if len(h.asks) != 1 || h.record().NextPrompt != nil {
		t.Fatal("a timeout should not be an answer")
	}
	h.tick(hintGap)
	h.tick(time.Second)
	h.tick(hintGap * 2)
	if len(h.asks) != 2 || h.record().NextPrompt != nil {
		t.Fatalf("expected a single retry, got %d attempts", len(h.asks))
	}
}

func TestHintActionContextHasOnlyToolKindsAndStatus(t *testing.T) {
	h := newHintRig(t)
	h.tick(time.Second)
	h.user("Проверь форму")
	h.tick(time.Second)
	h.tool("command-1", "echo private-argument")
	h.line(`"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"command-1","content":"private-output","is_error":true}]}`)
	h.say("Проверка пока не прошла")
	h.turnEnd()
	h.tick(time.Second)
	h.suggest()
	h.waited()
	if len(h.asks) != 1 || h.asks[0].ActionContext != "ERROR command" {
		t.Fatalf("unexpected action context: %+v", h.asks)
	}
}

func TestHintReturnReconsidersAnEmptyTurnOnlyOnce(t *testing.T) {
	h := newHintRig(t)
	h.answer = ""
	h.suggest()
	h.waited()
	h.tick(hintFresh + time.Minute)
	h.suggest()
	h.suggest()
	h.tick(time.Second)
	if len(h.asks) != 2 || h.asks[1].ReturnAfter < hintFresh {
		t.Fatalf("expected one return call: %+v", h.asks)
	}
}
