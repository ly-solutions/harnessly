package convo

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/transcriptindex"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestReattachRetiresTranscriptAndOldRoute(t *testing.T) {
	r := newRig(t)
	ix := transcriptindex.New(transcriptindex.Options{})
	r.rt.d.Transcripts = ix
	r.open()
	r.settle(wire.StateReady)
	first := r.recordOf(r.id)
	for i := range 32 {
		path := filepath.Join(r.dir, itoa(int64(i))+".jsonl")
		if err := writeFile(path, ""); err != nil {
			t.Fatal(err)
		}
		if err := r.rt.Attach(r.id, "s1", path, ""); err != nil {
			t.Fatal(err)
		}
		if n := ix.Counters(); n.Files != 1 || n.Subs != 1 {
			t.Fatalf("attach %d kept %+v", i, n)
		}
	}
	r.machine.probes["next"] = r.machine.probes["s1"]
	r.machine.panes["next"] = r.pane
	if err := r.rt.Attach(r.id, "next", "", ""); err != nil {
		t.Fatal(err)
	}
	latest := r.recordOf(r.id)
	if err := r.rt.FollowTranscript(context.Background(), first, first.TranscriptPath, "old-session"); err != nil {
		t.Fatal(err)
	}
	if got := r.recordOf(r.id); got.TranscriptPath != latest.TranscriptPath || got.Session != "next" || r.rt.ConvOfSession("s1") != "" || r.rt.ConvOfSession("next") != r.id {
		t.Fatal("a stale lookup moved the chat back")
	}
	if res := r.do(wire.ConversationDeleteCmd{OpID: "delete", ID: r.id}); res.R != wire.ResultAccepted {
		t.Fatal(res)
	}
	before := ix.Counters()
	for range 20 {
		r.tick(time.Second)
	}
	if got := ix.Counters(); got.Files != 0 || got.Subs != 0 || got.Looks != before.Looks {
		t.Fatalf("polls resurrected a deleted feed: %+v -> %+v", before, got)
	}
	if res := r.do(wire.ConversationRestoreCmd{OpID: "restore", ID: r.id}); res.R != wire.ResultAccepted {
		t.Fatal(res)
	}
	r.tick(time.Second)
	if n := ix.Counters(); n.Files != 1 || n.Subs != 1 {
		t.Fatalf("restore did not resume the feed: %+v", n)
	}
	r.rt.Stop()
	if n := ix.Counters(); n.Files != 0 || n.Subs != 0 {
		t.Fatalf("stopped actor held %+v", n)
	}
}

func TestQueuedCallCancelledBeforeActorStarts(t *testing.T) {
	rt := New(Deps{})
	a := &actor{mail: make(chan func()), stop: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := false
	result := make(chan error, 1)
	go func() { result <- rt.callOn(ctx, a, func(*conv, time.Time) { ran = true }) }()
	turn := <-a.mail
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	turn()
	if ran {
		t.Fatal("the abandoned request still ran")
	}
}

func TestConcurrentImportAndStopKeepOneOwner(t *testing.T) {
	rt := New(Deps{MachineID: "test", Machine: &fakeMachine{}, Publisher: &fakePub{t: t, seqs: map[wire.Channel]int64{}}})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer rt.Stop()
	tabs := []ImportTab{{ID: "tab-once", Provider: wire.ProviderClaude}}
	start := make(chan struct{})
	counts := make(chan int, 16)
	for range cap(counts) {
		go func() { <-start; counts <- rt.Import(tabs, nil) }()
	}
	close(start)
	total := 0
	for range cap(counts) {
		total += <-counts
	}
	if total != 1 || rt.Loaded() != 1 {
		t.Fatalf("imported %d times, %d actors", total, rt.Loaded())
	}
	var stopped sync.WaitGroup
	for range 2 {
		stopped.Add(1)
		go func() { defer stopped.Done(); rt.Stop() }()
	}
	stopped.Wait()
	if n := rt.Import([]ImportTab{{ID: "tab-late", Provider: wire.ProviderClaude}}, nil); n != 0 {
		t.Fatal("actor added after shutdown")
	}
}

type abandonedCandidate struct{ aborted chan struct{} }

func (*abandonedCandidate) Commit() error { return nil }
func (c *abandonedCandidate) Abort()      { close(c.aborted) }

func TestPreparedSwitchIsReleasedIfMailboxCloses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &abandonedCandidate{aborted: make(chan struct{})}
	result := preparedSwitch{candidate: c}
	result.guard(ctx, nil, "tab-test")
	cancel()
	select {
	case <-c.aborted:
	case <-time.After(time.Second):
		t.Fatal("the unclaimed terminal survived its actor")
	}
	if result.claim() {
		t.Fatal("the cancelled result could still be committed")
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	c = &abandonedCandidate{aborted: make(chan struct{})}
	result = preparedSwitch{candidate: c}
	result.guard(ctx, nil, "tab-test")
	if !result.claim() {
		t.Fatal("the actor could not claim a ready terminal")
	}
	cancel()
	select {
	case <-c.aborted:
		t.Fatal("the live terminal was aborted")
	default:
	}
}
