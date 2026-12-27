package convo

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestHintAfterCodexModelSwitchKeepsManualTitleAndGap(t *testing.T) {
	h := newHintRig(t)
	h.poke(func(c *conv) {
		c.rec.Provider, c.rec.Model = wire.ProviderCodex, &wire.Model{ID: "first"}
	})
	if result := h.do(wire.ConversationRenameCmd{OpID: h.uuid(), ID: h.id, Title: "  Named by me  "}); result.R != wire.ResultAccepted {
		t.Fatalf("rename: %+v", result)
	}
	h.suggest()
	h.tick(time.Second)
	if h.record().NextPrompt == nil || len(h.asks) != 1 {
		t.Fatal("first model did not offer a hint")
	}
	h.poke(func(c *conv) { c.applied(&wire.Model{ID: "second"}, h.clock.Now()) })
	if c := h.record(); c.NextPrompt != nil || c.TitleSource != wire.TitleFromUser || c.Title != "Named by me" {
		t.Fatalf("after switch: hint=%v, source=%v, name=%q", c.NextPrompt, c.TitleSource, c.Title)
	}
	h.answer = "Проверь второй вариант"
	h.suggest()
	h.suggest()
	if len(h.asks) != 1 {
		t.Fatal("the model switch bypassed the minimum interval")
	}
	h.tick(hintGap)
	h.tick(time.Second)
	if len(h.asks) != 2 || h.asks[1].Model.ID != "second" || h.asks[1].Title != "Named by me" {
		t.Fatalf("second model request: %+v", h.asks)
	}
	if p := h.record().NextPrompt; p == nil || p.Text != h.answer {
		t.Fatalf("second hint: %+v", p)
	}
}

func TestHintRejectsWorkerAcrossModelRoundTrip(t *testing.T) {
	h := newHintRig(t)
	serve := h.rt.d.Suggester
	h.poke(func(c *conv) {
		c.rec.Provider, c.rec.Model = wire.ProviderCodex, &wire.Model{ID: "first"}
		// NewInline drains this worker on the actor before delivering its result.
		h.rt.d.Suggester = func(ask SuggestAsk) (string, error) {
			c.applied(&wire.Model{ID: "second"}, h.clock.Now())
			c.applied(&wire.Model{ID: "first"}, h.clock.Now())
			c.suggest(c.rec.LastTurn.ID, h.clock.Now())
			return serve(ask)
		}
	})
	h.suggest()
	h.tick(time.Second)
	if p := h.record().NextPrompt; len(h.asks) != 1 || p != nil {
		t.Fatalf("late hint after round trip: asks=%d hint=%v", len(h.asks), p)
	}
}
