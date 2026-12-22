package feed

import (
	"strings"

	"github.com/ly-solutions/harnessly/internal/imagecard"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/transcript"
	"github.com/ly-solutions/harnessly/internal/transcriptindex"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// AntigravitySource reads the native brain/<uuid>/.system_generated/logs/transcript_full.jsonl (or compact fallback).
// DONE belongs to one native step, never to the conversation's turn.
type AntigravitySource struct {
	Root   string
	Path   string
	Index  *transcriptindex.Index
	offset int64
}

func (s *AntigravitySource) Tail(max int) transcript.Chunk {
	c := transcript.ReadAntigravityTail(s.Path, max, s.roots()...)
	s.Seat(c.FileSize)
	return c
}
func (s *AntigravitySource) Before(before int64, max int) transcript.Chunk {
	return transcript.ReadAntigravityBefore(s.Path, before, max, s.roots()...)
}
func (s *AntigravitySource) AtRest() bool { return true }
func (s *AntigravitySource) roots() []string {
	if s.Root != "" {
		return []string{s.Root}
	}
	return nil
}
func (s *AntigravitySource) Seat(offset int64) { s.offset = offset }
func (s *AntigravitySource) Close()            {}
func (s *AntigravitySource) Since() transcript.Incremental {
	f, err := transcript.OpenAntigravity(s.Path, s.roots()...)
	if err != nil {
		return transcript.Incremental{NewEntries: []*jsvalue.Object{}, NewOffset: s.offset}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return transcript.Incremental{NewOffset: s.offset}
	}
	if st.Size() < s.offset {
		s.offset = 0
	}
	// Read only the newly appended bytes; the final partial line is retried from its start.
	data := make([]byte, st.Size()-s.offset)
	n, _ := f.ReadAt(data, s.offset)
	inc := transcript.ParseAntigravityAppended(data[:n], s.offset)
	s.Seat(inc.NewOffset)
	return inc
}

// antigravityResultFailed detects obvious tool execution error prefixes in native GENERIC outputs.
func antigravityResultFailed(stdout string) bool {
	s := strings.TrimSpace(stdout)
	return strings.HasPrefix(s, "Encountered error in tool execution") ||
		strings.HasPrefix(s, "Error:") ||
		strings.HasPrefix(s, "error:")
}

// settleAntigravityTools marks any still-open tool calls in the current turn as completed so spinners stop once
// Antigravity moves on to an assistant answer or ends the turn.
func (b *builder) settleAntigravityTools(s *step, turnEnded bool) {
	if b.provider != wire.ProviderAntigravity || b.open == nil {
		return
	}
	for _, eid := range b.open.entries {
		i, ok := b.byID[eid]
		if !ok {
			continue
		}
		e := b.entries[i]
		if turnEnded && e.T == wire.EntrySubagent && e.Status == wire.SubagentRunning {
			e.Status = wire.SubagentDone
			e.Rev++
			b.entries[i] = e
			s.updated = append(s.updated, i)
			continue
		}
		if e.T != wire.EntryTool || e.OK != nil {
			continue
		}
		e.OK = okOf(true)
		e.Rev++
		b.entries[i] = e
		s.updated = append(s.updated, i)
	}
}

// antigravityAnswerText extracts the user's reply from Antigravity's GENERIC result for ask_question.
// Antigravity writes "Duration: ...\nA1: <answer>" (or "A1: ...\nA2: ..." for multi-question calls).
func antigravityAnswerText(stdout string) string {
	text := strings.TrimSpace(strings.ReplaceAll(stdout, "\r\n", "\n"))
	if strings.HasPrefix(text, "Duration:") {
		if _, rest, ok := strings.Cut(text, "\n"); ok {
			text = strings.TrimSpace(rest)
		} else {
			return ""
		}
	}
	if strings.HasPrefix(text, "A1: ") && !strings.Contains(text, "\nA2: ") {
		text = strings.TrimSpace(strings.TrimPrefix(text, "A1: "))
	}
	return text
}

// antigravityResult attaches a native GENERIC tool response to the earliest tool call in the open turn without output
// yet (Antigravity emits responses in call order), avoiding orphan "antigravity-result" cards and stopping spinners.
func (b *builder) antigravityResult(s *step, o *jsvalue.Object, id string, at wire.Ms, offset int64) {
	if b.agySeen[id] {
		return
	}
	if b.agySeen == nil {
		b.agySeen = map[string]bool{}
	}
	b.agySeen[id] = true
	stdout := str(o, "stdout")
	var imgPaths []string
	if v, ok := o.Get("imagePaths"); ok {
		if list, ok := v.([]any); ok {
			imgPaths = jsvalue.Strings(list)
		}
	}
	if b.open != nil {
		for _, eid := range b.open.entries {
			i, ok := b.byID[eid]
			if !ok {
				continue
			}
			e := b.entries[i]
			if e.T != wire.EntryTool || e.Tool == "output" || e.Output != nil || (e.Images != nil && e.Images.State != imagecard.Drawing) || e.OK != nil {
				continue
			}
			if e.Tool == "AskUserQuestion" {
				e.OK = okOf(!antigravityResultFailed(stdout))
				e.Rev++
				b.entries[i] = e
				s.updated = append(s.updated, i)
				answer := antigravityAnswerText(stdout)
				if gid, has := b.gates[e.ToolUseID]; has {
					delete(b.gates, e.ToolUseID)
					s.signals = append(s.signals, Signal{K: SignalGateResolved, EntryID: e.ID, GateID: gid, Offset: offset, At: at, Answered: answer != ""})
				}
				if answer != "" {
					// Antigravity records the user's answer to ask_question as a GENERIC step instead of USER_INPUT.
					// Close the previous turn so the agent's question stays visible and open a new turn for the reply.
					b.endTurn(s, at, wire.TurnDone)
					b.late = nil
					b.openTurn(s, id, at)
					b.open.sure = true
					b.push(s, wire.Entry{ID: id, At: at, Rev: 1, T: wire.EntryUser, Text: answer}, offset)
					s.signals = append(s.signals,
						Signal{K: SignalTurnOpened, EntryID: id, TurnID: id, Offset: offset, At: at},
						Signal{K: SignalUser, EntryID: id, TurnID: id, Offset: offset, At: at},
					)
				}
				return
			}
			if stdout != "" {
				e.Output = b.output(e.ID, stdout)
			}
			if len(imgPaths) > 0 {
				img := wire.ImageGen{Count: len(imgPaths), State: imagecard.Done, Done: imgPaths}
				if e.Images != nil {
					img.Prompt, img.Shape = e.Images.Prompt, e.Images.Shape
				}
				e.Images = &img
				b.drew(imgPaths)
			}
			e.OK = okOf(!antigravityResultFailed(stdout))
			e.Rev++
			b.entries[i] = e
			s.updated = append(s.updated, i)
			return
		}
	}
	// Do not spawn stray "output" cards for generic records that have no images (e.g. internal/background records).
	if len(imgPaths) == 0 {
		return
	}
	e := wire.Entry{ID: id, At: at, Rev: 1, T: wire.EntryTool, ToolUseID: id, Tool: "output", Summary: firstLine(stdout), Output: b.output(id, stdout), OK: okOf(true)}
	e.Images = &wire.ImageGen{Count: len(imgPaths), State: imagecard.Done, Done: imgPaths}
	b.drew(imgPaths)
	b.push(s, e, offset)
}
