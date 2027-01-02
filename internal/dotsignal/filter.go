package dotsignal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/pricing"
)

// The cheap filter of Metis (stage 1): before the full sorting of an event, one call of a cheap model without
// tools answers p — how likely the person needs to see or know it. It reads the message, what it answers and a few
// messages before it (for a chat) or the event's facts (for another connection). A message under the threshold stops
// here; one over it, or one the filter could not judge (fail-open), goes to the full sorting.

// DefaultThreshold is the p from which an event goes on to the full sorting.
const DefaultThreshold = 0.3

// Models the filter may run on: cheap ones only, by their OpenRouter ids. A smart model cannot be picked for this stage.
// OpenRouter (key openrouter-key) is the main path; Haiku and Luna fall back to the machine's subscriptions (claude -p,
// codex exec) when the API fails.
const (
	ModelHaiku    = "anthropic/claude-haiku-5.5"
	ModelLuna     = "openai/gpt-6-luna"
	ModelJev      = "typesafe/jev-1.14"                 // the decisions API
	ModelDeepSeek = "deepseek/deepseek-v4.1-flash-1017" // no subscription fallback
)

// The subscription names of the models with a fallback.
const (
	subscriptionHaiku = "claude-haiku-5-5"
	subscriptionLuna  = "gpt-6-luna"
)

// DefaultModel is the filter's model when the person picked none.
const DefaultModel = ModelHaiku

// DefaultMutedModel reads the batches of muted chats. The batch eval found no model cheaper than Haiku
// that keeps the important: DeepSeek V4.1 Flash costs 0.6× and caught 2 of 6 all-important batches; Luna is right in
// 69 of 75 at about Haiku's price. Muted chats save by their longer batches instead.
const DefaultMutedModel = ModelLuna

// DefaultBatchModel cuts the batches of chats: the most accurate of the cheap models on the batch eval.
const DefaultBatchModel = ModelLuna

// The arms of the filter's verdicts: chats and the events of other connections (A). B was the Luna half of the A/B that
// Haiku with reasoning won; the verdicts of those days still carry it.
const (
	ArmChat = "chat"
	ArmA    = "A"
	ArmB    = "B"
)

// FilterModel is the model and the reasoning of the single events.
func FilterModel() (model string, think bool) { return ModelHaiku, true }

// Models lists the cheap models, the default first.
func Models() []string { return []string{ModelHaiku, ModelLuna, ModelJev, ModelDeepSeek} }

// AllowedModel says whether a model may run the filter.
func AllowedModel(m string) bool {
	for _, x := range Models() {
		if x == m {
			return true
		}
	}
	return false
}

// OpenRouterKeyEnv carries the OpenRouter key into the filter (harnessly secret run --env OPENROUTER_API_KEY=openrouter-key).
const (
	OpenRouterKeyEnv    = "OPENROUTER_API_KEY"
	OpenRouterKeySecret = "openrouter-key"
)

// About is who the person is, told to the filter so that importance is judged against them.
const defaultAbout = "Пользователь — владелец ассистента: его задачи, дела, проекты, учёба и близкие важны; чужая болтовня в больших группах — нет."

// FilterQuestion is what the filter answers.
// The question stays short: a longer list of what is noise read better on a synthetic set and worse on the person's
// real events (12 of 13 important caught with this one, 5–9 with the longer one or in the system prompt; HRN-2041).
const FilterQuestion = "Насколько вероятно, что пользователю нужно увидеть или знать это событие (к нему обращаются, ждут его ответа или действия, срок, решение или изменение по его делам, сбой или риск в его проде, личное от близких)? Болтовня, мемы, объявления, рутинные изменения и автоматические смены статусов его же задач — неважно."

// Request is one call of the filter, as the hub hands it to a machine.
type Request struct {
	// Model is one of Models; Think turns the model's reasoning on (events of other connections, with little in them).
	Model string `json:"model,omitempty"`
	Think bool   `json:"think,omitempty"`
	// About is who the person is (their name, work, study).
	About string `json:"about,omitempty"`
	// Event is the bus event (dot.BusDeltaContext as JSON).
	Event json.RawMessage `json:"event"`
	// Context is the text to judge when the caller has it (an eval's recorded chat); else the machine reads it.
	Context string `json:"context,omitempty"`
	// Batch are the new messages of one chat (dot.BusDeltaContext each) to cut into segments, with the person's open
	// cases and the chat's live sorting; Event is then the last of them.
	Batch []json.RawMessage `json:"batch,omitempty"`
	Cases []Option          `json:"cases,omitempty"`
	Live  []Option          `json:"live,omitempty"`
	// Question replaces the filter's question: a watcher's yes-or-no check, «это ответ на мой вопрос?».
	// p is then the probability of yes, and Context is the text it is about.
	Question string `json:"question,omitempty"`
}

// Answer is what the filter says.
type Answer struct {
	P       float64 `json:"p"`
	Model   string  `json:"model"`
	Think   bool    `json:"think,omitempty"`
	Arm     string  `json:"arm,omitempty"`
	Via     string  `json:"via,omitempty"` // openrouter or subscription
	Ms      int64   `json:"ms"`
	Read    string  `json:"read,omitempty"` // what it read: chat, facts, given
	Error   string  `json:"error,omitempty"`
	CostUSD float64 `json:"costUsd,omitempty"`
	// Asked is AskedQuestion when the answer is to Request.Question: a machine too old to know questions answers the
	// filter's question instead, and the hub must not take that for a yes or a no.
	Asked string `json:"asked,omitempty"`
	// Segments is the answer about a batch.
	Segments []Segment `json:"segments,omitempty"`
	// TokensIn and TokensOut are the call's tokens when the path told them; a subscription's call is
	// priced at the API's list price, so its CostUSD is an estimate.
	TokensIn  int64 `json:"tokensIn,omitempty"`
	TokensOut int64 `json:"tokensOut,omitempty"`
}

// Spend is what one call of a model cost: dollars at the API's price and its tokens, when known.
type Spend struct {
	CostUSD float64
	In, Out int64
}

// AskedQuestion marks an answer to a watcher's question.
const AskedQuestion = "question"

// Prompt is the filter's system prompt and its question about one text.
func Prompt(about, text string) (system, prompt string) {
	return QuestionPrompt(about, text, FilterQuestion)
}

// answerJSON ends every question: the model gives p and nothing else.
const answerJSON = "\nОтветь только JSON: {\"p\": число 0..1}"

// QuestionPrompt is the system prompt and the question about one text: p is the probability of yes.
func QuestionPrompt(about, text, question string) (system, prompt string) {
	if strings.TrimSpace(about) == "" {
		about = defaultAbout
	}
	// The question follows the text: put into the system prompt (to be cached) it caught fewer important events.
	return about, strings.TrimSpace(text) + "\n\n" + strings.TrimSpace(question) + answerJSON
}

// splitPrompt takes a QuestionPrompt's prompt apart: the text and the question.
func splitPrompt(prompt string) (text, question string) {
	body := strings.TrimSuffix(prompt, answerJSON)
	i := strings.LastIndex(body, "\n\n")
	if i < 0 {
		return body, FilterQuestion
	}
	return body[:i], body[i+2:]
}

// JudgeQuestion asks a cheap model a yes-or-no question about a text and reads p, the probability of yes.
func JudgeQuestion(ctx context.Context, ask Asker, model string, think bool, about, text, question string) (Answer, error) {
	if strings.TrimSpace(question) == "" {
		return Judge(ctx, ask, model, think, about, text)
	}
	if model == "" {
		model = ModelJev
	}
	if !AllowedModel(model) {
		return Answer{}, fmt.Errorf("%s is not a cheap model: %s", model, strings.Join(Models(), ", "))
	}
	system, prompt := QuestionPrompt(about, text, question)
	start := time.Now()
	out, sp, via, err := ask(ctx, model, think, system, prompt)
	a := Answer{Model: model, Think: think, Via: via, Ms: time.Since(start).Milliseconds(), CostUSD: sp.CostUSD, TokensIn: sp.In, TokensOut: sp.Out,
		Read: "given", Asked: AskedQuestion}
	if err != nil {
		return a, err
	}
	p, ok := ParseP(out)
	if !ok {
		return a, fmt.Errorf("no p in the answer: %.120q", out)
	}
	a.P = p
	return a, nil
}

var pRe = regexp.MustCompile(`"p"\s*:\s*((?:[0-9]*\.)?[0-9]+(?:[eE][+-]?[0-9]+)?)\s*(?:[,}]|$)`)

// ParseP reads p from a model's answer.
func ParseP(text string) (float64, bool) {
	m := pRe.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	p, err := strconv.ParseFloat(m[1], 64)
	if err != nil || p < 0 || p > 1 {
		return 0, false
	}
	return p, true
}

// Asker asks a model once, without tools, and gives its text, its spend when known and the path it took.
type Asker func(ctx context.Context, model string, think bool, system, prompt string) (text string, spend Spend, via string, err error)

// Judge asks a model about a text and reads p.
func Judge(ctx context.Context, ask Asker, model string, think bool, about, text string) (Answer, error) {
	if model == "" {
		model = DefaultModel
	}
	if !AllowedModel(model) {
		return Answer{}, fmt.Errorf("%s is not a cheap model of the filter: %s", model, strings.Join(Models(), ", "))
	}
	return JudgeWith(ctx, ask, model, think, about, text)
}

// JudgeWith is Judge with any model: an eval compares the cheap ones with a larger one.
func JudgeWith(ctx context.Context, ask Asker, model string, think bool, about, text string) (Answer, error) {
	system, prompt := Prompt(about, text)
	start := time.Now()
	out, sp, via, err := ask(ctx, model, think, system, prompt)
	a := Answer{Model: model, Think: think, Via: via, Ms: time.Since(start).Milliseconds(), CostUSD: sp.CostUSD, TokensIn: sp.In, TokensOut: sp.Out}
	if err != nil {
		return a, err
	}
	p, ok := ParseP(out)
	if !ok {
		return a, fmt.Errorf("no p in the answer: %.120q", out)
	}
	a.P = p
	return a, nil
}

// Machine is how this machine reaches the models: Claude and Codex through their CLIs and the machine's subscriptions,
// OpenRouter by the key of the safe.
type Machine struct {
	ClaudeBinary string   // "claude" when empty
	ClaudeEnv    []string // the environment of Claude Code with the machine's login; os.Environ() when nil
	CodexEnv     []string
	// Key gives the OpenRouter key (openrouter-key of the safe); OpenRouterKeyEnv when nil.
	Key func(ctx context.Context) (string, error)
	// NoSubscription: no fallback to the CLIs (the hub has no subscription).
	NoSubscription bool
	// AnyModel lets an eval ask a model of OpenRouter beyond the cheap ones (to compare them with a larger one).
	AnyModel bool
}

// Via are the paths of an answer.
const (
	ViaOpenRouter   = "openrouter"
	ViaSubscription = "subscription"
)

// Ask asks a model once on this machine: through OpenRouter, and when it fails, Haiku and Luna through the machine's
// subscriptions.
func (m Machine) Ask(ctx context.Context, model string, think bool, system, prompt string) (string, Spend, string, error) {
	if !AllowedModel(model) && !m.AnyModel {
		return "", Spend{}, "", fmt.Errorf("unknown filter model %q", model)
	}
	// A hung API leaves time for the subscription.
	ways := 1
	if !m.NoSubscription && (model == ModelHaiku || model == ModelLuna) {
		ways = 2
	}
	actx, cancel := shareOfTime(ctx, ways)
	var text string
	var cost Spend
	var err error
	if model == ModelJev {
		text, cost, err = m.askJev(actx, model, system, prompt)
	} else {
		text, cost, err = m.askOpenRouter(actx, model, think, system, prompt)
	}
	cancel()
	if err == nil {
		if _, ok := ParseP(text); ok {
			return text, cost, ViaOpenRouter, nil
		}
		err = fmt.Errorf("openrouter: no p in %.120q", text)
	}
	if ctx.Err() != nil || m.NoSubscription {
		return "", Spend{}, ViaOpenRouter, err
	}
	switch model {
	case ModelHaiku:
		text, cost, err2 := m.askClaude(ctx, subscriptionHaiku, think, system, prompt)
		if err2 != nil {
			return "", Spend{}, ViaSubscription, fmt.Errorf("%v; %v", err, err2)
		}
		return text, cost, ViaSubscription, nil
	case ModelLuna:
		text, cost, err2 := m.askCodex(ctx, subscriptionLuna, think, system, prompt)
		if err2 != nil {
			return "", Spend{}, ViaSubscription, fmt.Errorf("%v; %v", err, err2)
		}
		return text, cost, ViaSubscription, nil
	}
	return "", Spend{}, ViaOpenRouter, err
}

func envOr(env []string) []string {
	if env == nil {
		return os.Environ()
	}
	return env
}

// ClaudeArgs make Claude Code answer once: no tools, MCP, slash commands, hooks or session.
func ClaudeArgs(model, system string, think bool) []string {
	args := []string{"--print", "--no-session-persistence", "--tools", "", "--strict-mcp-config", "--disable-slash-commands",
		"--settings", `{"disableAllHooks":true}`, "--output-format", "json", "--model", model, "--system-prompt", system}
	if think {
		args = append(args, "--effort", "medium")
	}
	return args
}

func (m Machine) askClaude(ctx context.Context, model string, think bool, system, prompt string) (string, Spend, error) {
	dir, err := os.MkdirTemp("", "hs-filter-")
	if err != nil {
		return "", Spend{}, err
	}
	defer os.RemoveAll(dir)
	bin := m.ClaudeBinary
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.CommandContext(ctx, bin, ClaudeArgs(model, system, think)...)
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(prompt)
	thinking := "0"
	if think {
		thinking = "4000"
	}
	cmd.Env = append(slices.Clone(envOr(m.ClaudeEnv)), "MAX_THINKING_TOKENS="+thinking, "CLAUDE_CODE_TMPDIR="+dir)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return "", Spend{}, fmt.Errorf("claude: %v %s", err, strings.TrimSpace(tail(errOut.String(), 300)))
	}
	var r struct {
		Result  string  `json:"result"`
		IsError bool    `json:"is_error"`
		Cost    float64 `json:"total_cost_usd"`
		Usage   struct {
			In          int64 `json:"input_tokens"`
			CacheRead   int64 `json:"cache_read_input_tokens"`
			CacheCreate int64 `json:"cache_creation_input_tokens"`
			Out         int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(out, &r) != nil || r.IsError {
		return "", Spend{}, fmt.Errorf("claude answered %.200q", out)
	}
	// total_cost_usd is Claude Code's own count at the API's list price, also through a subscription.
	return r.Result, Spend{CostUSD: r.Cost, In: r.Usage.In + r.Usage.CacheRead + r.Usage.CacheCreate, Out: r.Usage.Out}, nil
}

func (m Machine) askCodex(ctx context.Context, model string, think bool, system, prompt string) (string, Spend, error) {
	effort := "none" // gpt-6-luna refuses "minimal" (400: none, low, medium, high)
	if think {
		effort = "low"
	}
	dir, err := os.MkdirTemp("", "hs-filter-")
	if err != nil {
		return "", Spend{}, err
	}
	defer os.RemoveAll(dir)
	last := dir + "/last.txt"
	cmd := exec.CommandContext(ctx, "codex", "exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only",
		"-c", `approval_policy="never"`, "-c", `model_reasoning_effort="`+effort+`"`, "-m", model, "--output-last-message", last, "-")
	cmd.Dir, cmd.Stdin, cmd.Env = dir, strings.NewReader(system+"\n\n"+prompt), envOr(m.CodexEnv)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if out, err := cmd.Output(); err != nil {
		return "", Spend{}, fmt.Errorf("codex: %v %s %s", err, tail(string(out), 200), tail(errOut.String(), 200))
	}
	b, err := os.ReadFile(last)
	return string(b), codexSpend(model, errOut.String()), err
}

// OpenRouterURL is the API's base; a test points it at its own server.
var OpenRouterURL = "https://openrouter.ai/api"

func (m Machine) openRouterKey(ctx context.Context) (string, error) {
	if m.Key != nil {
		return m.Key(ctx)
	}
	k := strings.TrimSpace(os.Getenv(OpenRouterKeyEnv))
	if k == "" {
		return "", errors.New("no OpenRouter key: run under harnessly secret run --env " + OpenRouterKeyEnv + "=" + OpenRouterKeySecret)
	}
	return k, nil
}

func postJSON(ctx context.Context, url, key string, body any, out any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("openrouter %d: %s", res.StatusCode, tail(string(b), 300))
	}
	return json.Unmarshal(b, out)
}

func (m Machine) askOpenRouter(ctx context.Context, model string, think bool, system, prompt string) (string, Spend, error) {
	key, err := m.openRouterKey(ctx)
	if err != nil {
		return "", Spend{}, err
	}
	body := ChatBody(model, think, system, prompt)
	var r struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
		Usage struct {
			Cost float64 `json:"cost"`
			In   int64   `json:"prompt_tokens"`
			Out  int64   `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := postJSON(ctx, OpenRouterURL+"/v1/chat/completions", key, body, &r); err != nil {
		return "", Spend{}, err
	}
	if len(r.Choices) == 0 {
		return "", Spend{}, errors.New("openrouter: no choices")
	}
	return r.Choices[0].Message.Content, Spend{CostUSD: r.Usage.Cost, In: r.Usage.In, Out: r.Usage.Out}, nil
}

// askJev asks the decisions API one yes-or-no question (noul): its probability is p.
func (m Machine) askJev(ctx context.Context, model, system, prompt string) (string, Spend, error) {
	key, err := m.openRouterKey(ctx)
	if err != nil {
		return "", Spend{}, err
	}
	text, question := splitPrompt(prompt)
	body := map[string]any{"model": model, "state": []string{system, text},
		"questions": map[string]any{"important": map[string]any{"type": "noul", "instructions": question}}}
	var r struct {
		Answers map[string]struct {
			Type string   `json:"type"`
			Noul *float64 `json:"noul"`
		} `json:"answers"`
		Usage struct {
			Cost float64 `json:"cost"`
			In   int64   `json:"input_tokens"`
			Out  int64   `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := postJSON(ctx, OpenRouterURL+"/alpha/decisions", key, body, &r); err != nil {
		return "", Spend{}, err
	}
	a, ok := r.Answers["important"]
	if !ok || a.Noul == nil {
		return "", Spend{}, fmt.Errorf("jev gave no answer (%s)", a.Type)
	}
	return fmt.Sprintf(`{"p": %.4f}`, *a.Noul), Spend{CostUSD: r.Usage.Cost, In: r.Usage.In, Out: r.Usage.Out}, nil
}

var codexTokensRe = regexp.MustCompile(`(?i)tokens used\s*:?\s*([0-9][0-9,]*)`)

// codexSpend prices a Codex call through the subscription at the API's list price: Codex prints only its
// total tokens, so all but a tenth of them count as input, the rest as output.
func codexSpend(model, stderr string) Spend {
	m := codexTokensRe.FindStringSubmatch(stderr)
	if m == nil {
		return Spend{}
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
	if err != nil || n <= 0 {
		return Spend{}
	}
	out := n / 10
	cost, _ := pricing.OpenAICost(model, float64(n-out), 0, float64(out))
	return Spend{CostUSD: cost, In: n - out, Out: out}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// EventText is what the filter judges of an event that is not a chat message: what it says of itself.
func EventText(source, typ, actor, summary, ext, url string, facts map[string]string) string {
	var b strings.Builder
	b.WriteString("Событие подключения " + source + ": " + typ)
	if actor != "" {
		b.WriteString(", автор " + actor)
	}
	b.WriteString("\n")
	if summary != "" {
		b.WriteString(summary + "\n")
	}
	keys := make([]string, 0, len(facts))
	for k := range facts {
		if k != "summary" && k != "server" && k != Fact {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		b.WriteString(k + ": " + facts[k] + "\n")
	}
	if ext != "" {
		b.WriteString("id: " + ext + "\n")
	}
	if url != "" {
		b.WriteString("ссылка: " + url + "\n")
	}
	return b.String()
}

// PromptVersion is a short hash of the filter's question and prompt: a verdict keeps it, so a change of the prompt
// shows in the report.
func PromptVersion() string {
	system, prompt := Prompt("{about}", "{text}")
	sum := sha256.Sum256([]byte(FilterQuestion + "\x00" + system + "\x00" + prompt))
	return hex.EncodeToString(sum[:])[:10]
}

// ChatBody is the body of one chat request of the filter to OpenRouter: a call, or a request of a batch (orbatch).
func ChatBody(model string, think bool, system, prompt string) map[string]any {
	// The system prompt is the shared part of every call: marked for the provider's prompt cache (Anthropic needs the
	// mark; it caches only above its minimum length, others cache by themselves).
	sys := []map[string]any{{"type": "text", "text": system, "cache_control": map[string]string{"type": "ephemeral"}}}
	body := map[string]any{"model": model, "messages": []map[string]any{{"role": "system", "content": sys}, {"role": "user", "content": prompt}},
		"max_tokens": 1500, "reasoning": map[string]bool{"enabled": think}}
	if think {
		body["max_tokens"] = 6000 // the reasoning eats the answer under a small limit
	}
	if model == ModelLuna || !AllowedModel(model) {
		body["max_tokens"] = 6000 // Luna and the larger models of an eval reason by themselves
		delete(body, "reasoning")
	}
	return body
}
