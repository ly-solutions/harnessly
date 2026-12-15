package hlcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/design"
)

// The two hooks of a chat that edits a design. design-work runs before a tool call that may write a board:
// the chat is told once the order of the work (design guide), and the board's state is noted. design-verify runs at the
// turn's end: a noted board that changed after its last `design check` sends the agent back once to check what it made.
// Neither ever refuses a call; whatever goes wrong lets the work go on.

type verifyState struct {
	// Briefed is the agent's own session that has read the brief.
	Briefed string `json:"briefed"`
	// Boards are the noted files with the time they were last changed when noted or checked.
	Boards map[string]int64 `json:"boards"`
}

func (c *cli) verifyFile() string {
	name := c.hookSession()
	if name == "" {
		return ""
	}
	return filepath.Join(c.dataDir(), "design-verify", strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(name)+".json")
}

func readVerify(file string) verifyState {
	var s verifyState
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	if s.Boards == nil {
		s.Boards = map[string]int64{}
	}
	return s
}

func (s verifyState) write(file string) {
	raw, _ := json.Marshal(s)
	if os.MkdirAll(filepath.Dir(file), 0o755) == nil {
		_ = os.WriteFile(file, raw, 0o644)
	}
}

// changedAt is when a file was last changed; 0 for a file that is not there.
func changedAt(file string) int64 {
	st, err := os.Stat(file)
	if err != nil {
		return 0
	}
	return st.ModTime().UnixNano()
}

func (c *cli) hookJSON(v any) bool { return json.Unmarshal(c.hookInput(), v) == nil }

func (c *cli) designWorkHook() {
	var in struct {
		design.GuardInput
		SessionID string `json:"session_id"`
	}
	file := c.verifyFile()
	if file == "" || !c.hookJSON(&in) {
		return
	}
	boards := design.BoardFiles(in.GuardInput)
	if len(boards) == 0 {
		return
	}
	s := readVerify(file)
	for _, b := range boards {
		if _, ok := s.Boards[b]; !ok {
			s.Boards[b] = changedAt(b)
		}
	}
	brief := s.Briefed == "" || s.Briefed != in.SessionID
	if s.Briefed = in.SessionID; s.Briefed == "" {
		s.Briefed = "-"
	}
	s.write(file)
	if !brief {
		return
	}
	text, _ := design.WorkGuide("brief", design.GuardCLI())
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "additionalContext": text}})
	c.out("%s\n", out)
}

func (c *cli) designVerifyHook() {
	var in struct {
		Active bool `json:"stop_hook_active"`
	}
	file := c.verifyFile()
	if file == "" || !c.hookJSON(&in) {
		return
	}
	s := readVerify(file)
	if len(s.Boards) == 0 {
		return
	}
	var changed []string
	for b, at := range s.Boards {
		// A board that is gone needs no look.
		if now := changedAt(b); now != at && now != 0 {
			changed = append(changed, b)
		}
	}
	// The next turn starts anew: a board is asked about once per change.
	s.Boards = map[string]int64{}
	s.write(file)
	if in.Active || len(changed) == 0 {
		return
	}
	slices.Sort(changed)
	cli := design.GuardCLI()
	var lines []string
	for i, b := range changed {
		if i == 6 {
			lines = append(lines, fmt.Sprintf("… %d more", len(changed)-6))
			break
		}
		lines = append(lines, fmt.Sprintf("%s design check %s --board %q", cli, filepath.Base(filepath.Dir(filepath.Dir(b))), filepath.Base(b)))
	}
	reason := fmt.Sprintf("These boards were changed and not checked after the last change:\n%s\n"+
		"Check them, look at the screenshots and go through `%s design guide check` (a small edit needs only its first points). "+
		"Fix what you find (claim the board again first), then answer the person, saying in one line what you checked.",
		strings.Join(lines, "\n"), cli)
	out, _ := json.Marshal(map[string]string{"decision": "block", "reason": reason})
	c.out("%s\n", out)
}

// boardsChecked notes that the project's boards were checked as they are now: the named ones, or all of them when none
// is named (or the names are titles and numbers, which the files do not tell).
func (c *cli) boardsChecked(project string, names []string) {
	file := c.verifyFile()
	if file == "" {
		return
	}
	s := readVerify(file)
	var all, named []string
	for b := range s.Boards {
		if filepath.Base(filepath.Dir(filepath.Dir(b))) != project {
			continue
		}
		all = append(all, b)
		for _, n := range names {
			if strings.TrimSuffix(filepath.Base(n), ".dc.html") == strings.TrimSuffix(filepath.Base(b), ".dc.html") {
				named = append(named, b)
			}
		}
	}
	if len(named) == 0 {
		named = all
	}
	for _, b := range named {
		s.Boards[b] = changedAt(b)
	}
	if len(named) > 0 {
		s.write(file)
	}
}

// designGuide prints a topic of the rules of working on a board (no topic: the brief).
func (c *cli) designGuide(args []string) error {
	usage := "design guide [" + strings.Join(design.WorkGuideTopics, "|") + "]"
	topic := "brief"
	if len(args) > 1 {
		return usageErr("%s", usage)
	}
	if len(args) == 1 {
		topic = args[0]
	}
	text, ok := design.WorkGuide(topic, design.GuardCLI())
	if !ok {
		return usageErr("no guide topic %q (%s)", topic, usage)
	}
	c.out("%s", text)
	return nil
}
