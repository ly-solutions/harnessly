package convo

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// The person takes another model of the agent the chat has: the move is called off, and the model changes as it does in
// a chat that goes nowhere.
func TestAnotherModelOfTheSameAgentCallsTheMoveOff(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "a long job")
	claude := w.now()
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.pendingIs(wire.TransferWaiting, wire.TransferWaitTurn)
	if res := w.pick(wire.ProviderClaude, "", "sonnet"); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if p := w.record().PendingModel; p == nil || p.ID != "sonnet" || p.Provider != "" || p.Phase != "" {
		t.Fatalf("pending: %+v", p)
	}
	w.answer("done")
	w.calm(10 * time.Second)
	if w.now() != claude || w.startsOf("codex") != 0 || w.record().Provider != wire.ProviderClaude {
		t.Fatalf("the chat moved after all\n%s", w.where())
	}
	// What that model does not have is refused, and changes nothing.
	before := w.record().PendingModel
	if res := w.pick(wire.ProviderClaude, "", "sonnet", func(m *wire.ModelCmd) { fast := true; m.Fast = &fast }); res.Code != wire.RefuseOptionUnknown {
		t.Fatalf("a fast sonnet: %+v", res)
	}
	if after := w.record().PendingModel; (before == nil) != (after == nil) {
		t.Fatalf("a refused choice left %+v after %+v", after, before)
	}
}

// The new agent is not up yet: another model of it is refused, not lost, and the start goes on.
func TestAnotherModelOfAnAgentThatStartsIsRefused(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	w.stop = true
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.pendingIs(wire.TransferStarting, "")
	if res := w.pick(wire.ProviderCodex, "", "gpt-6-astra"); res.Code != wire.RefuseConflict {
		t.Fatalf("%+v", res)
	}
	w.stop = false
	next := w.arrive(wire.ProviderCodex, "")
	if next.model.ID != "gpt-6.1-sol" {
		t.Fatalf("it started on %+v", next.model)
	}
}

// Who may move a chat, and which one: not somebody else's, not a deleted one, not one on its way to another machine.
func TestAMoveIsRefusedWhereItIsNotAllowed(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	refused := func(what string, want wire.RefuseCode, with ...func(*wire.ModelCmd)) {
		t.Helper()
		if res := w.pick(wire.ProviderCodex, "", "gpt-6.1-sol", with...); res.Code != want {
			t.Fatalf("%s: %+v, want %s", what, res, want)
		}
		if p := w.record().PendingModel; p != nil {
			t.Fatalf("%s: pending %+v", what, p)
		}
	}
	mode := wire.PermissionMode("bypassPermissions")
	refused("a move that asks for wider permissions", wire.RefuseBadRequest, func(m *wire.ModelCmd) { m.Permission = &mode })

	w.poke(func(c *conv) {
		c.rec.Person = "ann@example.com"
		cmd := wire.ModelCmd{OpID: "as", ID: w.id, Provider: wire.ProviderCodex, Model: "gpt-6.1-sol"}
		if res := c.requestSwitch(cmd, "bob@example.com", w.clock.Now()); res.Code != wire.RefuseForbidden {
			t.Errorf("another person's chat: %+v", res)
		}
	})
	w.rt.d.Moves = blockSet{w.id: true}
	refused("a chat on its way to another machine", wire.RefuseConflict)
	w.rt.d.Moves = nil

	launcher := w.rt.d.Launcher
	w.poke(func(c *conv) { c.d.Launcher = nil })
	refused("a runtime that cannot start agents", wire.RefuseUnsupported)
	w.poke(func(c *conv) { c.d.Launcher = launcher })

	if res := w.do(wire.ConversationDeleteCmd{OpID: "delete", ID: w.id}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if res := w.pick(wire.ProviderCodex, "", "gpt-6.1-sol"); res.Code != wire.RefuseNotFound {
		t.Fatalf("a deleted chat: %+v", res)
	}
}

// The agent asks to be changed itself (delegation's tool): the account is part of what it says, never guessed.
func TestAnAgentAsksForAnotherOne(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	cmd := wire.ModelCmd{OpID: "self", ID: w.id, Model: "grok-build"}
	for _, bad := range []struct {
		cmd     wire.ModelCmd
		p       wire.Provider
		profile string
	}{
		{cmd, "", ""},
		{wire.ModelCmd{OpID: "self", ID: w.id, Model: "grok-build", Provider: wire.ProviderClaude}, wire.ProviderCodex, "xai"},
		{wire.ModelCmd{OpID: "self", ID: w.id, Model: "grok-build", Profile: "glm"}, wire.ProviderCodex, "xai"},
	} {
		if res := w.rt.SwitchModel(t.Context(), bad.cmd, bad.p, bad.profile); res.Code != wire.RefuseBadRequest {
			t.Fatalf("%+v on %s/%s: %+v", bad.cmd, bad.p, bad.profile, res)
		}
	}
	if res := w.rt.SwitchModel(t.Context(), cmd, wire.ProviderCodex, "xai"); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	w.pendingIs(wire.TransferWaiting, wire.TransferWaitTurn)
	w.answer("done")
	if grok := w.arrive(wire.ProviderCodex, "xai"); grok.model.ID != "grok-build" {
		t.Fatalf("%+v", grok.model)
	}
}

// What was right when it was chosen may be wrong once the turn is over: the chat stays, and says why.
func TestAChoiceThatWentBadWhileItWaited(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "a long job")
	claude := w.now()
	w.pick(wire.ProviderCodex, "xai", "grok-build")
	w.pendingIs(wire.TransferWaiting, wire.TransferWaitTurn)
	w.seats.configured = false // its key was taken away meanwhile
	w.answer("done")
	w.until("the move ends", func() bool { return w.record().PendingModel == nil })
	rec := w.record()
	if w.now() != claude || rec.Provider != wire.ProviderClaude || len(rec.ModelLog) != 1 || rec.ModelLog[0].Refused == nil {
		t.Fatalf("%+v\n%s", rec.ModelLog, w.where())
	}
}

// The permissions the chat runs with go with it, as they are when it goes; a choice saved with other ones is refused.
func TestAMoveKeepsThePermissionsOfTheChat(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "a long job")
	modes := wire.PermissionModes
	if len(modes) < 2 {
		t.Skip("one mode")
	}
	w.poke(func(c *conv) { c.rec.RunsIn = modes[0] })
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.pendingIs(wire.TransferWaiting, wire.TransferWaitTurn)
	if p := w.record().PendingModel; p.Permission != modes[0] {
		t.Fatalf("the choice has %q, the chat %q", p.Permission, modes[0])
	}
	w.poke(func(c *conv) {
		if code := c.validateSwitch(&switchTarget{Provider: wire.ProviderCodex, Model: wire.Model{ID: "gpt-6.1-sol", Permission: modes[1]}}); code != wire.RefuseConflict {
			t.Errorf("other permissions than the chat's: %q", code)
		}
		c.rec.RunsIn = modes[1] // the person changed it in the terminal meanwhile
	})
	w.answer("done")
	if next := w.arrive(wire.ProviderCodex, ""); next.model.Permission != modes[1] {
		t.Fatalf("the new agent runs with %q", next.model.Permission)
	}
}

// Work the agent left in the background is waited for, and said; «now» does not wait for it.
func TestAMoveWaitsForTheWorkInTheBackground(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	bg := &fakeBackground{}
	task := shell("b1", "npm test", ms(w.clock.Now()))
	task.ConversationID = w.id
	bg.set(task)
	w.withBackground(bg)
	w.poke(func(c *conv) { c.bg = []wire.BackgroundTask{task} })
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.pendingIs(wire.TransferWaiting, wire.TransferWaitBackground)
	w.calm(30 * time.Second)
	if w.startsOf("codex") != 0 {
		t.Fatal("the work in the background was cut")
	}
	if res := w.pick(wire.ProviderCodex, "", "gpt-6.1-sol", rightNow); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	bg.set()
	w.arrive(wire.ProviderCodex, "")
}

// What an agent that is up has to do before it is stopped, said by what the chat knows of it.
func TestWhatAnAgentStillHasToDo(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	now := w.clock.Now()
	for name, tc := range map[string]struct {
		set  func(c *conv)
		want wire.TransferWait
	}{
		"nothing":                       {func(*conv) {}, ""},
		"keys on their way":             {func(c *conv) { c.typing = true }, wire.TransferWaitMessage},
		"its terminal being stopped":    {func(c *conv) { c.stoppingTerm = true }, wire.TransferWaitMessage},
		"its start":                     {func(c *conv) { c.rec.State.K = wire.StateStarting }, wire.TransferWaitAgent},
		"nobody knows what":             {func(c *conv) { c.rec.State.K = wire.StateUnknown }, wire.TransferWaitAgent},
		"subagents":                     {func(c *conv) { c.rec.BgAgents = 2 }, wire.TransferWaitBackground},
		"nothing, it is stopped":        {func(c *conv) { c.rec.State.K = wire.StateStopped; c.rec.BgAgents = 2 }, ""},
		"nothing, its limit is used up": {func(c *conv) { c.rec.Limited = &wire.LimitHold{}; c.rec.BgAgents = 2 }, ""},
	} {
		w.poke(func(c *conv) {
			rec, typing, stopping := c.rec, c.typing, c.stoppingTerm
			defer func() { c.rec, c.typing, c.stoppingTerm = rec, typing, stopping }()
			tc.set(c)
			if got := c.seatBusy(&move{To: switchTarget{Provider: wire.ProviderCodex}}, now); got != tc.want {
				t.Errorf("%s: %q, want %q", name, got, tc.want)
			}
		})
	}
}

// The last lines of a turn come a moment after the prompt is free: they are waited for, but not for good.
func TestAMoveWaitsForTheLastLinesOfATurn(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	mv := &move{To: switchTarget{Provider: wire.ProviderCodex}}
	w.poke(func(c *conv) {
		if c.fd.OpenTurn() == "" {
			t.Fatal("no turn is open")
		}
		c.rec.State.K = wire.StateReady
		now := w.clock.Now()
		for at, want := range []wire.TransferWait{wire.TransferWaitTurn, wire.TransferWaitTurn, ""} {
			if got := c.seatBusy(mv, now.Add(time.Duration(at)*moveOpenTurn*2/3)); got != want {
				t.Errorf("look %d: %q, want %q", at, got, want)
			}
		}
	})
}

// The person changes their mind while the old agent is being stopped: it is back with the next message, nothing else
// was started, and the message goes to it.
func TestAMoveCalledOffWhileTheOldAgentStops(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	claude := w.now()
	w.poke(func(c *conv) {
		now := w.clock.Now()
		if res := c.requestSwitch(wire.ModelCmd{OpID: "go", ID: w.id, Provider: wire.ProviderCodex, Model: "gpt-6.1-sol"}, "", now); res.R != wire.ResultAccepted {
			t.Errorf("%+v", res)
		}
		if p := c.rec.PendingModel; p == nil || p.Phase != wire.TransferClosing {
			t.Errorf("the old agent is not being stopped: %+v", p)
		}
		if res := c.requestSwitch(wire.ModelCmd{OpID: "stay", ID: w.id, Provider: wire.ProviderClaude, Model: "opus"}, "", now); res.R != wire.ResultAccepted {
			t.Errorf("%+v", res)
		}
	})
	w.calm(5 * time.Second)
	if rec := w.record(); rec.PendingModel != nil || rec.Provider != wire.ProviderClaude || len(rec.ModelLog) != 0 || w.startsOf("codex") != 0 {
		t.Fatalf("the chat went all the same\n%s", w.where())
	}
	if back := w.talk("question two", "answer two"); back.session != claude.session {
		t.Fatalf("%+v", back)
	}
	w.whole()
}

// An agent that cannot be stopped, or was never this runtime's to stop, keeps the chat.
func TestAMoveFromAnAgentThatCannotBeStopped(t *testing.T) {
	for name, tc := range map[string]struct {
		terms Terminals
		want  wire.RefuseCode
	}{
		"the stop fails":              {stuckTerms{owned: true}, wire.RefuseInternal},
		"a terminal of somebody else": {stuckTerms{}, wire.RefuseUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.chat(wire.ProviderClaude, "", "opus", "question one")
			w.answer("answer one")
			claude := w.now()
			w.poke(func(c *conv) { c.d.Terminals = tc.terms })
			w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
			w.until("the move ends", func() bool { return w.record().PendingModel == nil })
			rec := w.record()
			if w.now() != claude || len(rec.ModelLog) != 1 || rec.ModelLog[0].Refused == nil || *rec.ModelLog[0].Refused != tc.want {
				t.Fatalf("%+v", rec.ModelLog)
			}
		})
	}
}

type stuckTerms struct{ owned bool }

func (s stuckTerms) Owned(string) bool              { return s.owned }
func (stuckTerms) Sample(string) (PaneSample, bool) { return idleTree(), true }
func (stuckTerms) Watched(string, string) bool      { return false }
func (stuckTerms) Stop(string) (int64, error)       { return 0, errors.New("tmux does not answer") }

// A record an earlier runtime left with a choice of the agent the chat has by now is a plain change of its model.
func TestAnEarlierRecordsChoiceOfTheAgentItHas(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.poke(func(c *conv) {
		c.rec.PendingModel = &wire.PendingModel{ID: "sonnet", Provider: wire.ProviderClaude, Since: ms(w.clock.Now()), Applying: true}
		c.restoreMove(nil)
		if p := c.rec.PendingModel; c.mv != nil || p == nil || p.ID != "sonnet" || p.Provider != "" || p.Applying {
			t.Errorf("a move %+v, pending %+v", c.mv, p)
		}
	})
}

// A branch off a turn of an earlier agent that the feed has not read back to since the runtime started.
func TestABranchOffATurnLongAgo(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "red question")
	w.answer("red answer")
	at := w.turnOf("red question")
	codex := w.move(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.takesOver(codex, "codex has read it")
	big := strings.Repeat("a line nobody needs\n", 40_000)
	for _, q := range []string{"green", "blue", "grey"} {
		w.ask(q + " question")
		w.now().tool("cat "+q, big)
		w.answer(q + " answer")
	}
	w.reboot()
	w.calm(3 * time.Second)
	res := w.do(wire.ConversationForkCmd{OpID: "fork", ID: w.id, AtTurn: &at})
	if res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if first := w.starts[len(w.starts)-1].First; !strings.Contains(first, "red answer") || strings.Contains(first, "green question") {
		t.Fatalf("the branch:\n%.400s", first)
	}
	none := "c:00000000-0000-4000-8000-999999999999#0"
	if res := w.do(wire.ConversationForkCmd{OpID: "fork-none", ID: w.id, AtTurn: &none}); res.Code != wire.RefuseNotFound {
		t.Fatalf("a turn that is not there: %+v", res)
	}
}

// Codex forks its own session, and the branch shows what the agents before it did.
func TestABranchOfACodexThatTookTheChatOver(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "red question")
	w.answer("red answer")
	codex := w.move(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.takesOver(codex, "codex has read it")
	w.talk("green question", "green answer")
	res := w.do(wire.ConversationForkCmd{OpID: "fork", ID: w.id})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("%+v", res)
	}
	req := w.starts[len(w.starts)-1]
	if !req.Fork || req.ResumeSessionID != codex.session {
		t.Fatalf("the CLI was asked for %+v", req)
	}
	w.due = nil
	source := w.id
	w.id = *res.ID
	if got := w.readByAgent(); len(got) != 2 || got[0] != "red question" || got[1] != "red answer" {
		t.Fatalf("before its own session the branch shows %q", got)
	}
	w.id = source
	w.whole()
}

// Where a transcript is kept: beside the CLI's own, a copy when a link cannot be made, nothing when there is no file.
func TestATranscriptIsKept(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "cli", "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(from), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(from, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s := &Store{dir: filepath.Join(dir, "v2")}
	kept := s.keepLeg("tab-a", from)
	if kept == "" || read(kept) != "{}\n" || s.keepLeg("tab-a", from) != kept {
		t.Fatalf("kept at %q", kept)
	}
	if got := s.keepLeg("tab-a", filepath.Join(dir, "none")); got != "" {
		t.Fatalf("a file that is not there is kept at %q", got)
	}

	// A copy, for a store on another disk than the CLI's.
	to := filepath.Join(dir, "copy.jsonl")
	if err := copyFile(from, to); err != nil || read(to) != "{}\n" {
		t.Fatalf("the copy: %v", err)
	}
	if err := copyFile(from, to); err == nil {
		t.Fatal("a copy went over a file that was there")
	}
	for _, bad := range [][2]string{{filepath.Join(dir, "none"), filepath.Join(dir, "x")}, {from, filepath.Join(dir, "no", "such", "x")}} {
		if err := linkOrCopy(bad[0], bad[1]); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%q: %v", bad, err)
		}
	}

	// The session an agent comes back to: there, put back, or gone.
	l := leg{Path: from, Kept: kept, Size: 3}
	if !comeBack(l) {
		t.Fatal("a session that is there")
	}
	if l.Size = 30; comeBack(l) {
		t.Fatal("a session that was cut is come back to")
	}
	l.Size = 3
	if err := os.RemoveAll(filepath.Dir(from)); err != nil {
		t.Fatal(err)
	}
	if !comeBack(l) || read(from) != "{}\n" {
		t.Fatal("the kept session was not put back")
	}
	if comeBack(leg{Path: filepath.Join(dir, "none"), Size: 3}) {
		t.Fatal("a session nobody kept is come back to")
	}
	if comeBack(leg{Path: filepath.Join(to, "s.jsonl"), Kept: kept, Size: 3}) {
		t.Fatal("a session was put back under a file")
	}
}

// The chat has nothing to hand over yet, or no chat is there at all: the drafts say so.
func TestTheDraftsOfAChatWithoutHistory(t *testing.T) {
	w := newWorld(t)
	w.goes["claude"] = startNoCli
	w.id = w.made(w.do(wire.ConversationCreateCmd{OpID: "create", Provider: wire.ProviderClaude, Cwd: w.dir, Model: &wire.Model{ID: "opus"},
		First: &wire.FirstMessage{ClientID: "first", Text: "do the thing", AttachmentIDs: []string{}}}))
	w.until("the start failed", func() bool { return w.state().K == wire.StateLaunchFailed })
	for id, want := range map[string]error{w.id: ErrNoTranscript, "tab-none": ErrNotFound} {
		if _, err := w.rt.Excerpt(id, "", "", ""); !errors.Is(err, want) {
			t.Fatalf("the excerpt of %s: %v", id, err)
		}
		if _, err := w.rt.History(id); !errors.Is(err, want) {
			t.Fatalf("the history of %s: %v", id, err)
		}
	}
	if res := w.do(wire.ConversationHandoffCmd{OpID: "handoff", ID: w.id, Provider: wire.ProviderCodex, Mode: wire.HandoffHistory, ArtifactID: "none"}); res.R != wire.ResultRefused {
		t.Fatalf("a handoff of a file that is not there: %+v", res)
	}
}
