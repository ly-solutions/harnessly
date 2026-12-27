package acpbridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A one-shot answer is the agent's text, its system prompt goes where the agent takes one, a tool call it asks for is
// refused, and a picture is not sent to an agent that says it takes none.
func TestOneShotAnswersOnceWithoutTools(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGY_ACP", "1")
	dump := filepath.Join(t.TempDir(), "session.json")
	t.Setenv("FAKE_AGY_SESSION_DUMP", dump)
	ask := func(text string, extra ...map[string]any) (string, error) {
		var out strings.Builder
		err := Ask(t.Context(), OneShot{Agy: exe, Cwd: t.TempDir(), System: "plan clicks",
			Prompt: append([]map[string]any{{"type": "text", "text": text}}, extra...)}, func(s string) { out.WriteString(s) })
		return out.String(), err
	}
	if got, err := ask("hello"); err != nil || got != "ok gemini-x\n" {
		t.Fatalf("answer %q %v", got, err)
	}
	var params struct {
		MCPServers []any `json:"mcpServers"`
		Meta       struct {
			Antigravity struct {
				SystemPrompt struct{ Append string } `json:"systemPrompt"`
			} `json:"antigravity"`
		} `json:"_meta"`
	}
	raw, _ := os.ReadFile(dump)
	if json.Unmarshal(raw, &params) != nil || params.MCPServers == nil || len(params.MCPServers) != 0 || params.Meta.Antigravity.SystemPrompt.Append != "plan clicks" {
		t.Fatalf("session/new: %s", raw)
	}
	if got, err := ask("run it"); err != nil || !strings.Contains(got, `"cancelled"`) {
		t.Fatalf("a tool call must be refused: %q %v", got, err)
	}
	if _, err := ask("look", map[string]any{"type": "image", "mimeType": "image/png", "data": "AA=="}); !errors.Is(err, ErrNoImages) {
		t.Fatalf("picture to an agent without images: %v", err)
	}
}

func TestOneShotUsesSelectedModel(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AGY_ACP", "1")
	req := OneShot{Agy: exe, Cwd: t.TempDir(), Model: "claude-y-low", Prompt: []map[string]any{{"type": "text", "text": "hello"}}}
	var out strings.Builder
	if err := Ask(t.Context(), req, func(s string) { out.WriteString(s) }); err != nil || out.String() != "ok claude-y\n" {
		t.Fatal(err, out.String())
	}
	req.Model = "not-listed"
	if err := Ask(t.Context(), req, func(string) { t.Error("used an unselected default") }); err == nil {
		t.Fatal("missing model accepted")
	}
}
