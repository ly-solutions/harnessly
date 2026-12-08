package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A read-only Dot run on Codex: when no machine has a Claude login with room left, the hub asks a machine to
// run the sorting through `codex exec --sandbox read-only` instead. Codex's own sandbox is the boundary, nothing is
// asked, and the run has no network, so it cannot call `dot report`: its last message is one JSON object, and the agent,
// which is not in the sandbox, hands it to the same `dot report` the Claude runs use.

const codexExecDefaultTimeout = 15 * time.Minute

// codexReportFlags are the options of `dot report` a read-only exec run (Codex or Antigravity) may set;
// nothing else of its message becomes an argument.
var codexReportFlags = []string{"summary", "action", "source", "source-at", "outcome", "body", "state", "area", "importance",
	"why", "layers", "ask", "answers", "result", "doc", "draft", "draft-title", "draft-target", "watch-title", "watch-kind",
	"watch-wake", "watch-ref", "watch-notes", "watch-parent", "watch-parent-title", "watch-plan", "watch-done", "rule-preset",
	"rule-title", "rule-instruction", "rule-scope", "rule-delete"}

// codexReportArgs turns the last message of a Codex run into the arguments of `dot report`: a JSON object, alone or
// inside a code fence or after a few words, whose keys are the option names. A value that is not text (the widget
// of --result, a number) is written as JSON.
func codexReportArgs(message string) ([]string, bool) {
	start, end := strings.Index(message, "{"), strings.LastIndex(message, "}")
	if start < 0 || end < start {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(message[start:end+1]), &obj) != nil {
		return nil, false
	}
	args := []string{"dot", "report"}
	for _, name := range codexReportFlags {
		raw, ok := obj[name]
		if !ok || string(raw) == "null" {
			continue
		}
		var text string
		if json.Unmarshal(raw, &text) != nil {
			text = string(raw)
		}
		args = append(args, "--"+name+"="+text)
	}
	return args, len(args) > 2
}

// codexFailureCode names why a Codex run gave no report, in the words the hub retries by.
func codexFailureCode(stderr string, timedOut bool) string {
	low := strings.ToLower(stderr)
	switch {
	case timedOut:
		return "timeout"
	case strings.Contains(low, "rate limit") || strings.Contains(low, "usage limit") || strings.Contains(low, "429"):
		return "rate_limit"
	case strings.Contains(low, "not logged in") || strings.Contains(low, "log in") || strings.Contains(low, "401"):
		return "no_login"
	}
	return "codex_failed"
}

// opCodexExec is the start of a read-only run on Codex: the run goes on in the background and reports for itself.
func (h *hub) opCodexExec(req map[string]json.RawMessage, runID, resultToken string) (any, func(), error) {
	return h.startReadOnlyExec(req, runID, resultToken, hubproto.ProviderCodex, "Codex", "codex_failed",
		codexFailureCode, func(dir, model, promptFile, answerFile, errFile string) string {
			return codexExecScript(h.a.cfg.EnvDir, dir, model, promptFile, answerFile, errFile)
		})
}

func (h *hub) startReadOnlyExec(req map[string]json.RawMessage, runID, resultToken, provider, label, failCode string,
	classify func(stderr string, timedOut bool) string,
	buildScript func(dir, model, promptFile, answerFile, errFile string) string) (any, func(), error) {
	if h.a.cfg.DotReport == nil {
		return nil, nil, hubproto.Errf(hubproto.CodeUnsupported, "this agent cannot report a %s run", label)
	}
	ctx, cancel := context.WithTimeout(h.ctx, 20*time.Second)
	status := h.oneStatus(ctx, provider)
	cancel()
	if !status.Installed || status.Login != hubproto.LoggedIn {
		return nil, nil, hubproto.Errf(hubproto.CodeNoLogin, "%s needs a new login", label)
	}
	prompt, _ := field[string](req, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return nil, nil, invalid("a %s run needs a prompt", label)
	}
	model, _ := field[string](req, "model")
	timeout, _ := field[int](req, "timeoutSec")
	if timeout <= 0 {
		timeout = int(codexExecDefaultTimeout.Seconds())
	}
	env, _ := field[map[string]string](req, "env")
	run := map[string]string{}
	for k, v := range env {
		run[k] = v
	}
	run[h.a.cfg.ReportPortEnv] = strconv.Itoa(h.a.cfg.Port)
	policy, checked := field[dotreport.Policy](req, dotreport.PolicyParam)
	h.a.mu.Lock()
	h.a.automationTokens[runID] = resultToken
	if checked {
		if h.a.dotFeedReports == nil {
			h.a.dotFeedReports = make(map[string]dotFeedAttempt)
		}
		h.a.dotFeedReports[runID] = dotFeedAttempt{policy: policy, expiresAt: time.Now().Add(time.Duration(timeout) * time.Second)}
	}
	h.a.mu.Unlock()
	h.audit.Record(opConversationsStart, true, map[string]any{"runId": runID, "provider": provider})
	go h.runReadOnlyExec(runID, provider, failCode, prompt, model, time.Duration(timeout)*time.Second, run, classify, buildScript)
	return map[string]any{"conversationId": ""}, nil, nil
}

func (h *hub) runReadOnlyExec(runID, provider, failCode, prompt, model string, timeout time.Duration, env map[string]string,
	classify func(stderr string, timedOut bool) string,
	buildScript func(dir, model, promptFile, answerFile, errFile string) string) {
	ctx, cancel := context.WithTimeout(h.ctx, timeout)
	defer cancel()
	failed := func(code string) {
		args := []string{"dot", "report", "--error=" + code, "--outcome=quiet"}
		if status, out := h.a.cfg.DotReport(args, env); status != 0 {
			Log("warn", "exec run failure not reported", F{"runId", runID}, F{"provider", provider}, F{"status", status}, F{"out", clipLog(out)})
		}
	}
	dir, err := os.MkdirTemp("", "dot-"+provider+"-")
	if err != nil {
		failed(failCode)
		return
	}
	defer os.RemoveAll(dir)
	promptFile, answerFile, errFile := filepath.Join(dir, "prompt.txt"), filepath.Join(dir, "answer.txt"), filepath.Join(dir, "stderr.txt")
	curPrompt := prompt
	// Allow up to 2 attempts: initial run + 1 correction turn when dot report returns validator feedback.
	for attempt := 0; attempt < 2; attempt++ {
		if err := os.WriteFile(promptFile, []byte(curPrompt), 0o600); err != nil {
			failed(failCode)
			return
		}
		_ = os.Remove(answerFile)
		_ = os.Remove(errFile)
		res, err := h.shell.RunLogin(ctx, buildScript(dir, model, promptFile, answerFile, errFile))
		stderr, _ := os.ReadFile(errFile)
		if err != nil || res.Exit != 0 {
			code := classify(string(stderr), ctx.Err() != nil)
			Log("warn", "exec run failed", F{"runId", runID}, F{"provider", provider}, F{"code", code}, F{"exit", res.Exit}, F{"stderr", clipLog(string(stderr))})
			failed(code)
			return
		}
		answer, _ := os.ReadFile(answerFile)
		args, ok := codexReportArgs(string(answer))
		if !ok {
			if attempt == 0 {
				curPrompt = prompt + "\n\nТвой предыдущий ответ не содержал корректный JSON-объект с полями отчёта. Верни ПОСЛЕДНИМ сообщением один JSON-объект без пояснений."
				continue
			}
			Log("warn", "exec run gave no json report", F{"runId", runID}, F{"provider", provider}, F{"answer", clipLog(string(answer))})
			failed(failCode)
			return
		}
		status, out := h.a.cfg.DotReport(args, env)
		if status == 0 {
			return
		}
		Log("warn", "exec run report refused", F{"runId", runID}, F{"provider", provider}, F{"attempt", attempt + 1}, F{"status", status}, F{"out", clipLog(out)})
		if attempt == 0 && strings.Contains(out, "Отчёт не принят") {
			curPrompt = prompt + "\n\n" + strings.TrimSpace(out) + "\nИсправь перечисленные замечания и верни ПОСЛЕДНИМ сообщением один исправленный JSON-объект без пояснений."
			continue
		}
		failed(failCode)
		return
	}
}

// codexExecScript is `codex exec` in Codex's read-only sandbox, with nothing asked, in an empty folder, reading the
// prompt from a file and writing its last message to another.
func codexExecScript(envDir, dir, model, promptFile, answerFile, errFile string) string {
	args := []string{"codex", "exec", "--sandbox", "read-only", "-c", `approval_policy="never"`, "--skip-git-repo-check",
		"--ephemeral", "-C", dir, "-o", answerFile}
	if model != "" {
		args = append(args, "-m", model)
	}
	args = append(args, "-")
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = agents.ShellQuote(a)
	}
	return agents.EnvSourcePrefix(envDir, agents.Codex) + strings.Join(quoted, " ") + " <" + agents.ShellQuote(promptFile) +
		" >/dev/null 2>" + agents.ShellQuote(errFile)
}

func clipLog(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}
