package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/livesession"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/sidechat"
	"github.com/ly-solutions/harnessly/internal/usagefeed"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The live session of a chat (internal/livesession): the chat's agent hands a goal to computer_task and a warm session
// of a model, owned by this runtime, steps on the person's computer with the device's tools. It grows from the
// computer plan route (v2_computer_plan.go): the same choice of provider, account and profile, but the process stays
// warm and has the live tools. Its MCP client reaches this runtime at liveMCPPath with the session's token in
// liveTokenHeader: that token, not a tmux pane, says whose session calls.

const (
	liveMCPPath     = "/api/cli/live/mcp"
	liveTokenHeader = "x-live-token"
	// liveSpoolRotate: the spool of the live sessions' spend starts anew past this size (the agent copies it every 45 s).
	liveSpoolRotate = 8 << 20
	// liveEffort is the effort of a live session on Claude's own models.
	liveEffort = "low"
)

// newLiveSessions makes the machine's live sessions. plan answers how a chat's provider runs (its profiles, its
// Claude and agy); mcpURL is the runtime's agents' MCP address, the live route is on the same port.
func newLiveSessions(v *v2Live, plan *v2ComputerPlan, mcpURL string, loggedIn func(wire.Provider) bool) *livesession.Manager {
	live := liveURL(mcpURL)
	spool := &liveSpool{path: filepath.Join(v.d.DataDir, "v2", usagefeed.SpoolFile), started: map[string]liveSpent{}}
	self := peerSelf(os.Getenv)
	m := livesession.New(livesession.Config{
		Devices:    desktopDeviceInventory(v.d.DataDir),
		CallDevice: desktopDevice(v.d.DataDir, false),
		NewEngine: func(conv, token string) (livesession.Engine, error) {
			if live == "" {
				return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: "this runtime serves no MCP address for a live session"}
			}
			if conv == livesession.DirectControlConv {
				return directLiveEngine(plan, live, token, loggedIn)
			}
			rec, ok := v.rt.Record(conv)
			if !ok {
				return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: "no such chat"}
			}
			return liveEngine(plan, rec, live, token, loggedIn)
		},
		Admit: func(conv string, payer livesession.Payer) string {
			return v.c.budgetGate().Admit(payer.Provider, payer.Model)
		},
		Wake: func(conv, text string) error {
			if conv == livesession.DirectControlConv {
				return nil
			}
			id := peers.NewID()
			env := peers.Envelope{ID: id, Person: self.Name(), Machine: self.MachineLabel(), Chat: "computer task", Via: "agent", Text: text}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if res := v.rt.DeliverPeer(ctx, conv, convo.PeerClientPrefix+id, peers.Wrap(env), true); res.R == wire.ResultRefused {
				return &livesession.Refusal{Code: string(res.Code), Message: "the chat did not take the message"}
			}
			return nil
		},
		Spend: func(conv, task string, payer livesession.Payer, c livesession.Call) {
			parent := ""
			if rec, ok := v.rt.Record(conv); ok {
				parent = rec.AgentSessionID
			}
			spool.add(conv, task, parent, payer, c)
		},
		Ended: spool.end,
		Store: filepath.Join(v.d.DataDir, "v2", "live-sessions.json"),
		Log: func(msg string, kv ...any) {
			fs := make([]agent.F, 0, len(kv)/2)
			for i := 0; i+1 < len(kv); i += 2 {
				k, _ := kv[i].(string)
				fs = append(fs, agent.F{K: k, V: kv[i+1]})
			}
			agent.Log("warn", msg, fs...)
		},
	})
	return m
}

// liveURL is the live route on the port of the agents' MCP address, "" without one.
func liveURL(mcpURL string) string {
	u, err := url.Parse(mcpURL)
	if err != nil || mcpURL == "" || u.Host == "" {
		return ""
	}
	u.Path, u.RawQuery = liveMCPPath, ""
	return u.String()
}

// directLiveEngine picks the fastest signed-in engine for Desktop's chat-free control session.
// Prefers Codex (warm low-reasoning app-server), then Claude (sonnet, low effort), then Antigravity.
func directLiveEngine(plan *v2ComputerPlan, live, token string, loggedIn func(wire.Provider) bool) (livesession.Engine, error) {
	switch {
	case loggedIn(wire.ProviderCodex):
		return liveEngine(plan, wire.Conversation{ID: livesession.DirectControlConv, Provider: wire.ProviderCodex}, live, token, loggedIn)
	case loggedIn(wire.ProviderClaude):
		return liveEngine(plan, wire.Conversation{ID: livesession.DirectControlConv, Provider: wire.ProviderClaude}, live, token, loggedIn)
	case loggedIn(wire.ProviderAntigravity):
		return liveEngine(plan, wire.Conversation{ID: livesession.DirectControlConv, Provider: wire.ProviderAntigravity}, live, token, loggedIn)
	default:
		return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: "no signed-in model is available on this machine for computer control"}
	}
}

// liveEngine is the engine of a chat's session: Claude for a Claude chat (sonnet, or its profile's model), Codex for
// a Codex chat (its model and profile), and for an Antigravity chat Claude when it is signed in on this machine, else
// Codex, else Antigravity a step at a time.
func liveEngine(plan *v2ComputerPlan, rec wire.Conversation, live, token string, loggedIn func(wire.Provider) bool) (livesession.Engine, error) {
	call, refusal := planCallFor(rec)
	if refusal != nil {
		return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: refusal.message}
	}
	provider, fallback := call.Provider, false
	if provider == wire.ProviderAntigravity {
		switch {
		case loggedIn(wire.ProviderClaude):
			provider, fallback = wire.ProviderClaude, true
			call = planCall{Provider: provider, Model: planModel()}
		case loggedIn(wire.ProviderCodex):
			provider, fallback = wire.ProviderCodex, true
			call = planCall{Provider: provider}
		}
	}
	payer := livesession.Payer{Profile: call.Profile, Fallback: fallback}
	switch provider {
	case wire.ProviderClaude:
		rt := sidechat.ReadRuntime(plan.runtimeFile)
		cfg := livesession.ClaudeConfig{Binary: rt.Binary, Model: call.Model, URL: live, Header: liveTokenHeader, Token: token, Payer: payer,
			Env: sidechat.Env(withAgentEnv(os.Environ(), plan.envDir, agents.Claude), rt)}
		if call.Profile == "" {
			cfg.Effort = liveEffort // a profile's model may not know the setting
		} else {
			body, err := plan.claudeProfileJSON(call.Profile, call.Model)
			if err != nil {
				return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: locale.T("The chat's profile is not ready: ", "Профиль чата не готов: ").String() + err.Error()}
			}
			cfg.SettingsFile = body
		}
		return livesession.NewClaude(cfg)
	case wire.ProviderCodex:
		env := withAgentEnv(os.Environ(), plan.envDir, agents.Codex)
		cfg := livesession.CodexConfig{Model: call.Model, URL: live, Header: liveTokenHeader, Token: token, Payer: payer,
			Home: env2("CODEX_HOME", filepath.Join(plan.home, ".codex"))}
		if call.Profile != "" {
			if plan.profiles == nil {
				return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: locale.T("The chat's profile is not on this machine", "Профиля чата нет на этой машине").String()}
			}
			prof, err := plan.profiles.Codex(call.Profile)
			if err != nil {
				return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: locale.T("The chat's profile is not ready: ", "Профиль чата не готов: ").String() + err.Error()}
			}
			cfg.Args = prof.Args
			if prof.Home != "" {
				env = append(env, "CODEX_HOME="+prof.Home)
				cfg.Home = prof.Home
			}
			if prof.KeyEnv != "" && prof.KeyFile != "" {
				key, err := os.ReadFile(prof.KeyFile)
				if err != nil {
					return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: locale.T("The chat's profile has no key", "У профиля чата нет ключа").String()}
				}
				env = append(env, prof.KeyEnv+"="+strings.TrimSpace(string(key)))
			}
		}
		cfg.Env = env
		return livesession.NewCodex(cfg)
	case wire.ProviderAntigravity:
		// Neither Claude nor Codex is signed in: Antigravity, a cold call per step.
		return &livesession.Stepper{Who: livesession.Payer{Provider: "antigravity"}, Ask: func(ctx context.Context, system string, msgs []livesession.StepMessage) (string, error) {
			var req planRequest
			req.System = system
			for _, m := range msgs {
				pm := planMessage{Role: m.Role}
				if m.Text != "" {
					pm.Blocks = append(pm.Blocks, planBlock{Type: "text", Text: m.Text})
				}
				for _, img := range m.Images {
					pm.Blocks = append(pm.Blocks, planBlock{Type: "image", MediaType: img.MediaType, Data: img.Data})
				}
				req.Messages = append(req.Messages, pm)
			}
			dir, err := os.MkdirTemp("", "live-step-")
			if err != nil {
				return "", err
			}
			defer os.RemoveAll(dir)
			var b strings.Builder
			err = plan.askAntigravity(ctx, planCall{Provider: wire.ProviderAntigravity, Dir: dir, Req: req}, func(s string) { b.WriteString(s) })
			if pe, ok := err.(*planError); ok {
				reason := livesession.ReasonCrashed
				switch pe.code {
				case planQuota:
					reason = livesession.ReasonQuota
				case planUnavailable, planUnsupported:
					reason = livesession.ReasonUnavailable
				}
				return "", &livesession.Failure{Reason: reason, Message: pe.message}
			}
			return b.String(), err
		}}, nil
	}
	return nil, &livesession.Failure{Reason: livesession.ReasonUnavailable, Message: "computer control runs on Claude, Codex or Antigravity chats"}
}

func env2(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// --- the spend ---

// liveSpool appends the live sessions' spend to the spool the machine agent copies into the usage outbox: a call record
// for every model call and a session record when a task's session first spends and when it ends. Numbers and ids only.
type liveSpool struct {
	path string

	mu      sync.Mutex
	started map[string]liveSpent // tasks whose session record is written, by session key
}

// liveSpent is what the session record of a task said.
type liveSpent struct {
	provider, parent string
	at               int64
}

func (s *liveSpool) add(conv, task, parent string, payer livesession.Payer, c livesession.Call) {
	provider := payer.Provider
	key := "live/" + task
	now := time.Now().UnixMilli()
	recs := []hubproto.UsageRecord{{Kind: hubproto.UsageCall, Call: &hubproto.UsageCallFact{Provider: provider, MsgKey: c.Key,
		SessionKey: key, Ts: now, Model: c.Model, Input: c.Input, Output: c.Output, CacheRead: c.CacheRead,
		CacheWrite5m: c.CacheWrite5m, CacheWrite1h: c.CacheWrite1h}}}
	s.mu.Lock()
	if _, ok := s.started[key]; !ok {
		s.started[key] = liveSpent{provider: provider, parent: parent, at: now}
		recs = append(recs, liveSession(key, s.started[key], nil))
	}
	s.mu.Unlock()
	s.write(recs)
}

// end writes the end of a task's session, when it spent anything.
func (s *liveSpool) end(t livesession.Task) {
	key := "live/" + t.ID
	s.mu.Lock()
	spent, ok := s.started[key]
	delete(s.started, key)
	s.mu.Unlock()
	if ok {
		ended := t.Ended
		s.write([]hubproto.UsageRecord{liveSession(key, spent, &ended)})
	}
}

func liveSession(key string, s liveSpent, ended *int64) hubproto.UsageRecord {
	return hubproto.UsageRecord{Kind: hubproto.UsageSession, Session: &hubproto.UsageSessionFact{Provider: s.provider, SessionKey: key,
		ParentKey: s.parent, Via: hubproto.ViaLive, StartedAt: s.at, EndedAt: ended, Origin: hubproto.OriginLive,
		Attribution: hubproto.AttributionGuessed}}
}

func (s *liveSpool) write(recs []hubproto.UsageRecord) {
	var b []byte
	for _, r := range recs {
		raw, err := json.Marshal(r)
		if err != nil {
			continue
		}
		b = append(append(b, raw...), '\n')
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return
	}
	if st, err := os.Stat(s.path); err == nil && st.Size() > liveSpoolRotate {
		_ = os.Rename(s.path, s.path+".old")
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		agent.Log("warn", "live session: the spend was not written", agent.F{K: "error", V: err.Error()})
		return
	}
	defer f.Close()
	_, _ = f.Write(b)
}

// --- the live route: the session's own MCP server ---

// serveLiveMCP answers the MCP client of a live session: the token in liveTokenHeader names the chat whose session it
// is, and the tools are that session's live tools alone.
func (c *core) serveLiveMCP(w http.ResponseWriter, r *http.Request) {
	v := c.v2.Load()
	if v == nil || v.live == nil {
		http.Error(w, "no live sessions", http.StatusServiceUnavailable)
		return
	}
	conv, ok := v.live.ConvOf(r.Header.Get(liveTokenHeader))
	if !ok {
		writeCoreJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, previewMCPLimit+1))
	if err != nil || len(raw) > previewMCPLimit {
		writeCoreJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too large"})
		return
	}
	payload, err := jsvalue.Parse([]byte(jscompat.DecodeUTF8(raw)))
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(mcpserver.ParseError())
		return
	}
	srv := &mcpserver.Server{Name: livesession.ServerName, Sets: []mcpserver.Toolset{livesession.LiveTools{M: v.live, Conv: conv}}}
	status, body := srv.Handle(r.Context(), payload)
	w.Header().Set("Cache-Control", "no-store")
	if body == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// --- the card: GET and POST /api/v2/conversations/{id}/computer/live[/{task}] ---

// serveComputerLive serves both a chat's live-session card and Desktop's direct chat-free control session
// (conv == livesession.DirectControlConv):
//   - GET .../computer/live lists its tasks
//   - GET .../computer/live/{task}[?waitMs=15000&after=N] returns or long-polls one task's status
//   - POST .../computer/live {action: warm|submit|steer|stop, text?, device?, app?, steerIfBusy?}
//   - POST .../computer/live/{task} {action: steer|stop, text?}
func (v *v2Live) serveComputerLive(w http.ResponseWriter, r *http.Request, conv string, rest []string) error {
	if conv != livesession.DirectControlConv {
		if _, ok := v.rt.Record(conv); !ok {
			return convo.ErrNotFound
		}
	}
	if v.live == nil {
		writeCoreJSON(w, http.StatusNotFound, map[string]string{"error": "no live sessions", "code": "not_found"})
		return nil
	}
	if r.Method == http.MethodGet && len(rest) == 0 {
		w.Header().Set("Cache-Control", "no-store")
		writeCoreJSON(w, http.StatusOK, map[string]any{"tasks": nonNilTasks(v.live.Tasks(conv))})
		return nil
	}
	if r.Method == http.MethodGet && len(rest) == 1 {
		wait := time.Duration(0)
		if raw := r.URL.Query().Get("waitMs"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				wait = min(time.Duration(n)*time.Millisecond, 25*time.Second)
			}
		}
		after := -1
		if raw := r.URL.Query().Get("after"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				after = n
			}
		}
		t, err := v.live.StatusAfter(r.Context(), conv, rest[0], wait, after)
		if err != nil {
			writeLiveError(w, err)
			return nil
		}
		w.Header().Set("Cache-Control", "no-store")
		writeCoreJSON(w, http.StatusOK, map[string]any{"task": t})
		return nil
	}
	if r.Method != http.MethodPost || len(rest) > 1 {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	var body struct {
		Action      string `json:"action"`
		Text        string `json:"text"`
		Device      string `json:"device"`
		App         string `json:"app"`
		SteerIfBusy bool   `json:"steerIfBusy"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		writeCoreJSON(w, http.StatusBadRequest, map[string]string{"error": "the body is not JSON", "code": "bad_request"})
		return nil
	}
	task := ""
	if len(rest) == 1 {
		task = rest[0]
	}
	var t livesession.Task
	var err error
	switch {
	case body.Action == "warm" && task == "":
		v.live.Warm(conv)
		w.WriteHeader(http.StatusNoContent)
		return nil
	case body.Action == "submit" && task == "":
		t, err = v.live.Submit(r.Context(), conv, body.Text, body.Device, body.App)
		if ref, ok := err.(*livesession.Refusal); ok && ref.Code == livesession.CodeBusy && body.SteerIfBusy {
			t, err = v.live.Steer(r.Context(), conv, "", body.Text)
		}
	case body.Action == "steer":
		t, err = v.live.Steer(r.Context(), conv, task, body.Text)
	case body.Action == "stop":
		t, err = v.live.Stop(r.Context(), conv, task, "the person")
	default:
		writeCoreJSON(w, http.StatusBadRequest, map[string]string{"error": "action: warm, submit, steer or stop", "code": "bad_request"})
		return nil
	}
	if err != nil {
		writeLiveError(w, err)
		return nil
	}
	writeCoreJSON(w, http.StatusOK, map[string]any{"task": t})
	return nil
}

func writeLiveError(w http.ResponseWriter, err error) {
	code, status := "failed", http.StatusConflict
	if ref, ok := err.(*livesession.Refusal); ok {
		code = ref.Code
		if code == livesession.CodeNotFound {
			status = http.StatusNotFound
		} else if code == livesession.CodeBadRequest {
			status = http.StatusBadRequest
		}
	}
	writeCoreJSON(w, status, map[string]string{"error": err.Error(), "code": code})
}

func nonNilTasks(ts []livesession.Task) []livesession.Task {
	if ts == nil {
		return []livesession.Task{}
	}
	return ts
}
