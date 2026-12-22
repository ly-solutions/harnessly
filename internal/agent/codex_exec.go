package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotexec"
	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A read-only Dot run on Codex: when no machine has a Claude login with room left, the hub asks a machine to
// run the sorting through `codex exec --sandbox read-only` instead. Codex's own sandbox is the boundary, nothing is
// asked, and the run has no network, so it cannot call `dot report`: its last message is one JSON object, and the agent,
// which is not in the sandbox, hands it to the same `dot report` the Claude runs use.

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
	var effort string
	_ = json.Unmarshal(req["effort"], &effort)
	effort = strings.TrimSpace(effort)
	return h.startReadOnlyExec(req, runID, resultToken, hubproto.ProviderCodex, "Codex", "codex_failed", effort, codexFailureCode)
}

func (h *hub) startReadOnlyExec(req map[string]json.RawMessage, runID, resultToken, provider, label, failCode, effort string,
	classify func(stderr string, timedOut bool) string) (any, func(), error) {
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
		timeout = int(dotexec.DefaultTimeout.Seconds())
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
	promptOnly, _ := field[bool](req, "promptOnly")
	go h.runReadOnlyExec(runID, failCode, dotexec.Request{PromptOnly: promptOnly, Provider: provider, Model: model, Effort: effort, Prompt: prompt, TimeoutSec: timeout}, run, classify)
	return map[string]any{"conversationId": ""}, nil, nil
}

type runTelemetryData struct {
	provider string
	raw      string
}

// execReadOnly runs the CLI in the runtime next door: the agent's service may not write to the person's home, and Codex
// and Antigravity do not start without their state folder there. A runtime that has no such route (it may be
// older than the agent) or did not answer leaves the run to the agent itself, as before.
func (h *hub) execReadOnly(ctx context.Context, runID string, req dotexec.Request) (dotexec.Result, error) {
	within := time.Duration(req.TimeoutSec) * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		within = time.Until(deadline)
		req.TimeoutSec = max(1, int(within.Seconds()))
	}
	raw, err := h.a.callRuntimeWithin(h.a.cfg.RuntimePlatformAPI+dotexec.Route, req, within+execAnswerGrace)
	if err == nil {
		var res dotexec.Result
		if err = json.Unmarshal(raw, &res); err == nil {
			return res, nil
		}
	}
	if ctx.Err() != nil {
		return dotexec.Result{Failed: true, TimedOut: true}, nil
	}
	Log("info", "the runtime did not run the exec, the agent does", F{"runId", runID}, F{"provider", req.Provider}, F{"error", clipLog(err.Error())})
	return dotexec.Run(ctx, h.shell, h.a.cfg.EnvDir, req, dotexec.Tools{})
}

// execAnswerGrace is how much longer than the run itself the agent waits for the runtime's answer about it.
const execAnswerGrace = 15 * time.Second

func (h *hub) runReadOnlyExec(runID, failCode string, req dotexec.Request, env map[string]string,
	classify func(stderr string, timedOut bool) string) {
	provider, prompt := req.Provider, req.Prompt
	ctx, cancel := context.WithTimeout(h.ctx, time.Duration(req.TimeoutSec)*time.Second)
	defer cancel()
	failed := func(code string) {
		args := []string{"dot", "report", "--error=" + code, "--outcome=quiet"}
		if status, out := h.a.cfg.DotReport(args, env); status != 0 {
			Log("warn", "exec run failure not reported", F{"runId", runID}, F{"provider", provider}, F{"status", status}, F{"out", clipLog(out)})
		}
	}
	defer func() {
		h.a.mu.Lock()
		delete(h.a.runTelemetry, runID)
		h.a.mu.Unlock()
	}()
	// Allow up to 2 attempts: initial run + 1 correction turn when dot report returns validator feedback.
	for attempt := 0; attempt < 2; attempt++ {
		res, err := h.execReadOnly(ctx, runID, req)
		if err != nil {
			Log("warn", "exec run not started", F{"runId", runID}, F{"provider", provider}, F{"error", clipLog(err.Error())})
			failed(failCode)
			return
		}
		if res.Failed {
			code := classify(res.Stderr, res.TimedOut)
			Log("warn", "exec run failed", F{"runId", runID}, F{"provider", provider}, F{"code", code}, F{"exit", res.Exit}, F{"stderr", clipLog(res.Stderr)})
			failed(code)
			return
		}
		args, ok := codexReportArgs(res.Answer)
		if req.PromptOnly {
			args, ok = automationReportArgs(res.Answer)
		}
		if !ok {
			if attempt == 0 {
				req.Prompt = prompt + "\n\nТвой предыдущий ответ не содержал корректный JSON-объект с полями отчёта. Верни ПОСЛЕДНИМ сообщением один JSON-объект без пояснений."
				continue
			}
			Log("warn", "exec run gave no json report", F{"runId", runID}, F{"provider", provider}, F{"answer", clipLog(res.Answer)})
			failed(failCode)
			return
		}
		if res.Telemetry != "" {
			h.a.mu.Lock()
			if h.a.runTelemetry == nil {
				h.a.runTelemetry = map[string]runTelemetryData{}
			}
			h.a.runTelemetry[runID] = runTelemetryData{provider: provider, raw: res.Telemetry}
			h.a.mu.Unlock()
		}
		status, out := h.a.cfg.DotReport(args, env)
		if status == 0 {
			return
		}
		Log("warn", "exec run report refused", F{"runId", runID}, F{"provider", provider}, F{"attempt", attempt + 1}, F{"status", status}, F{"out", clipLog(out)})
		refused := strings.Contains(out, dotreport.RefusedText)
		if attempt == 0 && refused {
			req.Prompt = prompt + "\n\n" + strings.TrimSpace(out) + "\nИсправь перечисленные замечания и верни ПОСЛЕДНИМ сообщением один исправленный JSON-объект без пояснений."
			continue
		}
		// No turn is left to correct the form. Its last submission is taken without what is wrong (dotreport.Salvage), so
		// that what the run found is not lost with it.
		if refused {
			if status, _ := h.a.cfg.DotReport(args, env); status == 0 {
				return
			}
		}
		failed(failCode)
		return
	}
}

func clipLog(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

// A source-controlled input cannot opt into a watch, a rule change, an
// urgent notification or a new chat through the normal report flags.
func automationReportArgs(answer string) ([]string, bool) {
	args, ok := codexReportArgs(answer)
	if !ok {
		return nil, false
	}
	out := []string{"dot", "report", "--area=work"}
	summary := false
	for _, arg := range args[2:] {
		flag, value, _ := strings.Cut(arg, "=")
		switch flag {
		case "--summary":
			summary = strings.TrimSpace(value) != ""
			out = append(out, arg)
		case "--body":
			out = append(out, arg)
		case "--area":
			if value == "life" {
				out[2] = arg
			}
		case "--outcome":
			if value == "quiet" {
				out = append(out, arg)
			} else if value != "" && value != "ok" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return out, summary
}
