package handoff

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRealCodexResumesPortableRolloutOnMac(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("HARNESSLY_TEST_MAC_CLI") != "1" {
		t.Skip("requires the isolated macOS CLI conformance runner")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()

	// This runner has an isolated user home. Codex reads its ordinary session store.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	session := "55555555-5555-4555-8555-555555555555"
	cwd := t.TempDir()
	line := strings.Join([]string{
		`{"timestamp":"2026-01-01T10:00:00Z","type":"session_meta","payload":{"id":"11111111-1111-4111-8111-111111111111","cwd":"/source","originator":"codex_cli_rs","cli_version":"0.173.0","source":"cli"}}`,
		`{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"task_started","turn_id":"test-turn","model_context_window":128000}}`,
		`{"timestamp":"2026-01-01T10:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Earlier portable user message"}]}}`,
		`{"timestamp":"2026-01-01T10:00:03Z","type":"event_msg","payload":{"type":"user_message","message":"Earlier portable user message","images":[],"local_images":[],"text_elements":[]}}`,
		`{"timestamp":"2026-01-01T10:00:04Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"test-turn","last_agent_message":null}}`,
	}, "\n")
	path, err := InstallCodexMoveRollout(filepath.Join(home, ".codex"), cwd, session, time.Now(), []byte(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })

	cmd := exec.CommandContext(ctx, codex, "app-server", "--listen", "stdio://")
	cmd.Dir = cwd
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	enc := json.NewEncoder(stdin)
	reader := bufio.NewReader(stdout)
	send := func(message any) {
		t.Helper()
		if err := enc.Encode(message); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(id int) map[string]json.RawMessage {
		t.Helper()
		for {
			raw, err := reader.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			var message map[string]json.RawMessage
			if json.Unmarshal(raw, &message) == nil && string(message["id"]) == fmt.Sprint(id) {
				if problem := message["error"]; len(problem) != 0 {
					t.Fatalf("Codex refused the fixture request: %s", problem)
				}
				return message
			}
		}
	}
	send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{
		"clientInfo": map[string]string{"name": "harnessly-test", "title": "Harnessly test", "version": "1"},
	}})
	reply(1)
	send(map[string]any{"method": "initialized"})
	send(map[string]any{"id": 2, "method": "thread/resume", "params": map[string]any{
		"threadId": session, "cwd": cwd, "approvalPolicy": "never", "sandbox": "read-only",
	}})
	out := reply(2)
	if !strings.Contains(string(out["result"]), session) || !strings.Contains(string(out["result"]), "Earlier portable user message") {
		t.Fatal("Codex resumed the session without the original message")
	}
}
