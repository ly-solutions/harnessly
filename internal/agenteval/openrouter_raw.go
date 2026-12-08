package agenteval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// AskOpenRouter is one plain chat call to OpenRouter for an eval of a single model call (the filter's Machine.Ask
// expects a probability in the answer): the text, its cost in USD and the model that answered. The key is
// OPENROUTER_API_KEY (harnessly secret run --env OPENROUTER_API_KEY=openrouter-key).
func AskOpenRouter(ctx context.Context, model, system, prompt string, maxTokens int) (text string, cost float64, answered string, err error) {
	key := strings.TrimSpace(os.Getenv(dotsignal.OpenRouterKeyEnv))
	if key == "" {
		return "", 0, "", errors.New("no " + dotsignal.OpenRouterKeyEnv)
	}
	sys := []map[string]any{{"type": "text", "text": system, "cache_control": map[string]string{"type": "ephemeral"}}}
	body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": maxTokens, "temperature": 1,
		"messages": []map[string]any{{"role": "system", "content": sys}, {"role": "user", "content": prompt}}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dotsignal.OpenRouterURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", 0, "", fmt.Errorf("openrouter %d: %.200s", resp.StatusCode, raw)
	}
	var r struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
		Usage struct {
			Cost float64 `json:"cost"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Choices) == 0 {
		return "", 0, "", fmt.Errorf("openrouter: no answer: %.200s", raw)
	}
	return r.Choices[0].Message.Content, r.Usage.Cost, r.Model, nil
}

// AskSubscription is the same single call through the machine's subscriptions when OpenRouter has no credits:
// Claude models through Claude Code (claude-haiku-5-5, claude-sonnet-5-5), OpenAI ones through Codex (gpt-6-luna).
func AskSubscription(ctx context.Context, model, system, prompt string) (text string, cost float64, answered string, err error) {
	dir, err := os.MkdirTemp("", "hs-eval-")
	if err != nil {
		return "", 0, "", err
	}
	defer os.RemoveAll(dir)
	if strings.HasPrefix(model, "gpt-") {
		last := filepath.Join(dir, "last.txt")
		cmd := exec.CommandContext(ctx, "codex", "exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only",
			"-c", `approval_policy="never"`, "-c", `model_reasoning_effort="low"`, "-m", model, "--output-last-message", last, "-")
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(system+"\n\n"+prompt)
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", 0, "", fmt.Errorf("codex: %v %.200s", err, out)
		}
		b, err := os.ReadFile(last)
		return string(b), 0, model, err
	}
	cmd := exec.CommandContext(ctx, "claude", dotsignal.ClaudeArgs(model, system, false)...)
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(prompt)
	cmd.Env = append(os.Environ(), "MAX_THINKING_TOKENS=0")
	out, err := cmd.Output()
	if err != nil {
		return "", 0, "", fmt.Errorf("claude: %v", err)
	}
	var r struct {
		Result     string         `json:"result"`
		IsError    bool           `json:"is_error"`
		Cost       float64        `json:"total_cost_usd"`
		ModelUsage map[string]any `json:"modelUsage"`
	}
	if json.Unmarshal(out, &r) != nil || r.IsError {
		return "", 0, "", fmt.Errorf("claude answered %.200q", out)
	}
	answered = model
	for m := range r.ModelUsage {
		if strings.Contains(m, strings.TrimPrefix(model, "claude-")) || len(r.ModelUsage) == 1 {
			answered = m
		}
	}
	return r.Result, r.Cost, answered, nil
}
