package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// opRoutineGate runs a routine's precondition for the hub: `sh -c <command>` in the work folder, with the
// routine's memory in HARNESS_ROUTINE_STATE, under the routine's timeout. It is served where conversations.start is: the
// hub that may start a conversation here may as well run the command that decides whether to start it. The hub reads
// the decision from the output; the machine only reports what the command did.
func (h *hub) opRoutineGate(req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if !h.automationsServed(pol) {
		if h.observe {
			return nil, nil, hubproto.Errf(hubproto.CodePolicyDenied, "%s is not served on an observe link: the operator did not opt in with %s=on", hubproto.OpRoutineGate, automationsOptIn)
		}
		return nil, nil, h.allow(hubproto.OpRoutineGate, false, "routine preconditions through the hub")
	}
	var call hubproto.GateCall
	raw, _ := json.Marshal(req)
	if err := json.Unmarshal(raw, &call); err != nil || strings.TrimSpace(call.Command) == "" || call.RunID == "" {
		return nil, nil, invalid("a gate needs runId and command")
	}
	ans := runGate(h.ctx, call, h.a.cfg.WorkDir, h.a.cfg.Home)
	h.audit.Record(hubproto.OpRoutineGate, ans.ExitCode >= 0, map[string]any{"runId": call.RunID, "exitCode": ans.ExitCode})
	return ans, nil, nil
}

// runGate runs the command and clips what it said.
func runGate(ctx context.Context, call hubproto.GateCall, dir, home string) hubproto.GateAnswer {
	timeout := call.TimeoutSec
	if timeout <= 0 || timeout > hubproto.GateMaxTimeout {
		timeout = 30
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", call.Command)
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		cmd.Dir = dir
	}
	exe, _ := os.Executable()
	cmd.Env = gateEnv(os.Environ(), exe, home, call)
	// The timeout ends what the command started too, not only its shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &limitWriter{b: &out, n: hubproto.GateMaxOutput}, &limitWriter{b: &errOut, n: 4 << 10}
	err := cmd.Run()
	ans := hubproto.GateAnswer{Stdout: out.String(), Stderr: errOut.String()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		ans.ExitCode, ans.TimedOut = -1, true
	case err == nil:
	case errors.As(err, &exit):
		ans.ExitCode = exit.ExitCode()
	default:
		ans.ExitCode = -1
		ans.Stderr = strings.TrimSpace(ans.Stderr + "\n" + err.Error())
	}
	return ans
}

// limitWriter keeps the first n bytes and drops the rest without failing the writer.
type limitWriter struct {
	b *bytes.Buffer
	n int
}

// gateEnv prepares the environment for a gate command, replacing PATH so the sibling harnessly CLI
// next to the running agent executable is always found even when ~/.local/bin has a broken symlink.
func gateEnv(base []string, exePath, home string, call hubproto.GateCall) []string {
	var currentPath string
	out := make([]string, 0, len(base)+3)
	for _, entry := range base {
		switch {
		case strings.HasPrefix(entry, "PATH="):
			currentPath = strings.TrimPrefix(entry, "PATH=")
		case strings.HasPrefix(entry, "HARNESS_ROUTINE_STATE="), strings.HasPrefix(entry, "HARNESS_ROUTINE_RUN="):
		default:
			out = append(out, entry)
		}
	}
	if p := gatePATH(exePath, home, currentPath); p != "" {
		out = append(out, "PATH="+p)
	}
	return append(out, "HARNESS_ROUTINE_STATE="+call.State, "HARNESS_ROUTINE_RUN="+call.RunID)
}

func gatePATH(exePath, home, current string) string {
	var prefixes []string
	if exePath != "" {
		exeDir := filepath.Dir(exePath)
		prefixes = append(prefixes, exeDir)
		paneDir := filepath.Join(filepath.Dir(exeDir), "bin", "pane")
		if st, err := os.Stat(paneDir); err == nil && st.IsDir() {
			prefixes = append(prefixes, paneDir)
		}
	}
	if home != "" {
		prefixes = append(prefixes, filepath.Join(home, ".local", "bin"))
	}
	seen := map[string]bool{}
	var parts []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		parts = append(parts, dir)
	}
	for _, p := range prefixes {
		add(p)
	}
	for _, p := range filepath.SplitList(current) {
		add(p)
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if room := w.n - w.b.Len(); room > 0 {
		if len(p) > room {
			w.b.Write(p[:room])
		} else {
			w.b.Write(p)
		}
	}
	return len(p), nil
}
