package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/wire"
)

type handoffTestPublisher struct{ seq int64 }

func (p *handoffTestPublisher) Publish(wire.Channel, wire.Event) int64 {
	p.seq++
	return p.seq
}

func TestHistoryDraftSnapshotsWithoutAnAgentSessionOrNoteWriter(t *testing.T) {
	root := t.TempDir()
	transcript := filepath.Join(root, "active.jsonl")
	const source = "{\"type\":\"user\",\"sessionId\":\"private-session\",\"message\":{\"role\":\"user\",\"content\":\"one\"}}\n" +
		"{\"type\":\"assistant\",\"message\":{\"role\":\"assistant\",\"model\":\"private-model\",\"content\":[{\"type\":\"text\",\"text\":\"two\"}]}}\n"
	if err := os.WriteFile(transcript, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	artifacts, err := handoff.NewArtifactStore(root)
	if err != nil {
		t.Fatal(err)
	}
	rt := convo.NewInline(convo.Deps{MachineID: "m1", Handoffs: artifacts, Publisher: &handoffTestPublisher{}})
	rt.Import([]convo.ImportTab{{ID: "tab-source_123", Provider: wire.ProviderClaude, Cwd: "/w",
		TranscriptPath: transcript}}, nil)
	writes := 0
	h := &v2Handoff{rt: rt, write: func(context.Context, handoff.NoteRun) (string, error) {
		writes++
		return "note", nil
	}}
	draft, err := h.Draft(context.Background(), "tab-source_123", wire.HandoffDraftRequest{Mode: wire.DraftHistory})
	if err != nil {
		t.Fatal(err)
	}
	if draft.Mode != wire.DraftHistory || draft.Artifact == nil || draft.Artifact.Bytes == 0 || draft.Text != "" {
		t.Fatalf("draft: %+v", draft)
	}
	if writes != 0 {
		t.Fatalf("history called the note writer %d times", writes)
	}
}

// Antigravity cannot write a note on a fork of its session: the draft is refused, and Claude is not asked in its place.
func TestANoteOfAnotherAgentIsNotAskedOfClaude(t *testing.T) {
	artifacts, err := handoff.NewArtifactStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := convo.NewInline(convo.Deps{MachineID: "m1", Handoffs: artifacts, Publisher: &handoffTestPublisher{}})
	const session = "0199a213-81c0-7800-8aa1-bbab2a035a53"
	asked := []wire.Provider{}
	h := &v2Handoff{rt: rt, write: func(_ context.Context, run handoff.NoteRun) (string, error) {
		asked = append(asked, run.Provider)
		return "note", nil
	}}
	for id, p := range map[string]wire.Provider{"tab-agy_1": wire.ProviderAntigravity, "tab-cla_1": wire.ProviderClaude} {
		rt.Import([]convo.ImportTab{{ID: id, Provider: p, Cwd: "/w", TranscriptPath: filepath.Join(t.TempDir(), session+".jsonl")}}, nil)
		_, err := h.Draft(context.Background(), id, wire.HandoffDraftRequest{Mode: wire.DraftNote})
		if refused := errors.Is(err, wire.ErrDraftUnsupported); refused != (p == wire.ProviderAntigravity) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if len(asked) != 1 || asked[0] != wire.ProviderClaude {
		t.Errorf("asked %v", asked)
	}
}
