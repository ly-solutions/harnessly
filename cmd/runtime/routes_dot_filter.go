package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/sidechat"
)

// The cheap filter of Metis on this machine: the hub asks it (through `harnessly dot filter`, which the
// hub runs here like a routine's precondition) how likely the person needs an event, before the full sorting. The text
// of a chat stays here: the machine reads the message and the few before it, and the hub gets only p.
//
//	POST /api/cli/dot/filter   dotsignal.Request → dotsignal.Answer

const (
	dotFilterPath    = "/api/cli/dot/filter"
	dotFilterTimeout = 90 * time.Second
	dotFilterBefore  = 6 // the message and the five before it
)

func dotFilterRoutes(d deps) []gate.Route {
	svc := connectorsFor(d)
	m := dotFilterMachine(d)
	slots := make(chan struct{}, 4)
	h := func(w http.ResponseWriter, r *http.Request) {
		if d.CLI == nil || !d.CLI.OK(r) {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method-not-allowed"})
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
		var req dotsignal.Request
		if err != nil || json.Unmarshal(raw, &req) != nil {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid-request"})
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-r.Context().Done():
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), dotFilterTimeout)
		defer cancel()
		secretJSON(w, http.StatusOK, runDotFilter(ctx, svc, m.Ask, req))
	}
	return []gate.Route{{Match: func(r *http.Request) bool { return r.URL.Path == dotFilterPath }, Handler: http.HandlerFunc(h)}}
}

// dotFilterMachine reaches the models the way the machine's background features do: Claude Code with the machine's
// login, Codex with its own, OpenRouter by openrouter-key of the safe.
func dotFilterMachine(d deps) dotsignal.Machine {
	rt := sidechat.ReadRuntime(os.Getenv("RUNTIME_SIDE_CHAT_CONFIG"))
	dir := agentEnvDir(d.DataDir)
	return dotsignal.Machine{
		ClaudeBinary: rt.Binary,
		ClaudeEnv:    sidechat.Env(withAgentEnv(os.Environ(), dir, agents.Claude), rt),
		CodexEnv:     withAgentEnv(os.Environ(), dir, agents.Codex),
		Key: func(ctx context.Context) (string, error) {
			values, err := safeFor(d).store.Reveal([]string{dotsignal.OpenRouterKeySecret}, secrets.Use{Title: locale.Pick("Metis filter", "Фильтр Метиса")})
			if err != nil {
				return "", err
			}
			return values[dotsignal.OpenRouterKeySecret], nil
		},
	}
}

// filterReader reads a connection the way the CLI's connector read does.
type filterReader interface {
	ReadRouted(ctx context.Context, id, tool string, args map[string]string) (string, error)
}

var _ filterReader = (*connectors.Service)(nil)

func runDotFilter(ctx context.Context, rd filterReader, ask dotsignal.Asker, req dotsignal.Request) dotsignal.Answer {
	if strings.TrimSpace(req.Question) != "" {
		// A watcher's check: the hub gives the text and the question.
		model := req.Model
		if model == "" {
			model = dotsignal.ModelJev
		}
		ans, err := dotsignal.FirstAnswer(ctx, dotsignal.Chain(model, false, true), func(ctx context.Context, c dotsignal.Choice) (dotsignal.Answer, error) {
			return dotsignal.JudgeQuestion(ctx, ask, c.Model, c.Think, req.About, req.Context, req.Question)
		})
		ans.Read, ans.Asked = "given", dotsignal.AskedQuestion
		if err != nil {
			ans.Error = err.Error()
		}
		return ans
	}
	if len(req.Batch) > 0 {
		return runDotBatch(ctx, rd, ask, req)
	}
	text, read := req.Context, "given"
	if strings.TrimSpace(text) == "" {
		text, read = filterText(ctx, rd, req.Event)
	}
	var e filterEvent
	_ = json.Unmarshal(req.Event, &e)
	ans, err := dotsignal.FirstAnswer(ctx, dotsignal.Chain(dotsignal.ModelOr(req.Model), req.Think, dotsignal.Private(e.Type)), func(ctx context.Context, c dotsignal.Choice) (dotsignal.Answer, error) {
		return dotsignal.Judge(ctx, ask, c.Model, c.Think, req.About, text)
	})
	ans.Read = read
	if err != nil {
		ans.Error = err.Error()
	}
	return ans
}

// filterEvent is what the filter reads of a bus event (dot.BusDeltaContext).
type filterEvent struct {
	Type       string            `json:"type"`
	Thread     string            `json:"thread"`
	Source     string            `json:"source"`
	Connection string            `json:"connection"`
	Actor      string            `json:"actor"`
	Ext        string            `json:"ext"`
	URL        string            `json:"url"`
	Summary    string            `json:"summary"`
	Facts      map[string]string `json:"facts"`
}

// filterText is the text the filter judges: a chat's message with the few before it, read here; or what an event of
// another connection says of itself.
func filterText(ctx context.Context, rd filterReader, raw json.RawMessage) (string, string) {
	var e filterEvent
	_ = json.Unmarshal(raw, &e)
	if e.Type == "chat.message" && e.Connection != "" && rd != nil {
		chat, id, ok := strings.Cut(e.Ext, ":")
		if n, err := strconv.Atoi(id); ok && err == nil && chat != "" {
			text, err := rd.ReadRouted(ctx, e.Connection, "messages", map[string]string{
				"chat": chat, "limit": strconv.Itoa(dotFilterBefore), "before": strconv.Itoa(n + 1)})
			if err == nil && strings.TrimSpace(text) != "" {
				return "Оцени последнее сообщение [" + e.Ext + "]; предыдущие — его контекст.\n" + text, "chat"
			}
		}
	}
	return dotsignal.EventText(e.Source, e.Type, e.Actor, e.Summary, e.Ext, e.URL, e.Facts), "facts"
}

// runDotBatch cuts a batch of one chat into segments: it reads the chat from before the first new message
// to the last one, and the model names the new ones by their ids.
func runDotBatch(ctx context.Context, rd filterReader, ask dotsignal.Asker, req dotsignal.Request) dotsignal.Answer {
	var events []filterEvent
	for _, raw := range req.Batch {
		var e filterEvent
		if json.Unmarshal(raw, &e) == nil && e.Ext != "" {
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return dotsignal.Answer{Error: "an empty batch"}
	}
	if batch, err := focusTelegram(ctx, rd, events); err != nil {
		return dotsignal.Answer{Read: "targeted_chat", Error: err.Error()}
	} else if batch != nil {
		var ans dotsignal.Answer
		if len(batch.messages) > 0 {
			ans, err = dotsignal.FirstAnswer(ctx, dotsignal.Chain(dotsignal.ModelOr(req.Model), req.Think, true), func(ctx context.Context, c dotsignal.Choice) (dotsignal.Answer, error) {
				return dotsignal.JudgeBatch(ctx, ask, c.Model, c.Think, req.About, "", batch.previous, batch.messages, req.Cases, req.Live)
			})
			if err != nil {
				ans.Error = err.Error()
				ans.Read = "targeted_chat"
				return ans
			}
		}
		batch.restore(&ans)
		return ans
	}
	msgs := make([]dotsignal.BatchMessage, len(events))
	chat, last := "", 0
	for i, e := range events {
		msgs[i] = dotsignal.BatchMessage{ID: e.Ext}
		c, id, _ := strings.Cut(e.Ext, ":")
		if n, err := strconv.Atoi(id); err == nil && n > last {
			chat, last = c, n
		}
	}
	text, read := "", "chat"
	if chat != "" && events[0].Connection != "" && rd != nil {
		out, err := rd.ReadRouted(ctx, events[0].Connection, "messages", map[string]string{
			"chat": chat, "limit": strconv.Itoa(min(len(events)+dotFilterBefore, 40)), "before": strconv.Itoa(last + 1)})
		if err == nil {
			text = out
		}
	}
	if strings.TrimSpace(text) == "" {
		// Nothing read: the model sees what the events say of themselves.
		read = "facts"
		for i, e := range events {
			msgs[i].Actor, msgs[i].Text = e.Actor, dotsignal.EventText(e.Source, e.Type, e.Actor, e.Summary, e.Ext, e.URL, e.Facts)
		}
	}
	var before []string
	if text != "" {
		before = []string{text}
	}
	ans, err := dotsignal.FirstAnswer(ctx, dotsignal.Chain(dotsignal.ModelOr(req.Model), req.Think, true), func(ctx context.Context, c dotsignal.Choice) (dotsignal.Answer, error) {
		return dotsignal.JudgeBatch(ctx, ask, c.Model, c.Think, req.About, "", before, msgs, req.Cases, req.Live)
	})
	ans.Read = read
	if err != nil {
		ans.Error = err.Error()
	}
	return ans
}
