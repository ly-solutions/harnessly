package hlcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/chatrole"
	"github.com/ly-solutions/harnessly/internal/desktoporigin"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/voice/consent"
)

// The read step of a Metis run (chatrole.Read) tells an MCP call that reads by its name and arguments.
func init() { chatrole.MCPRead = mcpconn.ReadOnlyNamedCall }

// voiceGuard is the PreToolUse hook of the voice mode (`harnessly hook voice-guard [--agent codex]`): while
// the person talks to this chat by voice, a call that reaches outside waits for their «да» (internal/voice/consent).
// Without a call on, or on any doubt about the chat, it says nothing and the call goes as before.
func (c *cli) voiceGuard(codex bool) error {
	session := strings.TrimSpace(c.env.Getenv("HARNESSLY_SESSION"))
	if session == "" && c.env.Session != nil {
		session = c.env.Session()
	}
	if session == "" {
		return nil
	}
	// The chat's role comes first: a chat that may not change anything is refused whatever the voice says.
	role := chatrole.Of(filepath.Join(c.dataDir(), chatrole.Dir), session)
	voice := consent.Live(filepath.Join(c.dataDir(), consent.LiveDir), session, time.Now())
	desktop := desktoporigin.Of(filepath.Join(c.dataDir(), desktoporigin.Dir), session)
	if role == chatrole.None && !voice && desktop == nil {
		return nil
	}
	in := c.hookInput()
	if out := chatrole.Answer(in, role); out != nil {
		_, _ = c.env.Stdout.Write(out)
		return nil
	}
	if out := desktoporigin.Answer(in, desktop, desktopMCPServer); out != nil {
		_, _ = c.env.Stdout.Write(out)
		return nil
	}
	if !voice {
		return nil
	}
	if out := consent.Answer(in, codex); out != nil {
		_, _ = c.env.Stdout.Write(out)
	}
	return nil
}

// roleGuard is the PreToolUse hook of a Codex chat (`harnessly hook role-guard`): the chat's role alone (internal/chatrole),
// without the voice mode, which Codex chats do not take part in.
func (c *cli) roleGuard() error {
	session := strings.TrimSpace(c.env.Getenv("HARNESSLY_SESSION"))
	if session == "" && c.env.Session != nil {
		session = c.env.Session()
	}
	if session == "" {
		return nil
	}
	role := chatrole.Of(filepath.Join(c.dataDir(), chatrole.Dir), session)
	desktop := desktoporigin.Of(filepath.Join(c.dataDir(), desktoporigin.Dir), session)
	if role == chatrole.None && desktop == nil {
		return nil
	}
	in := c.hookInput()
	if out := chatrole.Answer(in, role); out != nil {
		_, _ = c.env.Stdout.Write(out)
		return nil
	}
	if out := desktoporigin.Answer(in, desktop, desktopMCPServer); out != nil {
		_, _ = c.env.Stdout.Write(out)
	}
	return nil
}

// desktopMCPServer is the name the runtime's MCP server goes by in the agents, whose browser and computer tools the
// desktop guard looks at.
const desktopMCPServer = "harnessly"

// desktopContext is the UserPromptSubmit and SessionStart hook of every chat (`harnessly hook desktop-context`): when
// the chat is written from another Harnessly Desktop than its agent was last told (or no longer from one), or a
// compaction or /clear lost what it was told, the agent gets one line of it as additionalContext. Mostly it prints
// nothing, and it never blocks.
func (c *cli) desktopContext() error {
	var ev struct {
		Event  string `json:"hook_event_name"`
		Source string `json:"source"`
	}
	if json.Unmarshal(c.hookInput(), &ev) != nil || (ev.Event != "UserPromptSubmit" && ev.Event != "SessionStart") {
		return nil
	}
	session := c.session()
	if session == "" {
		return nil
	}
	// A new session, a compaction or /clear starts from what the agent keeps of the transcript: it is told again.
	forget := ev.Event == "SessionStart" && ev.Source != "resume"
	line := desktoporigin.Tell(filepath.Join(c.dataDir(), desktoporigin.Dir), session, forget)
	if line == "" {
		return nil
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": ev.Event, "additionalContext": line,
	}})
	_, _ = c.env.Stdout.Write(append(out, '\n'))
	return nil
}

// readGuardAntigravity is the hook of a read-only run on Antigravity (`harnessly hook read-guard --agent antigravity`).
func (c *cli) readGuardAntigravity() error {
	home, _ := os.UserHomeDir()
	_, _ = c.env.Stdout.Write(chatrole.AnswerAntigravity(c.hookInput(), home))
	return nil
}

// readGuard is the read step's hook (`harnessly hook read-guard`): it allows what reads and refuses what
// writes, whatever the chat's session is marked with.
func (c *cli) readGuard() error {
	if out := chatrole.Answer(c.hookInput(), chatrole.Read); out != nil {
		_, _ = c.env.Stdout.Write(out)
	}
	return nil
}
