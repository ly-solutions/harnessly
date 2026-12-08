package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents/antigravity"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity/acpbridge"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// startFakeBridge serves one minimal ACP bridge Unix socket that replies to hello/prompt/cancel/config.
func startFakeBridge(t *testing.T, sock string) (received func() []acpbridge.Request) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen %s: %v", sock, err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	})
	var mu sync.Mutex
	var reqs []acpbridge.Request
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var r acpbridge.Request
					if json.Unmarshal(sc.Bytes(), &r) != nil {
						continue
					}
					mu.Lock()
					reqs = append(reqs, r)
					mu.Unlock()
					rep := acpbridge.Reply{Req: r.Req, OK: true}
					if r.Op == "hello" || r.Op == "config" {
						rep.State = &acpbridge.State{Session: "75d22167-ba55-402b-bee1-e8d62b54cb85"}
					}
					raw, _ := json.Marshal(rep)
					_, _ = c.Write(append(raw, '\n'))
				}
			}(nc)
		}
	}()
	return func() []acpbridge.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]acpbridge.Request(nil), reqs...)
	}
}

func makeStaleSocket(t *testing.T, sock string) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen stale %s: %v", sock, err)
	}
	// Close the listener while keeping the socket file path on disk (simulates SIGKILL'd bridge).
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	_ = ln.Close()
	t.Cleanup(func() { _ = os.Remove(sock) })
}

func newTestAgyInput(t *testing.T) (*agyInput, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hagy-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	a := &agyInput{
		bound: map[string]agyBinding{},
		usage: map[string][2]int64{},
		tabOf: func(conv wire.Conversation) string {
			if conv.Session == "tk-ws-1-pane-1-tab-XmCU9I" {
				return "tab-XmCU9I"
			}
			return ""
		},
	}
	a.mgr = &acpbridge.Manager{Dir: dir, Sink: a}
	return a, dir
}

func TestAgyInputDeliversToResumedConvIDSocket(t *testing.T) {
	a, dir := newTestAgyInput(t)
	conv := wire.Conversation{ID: "tab-o3dm8mc51", Session: "tk-ws-1-pane-1-tab-XmCU9I"}
	got := startFakeBridge(t, filepath.Join(dir, conv.ID+".sock"))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.Send(ctx, conv, convo.InputMessage{ClientID: "m1", Text: "hello resumed"}); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if err := a.Interrupt(ctx, conv); err != nil {
		t.Fatalf("Interrupt failed: %v", err)
	}
	eff := wire.EffortHigh
	if err := a.Configure(ctx, conv, "gemini-4-neon", &eff, wire.PermissionBypass); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}

	var ops []string
	for _, r := range got() {
		ops = append(ops, r.Op)
	}
	want := []string{"hello", "prompt", "cancel", "config"}
	if len(ops) != len(want) {
		t.Fatalf("ops=%v want=%v", ops, want)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Fatalf("ops=%v want=%v", ops, want)
		}
	}
}

func TestAgyInputDeliversToFreshSessionTabSocket(t *testing.T) {
	a, dir := newTestAgyInput(t)
	conv := wire.Conversation{ID: "tab-o3dm8mc51", Session: "tk-ws-1-pane-1-tab-XmCU9I"}
	got := startFakeBridge(t, filepath.Join(dir, "tab-XmCU9I.sock"))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.Send(ctx, conv, convo.InputMessage{ClientID: "m2", Text: "hello fresh"}); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	reqs := got()
	if len(reqs) < 2 || reqs[1].Op != "prompt" || reqs[1].Text != "hello fresh" {
		t.Fatalf("unexpected requests: %+v", reqs)
	}
}

func TestAgyInputFallsThroughStaleSocketToLiveSocket(t *testing.T) {
	a, dir := newTestAgyInput(t)
	conv := wire.Conversation{ID: "tab-o3dm8mc51", Session: "tk-ws-1-pane-1-tab-XmCU9I"}
	// Stale conv.ID socket sits on disk while live bridge listens on sessionTab socket.
	makeStaleSocket(t, filepath.Join(dir, conv.ID+".sock"))
	got := startFakeBridge(t, filepath.Join(dir, "tab-XmCU9I.sock"))

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.Send(ctx, conv, convo.InputMessage{ClientID: "m3", Text: "fallthrough"}); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("fallthrough took too long (%v); stale socket should fail fast", elapsed)
	}
	reqs := got()
	if len(reqs) < 2 || reqs[1].Op != "prompt" || reqs[1].Text != "fallthrough" {
		t.Fatalf("unexpected requests: %+v", reqs)
	}
}

func TestAgyInputReturnsNoChannelWhenNeitherSocketExists(t *testing.T) {
	a, _ := newTestAgyInput(t)
	conv := wire.Conversation{ID: "tab-o3dm8mc51", Session: "tk-ws-1-pane-1-tab-XmCU9I"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := a.Send(ctx, conv, convo.InputMessage{ClientID: "m4", Text: "nobody"}); !errors.Is(err, acpbridge.ErrNoChannel) {
		t.Fatalf("err=%v want ErrNoChannel", err)
	}
}

func TestAgyInputStateBindsV2ConvWithoutLayoutTab(t *testing.T) {
	home := t.TempDir()
	rt := convo.New(convo.Deps{MachineID: "local", Publisher: &safeAccessPublisher{}, Machine: safeAccessMachine{}})
	t.Cleanup(rt.Stop)
	c := &core{cfg: coreConfig{Home: home, Tmux: tmux.New(tmux.Names{Prefix: "tk-"})}}
	v := &v2Live{c: c, rt: rt}
	a := newAgyInput(t.TempDir())
	v.configureAgyInput(a)

	const (
		convID    = "tab-x89tmsybk"
		session   = "tk-ws-HB3yox-pane-h3ZrDh-tab-1_-YFz"
		sessionID = "03a1802f-2489-416c-bb39-20759d4a91b0"
	)
	if n := rt.Import([]convo.ImportTab{{
		ID:       convID,
		Provider: wire.ProviderAntigravity,
		Cwd:      home,
	}}, nil); n != 1 {
		t.Fatalf("Import=%d want 1", n)
	}
	// First State arrives before Attach registers the tmux session: must NOT lock a.bound permanently.
	a.State("tab-1_-YFz", acpbridge.State{Session: sessionID})
	if rec, ok := rt.Record(convID); !ok || rec.AgentSessionID != "" {
		t.Fatalf("unexpected early bind: ok=%v rec=%+v", ok, rec)
	}

	// Attaching must recover even if the bridge sends no second State.
	if err := rt.Attach(convID, session, "", ""); err != nil {
		t.Fatalf("Attach session: %v", err)
	}
	a.attached("tab-1_-YFz")

	deadline := time.Now().Add(2 * time.Second)
	wantPath := antigravity.TranscriptPath(home, sessionID)
	for time.Now().Before(deadline) {
		if rec, ok := rt.Record(convID); ok && rec.AgentSessionID == sessionID && rec.TranscriptPath == wantPath {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	rec, _ := rt.Record(convID)
	t.Fatalf("transcript not bound: AgentSessionID=%q TranscriptPath=%q want=%q", rec.AgentSessionID, rec.TranscriptPath, wantPath)
}

func TestV2TmuxPaneDefersNativeOwnsCheck(t *testing.T) {
	calls := 0
	m := &v2Tmux{nativeOwns: func(string) bool {
		calls++
		return true
	}}
	p := m.Pane("tk-ws-1-pane-1-tab-1_-YFz")
	if calls != 0 {
		t.Fatalf("Pane() called nativeOwns eagerly %d times; want 0", calls)
	}
	owner, ok := p.(typist.NativeOwner)
	if !ok {
		t.Fatalf("Pane() did not return typist.NativeOwner")
	}
	if !owner.NativeAgentAlive() || calls != 1 {
		t.Fatalf("NativeAgentAlive() calls=%d want 1", calls)

	}
}
