package main

import (
	"github.com/ly-solutions/harnessly/internal/runnerwork"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// runnerWork is the answer of POST <platform>/runner-work: the «работа раннера» widget draws it.
type runnerWork struct {
	Title     string            `json:"title"`
	State     string            `json:"state"` // working | waiting | done | failed | stopped
	StartedAt int64             `json:"startedAt"`
	EndedAt   int64             `json:"endedAt,omitempty"`
	Model     string            `json:"model,omitempty"`
	Plan      []runnerwork.Step `json:"plan"`
	Action    string            `json:"action,omitempty"`
	Said      string            `json:"said,omitempty"`
	Derived   bool              `json:"derived,omitempty"`
	Result    string            `json:"result,omitempty"`
	Tools     int               `json:"tools"`
}

func runnerWorkOf(rec wire.Conversation) runnerWork {
	read := runnerwork.FromFile(rec.TranscriptPath)
	w := runnerWork{Title: rec.Title, StartedAt: int64(rec.CreatedAt), Plan: read.Plan, Action: read.Action, Said: read.Said, Derived: read.Derived}
	if w.Plan == nil {
		w.Plan = []runnerwork.Step{}
	}
	if rec.Model != nil {
		w.Model = rec.Model.ID
	}
	if rec.LastTurn != nil {
		w.Tools = rec.LastTurn.ToolCount
	}
	switch rec.State.K {
	case "working", "starting":
		w.State = "working"
	case "waiting-question", "waiting-permission":
		w.State = "waiting"
	case "launch-failed", "gone":
		w.State = "failed"
	default:
		w.State = "stopped"
		if t := rec.LastTurn; t != nil && t.EndedAt != nil {
			w.EndedAt = int64(*t.EndedAt)
			w.Result = t.Snippet
			w.State = "done"
			if t.Status == "failed" || t.Status == "interrupted" {
				w.State = "failed"
			}
		}
	}
	if rec.BgAgents > 0 && w.State == "done" {
		w.State, w.EndedAt, w.Result = "working", 0, "" // the agent still waits for its background work
	}
	return w
}
