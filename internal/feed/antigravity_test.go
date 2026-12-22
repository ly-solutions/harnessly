package feed

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/transcript"
	"github.com/ly-solutions/harnessly/internal/transcriptindex"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestAntigravityIndexedSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ix := transcriptindex.New(transcriptindex.Options{Fresh: -1})
	s := &AntigravitySource{Root: filepath.Dir(path), Path: path, Index: ix}
	defer s.Close()
	s.Tail(100)
	line := `{"source":"MODEL","type":"PLANNER_RESPONSE","content":"hello","status":"DONE"}` + "\n"
	appendFile(t, path, line, os.O_APPEND)
	inc := s.Since()
	if len(inc.NewEntries) != 1 || inc.NewEntries[0].String("markdown") != "hello" {
		t.Fatal(inc)
	}
	if again := s.Since(); len(again.NewEntries) != 0 {
		t.Fatal("indexed replay", again)
	}
}

func TestAntigravitySourcePartialAndTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	user := `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>hi</USER_REQUEST>"}` + "\n"
	reply := `{"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"hello"}` + "\n"
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(user + reply[:20])
	s := &AntigravitySource{Root: filepath.Dir(path), Path: path}
	if c := s.Tail(100); len(c.Entries) != 1 {
		t.Fatal(c)
	}
	if inc := s.Since(); len(inc.NewEntries) != 0 {
		t.Fatal(inc)
	}
	write(user + reply)
	if inc := s.Since(); len(inc.NewEntries) != 1 {
		t.Fatal(inc)
	}
	if inc := s.Since(); len(inc.NewEntries) != 0 {
		t.Fatal("replay", inc)
	}
	write(user)
	if inc := s.Since(); len(inc.NewEntries) != 1 || inc.NewOffset != int64(len(user)) {
		t.Fatal("truncate", inc)
	}
}

func TestAntigravityDoneDoesNotEndTurnOrSettleTool(t *testing.T) {
	content := `{"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>draw</USER_REQUEST>"}` + "\n" +
		`{"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"generate_image","args":{"Prompt":"mug"}}]}` + "\n" +
		`{"source":"MODEL","type":"GENERIC","status":"DONE","content":"Generated image","media":[{"mime_type":"image/jpeg","uri":"file:///tmp/mug.jpg"}]}` + "\n" +
		`{"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"Done"}` + "\n"
	b := newBuilder("test", wire.Provider("antigravity"))
	entries := transcript.ParseAntigravityContent(content)
	for _, e := range entries {
		step := b.add(e, 0)
		for _, sig := range step.signals {
			if sig.K == SignalTurnEnded {
				t.Fatal("native step ended whole turn")
			}
		}
	}
	if b.open == nil {
		t.Fatal("turn became idle")
	}
	if len(b.entries) != 3 {
		t.Fatalf("entries: %d", len(b.entries))
	}
	if b.entries[1].OK == nil || !*b.entries[1].OK {
		t.Fatal("expected tool call settled after GENERIC response")
	}
	if img := b.entries[1].Images; img == nil || len(img.Done) != 1 || img.Done[0] != "/tmp/mug.jpg" {
		t.Fatal(img)
	}
	if b.entries[1].Output == nil {
		t.Fatal("expected GENERIC output attached to generate_image tool call")
	}
	// Replaying native bytes cannot create duplicate entries.
	for _, e := range entries {
		b.add(e, 0)
	}
	if len(b.entries) != 3 {
		t.Fatal("replay duplicated entries")
	}
}

// Results of a step of several calls land on their own calls whatever their order, a failed one fails its call, and
// a step of calls alone draws no empty answer.
func TestAntigravityResultsPairByStep(t *testing.T) {
	content := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>go</USER_REQUEST>"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-test","tool_calls":[` +
		`{"name":"run_command","args":{"CommandLine":"\"false\""}},{"name":"generate_image","args":{"Prompt":"\"mug\""}}]}` + "\n" +
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Generated image","media":[{"mime_type":"image/jpeg","uri":"file:///tmp/mug.jpg"}]}` + "\n" +
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Command exited with code 1.\n\nCommand output:\nboom"}` + "\n"
	b := newBuilder("test", wire.Provider("antigravity"))
	for _, e := range transcript.ParseAntigravityContent(content) {
		b.add(e, 0)
	}
	var tools []wire.Entry
	for _, e := range b.entries {
		if e.T == wire.EntrySay {
			t.Fatal("empty answer drawn", e)
		}
		if e.T == wire.EntryTool {
			tools = append(tools, e)
		}
	}
	if len(tools) != 2 || tools[0].Tool != "Bash" || tools[1].Tool != "generate_image" {
		t.Fatal(tools)
	}
	if tools[0].OK == nil || *tools[0].OK || tools[0].Call == nil || tools[0].Call.Exit == nil || *tools[0].Call.Exit != 1 {
		t.Fatal("failed command not failed", tools[0])
	}
	if tools[1].OK == nil || !*tools[1].OK || tools[1].Images == nil || len(tools[1].Images.Done) != 1 {
		t.Fatal("picture not on its call", tools[1])
	}
	if b.model != "gemini-test" {
		t.Fatal(b.model)
	}
}

func TestAntigravityTasksReplacePicturesAndSubagentsSettle(t *testing.T) {
	line := func(s string) string { return s + "\n" }
	content := line(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>go</USER_REQUEST>"}`) +
		line(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[`+
			`{"name":"update_steps","args":{"steps":"[{\"status\":\"in_progress\",\"title\":\"Old step\"},{\"status\":\"pending\",\"title\":\"Drop me\"}]"}},`+
			`{"name":"invoke_subagent","args":{"TypeName":"\"research\"","Role":"\"Scout\"","Prompt":"\"look\""}},`+
			`{"name":"generate_image","args":{"Prompt":"\"neon mug\""}}]}`) +
		line(`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","content":"started subagent"}`) +
		line(`{"step_index":4,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Generated image","media":[{"mime_type":"image/jpeg","uri":"file:///tmp/neon.jpg"}]}`) +
		line(`{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[`+
			`{"name":"update_steps","args":{"steps":"[{\"status\":\"done\",\"title\":\"Renamed step\"}]"}}]}`)
	b := newBuilder("test", wire.Provider("antigravity"))
	for _, e := range transcript.ParseAntigravityContent(content) {
		b.add(e, 0)
	}
	tasks := b.tasks.all()
	if len(tasks) != 1 || tasks[0].Subject != "Renamed step" || tasks[0].Status != wire.TaskCompleted {
		t.Fatalf("tasks after replace = %+v", tasks)
	}
	if b.open == nil || len(b.open.rec.Pictures) != 1 || b.open.rec.Pictures[0] != "/tmp/neon.jpg" {
		t.Fatalf("turn pictures = %+v", b.open)
	}
	var sub wire.Entry
	var img *wire.ImageGen
	for _, e := range b.entries {
		if e.T == wire.EntrySubagent {
			sub = e
		}
		if e.Tool == "generate_image" {
			img = e.Images
		}
	}
	if sub.T != wire.EntrySubagent || sub.Description != "Scout" || sub.Status != wire.SubagentRunning {
		t.Fatalf("subagent while turn open = %+v", sub)
	}
	if img == nil || img.Prompt != "neon mug" || len(img.Done) != 1 {
		t.Fatalf("image card lost prompt = %+v", img)
	}
	b.endTurn(&step{}, 0, wire.TurnDone)
	for _, e := range b.entries {
		if e.T == wire.EntrySubagent && e.Status != wire.SubagentDone {
			t.Fatalf("subagent did not settle on turn end = %+v", e)
		}
	}
}

func TestAntigravityAskQuestionAnswerOpensNewTurn(t *testing.T) {
	line := func(s string) string { return s + "\n" }
	content := line(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-20T15:10:00Z","content":"<USER_REQUEST>/grill-me deck</USER_REQUEST>"}`) +
		line(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-20T15:11:00Z","content":"Question 1: who is the investor?","tool_calls":[{"name":"ask_question","args":{"questions":"[{\"question\":\"Who is the investor?\",\"options\":[\"VC\",\"Angel\"]}]"}}]}`) +
		line(`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-20T15:12:00Z","content":"Created At: 2026-12-20T15:11:00Z\nCompleted At: 2026-12-20T15:12:00Z\nDuration: 1m0s\nA1: Private angel investor"}`) +
		line(`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-20T15:12:10Z","content":"Got it, Question 2: what style?"}`)
	b := newBuilder("test", wire.ProviderAntigravity)
	var signals []Signal
	for _, e := range transcript.ParseAntigravityContent(content) {
		st := b.add(e, 0)
		signals = append(signals, st.signals...)
	}
	if len(b.turns) != 2 {
		t.Fatalf("turns = %d, want 2 (each ask_question answer opens a new turn)", len(b.turns))
	}
	if b.turns[0].rec.Status != wire.TurnDone {
		t.Fatalf("turn 0 status = %s, want done", b.turns[0].rec.Status)
	}
	var users []string
	for _, e := range b.entries {
		if e.T == wire.EntryUser {
			users = append(users, e.Text)
		}
	}
	if len(users) != 2 || users[0] != "/grill-me deck" || users[1] != "Private angel investor" {
		t.Fatalf("user entries = %q, want [/grill-me deck, Private angel investor]", users)
	}
	var sawResolved, sawUser bool
	for _, sg := range signals {
		if sg.K == SignalGateResolved && sg.GateID == "q:agy-2" {
			sawResolved = true
		}
		if sg.K == SignalUser && sg.TurnID == b.turns[1].rec.ID {
			sawUser = true
		}
	}
	if !sawResolved || !sawUser {
		t.Fatalf("signals missing gate-resolved=%v or user=%v", sawResolved, sawUser)
	}
}

func TestAntigravityMidStepMessages(t *testing.T) {
	const start = "2026-01-01T10:00:00Z"
	const result = "2026-01-01T10:03:00Z"
	user := func(at string) string {
		return `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"change direction","created_at":"` + at + `"}` + "\n"
	}
	first := user(start) +
		`{"source":"MODEL","step_index":1,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"write_file","args":{"TargetFile":"/tmp/report.html"}}]}` + "\n" +
		`{"source":"MODEL","step_index":2,"type":"GENERIC","content":"saved","created_at":"` + result + `"}` + "\n"
	mid := user("2026-01-01T10:01:00Z") + user("2026-01-01T10:02:00Z")
	for _, next := range []string{result, "2026-01-01T10:04:00Z", ""} {
		for _, chunks := range [][]string{{first, mid}, {first + mid}} {
			b := newBuilder("test", wire.ProviderAntigravity)
			var offset int64
			users := 0
			for _, chunk := range chunks {
				for _, e := range transcript.ParseAntigravityContentAt(chunk, offset) {
					for _, sig := range b.add(e, offset).signals {
						if sig.K == SignalTurnEnded {
							t.Fatal("mid-step prompt ended the running turn")
						}
						if sig.K == SignalUser {
							users++
						}
					}
				}
				offset += int64(len(chunk))
			}
			if len(b.turns) != 1 || users != 3 || b.open == nil {
				t.Fatalf("turns=%d users=%d", len(b.turns), users)
			}
			b.add(transcript.ParseAntigravityContentAt(user(next), offset)[0], offset)
			if len(b.turns) != 2 {
				t.Fatalf("lost next turn at %q", next)
			}
		}
	}
}
