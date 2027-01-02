package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
)

// A registration is worth something only with an agent running for it: the hub shows the machine as connecting until
// the agent links. register therefore makes sure one runs, the way the machine allows: the installer's unit when there
// is one (systemd restarts it with the new keys), otherwise the agent in the background of this account, its output in
// agent.log next to its data. A machine without a service manager (a container) gets no autostart: the status line and
// the output say how to start it again after a reboot.

// agentUnit is the unit the installer leaves (deploy/install/install.sh).
const agentUnit = "harnessly-agent.service"

// unitScope says whether the installer's unit is there: "--user" for the account's own, "" for the system one, and
// false for none.
func unitScope(home string) (string, bool) {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return "", false
	}
	if home != "" {
		if _, err := os.Stat(filepath.Join(home, ".config", "systemd", "user", agentUnit)); err == nil {
			return "--user", true
		}
	}
	for _, d := range []string{"/etc/systemd/system", "/lib/systemd/system", "/usr/lib/systemd/system"} {
		if _, err := os.Stat(filepath.Join(d, agentUnit)); err == nil {
			return "", true
		}
	}
	return "", false
}

// agentPort is the port the agent of this account listens on: the environment, an agent.env, else the default.
func agentPort() (int, error) {
	n, err := envInt("AGENT_PORT", DefaultAgentPort)
	if err != nil {
		return 0, err
	}
	if n <= 0 || n > 65535 {
		return 0, fmt.Errorf("AGENT_PORT must be a port number, not %d", n)
	}
	return n, nil
}

func localAgentAddress(port int) string {
	host := env("AGENT_HOST", "127.0.0.1")
	switch host {
	case "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func listening(port int) bool {
	c, err := net.DialTimeout("tcp", localAgentAddress(port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// startCommand is how a person starts the agent by hand on this machine.
func startCommand(dataDir string) string {
	exe, err := os.Executable()
	if err != nil {
		exe = "harnessly-agent"
	}
	return fmt.Sprintf("nohup %s >>%s 2>&1 &", agents.ShellQuote(exe), agents.ShellQuote(filepath.Join(dataDir, "agent.log")))
}

// startAfterRegister is startAgent; tests replace it.
var startAfterRegister = startAgent

// startAgent runs the agent for a fresh registration (see the top of the file).
func startAgent(paths cliPaths, machineID string, reuse bool, stdout, stderr io.Writer) int {
	loadEnvKeys(systemEnvFiles(paths.home), runEnvKeys, func(k string) (string, bool) { v, ok := os.LookupEnv(k); return v, ok && v != "" },
		func(k, v string) { _ = os.Setenv(k, v) })
	port, err := agentPort()
	if err != nil {
		fmt.Fprintln(stderr, "harnessly-agent register: registration saved, cannot start:", err)
		return 1
	}
	if reuse && runningRegistration(paths, machineID, port, 0, 0) {
		return 0
	}
	started := time.Now().UnixMilli()
	if scope, ok := unitScope(paths.home); ok {
		args := []string{"restart", agentUnit}
		if scope != "" {
			args = append([]string{scope}, args...)
		}
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err == nil {
			if !waitForAgent(paths, machineID, port, 0, started) {
				fmt.Fprintf(stderr, "registration saved, agent startup unconfirmed; check systemctl %s status %s and harnessly-agent status\n", scope, agentUnit)
				return 1
			}
			fmt.Fprintf(stdout, "restarted %s; check the hub link with harnessly-agent status\n", agentUnit)
			return 0
		} else {
			fmt.Fprintf(stderr, "harnessly-agent register: systemctl %v: %v %s\n", args, err, out)
		}
	}
	if listening(port) {
		fmt.Fprintf(stderr, "registration saved, but port %d is in use; check AGENT_PORT and restart the agent, then run harnessly-agent status\n", port)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "harnessly-agent register: cannot start the agent: %v; start it with: %s\n", err, startCommand(paths.dataDir))
		return 1
	}
	if err := os.MkdirAll(paths.dataDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "harnessly-agent register: cannot start the agent: %v\n", err)
		return 1
	}
	logPath := filepath.Join(paths.dataDir, "agent.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "harnessly-agent register: cannot start the agent: %v\n", err)
		return 1
	}
	defer f.Close()
	cmd := exec.Command(exe)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.Env = append(os.Environ(), "AGENT_PORT="+strconv.Itoa(port))
	detach(cmd)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "harnessly-agent register: cannot start the agent: %v; start it with: %s\n", err, startCommand(paths.dataDir))
		return 1
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	if !waitForAgent(paths, machineID, port, pid, started) {
		fmt.Fprintf(stderr, "registration saved, agent startup unconfirmed; check %s and harnessly-agent status\n", logPath)
		return 1
	}
	fmt.Fprintf(stdout, "started the agent in the background (pid %d, port %d), its log: %s\n", pid, port, logPath)
	fmt.Fprintf(stdout, "this machine has no service manager to start it after a reboot; then run: %s\n", startCommand(paths.dataDir))
	return 0
}

// A listening socket alone can belong to any program. The agent publishes
// its identity after binding and before attempting to connect to the hub.
func runningRegistration(paths cliPaths, machineID string, port, pid int, since int64) bool {
	st, err := ReadLinkState(LinkStatePath(paths.dataDir))
	if err != nil || st.MachineID != machineID || !st.Fresh(time.Now()) ||
		st.UpdatedAt < since || (pid != 0 && st.PID != pid) {
		return false
	}
	client := http.Client{Timeout: 500 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get("http://" + localAgentAddress(port) + "/healthz")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var health struct {
		OK      bool
		Version string
	}
	return res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&health) == nil &&
		health.OK && health.Version != "" && health.Version == st.Version
}

func waitForAgent(paths cliPaths, machineID string, port, pid int, since int64) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if runningRegistration(paths, machineID, port, pid, since) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}
