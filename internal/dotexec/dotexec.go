// Package dotexec runs a read-only Dot prompt on Codex or Antigravity in the CLI's own read-only sandbox and gives back
// its answer.
//
// The runtime runs it for the machine agent: the agent's service may not write to the person's home (ProtectHome), and
// both CLIs refuse to start when they cannot write their own state folder (~/.codex, ~/.gemini), so a run started by the
// agent itself failed at once on such a machine.
package dotexec

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/chatrole"
	"github.com/ly-solutions/harnessly/internal/preflight"
)

// Route is the runtime's route, under its platform prefix; only the machine agent may call it.
const Route = "/dot/exec"

const (
	DefaultTimeout = 15 * time.Minute
	MaxTimeout     = time.Hour

	maxAnswerBytes    = 256 << 10
	maxStderrBytes    = 64 << 10
	maxTelemetryBytes = 256 << 10
)

// Request is one run.
type Request struct {
	PromptOnly bool   `json:"promptOnly,omitempty"`
	Provider   string `json:"provider"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Prompt     string `json:"prompt"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
}

// Tools are what a run on Antigravity reads with: Guard is the command of its hook (chatrole.AnswerAntigravity), MCP the
// config of the read-only hub, Bin the folder of the harnessly command and DataDir the runtime's data folder it reads: a
// login shell has neither. Without a guard every call is refused in words, and the model answers from its prompt.
type Tools struct {
	Guard        string
	Bin, DataDir string
	MCP          []byte
}

// Result is what the CLI said. Failed is a run that gave no answer, TimedOut one that ran out of time.
type Result struct {
	Answer    string `json:"answer"`
	Stderr    string `json:"stderr"`
	Telemetry string `json:"telemetry"`
	Exit      int    `json:"exit"`
	Failed    bool   `json:"failed"`
	TimedOut  bool   `json:"timedOut"`
}

// Shell runs a script in the account's login shell.
type Shell interface {
	RunLogin(ctx context.Context, script string, extraEnv ...string) (preflight.LoginResult, error)
}

// Run runs one request. The error is for a request that could not be started at all.
func Run(ctx context.Context, sh Shell, envDir string, req Request, tools Tools) (Result, error) {
	if req.PromptOnly {
		if req.Provider != agents.Antigravity {
			return Result{}, errors.New("provider cannot guarantee a prompt-only run")
		}
		tools = Tools{}
	}
	if req.Provider != agents.Codex && req.Provider != agents.Antigravity {
		return Result{}, errors.New("a read-only run is for Codex or Antigravity")
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return Result{}, errors.New("a read-only run needs a prompt")
	}
	timeout := time.Duration(req.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, min(timeout, MaxTimeout))
	defer cancel()
	dir, err := os.MkdirTemp("", "dot-"+req.Provider+"-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	promptFile, answerFile, errFile := filepath.Join(dir, "prompt.txt"), filepath.Join(dir, "answer.txt"), filepath.Join(dir, "stderr.txt")
	if err := os.WriteFile(promptFile, []byte(req.Prompt), 0o600); err != nil {
		return Result{}, err
	}
	var script string
	if req.Provider == agents.Codex {
		effort := strings.TrimSpace(req.Effort)
		if effort == "" {
			effort = DefaultCodexEffort(req.Model)
		}
		script = codexScript(envDir, dir, req.Model, effort, promptFile, answerFile, errFile)
	} else {
		if err := writeAgyTools(dir, tools); err != nil {
			return Result{}, err
		}
		script = agyToolsEnv(tools) + agyScript(envDir, dir, req.Model, promptFile, answerFile, errFile)
	}
	// The runtime may be protected from the OOM killer; the run must not be (internal/oomguard).
	res, err := sh.RunLogin(ctx, "echo 0 >/proc/self/oom_score_adj 2>/dev/null\n"+script)
	return Result{
		Answer:    tail(answerFile, maxAnswerBytes),
		Stderr:    tail(errFile, maxStderrBytes),
		Telemetry: tail(answerFile+".ndjson", maxTelemetryBytes),
		Exit:      res.Exit,
		Failed:    err != nil || res.Exit != 0,
		TimedOut:  ctx.Err() != nil,
	}, nil
}

func tail(path string, limit int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(b) > limit {
		b = b[len(b)-limit:]
	}
	return strings.ToValidUTF8(string(b), "")
}

// DefaultCodexEffort picks the verified reasoning effort for Codex models when the hub does not pass one explicitly
// (gpt-6.1-terra requires explicit high effort; astra defaults to high).
func DefaultCodexEffort(model string) string {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "gpt-6.1-terra", "gpt-6.2-astra":
		return "high"
	default:
		return ""
	}
}

// codexScript is `codex exec` in Codex's read-only sandbox, with nothing asked, in an empty folder, reading the prompt
// from a file and writing its last message to another.
func codexScript(envDir, dir, model, effort, promptFile, answerFile, errFile string) string {
	args := []string{"codex", "exec", "--sandbox", "read-only", "-c", `approval_policy="never"`, "--skip-git-repo-check",
		"--ephemeral", "--json", "-C", dir, "-o", answerFile}
	if model != "" {
		args = append(args, "-m", model)
	}
	if eff := strings.TrimSpace(effort); eff != "" {
		args = append(args, "-c", `model_reasoning_effort="`+eff+`"`)
	}
	args = append(args, "-")
	return agents.EnvSourcePrefix(envDir, agents.Codex) + quote(args) + " <" + agents.ShellQuote(promptFile) +
		" >" + agents.ShellQuote(answerFile+".ndjson") + " 2>" + agents.ShellQuote(errFile)
}

const agySettings = "settings.json"

// writeAgyTools puts the run's permission rules, its hook and the read-only hub in its folder. The hook fails closed.
func writeAgyTools(dir string, tools Tools) error {
	const refuse = `{"decision":"deny","reason":"This run has no tools: answer from the prompt alone."}`
	line := "printf '%s' " + agents.ShellQuote(refuse)
	if tools.Guard != "" {
		line = "{ hl_out=$(" + tools.Guard + " 2>/dev/null); if [ $? -eq 0 ] && [ -n \"$hl_out\" ]; then printf '%s' \"$hl_out\"; else " + line + "; fi; }"
	}
	settings, err := json.Marshal(map[string]any{"permissions": map[string]any{"allow": chatrole.AntigravityAllow, "deny": chatrole.AntigravityDeny}})
	if err != nil {
		return err
	}
	hooks, err := json.Marshal(map[string]any{"guard": map[string]any{"PreToolUse": []any{map[string]any{"matcher": "*",
		"hooks": []any{map[string]any{"type": "command", "command": line, "timeout": 15}}}}}})
	if err != nil {
		return err
	}
	own := filepath.Join(dir, ".agents")
	if err := os.Mkdir(own, 0o700); err != nil {
		return err
	}
	if tools.Guard != "" && len(tools.MCP) > 0 {
		if err := os.WriteFile(filepath.Join(own, "mcp_config.json"), tools.MCP, 0o600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(own, "hooks.json"), hooks, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, agySettings), settings, 0o600)
}

// agyToolsEnv lets the run find the harnessly command its rules allow.
func agyToolsEnv(tools Tools) string {
	env := ""
	if tools.Bin != "" {
		env += "export PATH=" + agents.ShellQuote(tools.Bin) + ":\"$PATH\"\n"
	}
	if tools.DataDir != "" {
		env += "export HARNESSLY_DATA_DIR=" + agents.ShellQuote(tools.DataDir) + "\n"
	}
	return env
}

// agyScript runs `agy` under the rules of writeAgyTools in the run's own folder, reading the prompt from stdin and writing
// stdout to answerFile. Passes --disable-slash-commands so cold runs keep a lean ~5k prefix.
func agyScript(envDir, dir, model, promptFile, answerFile, errFile string) string {
	args := []string{"agy", "--sandbox", "--settings", filepath.Join(dir, agySettings), "--output-format", "text", "--disable-slash-commands"}
	if model != "" {
		args = append(args, "--model", model)
	}
	return agents.EnvSourcePrefix(envDir, agents.Antigravity) + "cd " + agents.ShellQuote(dir) + " && " + quote(args) +
		" <" + agents.ShellQuote(promptFile) + " >" + agents.ShellQuote(answerFile) + " 2>" + agents.ShellQuote(errFile)
}

func quote(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = agents.ShellQuote(a)
	}
	return strings.Join(quoted, " ")
}
