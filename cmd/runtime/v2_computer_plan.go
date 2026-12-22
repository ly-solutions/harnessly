package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity/acpbridge"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/livesession"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/sidechat"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// v2ComputerPlan is one planning step of an agent that acts on the person's computer. Freefall in Harnessly Desktop
// used it and is gone (docs/computer-policy-reference.md); the route stays for the live session that grows from it.
// The desktop sends the step's prompt with the person's session through the hub, and the
// conversation that set the task answers it with its own provider and account: one call of the model with no tools, MCP
// servers, hooks or saved session, in an empty folder, its text streamed back as NDJSON. One step runs per conversation
// at a time. Neither the prompt nor its pictures go into any log.
//
//	POST /api/v2/conversations/{id}/computer/plan  {system, messages: [{role, content: [{type:text,text} |
//	     {type:image,mediaType,data}]}], maxTokens?}
//	-> 200 application/x-ndjson: {"type":"delta","text"}…, then {"type":"done"} or {"type":"error","message","code"}
//	-> before the first line: a status and {"error","code"}
type v2ComputerPlan struct {
	record func(conv string) (wire.Conversation, bool)
	// dataDir is the runtime's data folder (its hooks.json is what a profile's Claude settings are made from); home the
	// person's home (where agy is found).
	dataDir, home string
	// runtimeFile is the machine's runtime config naming the Claude binary and login; envDir the agents' env files.
	runtimeFile, envDir string
	// profiles gives a chat on a backend profile what its CLI needs; nil when the machine has none.
	profiles agents.ProfileLauncher
	// run replaces the provider's call in a test.
	run func(ctx context.Context, p planCall, onDelta func(string)) error
	// timeout of one step (120 s) and how long the answer may wait for its first line before it begins anyway.
	timeout, commitAfter time.Duration
}

const (
	planBodyMax     = 16 << 20
	planSystemMax   = 200_000
	planTextMax     = 200_000
	planMessagesMax = 64
	planImagesMax   = 16
	planImageMax    = 8 << 20
	planTimeout     = 120 * time.Second
	// planCommitAfter stays under the hub's wait for an answer to begin (hub/proxy headerWait, 60 s).
	planCommitAfter = 30 * time.Second
)

// Codes of the contract.
const (
	planBadRequest  = "bad_request"
	planTooLarge    = "too_large"
	planBusy        = "busy"
	planUnsupported = "unsupported"
	planQuota       = "quota"
	planUnavailable = "unavailable"
	planTimeoutCode = "timeout"
	planFailed      = "failed"
	planCancelled   = "cancelled"
)

var planStatus = map[string]int{
	planBadRequest: http.StatusBadRequest, planTooLarge: http.StatusRequestEntityTooLarge, planBusy: http.StatusConflict,
	planUnsupported: http.StatusUnprocessableEntity, planQuota: http.StatusTooManyRequests,
	planUnavailable: http.StatusServiceUnavailable, planTimeoutCode: http.StatusGatewayTimeout,
	planFailed: http.StatusBadGateway, planCancelled: http.StatusServiceUnavailable,
}

// planError is a step that failed, with the contract's code.
type planError struct{ code, message string }

func (e *planError) Error() string { return e.code + ": " + e.message }

func planErr(code string, text locale.Text) *planError {
	return &planError{code: code, message: text.String()}
}

// planBlock is one piece of a message: text, or a picture with its bytes.
type planBlock struct {
	Type, Text, MediaType string
	Data                  []byte
}

type planMessage struct {
	Role   string
	Blocks []planBlock
}

// planRequest is a checked body.
type planRequest struct {
	System    string
	Messages  []planMessage
	MaxTokens int
}

// parsePlanRequest checks a body; the text says what is wrong with it.
func parsePlanRequest(raw []byte) (planRequest, string) {
	var body struct {
		System   *string `json:"system"`
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string `json:"type"`
				Text      string `json:"text"`
				MediaType string `json:"mediaType"`
				Data      string `json:"data"`
			} `json:"content"`
		} `json:"messages"`
		MaxTokens *int `json:"maxTokens"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return planRequest{}, "the body is not the JSON of a plan"
	}
	if body.System == nil || strings.TrimSpace(*body.System) == "" || len(*body.System) > planSystemMax {
		return planRequest{}, "system is required (at most " + strconv.Itoa(planSystemMax) + " bytes)"
	}
	if len(body.Messages) == 0 || len(body.Messages) > planMessagesMax {
		return planRequest{}, "messages: 1 to " + strconv.Itoa(planMessagesMax)
	}
	req := planRequest{System: *body.System}
	if body.MaxTokens != nil {
		if *body.MaxTokens < 1 || *body.MaxTokens > 64_000 {
			return planRequest{}, "maxTokens: 1 to 64000"
		}
		req.MaxTokens = *body.MaxTokens
	}
	images, text := 0, 0
	for i, m := range body.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			return planRequest{}, fmt.Sprintf("messages[%d].role: user or assistant", i)
		}
		if len(m.Content) == 0 {
			return planRequest{}, fmt.Sprintf("messages[%d].content is empty", i)
		}
		msg := planMessage{Role: m.Role}
		for j, c := range m.Content {
			switch c.Type {
			case "text":
				text += len(c.Text)
				msg.Blocks = append(msg.Blocks, planBlock{Type: "text", Text: c.Text})
			case "image":
				if m.Role != "user" {
					return planRequest{}, fmt.Sprintf("messages[%d]: only the person's messages carry pictures", i)
				}
				if c.MediaType != "image/jpeg" && c.MediaType != "image/png" {
					return planRequest{}, fmt.Sprintf("messages[%d].content[%d].mediaType: image/jpeg or image/png", i, j)
				}
				data, err := base64.StdEncoding.DecodeString(c.Data)
				if err != nil || len(data) == 0 || len(data) > planImageMax {
					return planRequest{}, fmt.Sprintf("messages[%d].content[%d].data: base64 of a picture up to %d MB", i, j, planImageMax>>20)
				}
				if images++; images > planImagesMax {
					return planRequest{}, "at most " + strconv.Itoa(planImagesMax) + " pictures"
				}
				msg.Blocks = append(msg.Blocks, planBlock{Type: "image", MediaType: c.MediaType, Data: data})
			default:
				return planRequest{}, fmt.Sprintf("messages[%d].content[%d].type: text or image", i, j)
			}
		}
		req.Messages = append(req.Messages, msg)
	}
	if text > planTextMax {
		return planRequest{}, "the messages' text is longer than " + strconv.Itoa(planTextMax) + " bytes"
	}
	if req.Messages[len(req.Messages)-1].Role != "user" {
		return planRequest{}, "the last message is the person's"
	}
	return req, ""
}

// ndjsonOut writes the answer a line at a time, each flushed. The status line waits for the first line (or for
// commitAfter, or the end), so a step that fails before it says anything answers with a status and {error, code}.
type ndjsonOut struct {
	w         http.ResponseWriter
	mu        sync.Mutex
	committed bool
}

func (o *ndjsonOut) commitLocked() {
	if o.committed {
		return
	}
	o.committed = true
	h := o.w.Header()
	h.Set("Content-Type", "application/x-ndjson")
	h.Set("Cache-Control", "no-store, no-transform")
	h.Set("X-Accel-Buffering", "no")
	o.w.WriteHeader(http.StatusOK)
	o.flushLocked()
}

func (o *ndjsonOut) flushLocked() {
	if f, ok := o.w.(http.Flusher); ok {
		f.Flush()
	}
}

// commit begins the answer now.
func (o *ndjsonOut) commit() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.commitLocked()
}

func (o *ndjsonOut) line(v any) {
	raw, _ := json.Marshal(v)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.commitLocked()
	_, _ = o.w.Write(append(raw, '\n'))
	o.flushLocked()
}

func (o *ndjsonOut) delta(text string) {
	if text != "" {
		o.line(map[string]string{"type": "delta", "text": text})
	}
}

func (o *ndjsonOut) done() { o.line(map[string]string{"type": "done"}) }

// fail ends the answer: a status and {error, code} while it has not begun, an error line after.
func (o *ndjsonOut) fail(e *planError) {
	o.mu.Lock()
	if !o.committed {
		o.committed = true
		status := planStatus[e.code]
		if status == 0 {
			status = http.StatusBadGateway
		}
		secretJSON(o.w, status, map[string]string{"error": e.message, "code": e.code})
		o.mu.Unlock()
		return
	}
	o.mu.Unlock()
	o.line(map[string]string{"type": "error", "message": e.message, "code": e.code})
}

// planCall is what a provider is asked: the step and how the conversation's CLI runs.
type planCall struct {
	Provider wire.Provider
	// Model is the model to ask ("" the CLI's own); Profile the chat's backend profile ("" its CLI's own account).
	Model, Profile string
	// Dir is the empty folder the CLI runs in; it is removed after the step.
	Dir string
	Req planRequest
	// OwnConfig has Codex read the person's config, as their chats do: it may name another provider than OpenAI.
	OwnConfig bool
	// ChatModel is the chat's own model: with OwnConfig it is asked instead of Model when that config names another
	// provider, which has no model of OpenAI's.
	ChatModel string
	// Alone takes Codex's own tools, hooks and MCP servers from the run (livesession.CodexAlone).
	Alone bool
	// Env is added to the environment of Claude Code.
	Env []string
}

// planModel is the model a Claude step runs on without a profile: a fast one with eyes (RUNTIME_COMPUTER_PLAN_MODEL
// names another).
func planModel() string {
	if m := strings.TrimSpace(os.Getenv("RUNTIME_COMPUTER_PLAN_MODEL")); m != "" && agents.ModelIDRe.MatchString(m) {
		return m
	}
	return "sonnet"
}

// planCallFor says how the conversation answers a step, or why it cannot.
func planCallFor(rec wire.Conversation) (planCall, *planError) {
	c := planCall{Provider: rec.Provider}
	if rec.Model != nil {
		c.Profile = rec.Model.Profile
	}
	switch rec.Provider {
	case wire.ProviderClaude:
		c.Model = planModel()
		if c.Profile != "" {
			// A vendor's models behind Claude Code: the chat's own model, the only one the profile surely has.
			if rec.Model.ID == "" {
				return planCall{}, planErr(planUnsupported, locale.T("The chat's profile names no model", "Профиль чата не называет модель"))
			}
			c.Model = rec.Model.ID
		}
	case wire.ProviderCodex:
		if rec.Model != nil {
			c.Model = rec.Model.ID
		}
	case wire.ProviderAntigravity:
		if c.Profile != "" {
			return planCall{}, planErr(planUnsupported, locale.T("Computer control does not run on an Antigravity profile", "Управление компьютером не работает на профиле Antigravity"))
		}
	default:
		return planCall{}, planErr(planUnsupported, locale.T("Computer control runs on Claude, Codex or Antigravity chats", "Управление компьютером работает в чатах Claude, Codex или Antigravity"))
	}
	return c, nil
}

// Serve answers POST /api/v2/conversations/{id}/computer/plan.
func (p *v2ComputerPlan) Serve(w http.ResponseWriter, r *http.Request, conv string) error {
	rec, ok := p.record(conv)
	if !ok {
		return convo.ErrNotFound
	}
	out := &ndjsonOut{w: w}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		out.fail(&planError{code: planBadRequest, message: "application/json is required"})
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, planBodyMax))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			out.fail(&planError{code: planTooLarge, message: "the body is larger than " + strconv.Itoa(planBodyMax>>20) + " MB"})
		} else {
			out.fail(&planError{code: planBadRequest, message: "the body could not be read"})
		}
		return nil
	}
	req, msg := parsePlanRequest(raw)
	if msg != "" {
		out.fail(&planError{code: planBadRequest, message: msg})
		return nil
	}
	call, refusal := planCallFor(rec)
	if refusal != nil {
		out.fail(refusal)
		return nil
	}
	release := sidechat.Claim("computer-plan/" + conv)
	if release == nil {
		out.fail(planErr(planBusy, locale.T("The previous step of this chat is still running", "Предыдущий шаг этого чата ещё выполняется")))
		return nil
	}
	defer release()
	dir, err := os.MkdirTemp("", "computer-plan-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	call.Dir, call.Req = dir, req
	timeout := p.timeout
	if timeout <= 0 {
		timeout = planTimeout
	}
	// The step ends with the request: the Desktop that closes it stops the CLI.
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	commitAfter := p.commitAfter
	if commitAfter <= 0 {
		commitAfter = planCommitAfter
	}
	early := time.AfterFunc(commitAfter, out.commit)
	defer early.Stop()
	run := p.run
	if run == nil {
		run = p.ask
	}
	started := time.Now()
	failure := planOutcome(run(ctx, call, out.delta), ctx, r.Context())
	switch {
	case failure == nil:
		out.done()
		return nil
	case failure.code != planCancelled:
		out.fail(failure)
	}
	// What failed and in how long, never what was asked.
	agent.Log("warn", "computer plan failed", agent.F{K: "conversation", V: conv}, agent.F{K: "provider", V: string(call.Provider)},
		agent.F{K: "code", V: failure.code}, agent.F{K: "ms", V: time.Since(started).Milliseconds()})
	return nil
}

// planOutcome is how a step ended: nil when it answered, cancelled when nobody reads the answer any more.
func planOutcome(err error, ctx, request context.Context) *planError {
	switch {
	case err == nil:
		return nil
	case request.Err() != nil:
		return &planError{code: planCancelled, message: "the request ended"}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return planErr(planTimeoutCode, locale.T("The model did not answer in time", "Модель не ответила вовремя"))
	}
	var pe *planError
	if errors.As(err, &pe) {
		return pe
	}
	return &planError{code: planFailed, message: err.Error()}
}

// ask is the step on the conversation's own CLI.
func (p *v2ComputerPlan) ask(ctx context.Context, c planCall, onDelta func(string)) error {
	switch c.Provider {
	case wire.ProviderClaude:
		return p.askClaude(ctx, c, onDelta)
	case wire.ProviderCodex:
		return p.askCodex(ctx, c, onDelta)
	case wire.ProviderAntigravity:
		return p.askAntigravity(ctx, c, onDelta)
	}
	return planErr(planUnsupported, locale.T("This provider cannot plan", "Этот провайдер не умеет планировать"))
}

// --- Claude Code ---

// claudePlanArgs: one answer, the prompt as stream-json on stdin (pictures as base64 image blocks), its text streamed,
// no tools, MCP servers, slash commands, hooks or saved session; settings is the file of a profile's settings or the
// inline JSON that turns the hooks off.
func claudePlanArgs(model, systemFile, settings string) []string {
	args := []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages", "--verbose"}
	if model != "" {
		args = append(args, "--model", model)
	}
	return append(args, "--system-prompt-file", systemFile, "--tools", "", "--strict-mcp-config", "--disable-slash-commands",
		"--settings", settings, "--no-session-persistence")
}

// earlierReply marks a reply of the model's own in the one user turn a step is sent as: Claude Code's stream input
// takes the person's messages only.
const earlierReply = "[Your earlier reply]\n"

// claudePlanInput is the step as Claude Code's stream-json input: one user message, the earlier replies as marked text.
func claudePlanInput(req planRequest) []byte {
	var content []map[string]any
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			switch {
			case b.Type == "image":
				content = append(content, map[string]any{"type": "image", "source": map[string]string{
					"type": "base64", "media_type": b.MediaType, "data": base64.StdEncoding.EncodeToString(b.Data)}})
			case m.Role == "assistant":
				content = append(content, map[string]any{"type": "text", "text": earlierReply + b.Text})
			case b.Text != "":
				content = append(content, map[string]any{"type": "text", "text": b.Text})
			}
		}
	}
	raw, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	return append(raw, '\n')
}

// claudePlanStream reads Claude Code's stream-json output: each text delta goes to onDelta as it comes (or the whole
// text of a message when the CLI sent no deltas); the result says how it ended.
type claudePlanStream struct {
	sawDelta bool
	result   *struct {
		isError bool
		text    string
	}
}

func (s *claudePlanStream) line(raw []byte, onDelta func(string)) {
	var ev struct {
		Type  string `json:"type"`
		Event struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	switch ev.Type {
	case "stream_event":
		if ev.Event.Type == "content_block_delta" && ev.Event.Delta.Type == "text_delta" && ev.Event.Delta.Text != "" {
			s.sawDelta = true
			onDelta(ev.Event.Delta.Text)
		}
	case "assistant":
		if s.sawDelta {
			return
		}
		for _, c := range ev.Message.Content {
			if c.Type == "text" && c.Text != "" {
				onDelta(c.Text)
			}
		}
	case "result":
		s.result = &struct {
			isError bool
			text    string
		}{ev.IsError, ev.Result}
	}
}

func (p *v2ComputerPlan) askClaude(ctx context.Context, c planCall, onDelta func(string)) error {
	rt := sidechat.ReadRuntime(p.runtimeFile)
	systemFile := filepath.Join(c.Dir, "system.txt")
	if err := os.WriteFile(systemFile, []byte(c.Req.System), 0o600); err != nil {
		return err
	}
	settings := `{"disableAllHooks":true}`
	if c.Profile != "" {
		file, err := p.claudeProfileSettings(c)
		if err != nil {
			return &planError{code: planUnavailable, message: locale.T("The chat's profile is not ready: ", "Профиль чата не готов: ").String() + err.Error()}
		}
		settings = file
	}
	cmd := exec.Command(rt.Binary, claudePlanArgs(c.Model, systemFile, settings)...)
	cmd.Dir = c.Dir
	cmd.Env = append(sidechat.Env(withAgentEnv(os.Environ(), p.envDir, agents.Claude), rt), c.Env...)
	cmd.Stdin = strings.NewReader(string(claudePlanInput(c.Req)))
	st := &claudePlanStream{}
	stderr, err := runPlanCLI(ctx, cmd, func(line []byte) { st.line(line, onDelta) })
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case st.result != nil && !st.result.isError:
		return nil
	case st.result != nil:
		return planCLIError("Claude", st.result.text+" "+stderr)
	case err != nil:
		return planCLIError("Claude", stderr+" "+err.Error())
	}
	return nil
}

// claudeProfileSettings is a settings file of the step on the chat's profile: the profile's own (the same file its chat
// starts with, made from the runtime's hooks.json) with its hooks taken out.
func (p *v2ComputerPlan) claudeProfileSettings(c planCall) (string, error) {
	body, err := p.claudeProfileJSON(c.Profile, c.Model)
	if err != nil {
		return "", err
	}
	path := filepath.Join(c.Dir, "settings.json")
	return path, os.WriteFile(path, body, 0o600)
}

// claudeProfileJSON is the settings of a call on the chat's profile: the profile's env, key helper and model, hooks off.
func (p *v2ComputerPlan) claudeProfileJSON(profile, model string) ([]byte, error) {
	if p.profiles == nil {
		return nil, errors.New("no profiles on this machine")
	}
	file, err := p.profiles.ClaudeSettings(profile, model, filepath.Join(p.dataDir, "hooks.json"))
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, err
	}
	own := map[string]any{"disableAllHooks": true}
	for _, k := range []string{"env", "apiKeyHelper", "model"} {
		if v, ok := settings[k]; ok {
			own[k] = v
		}
	}
	body, _ := json.Marshal(own)
	return body, nil
}

// --- Codex ---

// codexPlanArgs: one ephemeral run in a read-only sandbox with no config of the person's (so no MCP servers), never
// asking, events as JSON lines, the pictures attached and the prompt on stdin.
func codexPlanArgs(model string, profileArgs, images []string) []string {
	args := []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--ignore-user-config",
		"-c", `approval_policy="never"`, "-c", `model_reasoning_effort="low"`}
	args = append(args, profileArgs...)
	if model != "" {
		args = append(args, "-m", model)
	}
	for _, img := range images {
		args = append(args, "--image="+img)
	}
	return append(args, "-")
}

// codexPlanInput writes the pictures into dir and makes the one prompt: the system prompt, then the messages in
// order, each picture named where it stood.
func codexPlanInput(req planRequest, dir string) (string, []string, error) {
	var b strings.Builder
	b.WriteString("<system>\n" + req.System + "\n</system>\n")
	var images []string
	for _, m := range req.Messages {
		b.WriteString("\n<" + m.Role + ">\n")
		for _, blk := range m.Blocks {
			if blk.Type == "image" {
				ext := ".png"
				if blk.MediaType == "image/jpeg" {
					ext = ".jpg"
				}
				path := filepath.Join(dir, "image-"+strconv.Itoa(len(images)+1)+ext)
				if err := os.WriteFile(path, blk.Data, 0o600); err != nil {
					return "", nil, err
				}
				images = append(images, path)
				b.WriteString("[attached image " + strconv.Itoa(len(images)) + "]\n")
				continue
			}
			b.WriteString(blk.Text + "\n")
		}
		b.WriteString("</" + m.Role + ">\n")
	}
	b.WriteString("\nAnswer as the assistant to the last user message, following the system instructions.\n")
	return b.String(), images, nil
}

// codexPlanStream reads `codex exec --json`: an agent message's text as it is told (exec says a message whole when it
// is done), and the error a turn failed with.
type codexPlanStream struct {
	sent    map[string]int
	failure string
}

func (s *codexPlanStream) line(raw []byte, onDelta func(string)) {
	var ev struct {
		Type string `json:"type"`
		Item struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	switch ev.Type {
	case "item.updated", "item.completed":
		if ev.Item.Type != "agent_message" {
			return
		}
		if s.sent == nil {
			s.sent = map[string]int{}
		}
		// An update repeats the message so far: only what is new goes on.
		have := s.sent[ev.Item.ID]
		if len(ev.Item.Text) > have && strings.HasPrefix(ev.Item.Text, ev.Item.Text[:have]) {
			onDelta(ev.Item.Text[have:])
			s.sent[ev.Item.ID] = len(ev.Item.Text)
		}
	case "turn.failed":
		s.failure = ev.Error.Message
	case "error":
		s.failure = ev.Message
	}
}

func (p *v2ComputerPlan) askCodex(ctx context.Context, c planCall, onDelta func(string)) error {
	prompt, images, err := codexPlanInput(c.Req, c.Dir)
	if err != nil {
		return err
	}
	env := withAgentEnv(os.Environ(), p.envDir, agents.Codex)
	var profileArgs []string
	if c.Profile != "" {
		if p.profiles == nil {
			return planErr(planUnavailable, locale.T("The chat's profile is not on this machine", "Профиля чата нет на этой машине"))
		}
		prof, err := p.profiles.Codex(c.Profile)
		if err != nil {
			return &planError{code: planUnavailable, message: locale.T("The chat's profile is not ready: ", "Профиль чата не готов: ").String() + err.Error()}
		}
		profileArgs = prof.Args
		if prof.Home != "" {
			env = append(env, "CODEX_HOME="+prof.Home)
		}
		if prof.KeyEnv != "" && prof.KeyFile != "" {
			key, err := os.ReadFile(prof.KeyFile)
			if err != nil {
				return planErr(planUnavailable, locale.T("The chat's profile has no key", "У профиля чата нет ключа"))
			}
			env = append(env, prof.KeyEnv+"="+strings.TrimSpace(string(key)))
		}
	}
	configHome := ""
	if c.OwnConfig {
		configHome = codexHomeIn(env, p.home)
		if livesession.CodexOwnProvider(configHome) {
			c.Model = c.ChatModel
		}
	}
	if c.Alone {
		profileArgs = append(livesession.CodexAlone(configHome), profileArgs...)
	}
	args := codexPlanArgs(c.Model, profileArgs, images)
	if c.OwnConfig {
		args = slices.DeleteFunc(args, func(a string) bool { return a == "--ignore-user-config" })
	}
	cmd := exec.Command("codex", args...)
	cmd.Dir = c.Dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(prompt)
	st := &codexPlanStream{}
	stderr, err := runPlanCLI(ctx, cmd, func(line []byte) { st.line(line, onDelta) })
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case st.failure != "":
		return planCLIError("Codex", st.failure+" "+stderr)
	case err != nil:
		return planCLIError("Codex", stderr+" "+err.Error())
	}
	return nil
}

// codexHomeIn is the CODEX_HOME a Codex started with env has: the last one named there, else the person's ~/.codex.
func codexHomeIn(env []string, home string) string {
	if dir := lastEnv(env, "CODEX_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".codex")
}

// lastEnv is a variable's value in env, where a later line stands over an earlier one.
func lastEnv(env []string, name string) string {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// --- Antigravity ---

func (p *v2ComputerPlan) askAntigravity(ctx context.Context, c planCall, onDelta func(string)) error {
	agy := nativeAntigravityBinary(p.home)
	if agy == "" {
		return planErr(planUnavailable, locale.T("Antigravity is not installed on this machine", "Antigravity не установлен на этой машине"))
	}
	var blocks []map[string]any
	for _, m := range c.Req.Messages {
		for _, b := range m.Blocks {
			switch {
			case b.Type == "image":
				blocks = append(blocks, map[string]any{"type": "image", "mimeType": b.MediaType, "data": base64.StdEncoding.EncodeToString(b.Data)})
			case m.Role == "assistant":
				blocks = append(blocks, map[string]any{"type": "text", "text": earlierReply + b.Text})
			case b.Text != "":
				blocks = append(blocks, map[string]any{"type": "text", "text": b.Text})
			}
		}
	}
	// Antigravity says a limit of the subscription as the answer's text, and ends the turn as if it answered.
	var limit string
	err := acpbridge.Ask(ctx, acpbridge.OneShot{Agy: agy, Cwd: c.Dir, Env: withAgentEnv(os.Environ(), p.envDir, agents.Antigravity),
		System: c.Req.System, Prompt: blocks}, func(text string) {
		if limit != "" || agyLimitRe.MatchString(text) {
			limit += text
			return
		}
		onDelta(text)
	})
	switch {
	case limit != "" && ctx.Err() == nil:
		return planCLIError("Antigravity", limit)
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, acpbridge.ErrNoImages):
		return planErr(planUnsupported, locale.T("Antigravity on this machine does not take pictures", "Antigravity на этой машине не принимает картинки"))
	}
	return planCLIError("Antigravity", err.Error())
}

// --- running a CLI ---

// runPlanCLI starts cmd, hands each line of its stdout to onLine, and stops it when ctx ends (TERM, then KILL). It
// returns the end of its stderr and how it exited.
func runPlanCLI(ctx context.Context, cmd *exec.Cmd, onLine func([]byte)) (string, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr := &planTail{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return "", &planError{code: planUnavailable, message: locale.T("The agent's CLI does not start on this machine", "CLI агента не запускается на этой машине").String()}
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-stopped:
		case <-ctx.Done():
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
			}
		}
	}()
	r := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			onLine(line)
		}
		if err != nil {
			break
		}
	}
	err = cmd.Wait()
	close(stopped)
	return stderr.String(), err
}

var (
	planQuotaRe = regexp.MustCompile(`(?i)usage limit|rate limit|hit your (\S+ )?limit|limit reached|quota|too many requests|\b429\b|out of (credits|extra usage)`)
	planLoginRe = regexp.MustCompile(`(?i)not logged in|log ?in|authenticat|credential|\b401\b|unauthori[sz]ed`)
	planImageRe = regexp.MustCompile(`(?i)does not support (image|vision)|image input is not supported|no vision`)
	planSpaces  = regexp.MustCompile(`\s+`)
	// agyLimitRe is the notice Antigravity answers with instead of a reply: «⚠ Individual quota reached. …».
	agyLimitRe = regexp.MustCompile(`(?i)^\s*⚠.*(quota|limit)`)
)

// planCLIError names what a CLI's failure was: a limit of the subscription (quota), pictures the model cannot take
// (unsupported), no sign-in (unavailable), else failed with the end of what it said.
func planCLIError(who, said string) *planError {
	said = strings.TrimSpace(planSpaces.ReplaceAllString(said, " "))
	switch {
	case planQuotaRe.MatchString(said):
		return &planError{code: planQuota, message: who + locale.T(": the subscription's limit is reached", ": лимит подписки исчерпан").String()}
	case planImageRe.MatchString(said):
		return &planError{code: planUnsupported, message: who + locale.T(": the chat's model does not take pictures", ": модель чата не принимает картинки").String()}
	case planLoginRe.MatchString(said):
		return &planError{code: planUnavailable, message: who + locale.T(" is not signed in on this machine", " не авторизован на этой машине").String()}
	}
	if len(said) > 300 {
		said = said[len(said)-300:]
	}
	if said == "" {
		return &planError{code: planFailed, message: who + locale.T(" could not answer", " не смог ответить").String()}
	}
	return &planError{code: planFailed, message: who + locale.T(" could not answer: ", " не смог ответить: ").String() + said}
}

// planTail keeps the last 4000 bytes written.
type planTail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *planTail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > 4000 {
		t.buf = t.buf[len(t.buf)-4000:]
	}
	return len(b), nil
}

func (t *planTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
