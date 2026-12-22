package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/screen"
	"github.com/ly-solutions/harnessly/internal/sockets"
	"github.com/ly-solutions/harnessly/internal/status"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

type noopBroadcaster struct{}

func (noopBroadcaster) Broadcast(any, *sockets.Client) {}
func (noopBroadcaster) Shutdown()                      {}

type noopLauncher struct{}

func (noopLauncher) Launch(convo.LaunchRequest) error { return nil }
func (noopLauncher) Resume(wire.Conversation) error   { return nil }

type noopMachine struct{}

func (noopMachine) Pane(string) typist.Pane  { return nil }
func (noopMachine) Probe(string) convo.Probe { return convo.Probe{Session: true, Foreground: true} }

func createStartingConv(t *testing.T, rt *convo.Runtime, provider wire.Provider, cwd, text string) string {
	t.Helper()
	res := rt.Do(context.Background(), "d", wire.ConversationCreateCmd{
		OpID:     "create-" + text,
		Provider: provider,
		Cwd:      cwd,
		First:    &wire.FirstMessage{ClientID: "m1", Text: text},
	})
	if res.R != wire.ResultAccepted || res.ID == nil || *res.ID == "" {
		t.Fatalf("ConversationCreate failed: %+v", res)
	}
	return *res.ID
}

// Hooks that arrive while a launch is still writing layout.json (before rt.Attach binds the tmux session to its
// conversation) must be held and replayed right after Attach so the chat never stays stuck in StateStarting.
func TestEarlyHooksBeforeAttachReplayAndStartTurn(t *testing.T) {
	rt := convo.NewInline(convo.Deps{
		MachineID: "m1",
		Machine:   noopMachine{},
		Launcher:  noopLauncher{},
		Publisher: &handoffTestPublisher{},
	})
	const promptText = "check my pitch decks"
	const session = "tk-ws-1-pane-1-tab-early1"
	const agentSID = "07e88fac-8258-496d-9c9d-4b98b77ef249"

	convID := createStartingConv(t, rt, wire.ProviderClaude, t.TempDir(), promptText)
	rec, ok := rt.Record(convID)
	if !ok || rec.State.K != wire.StateStarting {
		t.Fatalf("initial state = %+v, want starting", rec.State)
	}

	v := &v2Live{
		rt:      rt,
		kick:    make(chan struct{}, 1),
		starter: &v2Launcher{},
	}
	v.ready.Store(true)
	v.starter.starting.Store(1)

	// Simulate Claude firing SessionStart and UserPromptSubmit before rt.Attach runs.
	v.hook(session, agents.Event{Kind: agents.SessionStart, AgentSession: agentSID})
	v.hook(session, agents.Event{Kind: agents.PromptSubmit, AgentSession: agentSID, PromptHash: screen.MessageHash(promptText)})

	// Still starting before Attach, but hooks are buffered.
	if rec, _ = rt.Record(convID); rec.State.K != wire.StateStarting {
		t.Fatalf("before Attach state = %s, want starting", rec.State.K)
	}

	if err := rt.Attach(convID, session, "", ""); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	v.replayEarly(convID, session)
	v.starter.starting.Store(0)

	rec, ok = rt.Record(convID)
	if !ok {
		t.Fatalf("Record missing after Attach")
	}
	if rec.State.K != wire.StateWorking {
		t.Fatalf("state after replayEarly = %s, want working", rec.State.K)
	}
	v.earlyMu.Lock()
	remaining := len(v.earlyHooks[session]) + len(v.earlyMeta)
	v.earlyMu.Unlock()
	if remaining != 0 {
		t.Fatalf("early buffer not drained: %d", remaining)
	}
}

// Early ApplyHookMeta (e.g. Codex naming its rollout file before Attach) is held and applied once Attach completes.
func TestEarlyFollowMetaBeforeAttachReplaysTranscript(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "rollout-07e88fac-8258-496d-9c9d-4b98b77ef249.jsonl")
	if err := os.WriteFile(transcript, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := convo.NewInline(convo.Deps{
		MachineID: "m1",
		Machine:   noopMachine{},
		Launcher:  noopLauncher{},
		Publisher: &handoffTestPublisher{},
	})
	convID := createStartingConv(t, rt, wire.ProviderCodex, dir, "hello")
	const session = "tk-ws-1-pane-1-tab-early2"
	const agentSID = "07e88fac-8258-496d-9c9d-4b98b77ef249"

	v := &v2Live{
		rt:      rt,
		kick:    make(chan struct{}, 1),
		starter: &v2Launcher{},
	}
	v.ready.Store(true)
	v.starter.starting.Store(1)

	v.followSession(session, agentSID, transcript)
	if err := rt.Attach(convID, session, "", ""); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	v.replayEarly(convID, session)
	v.starter.starting.Store(0)

	rec, _ := rt.Record(convID)
	if rec.TranscriptPath != transcript || rec.AgentSessionID != agentSID {
		t.Fatalf("after replayEarly: transcript=%q sid=%q, want %q / %q", rec.TranscriptPath, rec.AgentSessionID, transcript, agentSID)
	}
}

// Even if an owned session missed its initial hooks, syncOnce catches up its transcript from the keeper.
func TestSyncOnceHealsOwnedSessionWithoutTranscript(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "07e88fac-8258-496d-9c9d-4b98b77ef249.jsonl")
	if err := os.WriteFile(transcript, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := convo.NewInline(convo.Deps{
		MachineID: "m1",
		Machine:   noopMachine{},
		Launcher:  noopLauncher{},
		Publisher: &handoffTestPublisher{},
	})
	convID := createStartingConv(t, rt, wire.ProviderClaude, dir, "hello")
	const session = "tk-ws-1-pane-1-tab-heal1"
	const agentSID = "07e88fac-8258-496d-9c9d-4b98b77ef249"
	if err := rt.Attach(convID, session, "", ""); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if !rt.OwnsSession(session) {
		t.Fatalf("expected rt to own session %s", session)
	}

	mgr := status.New(status.Deps{Tmux: coreTmux{}}, noopBroadcaster{})
	mgr.RegisterTab("tab-heal1", status.Entry{
		CliState:        status.Busy,
		WorkspaceID:     "ws-1",
		TmuxSession:     session,
		PanelType:       status.Some("claude-code"),
		AgentProviderID: status.Some(agents.Claude),
		AgentSessionID:  status.Some(agentSID),
		JSONLPath:       transcript,
	})
	c := &core{m: mgr}

	v := &v2Live{
		c:        c,
		rt:       rt,
		kick:     make(chan struct{}, 1),
		attached: map[string]attachedAs{},
		starter:  &v2Launcher{},
	}
	v.ready.Store(true)

	v.syncOnce()

	rec, _ := rt.Record(convID)
	if rec.TranscriptPath != transcript || rec.AgentSessionID != agentSID {
		t.Fatalf("after syncOnce: transcript=%q sid=%q, want %q / %q", rec.TranscriptPath, rec.AgentSessionID, transcript, agentSID)
	}
}
