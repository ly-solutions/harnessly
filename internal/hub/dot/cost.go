package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// What Metis spends, by stage (docs: architecture section 8). Every priced call or run of Metis leaves a row
// in dot_costs: the cheap filter's call (its verdict tells cost and tokens), reading what a message carries (the
// event's fact «content_cost»), and each worker run — the sorting, the work step, a watcher's check, a case's
// continuation, upkeep — by the machine's own count at its report, replaced by the sum of usage_calls of the run's agent
// session once they reach the hub. A call through a subscription is priced at the API's list price. The day report
// sums them by stage and by the filter's arm, with the funnel of events: how many reached each stage.

// Stages of Metis's spend.
const (
	StageFilter  = "filter"  // the cheap filter before the sorting
	StageAttach  = "attach"  // reading voices, photos, documents and links of a message
	StageSort    = "sort"    // the sorting of an event (the first step)
	StageProbe   = "probe"   // short investigation without a provisional card
	StageWork    = "work"    // the work step of a sorted event
	StageWatch   = "watch"   // watchers: planning, checking a match, repairing, reviewing
	StageCase    = "case"    // a case woken by its alarm or mark, its continuation
	StageReply   = "reply"   // the person's message to Metis, a draft's rewrite
	StageUpkeep  = "upkeep"  // scouting connections, routines, the background care of cases
	StageReplay  = "replay"  // replays of a past window (evals), apart from live spend
	costRunPref  = "run:"    // a run's row id
	costFiltPref = "filter:" // a filter call's row id
	costAttPref  = "attach:" // an event's attachments row id
)

// CostStages is the order the report lists stages in.
var CostStages = []string{StageFilter, StageAttach, StageSort, StageProbe, StageWork, StageWatch, StageCase, StageReply, StageUpkeep, StageReplay}

// Sources of a cost row.
const (
	CostFromMachine = "machine" // the machine's own count at the report
	CostFromUsage   = "usage"   // usage_calls of the run's agent session
	CostFromCall    = "call"    // the call told its cost itself (the filter, attachments, a check)
)

// ContentCostFact is the event's fact with what reading its attachments cost, in USD (internal/connectors/tgaccount).
const ContentCostFact = "content_cost"

// CostEntry is one priced call or run.
type CostEntry struct {
	ID               string
	UserID           string
	RunID            string
	Stage            string
	Arm              string
	Model            string
	Via              string
	SessionKey       string
	Source           string
	TokensIn         int64
	TokensOut        int64
	TokensCacheRead  int64
	TokensCacheWrite int64
	TokensReasoning  int64
	ToolCalls        int
	LLMTurns         int
	CostUSD          float64
	At               time.Time
}

func usdMicros(usd float64) int64 {
	if usd <= 0 || math.IsNaN(usd) || usd > 10000 {
		return 0
	}
	return int64(math.Round(usd * 1e6))
}

// RecordCost keeps one priced call (insert or replace by id). Other parts of Metis that call a model on their own —
// a watcher's yes/no check, a maintenance pass — record their spend here with their stage.
func (s *Service) RecordCost(ctx context.Context, c CostEntry) error {
	if s.d.DB == nil || c.UserID == "" || c.Stage == "" {
		return nil
	}
	if c.ID == "" {
		c.ID = newID("dc")
	}
	if c.At.IsZero() {
		c.At = s.d.Now()
	}
	if c.Source == "" {
		c.Source = CostFromCall
	}
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_costs (id, user_id, run_id, stage, arm, model, via, session_key, source, tokens_in, tokens_out, tokens_cache_read, tokens_cache_write, tokens_reasoning, tool_calls, llm_turns, cost_micros, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET stage = excluded.stage, arm = excluded.arm, model = excluded.model, via = excluded.via,
			session_key = excluded.session_key, source = excluded.source, tokens_in = excluded.tokens_in,
			tokens_out = excluded.tokens_out, tokens_cache_read = excluded.tokens_cache_read,
			tokens_cache_write = excluded.tokens_cache_write, tokens_reasoning = excluded.tokens_reasoning,
			tool_calls = excluded.tool_calls, llm_turns = excluded.llm_turns, cost_micros = excluded.cost_micros`,
		c.ID, c.UserID, c.RunID, clip(c.Stage, 40), clip(c.Arm, 40), clip(c.Model, 120), clip(c.Via, 40), clip(c.SessionKey, 200),
		c.Source, max(c.TokensIn, 0), max(c.TokensOut, 0), max(c.TokensCacheRead, 0), max(c.TokensCacheWrite, 0), max(c.TokensReasoning, 0),
		max(c.ToolCalls, 0), max(c.LLMTurns, 0), usdMicros(c.CostUSD), store.Ms(c.At))
	return err
}

// RunStage is the stage a worker run's spend belongs to.
func RunStage(run WorkerRun) string {
	switch run.TriggerKind {
	case TriggerDelta:
		if probeOf(run) != nil {
			return StageProbe
		}
		if workStage(run) || strings.HasSuffix(run.DedupeKey, ":work") {
			return StageWork
		}
		return StageSort
	case triggerPlanWatch, triggerWatchMatch, triggerWatchRepair, triggerWatchReview:
		return StageWatch
	case TriggerWake:
		return StageCase
	case TriggerUserReply, triggerDraftRewrite:
		return StageReply
	}
	if strings.HasPrefix(run.ID, replayWorkerPrefix) {
		return StageReplay
	}
	return StageUpkeep
}

// recordFilterCost keeps the filter's call of a run as its own row, and the run's attachments when the event says
// what reading them cost.
func (s *Service) recordFilterCost(ctx context.Context, run WorkerRun, _ BusDeltaContext, v FilterVerdict) {
	if v.Rule == "" && (v.CostUSD > 0 || v.TokensIn > 0 || v.Error == "") {
		if err := s.RecordCost(ctx, CostEntry{ID: costFiltPref + run.ID, UserID: run.UserID, RunID: run.ID, Stage: StageFilter,
			Arm: v.Arm, Model: v.Model, Via: v.Via, TokensIn: v.TokensIn, TokensOut: v.TokensOut, CostUSD: v.CostUSD}); err != nil {
			s.d.Log.Warn("dot cost: filter not kept", "run", run.ID, "error", err)
		}
	}
}

// recordFilterAttempt keeps a failed call of the filter that still cost something (it is retried later).
func (s *Service) recordFilterAttempt(ctx context.Context, run WorkerRun, v FilterVerdict, attempt int) {
	if v.CostUSD <= 0 && v.TokensIn <= 0 {
		return
	}
	_ = s.RecordCost(ctx, CostEntry{ID: costFiltPref + run.ID + ":" + strconv.Itoa(attempt), UserID: run.UserID, RunID: run.ID,
		Stage: StageFilter, Arm: v.Arm, Model: v.Model, Via: v.Via, TokensIn: v.TokensIn, TokensOut: v.TokensOut, CostUSD: v.CostUSD})
}

func (s *Service) recordAttachCost(ctx context.Context, run WorkerRun, e BusDeltaContext) {
	usd, err := strconv.ParseFloat(strings.TrimSpace(e.Facts[ContentCostFact]), 64)
	if err != nil || usd <= 0 {
		return
	}
	if err := s.RecordCost(ctx, CostEntry{ID: costAttPref + e.EventID, UserID: run.UserID, RunID: run.ID, Stage: StageAttach,
		CostUSD: usd}); err != nil {
		s.d.Log.Warn("dot cost: attachments not kept", "run", run.ID, "error", err)
	}
}

// recordRunCost keeps what a run cost by its machine's report: the agent's own count and its session, which
// ReconcileCosts later matches with usage_calls.
func (s *Service) recordRunCost(ctx context.Context, runID string, costUSD *float64, sessionKey string) {
	s.recordRunCostWithTelemetry(ctx, runID, costUSD, sessionKey, "", "")
}

// recordRunCostWithTelemetry records machine-reported spend together with parsed CLI telemetry
// (TokensIn/Out, cache read/write, reasoning tokens, tool calls, LLM turns from `codex exec --json` / `agy stream-json`).
func (s *Service) recordRunCostWithTelemetry(ctx context.Context, runID string, costUSD *float64, sessionKey, telemetryProvider, telemetryRaw string) {
	if s.d.DB == nil {
		return
	}
	var run WorkerRun
	err := s.d.DB.QueryRow(ctx, `SELECT id, user_id, trigger_kind, safety_mode, dedupe_key, prompt_context, created_at FROM dot_worker_runs WHERE id = ?`, runID).
		Scan(&run.ID, &run.UserID, &run.TriggerKind, &run.SafetyMode, &run.DedupeKey, &run.PromptContext, &run.CreatedAt)
	if err != nil {
		return
	}
	var cost float64
	if costUSD != nil {
		cost = *costUSD
	}
	var tel AgentTelemetry
	if strings.TrimSpace(telemetryRaw) != "" {
		tel = ParseAgentTelemetry(telemetryProvider, telemetryRaw)
	}
	hasTel := tel.TokensIn > 0 || tel.TokensOut > 0 || tel.TokensCacheRead > 0 || tel.TokensReasoning > 0 || tel.ToolCalls > 0 || tel.LLMTurns > 0
	if cost <= 0 && sessionKey == "" && !hasTel {
		return // an old machine that tells nothing: no row rather than a zero that looks like a free run
	}
	_, model := workerTierAndModel(run) // usage_calls name the real one once they come
	if tel.Model != "" {
		model = tel.Model
	}
	var source string
	_ = s.d.DB.QueryRow(ctx, `SELECT source FROM dot_costs WHERE id = ?`, costRunPref+runID).Scan(&source)
	if source == CostFromUsage {
		return // usage_calls already priced it
	}
	// Warm/reused agent sessions report cumulative session spend on every turn; subtract prior machine-reported spend
	// for the same session_key so dot_costs never stacks cumulative cost N times before usage_calls reconcile.
	sess := strings.TrimSpace(sessionKey)
	if sess != "" && cost > 0 {
		var priorMicros int64
		if s.d.DB.QueryRow(ctx, `SELECT COALESCE(SUM(cost_micros), 0) FROM dot_costs WHERE session_key = ? AND id <> ?`, sess, costRunPref+runID).Scan(&priorMicros) == nil && priorMicros > 0 {
			delta := cost - float64(priorMicros)/1e6
			if delta < 0 {
				delta = 0
			}
			cost = delta
		}
	}
	if err := s.RecordCost(ctx, CostEntry{
		ID:               costRunPref + runID,
		UserID:           run.UserID,
		RunID:            runID,
		Stage:            RunStage(run),
		Model:            model,
		Via:              "machine",
		SessionKey:       sess,
		Source:           CostFromMachine,
		TokensIn:         tel.TokensIn,
		TokensOut:        tel.TokensOut,
		TokensCacheRead:  tel.TokensCacheRead,
		TokensCacheWrite: tel.TokensCacheWrite,
		TokensReasoning:  tel.TokensReasoning,
		ToolCalls:        tel.ToolCalls,
		LLMTurns:         tel.LLMTurns,
		CostUSD:          cost,
	}); err != nil {
		s.d.Log.Warn("dot cost: run not kept", "run", runID, "error", err)
	}
}

// costReconcileEvery is how often the hub matches runs with usage_calls; costReconcileWindow how far back it looks
// (a machine sends its usage within minutes, a sleeping laptop later).
const (
	costReconcileEvery  = 10 * time.Minute
	costReconcileWindow = 72 * time.Hour
)

// ReconcileCosts replaces the machine's count of recent runs by the sum of usage_calls of their agent sessions: the
// same numbers the usage screens show, with tokens and the model. It answers how many rows it priced.
// selects recently active session_keys, then reconciles ALL dot_costs rows of each session inside a single
// transaction so SUM(dot_costs for session) strictly equals session_total with zero window-boundary overcounting.
func (s *Service) ReconcileCosts(ctx context.Context) (int, error) {
	if s.d.DB == nil {
		return 0, nil
	}
	since := store.Ms(s.d.Now().Add(-costReconcileWindow))
	srows, err := s.d.DB.Query(ctx, `SELECT DISTINCT session_key FROM dot_costs WHERE session_key <> '' AND at >= ? LIMIT 500`, since)
	if err != nil {
		return 0, err
	}
	var sessions []string
	for srows.Next() {
		var sess string
		if srows.Scan(&sess) == nil && sess != "" {
			sessions = append(sessions, sess)
		}
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, sess := range sessions {
		u, ok := s.sessionUsage(ctx, sess)
		if !ok {
			continue
		}
		var updatedInSess int
		err := s.d.DB.Tx(ctx, func(tx store.Store) error {
			q := tx.Q()
			rows, err := q.Query(ctx, `SELECT id FROM dot_costs WHERE session_key = ? ORDER BY at ASC, id ASC`, sess)
			if err != nil {
				return err
			}
			var ids []string
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					ids = append(ids, id)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			k := len(ids)
			if k == 0 {
				return nil
			}
			// Split totals deterministically across ALL k rows of this session so sum(rows) == session_total.
			remIn, remOut, remCacheR, remCacheW, remMicros, remTurns := u.in, u.out, u.cacheRead, u.cacheWrite, u.micros, u.turns
			for i, id := range ids {
				var sIn, sOut, sCR, sCW, sMicros, sTurns int64
				if i == k-1 {
					sIn, sOut, sCR, sCW, sMicros, sTurns = remIn, remOut, remCacheR, remCacheW, remMicros, remTurns
				} else {
					sIn = u.in / int64(k)
					sOut = u.out / int64(k)
					sCR = u.cacheRead / int64(k)
					sCW = u.cacheWrite / int64(k)
					sMicros = u.micros / int64(k)
					sTurns = u.turns / int64(k)
					remIn -= sIn
					remOut -= sOut
					remCacheR -= sCR
					remCacheW -= sCW
					remMicros -= sMicros
					remTurns -= sTurns
				}
				res, err := q.Exec(ctx, `UPDATE dot_costs SET source = ?, tokens_in = ?, tokens_out = ?, tokens_cache_read = ?, tokens_cache_write = ?, llm_turns = ?, cost_micros = ?, model = ?, via = ?
					WHERE id = ? AND NOT (source = ? AND tokens_in = ? AND tokens_out = ? AND COALESCE(tokens_cache_read, 0) = ? AND COALESCE(tokens_cache_write, 0) = ? AND COALESCE(llm_turns, 0) = ? AND cost_micros = ? AND model = ? AND via = ?)`,
					CostFromUsage, sIn, sOut, sCR, sCW, sTurns, sMicros, u.model, u.via, id,
					CostFromUsage, sIn, sOut, sCR, sCW, sTurns, sMicros, u.model, u.via)
				if err != nil {
					return err
				}
				if aff, _ := res.RowsAffected(); aff > 0 {
					updatedInSess++
				}
			}
			return nil
		})
		if err != nil {
			return n, err
		}
		n += updatedInSess
	}
	return n, nil
}

type sessionSpend struct {
	in, out, cacheRead, cacheWrite, micros, turns int64
	model, via                                    string
}

// sessionUsage sums usage_calls of one agent session. via is «subscription» when the session ran on a plan (its
// list_cost_micros is the API's list price all the same).
func (s *Service) sessionUsage(ctx context.Context, session string) (sessionSpend, bool) {
	var u sessionSpend
	var calls int64
	var rawIn int64
	var model sql.NullString
	err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*), COALESCE(SUM(input), 0), COALESCE(SUM(cache_read), 0), COALESCE(SUM(cache_write_5m + cache_write_1h), 0), COALESCE(SUM(output), 0),
		COALESCE(SUM(list_cost_micros), 0), MAX(model) FROM usage_calls WHERE session_key = ?`, session).
		Scan(&calls, &rawIn, &u.cacheRead, &u.cacheWrite, &u.out, &u.micros, &model)
	if err != nil || calls == 0 {
		return u, false
	}
	u.turns = calls
	u.in = rawIn + u.cacheRead + u.cacheWrite
	u.model = model.String
	u.via = "subscription"
	var funding sql.NullString
	if s.d.DB.QueryRow(ctx, `SELECT funding FROM agent_sessions WHERE session_key = ? LIMIT 1`, session).Scan(&funding) == nil &&
		funding.String != "" && funding.String != "personal" {
		u.via = funding.String
	}
	return u, true
}

// AgentTelemetry is the normalized per-run token/cache/tool breakdown parsed from raw CLI output
// (`agy --output-format stream-json` or `codex exec --json`).
type AgentTelemetry struct {
	Provider         string `json:"provider"`
	Model            string `json:"model,omitempty"`
	TokensIn         int64  `json:"tokensIn"`
	TokensOut        int64  `json:"tokensOut"`
	TokensCacheRead  int64  `json:"tokensCacheRead"`
	TokensCacheWrite int64  `json:"tokensCacheWrite"`
	TokensReasoning  int64  `json:"tokensReasoning"`
	ToolCalls        int    `json:"toolCalls"`
	LLMTurns         int    `json:"llmTurns"`
}

// ParseAgentTelemetry extracts normalized token, cache, reasoning, turn, and tool-call metrics from NDJSON output
// emitted by `agy --output-format stream-json` or `codex exec --json`.
func ParseAgentTelemetry(provider, raw string) AgentTelemetry {
	out := AgentTelemetry{Provider: strings.ToLower(strings.TrimSpace(provider))}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		if m, ok := obj["model"].(string); ok && m != "" {
			out.Model = m
		}
		kind, _ := obj["type"].(string)
		if kind == "tool_use" || kind == "tool_call" || kind == "item.completed" {
			if item, ok := obj["item"].(map[string]any); ok {
				if it, _ := item["type"].(string); it == "command_execution" || it == "tool_call" || it == "mcp_tool_call" {
					out.ToolCalls++
				}
			} else if kind == "tool_use" || kind == "tool_call" {
				out.ToolCalls++
			}
		}
		if kind == "turn.completed" || kind == "message_stop" {
			out.LLMTurns++
		}
		// Extract usage from top-level "usage" or nested "stats" / "result.usage".
		var usage map[string]any
		if u, ok := obj["usage"].(map[string]any); ok {
			usage = u
		} else if st, ok := obj["stats"].(map[string]any); ok {
			usage = st
		} else if res, ok := obj["result"].(map[string]any); ok {
			if u, ok := res["usage"].(map[string]any); ok {
				usage = u
			}
		}
		if usage == nil {
			continue
		}
		in := telemetryInt64(usage, "input_tokens", "inputTokens", "prompt_tokens")
		outTok := telemetryInt64(usage, "output_tokens", "outputTokens", "completion_tokens")
		cacheRead := telemetryInt64(usage, "cached_input_tokens", "cached_tokens", "cache_read_input_tokens", "cachedTokens")
		cacheWrite := telemetryInt64(usage, "cache_creation_input_tokens", "cache_write_tokens", "cacheWriteTokens")
		reasoning := telemetryInt64(usage, "reasoning_output_tokens", "thoughts_tokens", "reasoning_tokens", "reasoningTokens")
		toolCalls := int(telemetryInt64(usage, "tool_calls", "toolCalls"))
		turns := int(telemetryInt64(usage, "turns", "llm_turns", "num_turns"))

		// OpenAI/Codex reports input_tokens inclusive of cached_input_tokens; subtract cached to avoid double-counting.
		if (out.Provider == "codex" || out.Provider == "openai") && cacheRead > 0 && in >= cacheRead {
			in -= cacheRead
		}

		// For final summary objects (type=="result"), prefer the summary values when present; for per-turn events, accumulate.
		if kind == "result" {
			if in > 0 {
				out.TokensIn = in
			}
			if outTok > 0 {
				out.TokensOut = outTok
			}
			if cacheRead > 0 {
				out.TokensCacheRead = cacheRead
			}
			if cacheWrite > 0 {
				out.TokensCacheWrite = cacheWrite
			}
			if reasoning > 0 {
				out.TokensReasoning = reasoning
			}
			if toolCalls > out.ToolCalls {
				out.ToolCalls = toolCalls
			}
			if turns > out.LLMTurns {
				out.LLMTurns = turns
			}
		} else {
			out.TokensIn += in
			out.TokensOut += outTok
			out.TokensCacheRead += cacheRead
			out.TokensCacheWrite += cacheWrite
			out.TokensReasoning += reasoning
			if toolCalls > 0 {
				out.ToolCalls += toolCalls
			}
			if turns > 0 {
				out.LLMTurns += turns
			}
		}
	}
	if out.LLMTurns == 0 && (out.TokensIn > 0 || out.TokensOut > 0) {
		out.LLMTurns = 1
	}
	return out
}

func telemetryInt64(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch n := v.(type) {
			case float64:
				if n > 0 {
					return int64(n)
				}
			case int64:
				if n > 0 {
					return n
				}
			case json.Number:
				if i, err := n.Int64(); err == nil && i > 0 {
					return i
				}
			}
		}
	}
	return 0
}

func (s *Service) reconcileCostsTick(ctx context.Context) {
	now := s.d.Now().UnixMilli()
	last := s.costSweep.Load()
	if last != 0 && now-last < costReconcileEvery.Milliseconds() {
		return
	}
	if !s.costSweep.CompareAndSwap(last, now) {
		return
	}
	if _, err := s.ReconcileCosts(ctx); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("dot cost reconcile failed", "error", err)
	}
}

// StageCost is the spend of one stage over a day.
type StageCost struct {
	Stage     string  `json:"stage"`
	Calls     int     `json:"calls"`
	TokensIn  int64   `json:"tokensIn"`
	TokensOut int64   `json:"tokensOut"`
	CostUSD   float64 `json:"costUsd"`
	// Unpriced are the calls that told no cost (an old machine, a session usage_calls has not reached yet).
	Unpriced int `json:"unpriced,omitempty"`
}

// ArmCost is one arm of the filter over a day, in money and in what it let through.
type ArmCost struct {
	Arm       string  `json:"arm"`
	Model     string  `json:"model,omitempty"`
	Events    int     `json:"events"`
	Passed    int     `json:"passed"`
	CostUSD   float64 `json:"costUsd"`
	TokensIn  int64   `json:"tokensIn"`
	TokensOut int64   `json:"tokensOut"`
	// SortUSD and WorkUSD are what the events the arm let through cost further on: an arm that lets more through is
	// dearer than its own calls.
	SortUSD  float64 `json:"sortUsd"`
	WorkUSD  float64 `json:"workUsd"`
	ProbeUSD float64 `json:"probeUsd,omitempty"`
	Cards    int     `json:"cards"`
	// Feedback is the person's marks on cards of the arm's events: «not mine», «important» and the rest.
	Feedback map[string]int `json:"feedback,omitempty"`
}

// CostFunnel is how many events reached each stage over a day.
type CostFunnel struct {
	Events     int `json:"events"`     // events that came to the sorting step
	Addressed  int `json:"addressed"`  // let straight through by the rules
	Filtered   int `json:"filtered"`   // stopped by the filter
	Skipped    int `json:"skipped"`    // stopped otherwise (stale, joined to a live run)
	Sorted     int `json:"sorted"`     // sorted to the end
	Cards      int `json:"cards"`      // put a card in the feed
	Work       int `json:"work"`       // got the work step
	Probes     int `json:"probes"`     // follow-up investigations, not new input events
	ProbeCards int `json:"probeCards"` // included in Cards
}

// CostDay is one day of Metis's spend.
type CostDay struct {
	Day     string      `json:"day"`
	CostUSD float64     `json:"costUsd"`
	Stages  []StageCost `json:"stages"`
	Arms    []ArmCost   `json:"arms,omitempty"`
	Funnel  CostFunnel  `json:"funnel"`
	// UsageUSD is what usage_calls hold for the same agent sessions (the check: within 5% of the runs' rows);
	// Sessions how many runs named their session.
	UsageUSD float64 `json:"usageUsd"`
	Sessions int     `json:"sessions"`
	// CostPerUseful is the legacy ratio per card without a negative mark.
	// It includes unrated cards. Only an explicit important mark contributes
	// to CostPerMarkedImportant, null when no such measurement is possible.
	MarkedImportant        int      `json:"markedImportant"`
	CostPerMarkedImportant *float64 `json:"costPerMarkedImportantCard"`
	Disliked               int      `json:"disliked"`
	CostPerUseful          float64  `json:"costPerUsefulCard"`
	DislikeShare           float64  `json:"dislikeShare"`
}

// CostReport is Metis's spend over some days.
type CostReport struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	Zone    string    `json:"zone"`
	CostUSD float64   `json:"costUsd"`
	Days    []CostDay `json:"days"`
}

// CostReportZone is the zone days are cut in when the caller names none.
const CostReportZone = "Europe/Moscow"

// CostReport sums the person's spend of Metis by day, stage and the filter's arm, for the days [from, to] of a zone.
func (s *Service) CostReport(ctx context.Context, userID string, from, to time.Time, zone string) (CostReport, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" {
		zone, loc = CostReportZone, time.FixedZone("MSK", 3*3600)
	}
	start := time.Date(from.In(loc).Year(), from.In(loc).Month(), from.In(loc).Day(), 0, 0, 0, 0, loc)
	endDay := to.In(loc)
	end := time.Date(endDay.Year(), endDay.Month(), endDay.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
	rep := CostReport{From: start.Format("2006-01-02"), To: end.AddDate(0, 0, -1).Format("2006-01-02"), Zone: zone}
	if s.d.DB == nil {
		return rep, nil
	}
	dayOf := func(ms int64) string { return time.UnixMilli(ms).In(loc).Format("2006-01-02") }
	days := map[string]*CostDay{}
	get := func(day string) *CostDay {
		d := days[day]
		if d == nil {
			d = &CostDay{Day: day}
			days[day] = d
		}
		return d
	}
	stages := map[string]map[string]*StageCost{}
	runCost := map[string]float64{} // run id → its sorting, investigation or work spend
	runStage := map[string]string{}
	sessions := map[string]map[string]bool{}

	rows, err := s.d.DB.Query(ctx, `SELECT run_id, stage, session_key, tokens_in, tokens_out, cost_micros, at FROM dot_costs
		WHERE user_id = ? AND at >= ? AND at < ?`, userID, store.Ms(start), store.Ms(end))
	if err != nil {
		return rep, err
	}
	for rows.Next() {
		var runID, stage, session string
		var in, out, micros, at int64
		if err := rows.Scan(&runID, &stage, &session, &in, &out, &micros, &at); err != nil {
			rows.Close()
			return rep, err
		}
		day := dayOf(at)
		if stages[day] == nil {
			stages[day] = map[string]*StageCost{}
		}
		sc := stages[day][stage]
		if sc == nil {
			sc = &StageCost{Stage: stage}
			stages[day][stage] = sc
		}
		sc.Calls++
		sc.TokensIn += in
		sc.TokensOut += out
		sc.CostUSD += float64(micros) / 1e6
		if micros == 0 {
			sc.Unpriced++
		}
		if stage == StageSort || stage == StageWork || stage == StageProbe {
			runCost[runID] += float64(micros) / 1e6
			runStage[runID] = stage
		}
		if session != "" {
			if sessions[day] == nil {
				sessions[day] = map[string]bool{}
			}
			sessions[day][session] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, err
	}
	for day, by := range stages {
		d := get(day)
		for _, st := range CostStages {
			if sc := by[st]; sc != nil {
				sc.CostUSD = round6(sc.CostUSD)
				d.Stages = append(d.Stages, *sc)
				d.CostUSD += sc.CostUSD
			}
		}
		for st, sc := range by {
			if !containsStr(CostStages, st) {
				sc.CostUSD = round6(sc.CostUSD)
				d.Stages = append(d.Stages, *sc)
				d.CostUSD += sc.CostUSD
			}
		}
	}
	for day, set := range sessions {
		d := get(day)
		d.Sessions = len(set)
		for session := range set {
			if u, ok := s.sessionUsage(ctx, session); ok {
				d.UsageUSD += float64(u.micros) / 1e6
			}
		}
		d.UsageUSD = round6(d.UsageUSD)
	}
	if err := s.costFunnel(ctx, userID, start, end, dayOf, get, runCost); err != nil {
		return rep, err
	}
	for _, d := range days {
		d.CostUSD = round6(d.CostUSD)
		if d.MarkedImportant > 0 {
			cost := round6(d.CostUSD / float64(d.MarkedImportant))
			d.CostPerMarkedImportant = &cost
		}
		if d.Funnel.Cards > 0 {
			d.DislikeShare = math.Round(float64(d.Disliked)/float64(d.Funnel.Cards)*1000) / 1000
			if useful := d.Funnel.Cards - d.Disliked; useful > 0 {
				d.CostPerUseful = round6(d.CostUSD / float64(useful))
			}
		}
		rep.CostUSD += d.CostUSD
		rep.Days = append(rep.Days, *d)
	}
	rep.CostUSD = round6(rep.CostUSD)
	sort.Slice(rep.Days, func(i, j int) bool { return rep.Days[i].Day < rep.Days[j].Day })
	return rep, nil
}

// costFunnel counts the events of the sorting step by day and the filter's arms with what their events cost further.
func (s *Service) costFunnel(ctx context.Context, userID string, start, end time.Time, dayOf func(int64) string,
	get func(string) *CostDay, runCost map[string]float64) error {
	rows, err := s.d.DB.Query(ctx, `SELECT r.id, r.dedupe_key, r.status, COALESCE(r.skip_reason, ''), COALESCE(r.filter_verdict, ''), r.created_at,
		(SELECT COUNT(*) FROM dot_messages m WHERE m.user_id = r.user_id AND r.conversation_id <> '' AND m.worker_chat_id = r.conversation_id)
		FROM dot_worker_runs r WHERE r.user_id = ? AND r.trigger_kind = ? AND r.created_at >= ? AND r.created_at < ?`,
		userID, TriggerDelta, store.Ms(start), store.Ms(end))
	if err != nil {
		return err
	}
	type sorted struct {
		day, arm, model string
		passed          bool
		cards           int
	}
	byKey := map[string]sorted{} // dedupe key of a sorting → its arm, to price its work step
	var works []struct{ id, key string }
	var probes []struct{ id, key string }
	arms := map[string]map[string]*ArmCost{}
	batches := map[string]bool{}
	armOf := func(day, arm, model string) *ArmCost {
		if arms[day] == nil {
			arms[day] = map[string]*ArmCost{}
		}
		a := arms[day][arm]
		if a == nil {
			a = &ArmCost{Arm: arm, Model: model}
			arms[day][arm] = a
		}
		return a
	}
	for rows.Next() {
		var id, key, status, skip, verdict string
		var at int64
		var cards int
		if err := rows.Scan(&id, &key, &status, &skip, &verdict, &at, &cards); err != nil {
			rows.Close()
			return err
		}
		day := dayOf(at)
		d := get(day)
		if strings.HasPrefix(id, "dr_probe_") {
			d.Funnel.Probes++
			if cards > 0 {
				d.Funnel.Cards++
				d.Funnel.ProbeCards++
			}
			probes = append(probes, struct{ id, key string }{id, strings.TrimSuffix(key, ":probe")})
			continue
		}
		if strings.HasSuffix(key, ":work") {
			d.Funnel.Work++
			works = append(works, struct{ id, key string }{id, strings.TrimSuffix(key, ":work")})
			continue
		}
		d.Funnel.Events++
		var v FilterVerdict
		hasVerdict := verdict != "" && json.Unmarshal([]byte(verdict), &v) == nil && (v.Arm != "" || v.Rule != "")
		switch {
		case skip == filterSkipReason:
			d.Funnel.Filtered++
		case status == RunSkipped:
			d.Funnel.Skipped++
		case status == RunDone:
			d.Funnel.Sorted++
		}
		if hasVerdict && v.Rule == "addressed" {
			d.Funnel.Addressed++
		}
		if cards > 0 {
			d.Funnel.Cards++
		}
		if !hasVerdict {
			continue
		}
		arm := v.Arm
		if v.Rule != "" {
			arm = v.Rule
		}
		a := armOf(day, arm, v.Model)
		a.Events++
		// A batch's call is one: its cost rides on the verdicts of its first segment, counted once.
		if v.BatchID == "" || !batches[v.BatchID] {
			a.CostUSD += v.CostUSD
			a.TokensIn += v.TokensIn
			a.TokensOut += v.TokensOut
		}
		if v.BatchID != "" {
			batches[v.BatchID] = true
		}
		if v.Passed {
			a.Passed++
			a.SortUSD += runCost[id]
			if cards > 0 {
				a.Cards++
			}
		}
		if key != "" {
			byKey[key] = sorted{day: day, arm: arm, model: v.Model, passed: v.Passed, cards: cards}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, w := range works {
		if src, ok := byKey[w.key]; ok {
			armOf(src.day, src.arm, src.model).WorkUSD += runCost[w.id]
		}
	}
	for _, w := range probes {
		if src, ok := byKey[w.key]; ok {
			armOf(src.day, src.arm, src.model).ProbeUSD += runCost[w.id]
		}
	}
	if fb, err := s.feedbackByArm(ctx, userID, start, end, dayOf); err == nil {
		for day, by := range fb {
			for arm, marks := range by {
				if arm != "" {
					armOf(day, arm, "").Feedback = marks
				}
				for mark, n := range marks {
					if mark == FeedbackImportant {
						get(day).MarkedImportant += n
					}
					if mark != FeedbackImportant && mark != FeedbackMissed {
						get(day).Disliked += n
					}
				}
			}
		}
	}
	for day, by := range arms {
		d := get(day)
		for _, a := range by {
			a.CostUSD, a.SortUSD, a.WorkUSD = round6(a.CostUSD), round6(a.SortUSD), round6(a.WorkUSD)
			a.ProbeUSD = round6(a.ProbeUSD)
			d.Arms = append(d.Arms, *a)
		}
		sort.Slice(d.Arms, func(i, j int) bool { return d.Arms[i].Arm < d.Arms[j].Arm })
	}
	return nil
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Marks that say a card was needed (the rest say it was not).
const (
	FeedbackImportant = "important"
	FeedbackMissed    = "missed"
)

// CostRange is the days a report covers: from and to as YYYY-MM-DD, or the last `days` days up to now (1: today).
func CostRange(now time.Time, days int, from, to string) (time.Time, time.Time, error) {
	end := now
	if to != "" {
		t, err := time.Parse("2006-01-02", to)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		end = t.Add(12 * time.Hour)
	}
	if from != "" {
		t, err := time.Parse("2006-01-02", from)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		if t.After(end) {
			return time.Time{}, time.Time{}, errFromAfterTo
		}
		return t.Add(12 * time.Hour), end, nil
	}
	if days < 1 || days > 90 {
		days = 1
	}
	return end.AddDate(0, 0, -(days - 1)), end, nil
}

var errFromAfterTo = errorString("from is after to")

type errorString string

func (e errorString) Error() string { return string(e) }
