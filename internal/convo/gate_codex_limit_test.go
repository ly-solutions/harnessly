package convo

import (
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

const codexLimitDialog = `
  Approaching rate limits
  Switch to gpt-6-luna for lower credit usage?

› 1. Switch to gpt-6-luna                   Fast and affordable model for easier
                                            tasks.
  2. Keep current model
  3. Keep current model (never show again)  Hide future rate limit reminders about
                                            switching models

  enter select · esc back
`

func TestCodexRateLimitBetweenTurns(t *testing.T) {
	r := codexRig(t, nil)
	idle := r.pane.screen
	r.pane.screen = codexLimitDialog
	r.tick(LookResting)
	p := r.waitsOnOneCard(t)
	if p.State.Refused != nil || len(p.Options) != 3 || p.Options[0].Label != "Switch to gpt-6-luna" ||
		p.Options[1].Label != "Keep current model" || p.Options[2].Label != "Keep current model (never show again)" {
		t.Fatalf("choices: %+v", p)
	}
	r.tick(LookResting)
	r.waitsOnOneCard(t)
	r.pane.onSend = func(call string) {
		if call == "keys:2" {
			r.pane.screen = idle
		}
	}
	res := r.do(wire.DecideCmd{OpID: "keep", ConversationID: r.id, PermissionID: p.ID, OptionID: "2"})
	if res.R != wire.ResultAccepted || r.typed("keys:2") != 1 {
		t.Fatalf("choice: %+v %v", res, r.pane.calls)
	}
}

func TestCodexRateLimitBelowPreviousAnswer(t *testing.T) {
	r := codexRig(t, nil)
	// A wide pane keeps the descriptions on the same line as the choices.
	r.pane.screen = `  All 24 tests passed. The changes are still local.

  Approaching rate limits
  Switch to gpt-6-luna for lower credit usage?

› 1. Switch to gpt-6-luna                   Fast and affordable model for easier tasks.
  2. Keep current model
  3. Keep current model (never show again)  Hide future rate limit reminders about switching models

  enter select · esc back
`
	r.tick(LookResting)
	p := r.waitsOnOneCard(t)
	if p.PlanMD == nil || *p.PlanMD != "Approaching rate limits\nSwitch to gpt-6-luna for lower credit usage?" || len(p.Options) != 3 {
		t.Fatalf("unexpected rate limit card: %+v", p)
	}
	// Resizing removes the previous answer and wraps descriptions.
	r.pane.screen = codexLimitDialog
	r.tick(LookResting)
	if next := r.waitsOnOneCard(t); next.ID != p.ID {
		t.Fatal("resizing replaced the rate limit card")
	}
}

func TestCodexPickerBetweenTurnsStaysInTerminal(t *testing.T) {
	for _, pane := range []string{"  Select model\n› 1. Alpha\n  2. Beta\n  enter select · esc back", strings.Replace(codexLimitDialog, "gpt-6-luna", "other", 1), codexLimitDialog + "\n› draft"} {
		r := codexRig(t, nil)
		r.pane.screen = pane
		r.tick(LookResting)
		r.tick(LookResting)
		if len(r.snap().Permissions) != 0 {
			t.Fatalf("unexpected card for %q", pane)
		}
	}
}
