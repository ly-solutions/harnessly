package convo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// fakeInput plays the agents' structured channel: what it was handed, and how it answers.
type fakeInput struct {
	got []InputMessage
	err error
}

func (f *fakeInput) Send(_ context.Context, _ wire.Conversation, m InputMessage) error {
	f.got = append(f.got, m)
	return f.err
}

// codexRig is a Codex chat at its prompt, with the structured channel in.
func codexRig(t *testing.T, in Input) *rig {
	t.Helper()
	r := newRig(t)
	r.deps = func(d *Deps) { d.Input = in }
	r.rt = r.runtime()
	r.pane.screen = tui(t, "codex-idle-placeholder.ansi.txt")
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Title: "work", Provider: wire.ProviderCodex, Cwd: "/w",
		TranscriptPath: r.path}}, nil)
	r.settle(wire.StateReady)
	return r
}

func (r *rig) typed(text string) int {
	n := 0
	for _, call := range r.pane.calls {
		if strings.Contains(call, text) {
			n++
		}
	}
	return n
}

// A message of a Codex chat with the channel goes over it: nothing is typed, the message is accepted by the channel's
// word, and the turn's end is the channel's to tell — the stop hook beside it does not end the turn a second time.
func TestAMessageGoesOverTheStructuredChannel(t *testing.T) {
	in := &fakeInput{}
	r := codexRig(t, in)
	if res := r.send("m1", "собери проект", wire.ModeQueue); res.R != wire.ResultQueued {
		t.Fatalf("%+v", res)
	}
	r.tick(time.Second)
	if len(in.got) != 1 || in.got[0].ClientID != "m1" || in.got[0].Text != "собери проект" {
		t.Fatalf("handed %+v", in.got)
	}
	if len(r.pane.calls) != 0 {
		t.Fatalf("typed %q", r.pane.calls)
	}
	if k := r.message("m1").State.K; k != wire.MsgAccepted && k != wire.MsgInTurn {
		t.Fatalf("m1 is %s", k)
	}
	r.hook("prompt-submit")
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("state %s", k)
	}
	r.hook("stop")
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("the hook ended the turn the channel owns: %s", k)
	}
	if err := r.rt.InputTurnEnded(r.id, false, ""); err != nil {
		t.Fatal(err)
	}
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("state %s after the channel's turn end", k)
	}
	// The channel is gone: the hook tells the ends again.
	r.rt.InputLost(r.id)
	r.hook("prompt-submit")
	r.hook("stop")
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("state %s after the hook's stop", k)
	}
	if len(in.got) != 1 {
		t.Fatalf("handed again: %+v", in.got)
	}
}

func TestAntigravityACPStatusAndContext(t *testing.T) {
	r := newRig(t)
	const session = "11111111-2222-4333-8444-555555555555"
	var used, limit int64
	r.deps = func(d *Deps) {
		d.Window = func(provider wire.Provider, id, _ string) (int64, int64) {
			if provider == wire.ProviderAntigravity && id == session {
				return used, limit
			}
			return 0, 0
		}
	}
	r.rt = r.runtime()
	r.pane.screen = tui(t, "codex-idle-placeholder.ansi.txt")
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Provider: wire.ProviderAntigravity, AgentSessionID: session}}, nil)
	r.hook("session-start")
	start := func() {
		t.Helper()
		if err := r.rt.InputTurnStarted(r.id); err != nil {
			t.Fatal(err)
		}
	}
	window := func(wantUsed, wantLimit int64) {
		t.Helper()
		got, err := r.rt.Context(context.Background(), r.id)
		if err != nil || got.UsedTokens != wantUsed || got.LimitTokens != wantLimit {
			t.Fatalf("context = %+v, %v; want %d/%d", got, err, wantUsed, wantLimit)
		}
	}
	if got, err := r.rt.Context(context.Background(), r.id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no ACP reading should be a missing context resource: %+v, %v", got, err)
	}
	start()
	if got := r.state().K; got != wire.StateWorking {
		t.Fatalf("before the first transcript line: %s", got)
	}
	r.tick(QuietAfter + time.Second)
	r.tick(QuietAfter + time.Second)
	if got := r.state().K; got != wire.StateWorking {
		t.Fatalf("a quiet ACP turn is still working, got %s", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reply := r.permissionHook(ctx, PermissionAsk{Tool: "Read", Cwd: "/w"})
	p := r.waitCards(1)[0]
	start()
	if got := r.state(); got.K != wire.StateWaitingPermission || got.PermissionID != p.ID {
		t.Fatalf("a replayed busy state closed the approval: %+v", got)
	}
	if res := r.do(wire.DecideCmd{OpID: "d1", ConversationID: r.id, PermissionID: p.ID, OptionID: p.Options[0].ID}); res.R != wire.ResultAccepted {
		t.Fatalf("decide: %+v", res)
	}
	if got := answered(t, reply); !got.ok || got.reply.Behavior != "allow" {
		t.Fatalf("ACP did not get the approval: %+v", got)
	}
	limit = 1048576
	window(0, 1048576)
	used = 29060
	if err := r.rt.InputTurnEnded(r.id, false, ""); err != nil {
		t.Fatal(err)
	}
	if got := r.state().K; got != wire.StateReady {
		t.Fatalf("after ACP ended the turn: %s", got)
	}
	window(29060, 1048576)
}

// Antigravity chats running over the ACP bridge deliver images and mid-turn steer over the structured channel;
// the terminal typist's screen check (which refuses images/steer for raw terminal TUI) must not hold them in agent-busy.
func TestAntigravityStructuredImagesAndSteerBypassTerminalScreen(t *testing.T) {
	in := &fakeInput{}
	r := newRig(t)
	r.deps = func(d *Deps) {
		d.Input = in
		d.Uploads = fakeUploads{
			"up_PIC": {ID: "up_PIC", Name: "shot.png", Kind: wire.AttachmentImage, Mime: "image/png"},
		}
	}
	r.rt = r.runtime()
	// Screen that raw terminal typist would reject for images and steer.
	r.pane.screen = "antigravity-acp bridge log\n"
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Provider: wire.ProviderAntigravity}}, nil)
	r.hook("session-start")
	if err := r.rt.InputTurnEnded(r.id, false, ""); err != nil {
		t.Fatal(err)
	}
	res := r.do(wire.SendCmd{
		OpID:           "m1",
		ConversationID: r.id,
		ClientID:       "m1",
		Text:           "посмотри скрин",
		AttachmentIDs:  []string{"up_PIC"},
		Mode:           wire.ModeQueue,
		Kind:           wire.KindPrompt,
	})
	if res.R != wire.ResultQueued && res.R != wire.ResultAccepted {
		t.Fatalf("send image: %+v", res)
	}
	r.tick(time.Second)
	if len(in.got) != 1 || len(in.got[0].Images) != 1 {
		t.Fatalf("image was not delivered to ACP input: %+v (msg=%+v)", in.got, r.message("m1"))
	}

	// While a turn is running, a steer message with text also goes straight to ACP instead of stalling.
	if err := r.rt.InputTurnStarted(r.id); err != nil {
		t.Fatal(err)
	}
	r.send("m-steer", "дополню промпт", wire.ModeSteer)
	r.tick(time.Second)
	if len(in.got) != 2 || in.got[1].Text != "дополню промпт" || !in.got[1].Steer {
		t.Fatalf("steer was not delivered to ACP input: %+v (msg=%+v)", in.got, r.message("m-steer"))
	}
}

// A channel that fails before the agent took anything loses no message: the same one is typed in the terminal, once,
// and the conversation stays with the terminal.
func TestAFailedChannelFallsBackToTyping(t *testing.T) {
	in := &fakeInput{err: errors.New("no app-server")}
	r := codexRig(t, in)
	r.send("m1", "первое", wire.ModeQueue)
	r.tick(time.Second)
	if len(in.got) != 1 || r.typed("первое") != 1 {
		t.Fatalf("handed %+v, typed %q", in.got, r.pane.calls)
	}
	if k := r.message("m1").State.K; k == wire.MsgFailed || k == wire.MsgCancelled {
		t.Fatalf("m1 is %s", k)
	}
	// The stop hook counts for a conversation that types.
	r.hook("prompt-submit")
	r.hook("stop")
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("state %s", k)
	}
	r.send("m2", "второе", wire.ModeQueue)
	r.tick(time.Second)
	if len(in.got) != 1 || r.typed("второе") != 1 {
		t.Fatalf("handed %+v, typed %q", in.got, r.pane.calls)
	}
}

// A channel that broke after the message was written does not know whether the agent has it: the message is neither
// typed nor handed over again, and waits for the transcript like a typed one.
func TestAnUncertainHandOverIsNeitherTypedNorRepeated(t *testing.T) {
	in := &fakeInput{err: ErrInputUncertain}
	r := codexRig(t, in)
	r.send("m1", "один раз", wire.ModeQueue)
	for range 5 {
		r.tick(time.Second)
	}
	if len(in.got) != 1 || len(r.pane.calls) != 0 {
		t.Fatalf("handed %+v, typed %q", in.got, r.pane.calls)
	}
	if k := r.message("m1").State.K; k != wire.MsgInInput {
		t.Fatalf("m1 is %s", k)
	}
}

// Without the channel, and for what the terminal reads as its own command, a Codex chat types as before.
func TestCommandsAndChatsWithoutTheChannelAreTyped(t *testing.T) {
	in := &fakeInput{}
	r := codexRig(t, in)
	r.send("m1", "/compact", wire.ModeQueue)
	r.tick(time.Second)
	if len(in.got) != 0 || r.typed("/compact") != 1 {
		t.Fatalf("handed %+v, typed %q", in.got, r.pane.calls)
	}
	plain := codexRig(t, nil)
	plain.send("m1", "как раньше", wire.ModeQueue)
	plain.tick(time.Second)
	if plain.typed("как раньше") != 1 {
		t.Fatalf("typed %q", plain.pane.calls)
	}
}

type fakeConfigInput struct {
	fakeInput
	configured int
}

func (f *fakeConfigInput) Configure(_ context.Context, _ wire.Conversation, _ string, _ *wire.Effort, _ wire.PermissionMode) error {
	f.configured++
	return nil
}

func TestAntigravityContextFallsBackToTranscriptAndLivePermissionUpdatesRunsIn(t *testing.T) {
	in := &fakeConfigInput{}
	r := newRig(t)
	r.deps = func(d *Deps) { d.Input = in }
	r.rt = r.runtime()
	home := t.TempDir()
	t.Setenv("HOME", home)
	const session = "22222222-3333-4444-8555-666666666666"
	path := filepath.Join(home, ".gemini", "antigravity-cli", "brain", session, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T17:12:46Z","content":"<USER_REQUEST>hi</USER_REQUEST>"}`+"\n"+
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T17:12:47Z","model":"gemini-4-neon-high","input_tokens":3000,"cache_read_tokens":97000,"content":"hello"}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Provider: wire.ProviderAntigravity, AgentSessionID: session,
		TranscriptPath: path}}, nil)
	r.rt.LaunchMode(r.id, wire.PermissionAsk)
	r.hook("session-start")
	got, err := r.rt.Context(context.Background(), r.id)
	if err != nil || got.UsedTokens != 100000 || got.LimitTokens != 1<<20 {
		t.Fatalf("transcript fallback context = %+v, %v; want 100000/%d", got, err, 1<<20)
	}
	bypass := wire.PermissionBypass
	if res := r.do(wire.ModelCmd{OpID: "m-perm", ID: r.id, Model: "gemini-4-neon", Permission: &bypass}); res.R != wire.ResultAccepted {
		t.Fatalf("model switch = %+v", res)
	}
	rec, ok := r.rt.Record(r.id)
	if !ok || rec.RunsIn != wire.PermissionBypass || in.configured != 1 {
		t.Fatalf("runsIn after live ACP permission change = %q (configured=%d)", rec.RunsIn, in.configured)
	}
}

func TestCodexNarrowTerminalKeepsTurnWorking(t *testing.T) {
	r := codexRig(t, nil)
	r.hook("prompt-submit")
	r.pane.screen = "• Planning initial UI prototype (2m 01s • …\n\n  ⚠ weekly 3% left\n─────\n› Ask Codex to do anything\n─────"
	for range 3 {
		r.tick(QuietAfter + time.Second)
	}
	if got := r.state().K; got != wire.StateWorking {
		t.Fatalf("active Codex in a narrow pane: %s", got)
	}
}

func TestAntigravityAskQuestionSurvivesTurnEndedAndSendsAnswer(t *testing.T) {
	in := &fakeConfigInput{}
	r := newRig(t)
	r.deps = func(d *Deps) { d.Input = in }
	r.rt = r.runtime()
	home := t.TempDir()
	t.Setenv("HOME", home)
	const session = "33333333-4444-5555-8666-777777777777"
	path := filepath.Join(home, ".gemini", "antigravity-cli", "brain", session, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-20T15:10:00Z","content":"<USER_REQUEST>/grill-me</USER_REQUEST>"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-20T15:11:00Z","content":"Pick one","tool_calls":[{"name":"ask_question","args":{"questions":"[{\"question\":\"Audience?\",\"options\":[\"VC\",\"Angel\"]}]"}}]}` + "\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Provider: wire.ProviderAntigravity, AgentSessionID: session,
		TranscriptPath: path}}, nil)
	r.hook("session-start")
	// Antigravity ACP ends session/prompt right after emitting ask_question.
	if err := r.rt.InputTurnEnded(r.id, false, ""); err != nil {
		t.Fatal(err)
	}
	if got := r.state().K; got != wire.StateWaitingQuestion {
		t.Fatalf("state after InputTurnEnded with ask_question = %s, want waiting-question", got)
	}
	snap := r.snap()
	if len(snap.Questions) != 1 || snap.Questions[0].State.K != wire.GateStateOpen {
		t.Fatalf("questions = %+v, want 1 open question", snap.Questions)
	}
	// Answering the question card resolves the gate into ready and immediately dispatches the answer to ACP Input.
	if res := r.do(wire.AnswerCmd{
		OpID: "ans-1", ConversationID: r.id, QuestionID: snap.Questions[0].ID,
		Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{1}}},
	}); res.R != wire.ResultAccepted {
		t.Fatalf("answer question = %+v", res)
	}
	r.tick(time.Second)
	if len(in.got) != 1 || in.got[0].Text != "Angel" {
		t.Fatalf("dispatched to ACP input = %+v, want [Angel]", in.got)
	}
}

func TestAntigravityLiveNowStreamsBeforeTranscriptFlushes(t *testing.T) {
	in := &fakeConfigInput{}
	r := newRig(t)
	r.deps = func(d *Deps) { d.Input = in }
	r.rt = r.runtime()
	home := t.TempDir()
	t.Setenv("HOME", home)
	const session = "44444444-5555-6666-8777-888888888888"
	path := filepath.Join(home, ".gemini", "antigravity-cli", "brain", session, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-21T17:50:00Z","content":"<USER_REQUEST>do it</USER_REQUEST>"}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Provider: wire.ProviderAntigravity, AgentSessionID: session,
		TranscriptPath: path}}, nil)
	r.hook("session-start")
	if err := r.rt.InputTurnStarted(r.id); err != nil {
		t.Fatal(err)
	}
	if err := r.rt.InputNow(r.id, wire.Now{Action: &wire.NowAction{Tool: "run_command", Summary: "vitest run turn.test.tsx"}}); err != nil {
		t.Fatal(err)
	}
	snap := r.snap()
	if snap.Now == nil || snap.Now.Action == nil || snap.Now.Action.Summary != "vitest run turn.test.tsx" {
		t.Fatalf("snap.Now = %+v, want live ACP action summary", snap.Now)
	}
}

// A Codex process survived the runtime restart at its prompt. The terminal
// showed the double-chevron composer, and the next message remained queued
// indefinitely because the initial unknown state never saw an idle screen.
func TestCodexFramedComposerWakesQueueOnRestart(t *testing.T) {
	in := &fakeInput{}
	r := codexRig(t, in)
	r.rt.Stop()
	rule := strings.Repeat("─", 80)
	r.pane.screen = rule + "\n» \x1b[2mAsk Codex to do anything\x1b[0m\n" + rule + "\n  GPT-6.3 Astra ultra · /work\n  ← for agents · ? for shortcuts\n"
	r.restart()
	if res := r.send("resume-one", "continue review", wire.ModeQueue); res.R != wire.ResultQueued {
		t.Fatalf("send: %+v", res)
	}
	for i := 0; i < 60 && len(in.got) == 0; i++ {
		r.tick(time.Second)
	}
	if len(in.got) != 1 || in.got[0].ClientID != "resume-one" || in.got[0].Text != "continue review" {
		t.Fatalf("after restart state=%s message=%+v calls=%+v", r.state().K, r.message("resume-one").State, in.got)
	}
	for range 4 {
		r.tick(time.Second)
	}
	if len(in.got) != 1 || len(r.pane.calls) != 0 {
		t.Fatalf("message submitted more than once: structured=%+v terminal=%v", in.got, r.pane.calls)
	}
}

func TestCodexFramedComposerRecoversOutstandingMessage(t *testing.T) {
	for _, tc := range []struct {
		name, prompt           string
		acknowledged           bool
		wantPastes, wantEnters int
	}{
		{"own draft", "work", false, 0, 1},
		{"foreign draft", "keep my draft", false, 0, 0},
		{"menu", " 1. Yes\n   2. No", false, 0, 0},
		{"empty field", "", false, 1, 1},
		{"already in transcript", "", true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := codexRig(t, nil)
			r.send("old", "work", wire.ModeQueue)
			if k := r.message("old").State.K; k != wire.MsgInInput {
				t.Fatalf("before restart: %s (%v)", k, r.pane.calls)
			}
			r.rt.Stop()
			r.clock.Sleep(time.Second)
			rule := strings.Repeat("─", 80)
			show := func(draft string) {
				r.pane.screen = rule + "\n» " + draft + "\n" + rule + "\n  GPT-6.3 Astra ultra · /work\n  ← for agents · ? for shortcuts\n"
			}
			show(tc.prompt)
			accept := func() {
				r.codexEvent(`{"type":"task_started","turn_id":"restored"}`)
				r.codexEvent(`{"type":"user_message","message":"work"}`)
				r.pane.screen = "• Working (1s • esc to interrupt)"
			}
			if tc.acknowledged {
				accept()
			}
			before := len(r.pane.calls)
			r.pane.onSend = func(call string) {
				switch call {
				case "paste:work":
					show("work")
				case "keys:Enter":
					accept()
				}
			}
			r.restart()
			for range 40 {
				r.tick(time.Second)
			}
			pasted, entered := 0, 0
			for _, call := range r.pane.calls[before:] {
				switch call {
				case "keys:Enter":
					entered++
				case "paste:work":
					pasted++
				default:
					t.Fatalf("unexpected input %q", call)
				}
			}
			if pasted != tc.wantPastes || entered != tc.wantEnters {
				t.Fatalf("after restart: got %d pastes, %d Enters; want %d/%d, message=%+v", pasted, entered, tc.wantPastes, tc.wantEnters, r.message("old").State)
			}
			if tc.acknowledged || tc.wantEnters == 1 {
				if k := r.message("old").State.K; k != wire.MsgInTurn && k != wire.MsgAccepted {
					t.Fatalf("not accepted: %s", k)
				}
			}
		})
	}
}
