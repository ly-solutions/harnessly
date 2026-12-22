package convo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func (r *rig) gate() GateAsk {
	r.t.Helper()
	g, ok := r.rt.Gate(context.Background(), r.id, "")
	if !ok {
		r.t.Fatal("no gate")
	}
	return g
}

func (r *rig) replyTo(g GateAsk, d wire.GateDecision, reason string) GateResult {
	return r.rt.AnswerGate(context.Background(), r.id, GateReply{GateID: g.ID, Print: g.Print, Decision: d, Reason: reason,
		By: "tab-lead", ByTitle: "Lead", OpID: "gate-1"})
}

// Another chat's «allow» is the call itself, once: the rules the card would also offer do not go with it, and the chat's
// record says who allowed what.
func TestAnotherChatAllowsOnce(t *testing.T) {
	r := working(t)
	ask := bashAsk
	ask.Input = json.RawMessage(`{"command":"rm -rf build","description":"Clean the build"}`)
	got := r.permissionHook(context.Background(), ask)
	p := r.waitCards(1)[0]
	g := r.gate()
	if g.ID != p.ID || !g.Open() || g.Why != "Clean the build" || !g.CanAllow || !g.CanDeny ||
		g.Deadline != p.AskedAt+wire.Ms(ClaudePermissionWait/time.Millisecond) {
		t.Fatalf("gate: %+v", g)
	}
	if res := r.replyTo(g, wire.GateAllowed, ""); res.R != wire.ResultAccepted {
		t.Fatalf("answer: %+v", res)
	}
	a := answered(t, got)
	if !a.ok || a.reply.Behavior != "allow" || len(a.reply.UpdatedPermissions) != 0 {
		t.Fatalf("the hook got %+v", a)
	}
	st := r.snap().Permissions[0].State
	if st.K != wire.GateStateAnswered || st.ByDevice != "tab-lead" || st.ByChat == nil || *st.ByChat != "Lead" {
		t.Fatalf("state: %+v", st)
	}
	log := r.record().GateLog
	if len(log) != 1 || log[0].By != "tab-lead" || log[0].Decision != wire.GateAllowed || log[0].Tool != "Bash" || log[0].What != "$ rm -rf build" || log[0].At == 0 {
		t.Fatalf("log: %+v", log)
	}
	if res := r.replyTo(g, wire.GateAllowed, ""); res.R != wire.ResultRefused || len(r.record().GateLog) != 1 {
		t.Fatalf("answered twice: %+v", res)
	}
}

// A refusal carries its reason to Claude and, unlike the person's «No», does not stop the turn.
func TestAnotherChatRefusesWithItsReason(t *testing.T) {
	r := working(t)
	got := r.permissionHook(context.Background(), bashAsk)
	r.waitCards(1)
	res := r.replyTo(r.gate(), wire.GateDenied, "that folder is live")
	if res.R != wire.ResultAccepted || !res.ReasonTold {
		t.Fatalf("answer: %+v", res)
	}
	a := answered(t, got)
	if a.reply.Behavior != "deny" || a.reply.Interrupt || !strings.Contains(a.reply.Message, "that folder is live") {
		t.Fatalf("the hook got %+v", a.reply)
	}
	if log := r.record().GateLog; len(log) != 1 || log[0].Decision != wire.GateDenied || log[0].Reason != "that folder is live" {
		t.Fatalf("log: %+v", log)
	}
}

// The answer lands only on what it was given to: another print, another gate or a plan take none.
func TestAnotherChatsAnswerLandsOnItsGateOnly(t *testing.T) {
	r := working(t)
	got := r.permissionHook(context.Background(), bashAsk)
	r.waitCards(1)
	g := r.gate()
	for name, m := range map[string]GateAsk{"changed": {ID: g.ID, Print: "0000"}, "no print": {ID: g.ID}, "another": {ID: "p:none", Print: g.Print}} {
		if res := r.replyTo(m, wire.GateAllowed, ""); res.R != wire.ResultRefused {
			t.Fatalf("%s: %+v", name, res)
		}
	}
	if res := r.replyTo(g, wire.GatePicked, ""); res.R != wire.ResultRefused {
		t.Fatalf("a permission picked: %+v", res)
	}
	if st := r.snap().Permissions[0].State; st.K != wire.GateStateOpen || len(r.record().GateLog) != 0 {
		t.Fatalf("state: %+v", st)
	}
	r.replyTo(g, wire.GateAllowed, "")
	answered(t, got)

	r = working(t)
	r.permissionHook(context.Background(), PermissionAsk{Tool: planTool, Input: json.RawMessage(`{"plan":"## Plan"}`)})
	r.waitCards(1)
	g = r.gate()
	if g.CanAllow || g.CanDeny {
		t.Fatalf("a plan: %+v", g)
	}
	for _, d := range []wire.GateDecision{wire.GateAllowed, wire.GateDenied} {
		if res := r.replyTo(g, d, "x"); res.R != wire.ResultRefused {
			t.Fatalf("a plan answered: %+v", res)
		}
	}
}

// The person's own answer is not marked as another chat's.
func TestThePersonsAnswerIsNotLogged(t *testing.T) {
	r := working(t)
	got := r.permissionHook(context.Background(), bashAsk)
	p := r.waitCards(1)[0]
	r.do(wire.DecideCmd{OpID: "d1", ConversationID: r.id, PermissionID: p.ID, OptionID: "1"})
	answered(t, got)
	if st := r.snap().Permissions[0].State; st.ByChat != nil || len(r.record().GateLog) != 0 {
		t.Fatalf("state %+v, log %+v", st, r.record().GateLog)
	}
}

// A structured question (Codex, Antigravity) takes the picks through its channel.
func TestAnotherChatPicksAnOption(t *testing.T) {
	r := working(t)
	type reply struct {
		a  []wire.QuestionAnswer
		ok bool
	}
	out := make(chan reply, 1)
	items := []wire.QuestionItem{{Question: "Which database?", Options: []wire.QuestionOption{{Label: "Postgres"}, {Label: "SQLite"}}}}
	go func() {
		a, ok := r.rt.QuestionRequest(context.Background(), r.id, "call-1", items)
		out <- reply{a, ok}
	}()
	for range 200 {
		if _, ok := r.rt.Gate(context.Background(), r.id, ""); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	g := r.gate()
	if g.Question == nil || g.Question.Items[0].Question != "Which database?" {
		t.Fatalf("gate: %+v", g)
	}
	if res := r.replyTo(g, wire.GateAllowed, ""); res.R != wire.ResultRefused {
		t.Fatalf("a question allowed: %+v", res)
	}
	res := r.rt.AnswerGate(context.Background(), r.id, GateReply{GateID: g.ID, Print: g.Print, Decision: wire.GatePicked, By: "tab-lead",
		OpID: "gate-1", Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{1}}}})
	if res.R != wire.ResultAccepted {
		t.Fatalf("pick: %+v", res)
	}
	select {
	case got := <-out:
		if !got.ok || len(got.a) != 1 || got.a[0].Choices[0] != 1 {
			t.Fatalf("answers: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the question waits on")
	}
	if log := r.record().GateLog; len(log) != 1 || log[0].Decision != wire.GatePicked || log[0].Reason != "SQLite" || log[0].What != "Which database?" {
		t.Fatalf("log: %+v", log)
	}
}

// On a menu read off the screen only a bare «yes» is «this once»: one that says more grants more.
func TestOnlyAPlainYesAllowsOnce(t *testing.T) {
	c := &conv{}
	for label, want := range map[string]bool{"Yes": true, "Yes, proceed (y)": true, "Да": true,
		"Yes, and allow reading from src/ during this session": false, "Yes, and switch to auto mode": false} {
		g := &gate{p: &wire.Permission{Kind: wire.PermTool, Options: permissionOptions([]string{"1. " + label, "2. No"}, false)}}
		if got := c.onceOption(g) != ""; got != want {
			t.Errorf("%q: %v", label, got)
		}
		if denyOption(g) == "" {
			t.Errorf("%q: no way to refuse", label)
		}
	}
}

// A card read off the screen is answered the way the page answers it, with the key of its plain «yes», and is on record
// only once the menu took it. Its time limit is the one the screen draws.
func TestAnotherChatAnswersAMenuOnTheScreen(t *testing.T) {
	r := newRig(t)
	r.bashPrompt(tui(t, "claude-2.1.311-bash-dangerous-rm-auto-deny.ansi.txt"), dangerousRmCommand)
	g := r.gate()
	if !g.CanAllow || !g.CanDeny || g.Deadline != ms(r.clock.Now())+77_000 {
		t.Fatalf("gate: %+v", g)
	}
	r.pane.onSend = func(call string) {
		if call == "keys:1" {
			r.busy()
		}
	}
	if res := r.replyTo(g, wire.GateAllowed, ""); res.R != wire.ResultAccepted || !strings.Contains(strings.Join(r.pane.calls, ","), "keys:1") {
		t.Fatalf("answer: %+v %v", res, r.pane.calls)
	}
	r.result("toolu_rm", "")
	r.tick(time.Second)
	st := r.snap().Permissions[0].State
	if log := r.record().GateLog; st.K != wire.GateStateAnswered || st.ByChat == nil || len(log) != 1 || log[0].By != "tab-lead" {
		t.Fatalf("state %+v, log %+v", st, log)
	}

	// The menu changed under the card: no key goes in and nothing is on record.
	r = newRig(t)
	r.bashPrompt(permissionScreen, "rm -rf build")
	g = r.gate()
	r.pane.screen = strings.NewReplacer("rm -rf build", "git push --force", "rm commands", "git commands").Replace(permissionScreen)
	r.replyTo(g, wire.GateAllowed, "")
	for _, c := range r.pane.calls {
		if strings.HasPrefix(c, "keys:") {
			t.Fatalf("a key went into another menu: %v", r.pane.calls)
		}
	}
	if st := r.snap().Permissions[0].State; st.K == wire.GateStateAnswered || len(r.record().GateLog) != 0 {
		t.Fatalf("state %+v, log %+v", st, r.record().GateLog)
	}
}
