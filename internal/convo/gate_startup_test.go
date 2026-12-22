package convo

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

const startupKeyScreen = `
 Detected a custom API key in your environment
 ANTHROPIC_API_KEY: private-fixture-marker

 Do you want to use this API key?
    Yes
  ❯ No (recommended)

 Enter to confirm · Esc to cancel
`

func startingWithMenu(t *testing.T, provider wire.Provider, menu string, first *wire.FirstMessage) *rig {
	t.Helper()
	r := newRig(t)
	r.id = r.made(r.do(wire.ConversationCreateCmd{OpID: "start", Cwd: "/w", Provider: provider, First: first}))
	r.pane.screen = menu
	if err := r.rt.Attach(r.id, "s1", r.path, "sess"); err != nil {
		t.Fatal(err)
	}
	for range 12 {
		r.tick(time.Second)
	}
	return r
}

func TestStartupCredentialChoice(t *testing.T) {
	r := startingWithMenu(t, wire.ProviderClaude, startupKeyScreen, nil)
	p := r.waitsOnOneCard(t)
	if p.State.Refused != nil || len(p.Options) != 2 || p.TurnID != nil {
		t.Fatalf("startup choice: options=%d refused=%v", len(p.Options), p.State.Refused)
	}
	for range 12 {
		r.tick(time.Second)
	}
	r.hook("session-start")
	if again := r.waitsOnOneCard(t); again.ID != p.ID || len(r.pane.calls) != 0 {
		t.Fatal("repeated observations or a session hook created or answered another card")
	}
	for _, event := range r.pub.all {
		raw, err := json.Marshal(event.e)
		if err != nil || strings.Contains(string(raw), "private-fixture-marker") {
			t.Fatal("credential hint appeared on the wire")
		}
	}
	r.pane.onSend = func(call string) {
		if call == "keys:Enter" {
			r.idle()
		}
	}
	res := r.do(wire.DecideCmd{OpID: "choose", ConversationID: r.id, PermissionID: p.ID, OptionID: "2"})
	if res.R != wire.ResultAccepted || strings.Join(r.pane.calls, ",") != "keys:Enter" {
		t.Fatalf("decision: %s, input events: %d", res.R, len(r.pane.calls))
	}
	for range 12 {
		r.tick(time.Second)
	}
	if k := r.state().K; k != wire.StateReady && k != wire.StateIdle {
		t.Fatalf("agent status after startup: %s", k)
	}
}

func TestUnknownStartupMenuOffersTerminal(t *testing.T) {
	const menu = "\n Select account\n ❯ 1. private-fixture-marker\n   2. Other account\n Enter to confirm · Esc to cancel\n"
	for _, provider := range []wire.Provider{wire.ProviderClaude, wire.ProviderCodex} {
		t.Run(string(provider), func(t *testing.T) {
			r := startingWithMenu(t, provider, menu, nil)
			p := r.waitsOnOneCard(t)
			if p.State.Refused == nil || len(p.Options) != 0 || p.PlanMD == nil || *p.PlanMD != startupTerminalRequest || len(r.pane.calls) != 0 {
				t.Fatal("unknown startup menu was not terminal-only")
			}
			r.idle()
			for range 12 {
				r.tick(time.Second)
			}
			if r.state().K == wire.StateWaitingPermission {
				t.Fatal("terminal answer did not clear the wait")
			}
		})
	}
}

// The agent's own sign-in at the start is told apart from a screen nobody knows: the card names what to do.
func TestStartupSignInIsNamed(t *testing.T) {
	for provider, screen := range map[wire.Provider]string{
		wire.ProviderClaude: "\n Login\n\n Select login method:\n\n ❯ 1. Claude account with subscription\n   2. Anthropic Console account\n\n Esc to cancel\n",
		// codex-rs/tui/src/onboarding/auth.rs, its snapshot test.
		wire.ProviderCodex: "\n  Choose how you want to use Codex.\n\n> 1. Sign in with ChatGPT\n     Usage included with Plus, Pro, Business, and Enterprise plans\n\n" +
			"  2. Sign in with Device Code\n     Sign in from another device with a one-time code\n\n  Press enter to continue\n",
	} {
		t.Run(string(provider), func(t *testing.T) {
			r := startingWithMenu(t, provider, screen, nil)
			p := r.waitsOnOneCard(t)
			if p.State.Refused == nil || len(p.Options) != 0 || p.PlanMD == nil || *p.PlanMD != startupSignInRequest || len(r.pane.calls) != 0 {
				t.Fatalf("the sign-in's card: %+v", p)
			}
			r.idle()
			for range 12 {
				r.tick(time.Second)
			}
			if k := r.state().K; k == wire.StateWaitingPermission {
				t.Fatalf("a sign-in done in the terminal left the card up: %s", k)
			}
		})
	}
}

// The first message travels with the CLI launch. A person may leave the credential card open for minutes.
func TestStartupGateKeepsTheCarriedFirstMessage(t *testing.T) {
	r := startingWithMenu(t, wire.ProviderClaude, startupKeyScreen,
		&wire.FirstMessage{ClientID: "first", Text: "hello", AttachmentIDs: []string{}})
	p := r.waitsOnOneCard(t)
	r.tick(11 * time.Minute)
	if m := r.message("first"); m.State.K != wire.MsgInInput || len(r.pane.calls) != 0 {
		t.Fatalf("first message while waiting: %s, input events: %d", m.State.K, len(r.pane.calls))
	}
	r.pane.onSend = func(call string) {
		if call == "keys:Enter" {
			r.idle()
		}
	}
	r.do(wire.DecideCmd{OpID: "choose", ConversationID: r.id, PermissionID: p.ID, OptionID: "2"})
	r.hook("prompt-submit")
	if m := r.message("first"); m.State.K != wire.MsgAccepted && m.State.K != wire.MsgInTurn {
		t.Fatalf("first message after launch: %s", m.State.K)
	}
}

func TestLateLaunchDialogRecoversAFailedStart(t *testing.T) {
	r := newRig(t)
	r.id = r.made(r.do(wire.ConversationCreateCmd{OpID: "start", Cwd: "/w", Provider: wire.ProviderClaude}))
	if err := r.rt.Attach(r.id, "s1", "", ""); err != nil {
		t.Fatal(err)
	}
	r.pane.screen = "Starting..."
	for range 11 {
		r.tick(time.Minute)
	}
	if r.state().K != wire.StateLaunchFailed {
		t.Fatal("launch did not reach its deadline")
	}
	r.pane.screen = startupKeyScreen
	for range 15 {
		r.tick(time.Second)
	}
	r.waitsOnOneCard(t)
}
