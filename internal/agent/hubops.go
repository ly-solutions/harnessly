package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agentlogin"
	"github.com/ly-solutions/harnessly/internal/agentnet"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/install"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/viewonly"
)

// The operations of protocol 2. Each one is asked of the local policy first, on this machine, at this moment; what it
// refuses answers `policy_denied`. What changes something is written to the audit log, without its secrets.

var (
	jobIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

	// closedClusterOps are protocol 1's operations. A hub does not use them, and a hub link may not.
	closedClusterOps = map[string]bool{
		"transcripts.list": true, "transcripts.read": true, "state.list": true, "state.put": true, "state.mode": true,
		"state.result": true, "conversations.start": true, "docs.notify": true,
		"design.notify": true, "apps.team": true, "apps.team.snapshot": true, "apps.public": true, "apps.public.snapshot": true, "eval.start": true, "eval.poll": true, "eval.stop": true, "status.send": true,
	}

	// keyVars are the variables the agents take their API key from.
	keyVars = map[string]string{hubproto.ProviderClaude: "ANTHROPIC_API_KEY", hubproto.ProviderCodex: "OPENAI_API_KEY"}
)

// sessionTTL is how long a page session made for a hub's person lasts.
const sessionTTL = 12 * time.Hour

func empty() map[string]any { return map[string]any{} }

func invalid(format string, args ...any) error {
	return hubproto.Errf(hubproto.CodeInvalid, format, args...)
}

// provider reads and checks the `provider` parameter: claude or codex. Gemini is a card in the UI and has nothing here.
func provider(req map[string]json.RawMessage) (string, error) {
	p, _ := field[string](req, "provider")
	switch p {
	case hubproto.ProviderClaude, hubproto.ProviderCodex:
		return p, nil
	case hubproto.ProviderGemini:
		return "", hubproto.Errf(hubproto.CodeUnsupported, "there is nothing for %s on a machine yet", p)
	}
	return "", invalid("provider must be claude or codex")
}

// loginProvider is provider, or a CLI of the machine's cli-logins.json, which only signs in (#58).
func (h *hub) loginProvider(req map[string]json.RawMessage) (string, error) {
	p, _ := field[string](req, "provider")
	if !agentlogin.Reserved(p) {
		if _, ok := agentlogin.FindCLI(h.clisFile(), p); ok {
			return p, nil
		}
	}
	return provider(req)
}

// opConversationsStart starts an automation's conversation (the hub's automations, docs/hub/automations.md).
const opConversationsStart = "conversations.start"

// opConversationsSend puts a routine's run into the chat it continues (docs/hub/routines.md).
const opConversationsSend = hubproto.OpConversationsSend

// automationsOptIn is the operator's switch that lets the hub run its automations on a machine whose own cluster runs it
// (an observe link): AGENT_HUB_AUTOMATIONS=on, like AGENT_HUB_PEERS. The machine's policy file does not apply to an observe
// link, so the operator's word is what lets the hub reach the runtime here.
const automationsOptIn = "AGENT_HUB_AUTOMATIONS"

// automationsOptedIn says whether the operator opted this machine in to the hub's automations.
func automationsOptedIn() bool { return os.Getenv(automationsOptIn) == "on" }

// automationsServed says whether this link starts the hub's automations and carries their reports: an own link follows
// the machine's policy (runtime_session), an observe link only the operator's opt-in. The kill switch turns both off.
func (h *hub) automationsServed(pol hubproto.Policy) bool {
	if h.policy.Disabled() {
		return false
	}
	if h.observe {
		return automationsOptedIn()
	}
	return pol.RuntimeSession
}

// opAutomationStart is conversations.start on a hub link: only a run of the hub's automation (runId and resultToken),
// and only while the link may serve automations (automationsServed): on the hub the machine belongs to, the machine's
// policy lets the hub reach the runtime; on an observe link, the operator opted in with AGENT_HUB_AUTOMATIONS=on.
// Anything else is refused as before.
//
// The read-only operation (hubproto.OpConversationsStartReadOnly) starts the chat able only to read whatever its
// parameters say: the mode is set here. A plain start may ask for it too (safetyMode), never for less.
func (h *hub) opAutomationStart(op string, req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if op == hubproto.OpConversationsStartReadOnly {
		mode, _ := json.Marshal(hubproto.SafetyReadOnlyDraft)
		req["safetyMode"] = mode
	}
	runID, _ := field[string](req, "runId")
	resultToken, _ := field[string](req, "resultToken")
	if runID == "" || resultToken == "" {
		return nil, nil, hubproto.Errf(hubproto.CodePolicyDenied, "%s is served on a hub link for automation runs only", opConversationsStart)
	}
	if !h.automationsServed(pol) {
		if h.observe {
			return nil, nil, hubproto.Errf(hubproto.CodePolicyDenied, "%s is not served on an observe link: the operator did not opt in with %s=on", opConversationsStart, automationsOptIn)
		}
		return nil, nil, h.allow(opConversationsStart, false, "starting automation conversations through the hub")
	}
	if provider, _ := field[string](req, "provider"); provider != "" {
		if req["backgroundRoute"] != nil || op != hubproto.OpConversationsStartReadOnly {
			return nil, nil, invalid("only a read-only run may name Codex or Antigravity as its provider")
		}
		switch provider {
		case hubproto.ProviderCodex:
			return h.opCodexExec(req, runID, resultToken)
		case hubproto.ProviderAntigravity:
			return h.opAgyExec(req, runID, resultToken)
		default:
			return nil, nil, invalid("only a read-only run may name Codex or Antigravity as its provider")
		}
	}
	tier, _ := field[string](req, "tier")
	if probe, _ := field[bool](req, "providerPreflight"); probe {
		if tier == "" {
			ctx, cancel := context.WithTimeout(h.ctx, 5*time.Second)
			status := h.oneStatus(ctx, hubproto.ProviderClaude)
			cancel()
			switch status.Login {
			case hubproto.LoggedOut:
				return nil, nil, hubproto.Errf(hubproto.CodeNoLogin, "Claude needs a new login")
			case hubproto.LoggedIn:
			default:
				return nil, nil, hubproto.Errf(hubproto.CodeFailed, "Claude login could not be verified")
			}
		}
		defer h.refreshWorkerLimits()
	}
	started, err := h.a.startConversation(req)
	h.audit.Record(opConversationsStart, err == nil, map[string]any{"runId": runID})
	if err != nil {
		if wireErr := hubproto.ParseError(err.Error()); wireErr.Code == hubproto.CodeNoLogin {
			return nil, nil, wireErr
		}
		return nil, nil, err
	}
	if req["backgroundRoute"] != nil {
		h.monitorWorkerStop(req, started, runID, resultToken)
	}
	return started, nil, nil
}

// opDotNotify hands Metis's news to the runtime, which pushes it to the person's devices; served where the link may serve
// automations.
func (h *hub) opDotNotify(req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if !h.automationsServed(pol) {
		return nil, nil, h.allow(hubproto.OpDotNotify, false, "notifications of Metis through the hub")
	}
	if h.a.cfg.RuntimePort == 0 {
		return nil, nil, hubproto.Errf(hubproto.CodeUnsupported, "no runtime to send notifications on this machine")
	}
	res, err := h.a.callRuntime(h.a.cfg.RuntimeAPI+"/dot/notify", body(req))
	if err != nil {
		return nil, nil, hubproto.Errf(hubproto.CodeFailed, "%s", err.Error())
	}
	return res, nil, nil
}

// opAutomationSend is conversations.send on a hub link: a routine's run into an existing chat, under the same rule as
// opAutomationStart — a run of the hub's automation only, and only while the link may serve automations.
func (h *hub) opAutomationSend(req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	runID, _ := field[string](req, "runId")
	resultToken, _ := field[string](req, "resultToken")
	if runID == "" || resultToken == "" {
		return nil, nil, hubproto.Errf(hubproto.CodePolicyDenied, "%s is served on a hub link for automation runs only", opConversationsSend)
	}
	if !h.automationsServed(pol) {
		if h.observe {
			return nil, nil, hubproto.Errf(hubproto.CodePolicyDenied, "%s is not served on an observe link: the operator did not opt in with %s=on", opConversationsSend, automationsOptIn)
		}
		return nil, nil, h.allow(opConversationsSend, false, "continuing chats with automation runs through the hub")
	}
	sent, err := h.a.sendConversation(req)
	conv, _ := field[string](req, "conversationId")
	h.audit.Record(opConversationsSend, err == nil, map[string]any{"runId": runID, "conversationId": conv})
	if err != nil {
		return nil, nil, err
	}
	return sent, nil, nil
}

// emitAutomationResult sends an automation's report to the hub the machine belongs to, as its batch when the hub
// started batches for it.
func (h *hub) emitAutomationResult(ev evAutomationResult) {
	if h.observe && !automationsOptedIn() {
		return
	}
	frame, err := marshal(ev)
	if err != nil {
		Log("error", "event not encoded", F{"event", ev.Event}, F{"error", err.Error()})
		return
	}
	for _, l := range h.hubLinks() {
		if l.wants(hubproto.EventAutomationResult) {
			l.sendEvent(hubproto.EventAutomationResult, frame)
		}
	}
}

// opRepl is repl.start and repl.ack: the kinds the hub names (the chats' frames, the machine's reports, the documents'
// events) go to it as acknowledged batches (repl.go).
func (h *hub) opRepl(l *link, op string, req map[string]json.RawMessage) (any, func(), error) {
	if op == hubproto.OpReplStart {
		window, _ := field[int](req, "window")
		kinds, _ := field[[]string](req, "kinds")
		l.startRepl(hubproto.ReplStart{Window: window, Kinds: kinds})
		return empty(), nil, nil
	}
	kind, _ := field[string](req, "kind")
	seq, _ := field[int64](req, "seq")
	retry, _ := field[bool](req, "retry")
	if o := l.repl.Load(); o != nil {
		o.ack(kind, seq, retry)
	}
	return empty(), nil, nil
}

// opHistory is history.start and history.ack: the hub's copy of the chats, the same replica as a cluster's.
func (h *hub) opHistory(op string, req map[string]json.RawMessage) (any, func(), error) {
	if !h.historyServed() {
		return nil, nil, hubproto.Errf(hubproto.CodeUnsupported, "%s: this link reads no chats", op)
	}
	if op == hubproto.OpHistoryAck {
		ch, _ := field[string](req, "ch")
		epoch, _ := field[string](req, "epoch")
		ackSeq, _ := field[int64](req, "ackSeq")
		gap, _ := field[bool](req, "gap")
		h.historyReplica().ack(ch, epoch, ackSeq, gap)
		return empty(), nil, nil
	}
	enabled, _ := field[bool](req, "enabled")
	in, _ := field[map[string]hubproto.HistoryCursor](req, "cursors")
	known, _ := field[map[string]int64](req, "known")
	pending, _ := field[map[string]string](req, "pending")
	if pending == nil {
		pending = map[string]string{} // a hub always keeps the cursors
	}
	cursors := make(map[string]cursor, len(in))
	for ch, c := range in {
		cursors[ch] = cursor{Epoch: c.Epoch, Seq: c.Seq}
	}
	h.historyReplica().start(enabled, cursors, known, pending)
	return empty(), nil, nil
}

// allow is the policy's yes or no for an operation; a no is recorded and answered.
func (h *hub) allow(op string, ok bool, what string) error {
	if ok {
		return nil
	}
	h.audit.Record("policy.denied", false, map[string]any{"denied": op})
	return hubproto.Errf(hubproto.CodePolicyDenied, "%s is switched off by this machine's policy (%s)", what, h.current().Source)
}

func (h *hub) handle(l *link, req map[string]json.RawMessage) (any, func(), error) {
	op, _ := field[string](req, "op")
	if h.policy.Disabled() {
		return nil, nil, hubproto.Errf(hubproto.CodePolicyDenied, "this agent is switched off on the machine")
	}
	pol := h.current()
	switch op {
	case hubproto.OpGitAuthor:
		h.allowMu.Lock()
		defer h.allowMu.Unlock()
		if err := h.allow(op, h.setupAllowed(), "environment setup"); err != nil {
			return nil, nil, err
		}
		author, ok := field[hubproto.GitAuthor](req, "author")
		if !ok {
			return nil, nil, invalid("missing Git author")
		}
		err := syncGitAuthor(h.a.cfg.Home, os.Getenv("XDG_CONFIG_HOME"), h.dir, author)
		h.audit.Record(op, err == nil, nil)
		return empty(), nil, err
	case hubproto.OpHello:
		return h.hello(), nil, nil
	case hubproto.OpLinkSubscribe:
		events, _ := field[[]string](req, "events")
		l.subscribe(events)
		work, projects := slices.Contains(events, hubproto.EventChatWork), slices.Contains(events, hubproto.EventProjects)
		slot := slices.Contains(events, hubproto.EventNoticeSlot)
		if work || projects || slot {
			return empty(), func() {
				if work {
					h.sendWork(l)
				}
				if slot {
					h.sendSlot(l)
				}
				if projects {
					h.sendProjectsFull(l)
				}
			}, nil
		}
		return empty(), nil, nil
	case hubproto.OpPreflightRun:
		ctx, cancel := context.WithTimeout(h.ctx, preflightTimeout)
		defer cancel()
		return h.report(ctx), nil, nil
	case hubproto.OpAgentsStatus:
		var providers []string
		for _, p := range func() []string { v, _ := field[[]string](req, "providers"); return v }() {
			if p == hubproto.ProviderClaude || p == hubproto.ProviderCodex || p == hubproto.ProviderAntigravity {
				providers = append(providers, p)
			}
		}
		ctx, cancel := context.WithTimeout(h.ctx, statusTimeout)
		defer cancel()
		agents := h.statuses(ctx, providers)
		resp := map[string]any{"agents": agents, "automationsServed": h.automationsServed(pol)}
		if catalog, _ := field[bool](req, "automationCatalog"); catalog {
			var choices json.RawMessage
			if h.a.runtimeGetJSON(ctx, h.a.cfg.RuntimePlatformAPI+"/automations/catalog-v1", &choices) {
				resp["automationModels"] = choices
				resp["promptOnlyV1"] = true
			}
		}
		if h.a.cfg.DotReport != nil {
			resp["codexExec"] = true // this agent runs a read-only Dot run on Codex (codex_exec.go)
			resp["agyExec"] = true   // this agent runs a read-only Dot run on Antigravity/Gemini (agy_exec.go)
			resp["agyTools"] = true  // and gives it the tools that read (HRN-2118)
		}
		for _, ag := range agents {
			if ag.Provider == hubproto.ProviderClaude && ag.Installed {
				var cap struct {
					BackgroundRouteV1, BackgroundGPT, BackgroundQwen bool
					BackgroundClaude                                 *bool
				}
				var fallback, readOnly bool
				if h.a.runtimeGetJSON(ctx, h.a.cfg.RuntimePlatformAPI+"/automations/background-route-v1", &cap) && cap.BackgroundRouteV1 {
					resp["backgroundRouteV1"] = true
					if cap.BackgroundClaude != nil {
						resp["backgroundClaude"] = *cap.BackgroundClaude
					}
					resp["backgroundGPT"] = cap.BackgroundGPT
					resp["backgroundQwen"] = cap.BackgroundQwen
					fallback = cap.BackgroundGPT || cap.BackgroundQwen
					readOnly = fallback
				} else {
					fallback, readOnly = h.tierFallbackAvailability(ctx)
				}
				if fallback {
					resp["tierFallback"] = true
				}
				if readOnly {
					resp["readOnlyTierFallback"] = true
				}
				break
			}
		}
		return resp, nil, nil
	case hubproto.OpAgentsInstall:
		return h.opInstall(req, pol)
	case hubproto.OpProviderCheck:
		return h.opProviderCheck(req)
	case hubproto.OpProxyGet:
		return h.proxies.Summary(), nil, nil
	case hubproto.OpProxySet, hubproto.OpProxyClear:
		return h.opProxy(op, req, pol)
	case hubproto.OpLoginStart, hubproto.OpLoginCode, hubproto.OpLoginCancel:
		return h.opLogin(op, req, pol)
	case hubproto.OpKeyDeliver:
		return h.opKeyDeliver(req, pol)
	case hubproto.OpKeyVerify:
		return h.opKeyVerify(req, pol)
	case hubproto.OpEnvDeliver, hubproto.OpEnvRemove:
		return h.opEnv(op, req, pol)
	case hubproto.OpGitkeyEnsure:
		if err := h.allow(op, pol.Env, "the git key"); err != nil {
			return nil, nil, err
		}
		pub, err := EnsureGitKeyIn(h.a.cfg.Home, h.a.cfg.DataDir, h.a.hello.Hostname)
		h.audit.Record(op, err == nil, nil)
		if err != nil {
			return nil, nil, err
		}
		return map[string]string{"publicKey": pub}, nil, nil
	case hubproto.OpRuntimeSess, hubproto.OpInboxTriageGrant:
		return h.opSession(op, req, pol)
	case hubproto.OpUsageRead, hubproto.OpUsageAck:
		return h.opUsage(op, req)
	case hubproto.OpTunnelOpen:
		return h.opTunnel(l, req, pol)
	case hubproto.OpRuntimeRestart, hubproto.OpRuntimeRestartCancel, hubproto.OpRuntimeRestartStatus:
		return h.opRestart(op, req)
	case hubproto.OpBudgetSet:
		if h.observe {
			return nil, nil, h.allow(op, false, "the hub's limits")
		}
		return h.opBudget(req)
	case hubproto.OpEnvRun:
		// Own link: the policy's `setup`. Observe link: only when the operator opted in with AGENT_HUB_SETUP=on (the closed
		// cluster's machine is not the hub's to set up on its own say).
		if err := h.allow(op, h.setupAllowed(), "setting the machine up from the environment list"); err != nil {
			return nil, nil, err
		}
		return h.opEnvRun(req)
	case hubproto.OpDesignAccess, hubproto.OpDesignPublicToken:
		return h.opDesign(op, req)
	case hubproto.OpEnvSet:
		// Served on an observe link too: the list is applied only into the link's own folder (a plugin the runtime adds
		// to new chats) and changes nothing the cluster set up.
		return h.opEnvSet(req)
	case hubproto.OpPeersDeliver, hubproto.OpPeersDirectory:
		// Served on an observe link only when the operator opted in with AGENT_HUB_PEERS=on.
		return h.opPeers(op, req)
	case hubproto.OpHistoryStart, hubproto.OpHistoryAck:
		return h.opHistory(op, req)
	case hubproto.OpReplStart, hubproto.OpReplAck:
		return h.opRepl(l, op, req)
	case opConversationsStart, hubproto.OpConversationsStartReadOnly:
		return h.opAutomationStart(op, req, pol)
	case hubproto.OpDotNotify:
		return h.opDotNotify(req, pol)
	case hubproto.OpRoutineGate:
		return h.opRoutineGate(req, pol)
	case opConversationsSend:
		return h.opAutomationSend(req, pol)
	case hubproto.OpConnectorsWebhook:
		return h.opWebhook(req, pol)
	case hubproto.OpConnBind, hubproto.OpConnUnbind, hubproto.OpConnSync, hubproto.OpConnCall, hubproto.OpConnApprovedAction, hubproto.OpConnCallPinned, hubproto.OpConnHook, hubproto.OpConnSpool, hubproto.OpOAuthRefresh, hubproto.OpOAuthAbort:
		return h.opSources(op, req, pol)
	case hubproto.OpEnvProposed:
		if h.observe {
			return nil, nil, h.allow(op, false, "changes of the organization's environment")
		}
		return h.opEnvProposed(req)
	case hubproto.OpPushAPNsResult:
		if h.observe {
			return nil, nil, h.allow(op, false, "notifications of the person's app")
		}
		return h.opPushAPNsResult(req)
	case hubproto.OpTbotJoined:
		return h.opTbotJoined(req)
	case hubproto.OpEnvOwned:
		if h.observe {
			return nil, nil, h.allow(op, false, "changes of the person's own environment")
		}
		return h.opEnvOwned(req)
	case hubproto.OpDocResult, hubproto.OpDocsDeliver:
		// Served on an observe link only when the operator opted in with AGENT_HUB_DOCS=on (hubdocs.go).
		return h.opDocs(op, req)
	case hubproto.OpJobCaps, hubproto.OpJobStart, hubproto.OpJobPoll, hubproto.OpJobCancel:
		// Served only when the operator opted in with AGENT_HUB_JOBS=on (hubjobs.go).
		return h.opJob(op, req)
	case hubproto.OpEvalRunStart, hubproto.OpEvalRunPoll, hubproto.OpEvalRunStop:
		// Served only when the operator opted in with AGENT_HUB_EVAL=on and the machine can sandbox a run (hubeval.go).
		return h.opEval(op, req)
	}
	if closedClusterOps[op] {
		return nil, nil, hubproto.Errf(hubproto.CodePolicyDenied, "%s is not served on a hub link", op)
	}
	return nil, nil, hubproto.Errf(hubproto.CodeUnsupported, "unknown operation %s", op)
}

func (h *hub) opInstall(req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if err := h.allow(hubproto.OpAgentsInstall, pol.Install, "installing agents"); err != nil {
		return nil, nil, err
	}
	jobID, _ := field[string](req, "jobId")
	if !jobIDPattern.MatchString(jobID) {
		return nil, nil, invalid("jobId must be 32 lower-case hex characters")
	}
	p, err := provider(req)
	if err != nil {
		return nil, nil, err
	}
	from, _ := field[string](req, "from")
	if from != "" && from != "provider" {
		return nil, nil, invalid("from must be provider or absent")
	}
	if err := h.installs.Start(jobID, p, from == "provider"); err != nil {
		if errors.Is(err, install.ErrBusy) {
			return nil, nil, hubproto.Errf(hubproto.CodeBusy, "%s", err.Error())
		}
		return nil, nil, invalid("%s", err.Error())
	}
	h.audit.Record(hubproto.OpAgentsInstall, true, map[string]any{"provider": p, "jobId": jobID, "from": from})
	return map[string]string{"jobId": jobID}, nil, nil
}

func (h *hub) opProviderCheck(req map[string]json.RawMessage) (any, func(), error) {
	p, err := provider(req)
	if err != nil {
		return nil, nil, err
	}
	var override *agentnet.ProxyURL
	if raw, _ := field[string](req, "proxyUrl"); raw != "" {
		pu, err := agentnet.ParseProxy(raw)
		if err != nil {
			return nil, nil, invalid("%s", err.Error())
		}
		override = &pu
	}
	ctx, cancel := context.WithTimeout(h.ctx, checkTimeout)
	defer cancel()
	// A check through a proxy the person is only trying says nothing about the machine's own settings: it is not kept.
	return h.checkProvider(ctx, p, override, override == nil), nil, nil
}

func (h *hub) opProxy(op string, req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if err := h.allow(op, pol.Env, "changing the proxy"); err != nil {
		return nil, nil, err
	}
	scope, _ := field[string](req, "scope")
	if !agentnet.ValidScope(scope) {
		return nil, nil, invalid("scope must be all, claude or codex")
	}
	if op == hubproto.OpProxyClear {
		sum, err := h.proxies.Clear(scope)
		h.audit.Record(op, err == nil, map[string]any{"scope": scope})
		if err != nil {
			return nil, nil, err
		}
		return sum, nil, nil
	}
	raw, _ := field[string](req, "url")
	pu, err := agentnet.ParseProxy(raw)
	if err != nil {
		return nil, nil, invalid("%s", err.Error())
	}
	sum, err := h.proxies.Set(scope, raw)
	// The address without its login is what the log may hold.
	h.audit.Record(op, err == nil, map[string]any{"scope": scope, "proxy": pu.Scheme + "://" + pu.HostPort()})
	if err != nil {
		return nil, nil, err
	}
	return sum, nil, nil
}

func (h *hub) opLogin(op string, req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if err := h.allow(op, pol.AgentLogin, "signing agents in"); err != nil {
		return nil, nil, err
	}
	loginID, _ := field[string](req, "loginId")
	switch op {
	case hubproto.OpLoginStart:
		p, err := h.loginProvider(req)
		if err != nil {
			return nil, nil, err
		}
		method, _ := field[string](req, "method")
		// A console login is a terminal tab; without the terminal there is none.
		if err := h.allow(op, pol.Terminal || method != hubproto.MethodConsole, "a login in the console"); err != nil {
			return nil, nil, err
		}
		login, err := h.logins.Start(loginID, p, method)
		h.audit.Record(op, err == nil, map[string]any{"provider": p, "method": method, "loginId": loginID})
		if err != nil {
			return nil, nil, err
		}
		return login, nil, nil
	case hubproto.OpLoginCode:
		code, _ := field[string](req, "code")
		err := h.logins.Code(loginID, code)
		// What was typed is not recorded, only that a code came.
		h.audit.Record(op, err == nil, map[string]any{"loginId": loginID})
		if err != nil {
			return nil, nil, err
		}
		return empty(), nil, nil
	default:
		err := h.logins.Cancel(loginID)
		h.audit.Record(op, err == nil, map[string]any{"loginId": loginID})
		if err != nil {
			return nil, nil, err
		}
		return empty(), nil, nil
	}
}

// openEnvelope opens what the browser sealed to this machine for purpose.
func (h *hub) openEnvelope(req map[string]json.RawMessage, purpose string) ([]byte, error) {
	env, ok := field[hubproto.Envelope](req, "envelope")
	if !ok {
		return nil, invalid("envelope is missing")
	}
	plain, err := hubproto.Open(h.machine.SealingKey(), h.machine.MachineID, purpose, env)
	if err != nil {
		// Nothing of why: an envelope for another machine or purpose, a damaged one and a forged one look alike.
		return nil, invalid("the envelope does not open on this machine")
	}
	return plain, nil
}

// validAPIKey: a key is one printable word.
func validAPIKey(k string) bool {
	if k == "" || len(k) > apiKeyLimit {
		return false
	}
	for _, r := range k {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return true
}

func (h *hub) opKeyDeliver(req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if err := h.allow(hubproto.OpKeyDeliver, pol.Keys, "saving keys"); err != nil {
		return nil, nil, err
	}
	p, err := provider(req)
	if err != nil {
		return nil, nil, err
	}
	plain, err := h.openEnvelope(req, "key:"+p)
	if err != nil {
		return nil, nil, err
	}
	key := strings.TrimSpace(string(plain))
	if !validAPIKey(key) {
		return nil, nil, invalid("that is not an API key")
	}
	if err := h.env.Set(p, map[string]string{keyVars[p]: key}); err != nil {
		h.audit.Record(hubproto.OpKeyDeliver, false, map[string]any{"provider": p})
		return nil, nil, err
	}
	if p == hubproto.ProviderCodex {
		h.codexLoginWithKey(key)
	}
	h.audit.Record(hubproto.OpKeyDeliver, true, map[string]any{"provider": p})
	ctx, cancel := context.WithTimeout(h.ctx, 15*time.Second)
	defer cancel()
	res := h.keyCheck(ctx, p, key)
	res.Saved = true
	h.goBG(func() { h.refreshAgents(true) })
	return res, nil, nil
}

// codexLoginWithKey hands the key to `codex login --with-api-key`: Codex does not sign in from the variable alone. A
// failure is not the key's fault and the variable is saved anyway, so it is only logged.
func (h *hub) codexLoginWithKey(key string) {
	ctx, cancel := context.WithTimeout(h.ctx, 30*time.Second)
	defer cancel()
	script := agents.EnvSourcePrefix(h.a.cfg.EnvDir, agents.Codex) + agents.FindBinary("codex") +
		`if [ -z "$bin" ]; then exit 0; fi
printf '%s' "$HL_API_KEY" | "$bin" login --with-api-key >/dev/null 2>&1`
	res, err := h.shell.RunLogin(ctx, script, "HL_API_KEY="+key)
	if err != nil || res.Exit != 0 {
		Log("warn", "codex did not take the key with `login --with-api-key`; the variable is saved")
	}
}

// keyCheck asks the provider about a key through the proxy the agent has.
func (h *hub) keyCheck(ctx context.Context, p, key string) hubproto.KeyCheck {
	var proxy *agentnet.ProxyURL
	if eff, ok := h.proxies.Effective(p); ok {
		proxy = &eff
	}
	return h.check.CheckKey(ctx, p, key, proxy)
}

func (h *hub) opKeyVerify(req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if err := h.allow(hubproto.OpKeyVerify, pol.Keys, "checking keys"); err != nil {
		return nil, nil, err
	}
	p, err := provider(req)
	if err != nil {
		return nil, nil, err
	}
	// The key a login shell of the account sees: ours, or one the person exported themselves.
	ctx, cancel := context.WithTimeout(h.ctx, 15*time.Second)
	defer cancel()
	name := keyVars[p]
	res, err := h.shell.RunLogin(ctx, agents.EnvSourcePrefix(h.a.cfg.EnvDir, p)+`printf '%s' "$`+name+`"`)
	if err != nil {
		return nil, nil, fmt.Errorf("the login shell did not answer: %w", err)
	}
	return h.keyCheck(ctx, p, strings.TrimSpace(res.Stdout)), nil, nil
}

func (h *hub) opEnv(op string, req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if err := h.allow(op, pol.Env, "saving secrets"); err != nil {
		return nil, nil, err
	}
	name, _ := field[string](req, "name")
	check := agentnet.CheckName
	if op == hubproto.OpEnvRemove {
		check = agentnet.CheckRemove
	}
	if err := check(name); err != nil {
		return nil, nil, invalid("%s", err.Error())
	}
	if op == hubproto.OpEnvDeliver {
		plain, err := h.openEnvelope(req, "env:"+name)
		if err != nil {
			return nil, nil, err
		}
		value := string(plain)
		if strings.ContainsRune(value, 0) {
			return nil, nil, invalid("a secret cannot hold a NUL character")
		}
		if err := h.env.Set(agentnet.ScopeAll, map[string]string{name: value}); err != nil {
			h.audit.Record(op, false, map[string]any{"name": name})
			return nil, nil, err
		}
	} else if err := h.env.Unset(agentnet.ScopeAll, name); err != nil {
		h.audit.Record(op, false, map[string]any{"name": name})
		return nil, nil, err
	}
	h.audit.Record(op, true, map[string]any{"name": name})
	if h.environment.Reapply() { // an MCP server of the list may have waited for this secret
		h.emit(hubproto.EventEnvState, "state", h.environment.State())
	}
	names := h.env.Names(agentnet.ScopeAll, agentnet.IsProxyName)
	if names == nil {
		names = []string{}
	}
	return map[string]any{"env": names}, nil, nil
}

func (h *hub) opSession(op string, req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	if err := h.allow(op, pol.RuntimeSession && (op != hubproto.OpInboxTriageGrant || !h.observe), "opening the runtime through the hub"); err != nil {
		return nil, nil, err
	}
	subject, _ := field[string](req, "subject")
	subject = strings.TrimSpace(subject)
	if subject == "" || len(subject) > 254 || strings.ContainsFunc(subject, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, nil, invalid("subject must be the person's email")
	}
	secret := h.a.sessionSecret()
	if secret == nil {
		return nil, nil, errors.New("the runtime has not written its secret yet")
	}
	aud, ttl := "", sessionTTL
	verifiedOwner, _ := field[bool](req, "verifiedOwner")
	if op == hubproto.OpInboxTriageGrant {
		// A triage grant is never a page session: an audience of its own, a minute, no owner's rights.
		aud, ttl, verifiedOwner = hubproto.InboxTriageAudience, time.Minute, false
	}
	level := ""
	if watching, _ := field[bool](req, "view"); watching && op == hubproto.OpRuntimeSess {
		level, verifiedOwner = viewonly.Level, false
	}
	token := signClaims(secret, Claims{Sub: subject, Aud: aud, Level: level, VerifiedOwner: verifiedOwner && !h.observe}, ttl)
	h.audit.Record(op, true, map[string]any{"subject": subject})
	return hubproto.SessionGrant{CookieName: h.a.cfg.RuntimeCookie, Token: token, ExpiresAt: time.Now().Add(ttl).UnixMilli()}, nil, nil
}

func (h *hub) opTunnel(l *link, req map[string]json.RawMessage, pol hubproto.Policy) (any, func(), error) {
	// An observe link opens tunnels only to its guest filter, when it keeps the designs' access.
	allowed, port := pol.RuntimeSession, 0
	if h.observe {
		allowed, port = h.guestPort != 0 && h.designServed(), h.guestPort
	}
	if err := h.allow(hubproto.OpTunnelOpen, allowed, "opening the runtime through the hub"); err != nil {
		return nil, nil, err
	}
	spec, _ := field[TunnelOpen](req, "spec")
	if spec.Target != "runtime" {
		return nil, nil, invalid("a hub may open tunnels to the runtime only")
	}
	start, err := h.a.tunnels.OpenAt(l, spec, port)
	if err != nil {
		return nil, nil, err
	}
	return tunnelOpened(spec), start, nil
}

// opDesign is design.access (the hub's access snapshot for the runtime to enforce) and design.public.token (a short
// read-only token over one project for a guest of a share link, signed by the runtime). An observe link changes nothing
// of the machine unless its operator handed the designs' access to the hub (AGENT_HUB_DESIGN=on).
func (h *hub) opDesign(op string, req map[string]json.RawMessage) (any, func(), error) {
	if !h.designServed() {
		return nil, nil, h.allow(op, false, "designs' access")
	}
	route := h.a.cfg.RuntimePlatformAPI + "/design/access"
	if op == hubproto.OpDesignPublicToken {
		route = h.a.cfg.RuntimePlatformAPI + "/design/guest-token"
	}
	res, err := h.a.callRuntime(route, body(req))
	if op == hubproto.OpDesignAccess {
		h.audit.Record(op, err == nil, nil)
	}
	if err != nil {
		return nil, nil, hubproto.Errf(hubproto.CodeFailed, "%s", err.Error())
	}
	return res, nil, nil
}

// Hidden Metis workers may fail over to the owner's ChatGPT subscription, not API keys.
// A logged-in Codex CLI alone can run an offline exec, but a full read step also
// needs the Claude-hosted relay enabled. Its transport is checked again on launch.
func (h *hub) tierFallbackAvailability(ctx context.Context) (available, readOnly bool) {
	if h.a == nil || h.a.cfg.DataDir == "" {
		return false, false
	}
	if _, err := os.Stat(filepath.Join(h.a.cfg.DataDir, "providers", "gpt.off")); !errors.Is(err, os.ErrNotExist) {
		return false, false
	}
	status := h.oneStatus(ctx, hubproto.ProviderCodex)
	ready := status.Installed && status.Login == hubproto.LoggedIn
	return ready, ready
}
