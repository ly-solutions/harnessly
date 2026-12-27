package acpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"sync"
	"time"
)

// OneShot is one answer of a fresh `agy acp` session that is not a chat: no MCP servers, every tool call refused, the
// session's folder an empty one of the caller's. The prompt is ACP content blocks (text, and image blocks of
// {type, mimeType, data}).
type OneShot struct {
	// Agy is the official CLI's executable; Cwd the empty folder the session runs in; Env its environment (nil
	// inherits).
	Agy, Cwd string
	Model    string // optional CLI model ID, including its level
	Env      []string
	// System is appended to the session's system prompt where the agent takes that (Antigravity's _meta), else put
	// before the prompt's first block.
	System string
	Prompt []map[string]any
	// RequireComplete rejects an interrupted stream even if it yielded text.
	RequireComplete bool
}

// ErrNoImages: the agent says it does not take images in a prompt.
var ErrNoImages = errors.New("acp: the agent does not take images")

// Ask runs the one-shot session and hands each piece of the answer's text to onText as it comes. It ends with the
// prompt's turn; a cancelled ctx stops the agent.
func Ask(ctx context.Context, o OneShot, onText func(string)) error {
	cmd := exec.Command(o.Agy, "acp")
	cmd.Dir = o.Cwd
	cmd.Env = o.Env
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	errs := &tail{max: 40}
	cmd.Stderr = errs
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	defer func() {
		_ = in.Close()
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
	}()
	var mu sync.Mutex
	handle := func(method string, params json.RawMessage) (any, error) {
		switch method {
		case "session/update":
			var p struct {
				Update struct {
					SessionUpdate string `json:"sessionUpdate"`
					Content       struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			}
			if json.Unmarshal(params, &p) == nil && p.Update.SessionUpdate == "agent_message_chunk" &&
				p.Update.Content.Type == "text" && p.Update.Content.Text != "" {
				mu.Lock()
				onText(p.Update.Content.Text)
				mu.Unlock()
			}
			return nil, nil
		case "session/request_permission":
			// A planning step uses no tools.
			return map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, nil
		}
		return nil, &rpcError{Code: -32601, Message: "method not found: " + method}
	}
	rpc := newRPC(out, in, handle)
	var init struct {
		AgentCapabilities struct {
			PromptCapabilities struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
			SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
			Meta                struct {
				Antigravity struct {
					SystemPrompt struct {
						Append bool `json:"append"`
					} `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	if err := rpc.call(ctx, "initialize", map[string]any{"protocolVersion": 1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]string{"name": "harnessly", "version": "1"}}, &init); err != nil {
		return withStderr(err, errs)
	}
	for _, b := range o.Prompt {
		if b["type"] == "image" && !init.AgentCapabilities.PromptCapabilities.Image {
			return ErrNoImages
		}
	}
	var sess struct {
		SessionID     string         `json:"sessionId"`
		ConfigOptions []configOption `json:"configOptions"`
	}
	params := map[string]any{"cwd": o.Cwd, "mcpServers": []MCPServer{}}
	blocks := o.Prompt
	switch {
	case o.System == "":
	case init.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append:
		params["_meta"] = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": o.System}}}
	default:
		blocks = append([]map[string]any{{"type": "text", "text": o.System}}, blocks...)
	}
	if err := rpc.call(ctx, "session/new", params, &sess); err != nil {
		return withStderr(err, errs)
	}
	if _, ok := init.AgentCapabilities.SessionCapabilities["close"]; ok {
		// The session is no chat: it is closed once it answered.
		defer func() {
			cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rpc.call(cctx, "session/close", map[string]string{"sessionId": sess.SessionID}, nil)
		}()
	}
	if o.Model != "" {
		bridge := Bridge{rpc: rpc, session: sess.SessionID, options: sess.ConfigOptions}
		if err := bridge.configureOptions(ctx, o.Model, "", ""); err != nil {
			return err
		}
	}
	var res struct {
		StopReason string `json:"stopReason"`
	}
	if err := rpc.call(ctx, "session/prompt", map[string]any{"sessionId": sess.SessionID, "prompt": blocks}, &res); err != nil {
		if ctx.Err() != nil {
			_ = rpc.notify("session/cancel", map[string]string{"sessionId": sess.SessionID})
			return ctx.Err()
		}
		return withStderr(err, errs)
	}
	if res.StopReason == "refusal" {
		return errors.New("acp: the agent refused")
	}
	if o.RequireComplete && res.StopReason != "end_turn" {
		return errors.New("acp: incomplete answer")
	}
	return nil
}

// withStderr adds the end of what the CLI wrote to stderr: a limit or a sign-in problem is said there.
func withStderr(err error, errs *tail) error {
	if t := errs.String(); t != "" {
		return errors.New(err.Error() + ": " + t)
	}
	return err
}
