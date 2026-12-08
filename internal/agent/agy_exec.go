package agent

import (
	"encoding/json"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A read-only Dot run on Antigravity/Gemini (`agy`): when Claude or GPT cannot take the run (or a routine requests
// Gemini), the hub asks a machine to run the sorting through `agy --sandbox --mode plan --output-format text`.
// The CLI prints a single JSON object to stdout, and the agent submits it through the same `dot report` path.

func agyFailureCode(stderr string, timedOut bool) string {
	low := strings.ToLower(stderr)
	switch {
	case timedOut:
		return "timeout"
	case strings.Contains(low, "rate limit") || strings.Contains(low, "usage limit") ||
		strings.Contains(low, "quota") || strings.Contains(low, "resource_exhausted") || strings.Contains(low, "429"):
		return "rate_limit"
	case strings.Contains(low, "not logged in") || strings.Contains(low, "log in") ||
		strings.Contains(low, "unauthenticated") || strings.Contains(low, "unauthorized") || strings.Contains(low, "401"):
		return "no_login"
	}
	return "agy_failed"
}

// opAgyExec starts a read-only Dot run on Antigravity (`agy`) in the background.
func (h *hub) opAgyExec(req map[string]json.RawMessage, runID, resultToken string) (any, func(), error) {
	return h.startReadOnlyExec(req, runID, resultToken, hubproto.ProviderAntigravity, "Antigravity", "agy_failed",
		agyFailureCode, func(dir, model, promptFile, answerFile, errFile string) string {
			return agyExecScript(h.a.cfg.EnvDir, dir, model, promptFile, answerFile, errFile)
		})
}

// agyExecScript runs `agy` in its read-only plan sandbox inside an empty folder, reading the prompt from stdin and
// writing stdout to answerFile.
func agyExecScript(envDir, dir, model, promptFile, answerFile, errFile string) string {
	args := []string{"agy", "--sandbox", "--mode", "plan", "--output-format", "text"}
	if model != "" {
		args = append(args, "--model", model)
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = agents.ShellQuote(a)
	}
	return agents.EnvSourcePrefix(envDir, agents.Antigravity) +
		"cd " + agents.ShellQuote(dir) + " && " +
		strings.Join(quoted, " ") +
		" <" + agents.ShellQuote(promptFile) +
		" >" + agents.ShellQuote(answerFile) +
		" 2>" + agents.ShellQuote(errFile)
}
