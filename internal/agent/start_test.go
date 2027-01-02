package agent

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRegisterPortConflictAndReuse(t *testing.T) {
	_, data := cliRig(t)
	hub := newFakeRegistry(t)
	t.Setenv("AGENT_HOST", "127.0.0.1")
	t.Setenv("HARNESSLY_AGENT_NO_START", "")
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	}))
	defer other.Close()
	port := other.Listener.Addr().(*net.TCPAddr).Port
	t.Setenv("AGENT_PORT", strconv.Itoa(port))
	// No systemctl, even when the host running this test has a service.
	t.Setenv("PATH", t.TempDir())
	prev := startAfterRegister
	startAfterRegister = startAgent
	defer func() { startAfterRegister = prev }()
	register := []string{"register", "--hub", hub.srv.URL, "--profile", "full", "--token", "hx_test"}
	code, out, msg := runCLI(t, register...)
	if code != 1 || !strings.Contains(msg, "in use") || !strings.Contains(out, "registered as") {
		t.Fatalf("occupied: %d %q %q", code, out, msg)
	}
	st := LinkState{MachineID: "abcdefghijklmnopqrst", PID: os.Getpid(), UpdatedAt: time.Now().UnixMilli(), Version: "dev"}
	if err := WriteLinkState(LinkStatePath(data), st); err != nil {
		t.Fatal(err)
	}
	reuse := append(register, "--reuse")
	if code, _, msg := runCLI(t, reuse...); code != 1 || !strings.Contains(msg, "in use") {
		t.Fatalf("unrelated HTTP server mistaken for the agent: %d %s", code, msg)
	}
	if code, _, msg := runCLI(t, append(reuse, "--no-start")...); code != 0 || msg != "" {
		t.Fatalf("registration-only: %d %s", code, msg)
	}
	a := &Agent{cfg: Config{Version: st.Version}}
	agent := httptest.NewServer(http.HandlerFunc(a.handler))
	defer agent.Close()
	port = agent.Listener.Addr().(*net.TCPAddr).Port
	t.Setenv("AGENT_PORT", strconv.Itoa(port))
	if code, _, msg := runCLI(t, reuse...); code != 0 || msg != "" || len(hub.got) != 1 {
		t.Fatalf("reuse: %d %q, registrations %d", code, msg, len(hub.got))
	}
	paths := cliPaths{dataDir: data}
	if runningRegistration(paths, st.MachineID, port, st.PID+1, 0) || runningRegistration(paths, st.MachineID, port, st.PID, st.UpdatedAt+1) {
		t.Fatal("accepted another process or a stale heartbeat")
	}
}

func TestAgentConflictKeepsLocalState(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.json")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{cfg: Config{DataDir: dir, Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}}
	if err := a.Run(context.Background()); err == nil {
		t.Fatal("started on a busy port")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "existing" {
		t.Fatalf("state changed: %q %v", got, err)
	}
}

func TestAgentPortValidation(t *testing.T) {
	for _, raw := range []string{"-1", "0", "65536", "typo"} {
		t.Setenv("AGENT_PORT", raw)
		if _, err := agentPort(); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	t.Setenv("AGENT_PORT", "")
	if port, err := agentPort(); err != nil || port != DefaultAgentPort {
		t.Fatalf("default: %d %v", port, err)
	}
}
