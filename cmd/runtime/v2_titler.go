package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/sidechat"
	"github.com/ly-solutions/harnessly/internal/wire"
)

const (
	titleCallTimeout = 90 * time.Second
	titleMaxRunes    = 60
	titleInputRunes  = 700
)

// v2Titler makes one cheap, tool-less, session-less call of an agent's CLI (Claude on Haiku; Codex's default model): a
// deck's notes (deck_tidy.go), and the ground of the turns' summaries. A chat's title is v2Small's. The calls take
// turns: the machine is small, and what they make can wait.
type v2Titler struct {
	runtimeFile string
	// envDir holds the machine agent's env files, whose variables the CLI gets ("" when there is none).
	envDir string
	slot   chan struct{}
	// run is the CLI call; a test puts its own.
	run func(ctx context.Context, p wire.Provider, prompt string) (string, error)
}

// oneShotSlot is the machine's one turn for these calls, shared by every titler and by v2Small.
var oneShotSlot = make(chan struct{}, 1)

func newV2Titler(runtimeFile, envDir string) *v2Titler {
	t := &v2Titler{runtimeFile: runtimeFile, envDir: envDir, slot: oneShotSlot}
	t.run = t.runCLI
	return t
}

// oneShot is one call of the agent's CLI with a prompt, in its turn: the titles of chats and a deck's notes made from a
// dictation take the same slot, the machine is small.
func (t *v2Titler) oneShot(ctx context.Context, p wire.Provider, prompt string) (string, error) {
	select {
	case t.slot <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-t.slot }()
	return t.run(ctx, p, prompt)
}

func cut(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	return string([]rune(s)[:runes]) + "…"
}

// cleanTitle takes the first non-empty line of what the agent said, without the quotes, markup and final period it adds.
func cleanTitle(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(strings.TrimLeft(line, "#*-> \t"))
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "Title:"), "Название:"))
		line = strings.Trim(line, "\"'`«»“”*. ")
		if line != "" {
			return cut(line, titleMaxRunes)
		}
	}
	return ""
}

func (t *v2Titler) runCLI(ctx context.Context, p wire.Provider, prompt string) (string, error) {
	dir, err := os.MkdirTemp("", "hs-title-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	var cmd *exec.Cmd
	if p == wire.ProviderCodex {
		cmd = exec.CommandContext(ctx, "codex", "exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "-c",
			`approval_policy="never"`, prompt)
		cmd.Env = withAgentEnv(os.Environ(), t.envDir, agents.Codex)
	} else {
		rt := sidechat.ReadRuntime(t.runtimeFile)
		cmd = exec.CommandContext(ctx, rt.Binary, "--print", "--model", "haiku", "--no-session-persistence", "--tools", "",
			"--strict-mcp-config", "--disable-slash-commands", "--settings", `{"disableAllHooks":true}`)
		cmd.Env = sidechat.Env(withAgentEnv(os.Environ(), t.envDir, agents.Claude), rt)
		cmd.Stdin = strings.NewReader(prompt)
	}
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}
