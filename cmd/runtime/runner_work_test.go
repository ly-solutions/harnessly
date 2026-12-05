package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestRunnerWorkOf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	_ = os.WriteFile(path, []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TodoWrite","input":{"todos":[{"content":"A","status":"completed"},{"content":"B","status":"in_progress"}]}}]}}`+"\n"), 0o600)
	rec := wire.Conversation{Title: "HRN-1", CreatedAt: 1000, TranscriptPath: path, State: wire.AgentState{K: wire.StateWorking}}
	w := runnerWorkOf(rec)
	if w.State != "working" || len(w.Plan) != 2 || w.Plan[1].State != "now" || w.StartedAt != 1000 {
		t.Fatalf("working: %+v", w)
	}
	end := wire.Ms(5000)
	rec.State = wire.AgentState{K: wire.StateReady}
	rec.LastTurn = &wire.TurnSummary{Status: wire.TurnDone, EndedAt: &end, Snippet: "Выкачено"}
	if w := runnerWorkOf(rec); w.State != "done" || w.Result != "Выкачено" || w.EndedAt != 5000 {
		t.Fatalf("done: %+v", w)
	}
}
