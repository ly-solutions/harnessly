package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The cheap filter before the full sorting (stage 1). An event the rules let straight through (a private
// chat, a mention or a reply to the person, the person's own message) goes to the sorting as it is. Any other event
// of the sorting step is first judged by a cheap model on a machine of the person (`harnessly dot filter`, run there
// like a routine's precondition, so the text of a chat stays on the machine): p, how likely the person needs to see or
// know it. Under the threshold the run ends here, skipped «filter»; over it, or when the filter could not judge
// (fail-open), it goes on. The verdict — arm, model, p, time, cost, path — stays on the run (filter_verdict).

const (
	filterParallel   = 6
	filterGateSec    = 100
	filterCallMax    = 110 * time.Second
	filterSkipReason = "filter"
	filterCommand    = "harnessly dot filter"
)

// FilterVerdict is what the filter said of a run.
type FilterVerdict struct {
	Rule     string  `json:"rule,omitempty"` // addressed: the rules let it straight through
	Arm      string  `json:"arm,omitempty"`
	Model    string  `json:"model,omitempty"`
	Think    bool    `json:"think,omitempty"`
	P        float64 `json:"p"`
	Passed   bool    `json:"passed"`
	Ms       int64   `json:"ms,omitempty"`
	CostUSD  float64 `json:"costUsd,omitempty"`
	Via      string  `json:"via,omitempty"`
	Read     string  `json:"read,omitempty"`
	Error    string  `json:"error,omitempty"`
	Fallback string  `json:"fallback,omitempty"`
	Machine  string  `json:"machine,omitempty"`
	// Threshold and Prompt are what the verdict was judged by: the source's threshold and the prompt's version.
	Threshold float64 `json:"threshold,omitempty"`
	Prompt    string  `json:"prompt,omitempty"`
	// Retry is how many calls failed for an event not addressed to the person; RetryAt (Unix ms) is when the next
	// one is due. Such an event waits in the queue, it is neither skipped nor let through unjudged.
	Retry   int   `json:"retry,omitempty"`
	RetryAt int64 `json:"retryAt,omitempty"`
	// A message judged in its chat's batch: the batch (its first run), its size, the segment (1…) and its route.
	BatchID     string `json:"batch,omitempty"`
	ScopedQueue bool   `json:"scopedQueue,omitempty"`
	Size        int    `json:"size,omitempty"`
	Segment     int    `json:"segment,omitempty"`
	Route       string `json:"route,omitempty"`
	Why         string `json:"why,omitempty"`
	// TokensIn and TokensOut are the call's tokens.
	TokensIn  int64 `json:"tokensIn,omitempty"`
	TokensOut int64 `json:"tokensOut,omitempty"`
}

// FilterConfig is the person's setting of the filter.
type FilterConfig struct {
	Threshold float64 `json:"threshold"`
	// Thresholds are the thresholds of single sources (telegram-account, mcp:conn_…, mcp-recipe), tuned to catch the
	// share of the important one wants of each; the rest use Threshold.
	Thresholds map[string]float64 `json:"thresholds,omitempty"`
	ChatModel  string             `json:"chatModel,omitempty"`
	// BatchModel cuts the batches of chats; MutedModel those of muted chats, cheaper.
	BatchModel string `json:"batchModel,omitempty"`
	MutedModel string `json:"mutedModel,omitempty"`
	Off        bool   `json:"off,omitempty"`
}

// ThresholdFor is the threshold of an event's source.
func (c FilterConfig) ThresholdFor(source string) float64 {
	if t, ok := c.Thresholds[strings.ToLower(strings.TrimSpace(source))]; ok && t > 0 && t < 1 {
		return t
	}
	return c.Threshold
}

// FilterConfigForUser reads the person's setting, the defaults where unset.
func (s *Service) FilterConfigForUser(ctx context.Context, userID string) FilterConfig {
	cfg := FilterConfig{Threshold: dotsignal.DefaultThreshold, ChatModel: dotsignal.DefaultModel, BatchModel: dotsignal.DefaultBatchModel, MutedModel: dotsignal.DefaultMutedModel}
	if s.d.DB == nil || userID == "" {
		return cfg
	}
	var raw sql.NullString
	if s.d.DB.QueryRow(ctx, `SELECT filter_config FROM dot_settings WHERE user_id = ?`, userID).Scan(&raw) != nil || !raw.Valid {
		return cfg
	}
	var got FilterConfig
	if json.Unmarshal([]byte(raw.String), &got) != nil {
		return cfg
	}
	if got.Threshold > 0 && got.Threshold < 1 {
		cfg.Threshold = got.Threshold
	}
	if dotsignal.AllowedModel(got.ChatModel) {
		cfg.ChatModel = got.ChatModel
	}
	if dotsignal.AllowedModel(got.BatchModel) {
		cfg.BatchModel = got.BatchModel
	}
	if dotsignal.AllowedModel(got.MutedModel) {
		cfg.MutedModel = got.MutedModel
	}
	cfg.Off = got.Off
	for k, t := range got.Thresholds {
		if t > 0 && t < 1 {
			if cfg.Thresholds == nil {
				cfg.Thresholds = map[string]float64{}
			}
			cfg.Thresholds[strings.ToLower(strings.TrimSpace(k))] = t
		}
	}
	return cfg
}

// SetFilterConfig keeps the person's setting of the filter: a threshold in (0, 1) and a cheap model for chats.
func (s *Service) SetFilterConfig(ctx context.Context, userID string, cfg FilterConfig) (FilterConfig, error) {
	if cfg.Threshold <= 0 || cfg.Threshold >= 1 {
		cfg.Threshold = dotsignal.DefaultThreshold
	}
	if !dotsignal.AllowedModel(cfg.ChatModel) {
		cfg.ChatModel = dotsignal.DefaultModel
	}
	raw, _ := json.Marshal(cfg)
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_settings (user_id, paused, updated_at, filter_config) VALUES (?, 0, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET filter_config = excluded.filter_config, updated_at = excluded.updated_at`,
		userID, store.Ms(s.d.Now()), string(raw))
	return cfg, err
}

// filterRoute says how a run passes the stage: straight through by the rules (addressed), or by the filter with an arm.
// need is false for a run the filter does not concern (not an event's sorting).
func filterRoute(run WorkerRun) (need bool, addressed bool, arm string, e BusDeltaContext) {
	if run.TriggerKind != TriggerDelta || json.Unmarshal([]byte(run.PromptContext), &e) != nil || e.Stage != "" || e.EventID == "" {
		return false, false, "", e
	}
	if e.Type == "chat.message" {
		if e.Mine || strings.EqualFold(e.Facts["mentioned"], "true") || strings.EqualFold(e.Facts["mention"], "true") ||
			strings.EqualFold(e.Facts["chat"], "private") && !strings.EqualFold(e.Facts["bot"], "true") {
			return true, true, "", e
		}
		return true, false, dotsignal.ArmChat, e
	}
	if e.Mine {
		return true, true, "", e
	}
	return true, false, dotsignal.ArmA, e
}

// filterQueued runs the filter for the queued runs that need it and gives the runs that go on.
func (s *Service) filterQueued(ctx context.Context, queued []WorkerRun) []WorkerRun {
	type job struct {
		i   int
		run WorkerRun
		arm string
		e   BusDeltaContext
	}
	var jobs []job
	skip := map[int]bool{}
	cfgs := map[string]FilterConfig{}
	for i, r := range queued {
		need, addressed, arm, e := filterRoute(r)
		if !need {
			continue
		}
		s.recordAttachCost(ctx, r, e) // by the event's id: a second dispatch charges nothing again
		switch s.claimFilter(ctx, r.ID) {
		case filterJudged:
			continue
		case filterBusy:
			skip[i] = true // another dispatch judges it now; it goes on after its verdict
			continue
		}
		if _, ok := cfgs[r.UserID]; !ok {
			cfgs[r.UserID] = s.FilterConfigForUser(ctx, r.UserID)
		}
		if addressed || cfgs[r.UserID].Off {
			rule := "addressed"
			if !addressed {
				rule = "off"
			}
			skip[i] = !s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Rule: rule, Passed: true, P: 1})
			continue
		}
		if arm == dotsignal.ArmChat && len(e.Batch) == 0 && joinKey(e) != "" {
			// A message of a group not addressed to the person waits for its chat's batch (chat_batch.go).
			s.parkForBatch(ctx, r, e)
			skip[i] = true
			continue
		}
		if s.eventOfOpenCase(ctx, r) {
			// An event of an open case is the case's: it is sorted inside the case, the filter does not judge
			// it — a group's message after its chat's batch (its segments go to the router), once its voice or photo is
			// read, so that the case gets the words, not «[voice]».
			if until := contentPendingUntil(e); until > store.Ms(s.d.Now()) {
				s.deferFilter(ctx, r.ID, filterRetryOf(ctx, s, r.ID), until, "waiting for the attachments to be read")
				skip[i] = true
				continue
			}
			skip[i] = !s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Rule: "case", Passed: true, P: 1})
			continue
		}
		if until := contentPendingUntil(e); until > store.Ms(s.d.Now()) {
			// Its voice or photo is still being read: judge it by what it says, not by «[voice]».
			s.deferFilter(ctx, r.ID, filterRetryOf(ctx, s, r.ID), until, "waiting for the attachments to be read")
			skip[i] = true
			continue
		}
		if until := s.filterPauseUntil.Load(); until > store.Ms(s.d.Now()) {
			// The API failed too often: the run waits for the pause to end, with its retry count as it was.
			s.deferFilter(ctx, r.ID, filterRetryOf(ctx, s, r.ID), until, "the filter is paused after failures")
			skip[i] = true
			continue
		}
		if e.Type != "chat.message" && s.ownActor(ctx, r.UserID, e.Actor) {
			// The person's own change (or their agent's, under their account) of a task or a record: they know it.
			s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Rule: "own", Passed: false, P: 0})
			s.skipFiltered(ctx, r.ID)
			skip[i] = true
			continue
		}
		jobs = append(jobs, job{i: i, run: r, arm: arm, e: e})
	}
	if len(jobs) == 0 && len(skip) == 0 {
		return append(queued, s.judgeBatches(ctx, cfgs)...)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, filterParallel)
	for _, j := range jobs {
		wg.Add(1)
		slots <- struct{}{}
		go func(j job) {
			defer func() { <-slots; wg.Done() }()
			cfg := cfgs[j.run.UserID]
			ctx := context.WithoutCancel(ctx)
			v := s.judge(ctx, j.run, j.e, j.arm, cfg)
			v.Threshold, v.Prompt = cfg.ThresholdFor(j.e.Source), dotsignal.PromptVersion()
			if v.Error != "" {
				s.noteFilterFailure()
				// Not addressed to the person: a failure is not a pass. The run waits and is judged again later; only
				// after filterRetries failures it goes on unjudged, so nothing is lost for good.
				retry := filterRetryOf(ctx, s, j.run.ID) + 1
				s.recordFilterAttempt(ctx, j.run, v, retry) // a failed call may still have cost
				if retry < filterRetries {
					s.deferFilter(ctx, j.run.ID, retry, store.Ms(s.d.Now().Add(filterBackoff(retry))), v.Error)
					mu.Lock()
					skip[j.i] = true
					mu.Unlock()
					return
				}
				v.Passed, v.P = true, 1
			} else {
				s.filterFails.Store(0)
				v.Passed = v.P >= v.Threshold
			}
			if !s.saveFilterVerdict(ctx, j.run.ID, v) {
				mu.Lock()
				skip[j.i] = true
				mu.Unlock()
				return
			}
			s.recordFilterCost(ctx, j.run, j.e, v)
			if !v.Passed {
				s.skipFiltered(ctx, j.run.ID)
				mu.Lock()
				skip[j.i] = true
				mu.Unlock()
			}
		}(j)
	}
	wg.Wait()
	out := queued[:0:0]
	for i, r := range queued {
		if !skip[i] {
			out = append(out, r)
		}
	}
	return append(out, s.judgeBatches(ctx, cfgs)...)
}

const (
	filterMine   = iota // this dispatch judges the run
	filterJudged        // the run has its verdict
	filterBusy          // another dispatch judges it
)

// filterPendingMax is how long a claim of another dispatch holds; a run left pending longer (the hub restarted
// mid-call) goes on unjudged.
const filterPendingMax = 3 * time.Minute

// claimFilter takes the run for this dispatch, atomically, so that two dispatches never ask twice.
func (s *Service) claimFilter(ctx context.Context, runID string) int {
	now := s.d.Now()
	pending, _ := json.Marshal(map[string]int64{"pending": store.Ms(now)})
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND filter_verdict IS NULL`, string(pending), runID)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 1 {
			return filterMine
		}
	}
	var raw sql.NullString
	if s.d.DB.QueryRow(ctx, `SELECT filter_verdict FROM dot_worker_runs WHERE id = ?`, runID).Scan(&raw) != nil || !raw.Valid {
		return filterBusy
	}
	var p struct {
		Pending int64 `json:"pending"`
		RetryAt int64 `json:"retryAt"`
		Retry   int   `json:"retry"`
	}
	if json.Unmarshal([]byte(raw.String), &p) != nil {
		return filterBusy
	}
	if p.Pending == 0 && p.RetryAt > 0 {
		if store.Ms(now) < p.RetryAt {
			return filterBusy
		}
		claim, _ := json.Marshal(map[string]int64{"pending": store.Ms(now), "retry": int64(p.Retry)})
		res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND filter_verdict = ?`, string(claim), runID, raw.String)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 1 {
				return filterMine
			}
		}
		return filterBusy
	}
	if p.Pending == 0 {
		var v FilterVerdict
		if json.Unmarshal([]byte(raw.String), &v) != nil || !v.Passed {
			return filterBusy
		}
		if !s.saveFilterVerdict(ctx, runID, v) {
			return filterBusy
		}
		return filterJudged
	}
	if now.Sub(time.UnixMilli(p.Pending)) > filterPendingMax {
		// The hub restarted during the call: judge it again.
		claim, _ := json.Marshal(map[string]int64{"pending": store.Ms(now), "retry": int64(p.Retry)})
		if res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND filter_verdict = ?`, string(claim), runID, raw.String); err == nil {
			if n, err := res.RowsAffected(); err == nil && n == 1 {
				return filterMine
			}
		}
		return filterBusy
	}
	return filterBusy
}

func (s *Service) saveFilterVerdict(ctx context.Context, runID string, v FilterVerdict) bool {
	raw, _ := json.Marshal(v)
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ?, accepted_as=? WHERE id = ? AND status='queued'`, string(raw), acceptedAs(v), runID)
	if err != nil {
		s.d.Log.Warn("dot filter: verdict not kept", "run", runID, "error", err)
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}

// judge asks a machine of the person; any failure lets the run through.
func (s *Service) judge(ctx context.Context, run WorkerRun, e BusDeltaContext, arm string, cfg FilterConfig) FilterVerdict {
	model, think := dotsignal.FilterModel()
	if arm == dotsignal.ArmChat {
		model, think = cfg.ChatModel, cfg.ChatModel == dotsignal.ModelHaiku
	}
	v := FilterVerdict{Arm: arm, Model: model, Think: think}
	// One deadline for the hub's try and the machine's. The dispatch's own is shorter than a call through the
	// subscription: the filter keeps its own.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), filterCallMax)
	defer cancel()
	machine := ""
	if s.d.Links != nil {
		machine = s.connectedMachineFor(ctx, run.UserID, strings.TrimSpace(e.MachineID))
	}
	if s.d.FilterKey != "" {
		if text, read, ok := s.hubFilterText(ctx, run.UserID, e); ok {
			hub := s.judgeOnHub(cctx, v, e.Type, s.filterAbout(ctx, run.UserID), text, read)
			// No model of the API answered (its money ran out): the machine's subscriptions, while there is time.
			if hub.Error == "" || machine == "" || !timeForMachine(cctx) {
				return hub
			}
		}
	}
	if machine == "" {
		v.Error = "no machine"
		return v
	}
	v.Machine = machine
	event, _ := json.Marshal(e)
	req, _ := json.Marshal(dotsignal.Request{Model: model, Think: think, About: s.filterAbout(ctx, run.UserID), Event: event})
	raw, err := s.d.Links.Do(cctx, machine, hubproto.OpRoutineGate, hubproto.GateCall{
		RunID: run.ID, Command: filterCommand, TimeoutSec: filterGateSec, State: string(req)}, filterCallMax)
	if err != nil {
		v.Error = clip(err.Error(), 300)
		return v
	}
	var gate hubproto.GateAnswer
	var ans dotsignal.Answer
	if json.Unmarshal(raw, &gate) != nil || gate.ExitCode != 0 || json.Unmarshal([]byte(strings.TrimSpace(gate.Stdout)), &ans) != nil {
		v.Error = clip(strings.TrimSpace("filter did not answer: "+gate.Stderr), 300)
		return v
	}
	v.Ms, v.CostUSD, v.Via, v.Read = ans.Ms, ans.CostUSD, ans.Via, ans.Read
	v.TokensIn, v.TokensOut = ans.TokensIn, ans.TokensOut
	if ans.Error != "" {
		v.Error = clip(ans.Error, 300)
		return v
	}
	v.answeredBy(ans)
	v.P = ans.P
	return v
}

// filterAbout is who the person is, for the filter: their name and the cases they keep.
func (s *Service) filterAbout(ctx context.Context, userID string) string {
	var name, email string
	_ = s.d.DB.QueryRow(ctx, `SELECT COALESCE(name, ''), COALESCE(email, '') FROM users WHERE id = ?`, userID).Scan(&name, &email)
	who := strings.TrimSpace(name)
	if who == "" {
		who, _, _ = strings.Cut(email, "@")
	}
	var b strings.Builder
	b.WriteString("Пользователь — " + who + ", владелец ассистента. Важны его задачи, дела, проекты, учёба, сессия, официальные каналы программ/команд, работа и близкие; пустой флуд, мемы и коммерческая реклама — нет.")
	// Personality v2 strict filter_projection: adds non-sensitive focus zones and not_mine ONLY;
	// NEVER exposes VIP/family names, sensitive zones, or near-future personal trips to the external filter.
	if prof, err := s.GetUserProfile(ctx, userID); err == nil {
		if fp := prof.FilterProjection(); fp != "" {
			b.WriteString(" " + fp)
		}
	}
	// Metis vNext: inject non-sensitive verified sources from dot_sources
	// so official channels/calendars/chats (e.g. university program channels) are not dropped as generic noise.
	if srcs, err := s.ListSourcesForFilter(ctx, userID); err == nil && len(srcs) > 0 {
		var parts []string
		for _, src := range srcs {
			if len(parts) >= 12 {
				break
			}
			label := strings.TrimSpace(src.Title)
			if label == "" {
				label = strings.TrimSpace(src.Locator)
			}
			if label == "" {
				continue
			}
			if w := strings.TrimSpace(src.WhatLivesHere); w != "" {
				label += " (" + clip(w, 60) + ")"
			}
			parts = append(parts, clip(label, 90))
		}
		if len(parts) > 0 {
			b.WriteString(" Важные источники: " + strings.Join(parts, "; ") + ".")
		}
	}
	rows, err := s.d.DB.Query(ctx, `SELECT title FROM dot_watch_items WHERE user_id = ? AND kind = ? AND status IN (?, ?) ORDER BY updated_at DESC LIMIT 15`,
		userID, KindCase, StatusActive, StatusFired)
	if err == nil {
		var titles []string
		for rows.Next() {
			var t string
			if rows.Scan(&t) == nil && strings.TrimSpace(t) != "" {
				titles = append(titles, clip(t, 80))
			}
		}
		rows.Close()
		if len(titles) > 0 {
			b.WriteString(" Его дела: " + strings.Join(titles, "; ") + ".")
		}
	}
	return b.String()
}

// FilterArmReport is one arm of the filter over a period: what came, what went on, what reached the feed.
type FilterArmReport struct {
	Arm    string `json:"arm"`
	Model  string `json:"model"`
	Events int    `json:"events"`
	Passed int    `json:"passed"`
	Failed int    `json:"failed"` // the filter did not judge: passed fail-open
	// Counts are per event, including every member of a failed batch.
	// Emit a closed set of codes. Error strings can contain message bodies.
	FailureKinds  map[string]int  `json:"failureKinds,omitempty"`
	ModelEvents   map[string]int  `json:"modelEvents,omitempty"`
	BatchCoverage []BatchCoverage `json:"batchCoverage,omitempty"`
	BatchResults  []BatchResult   `json:"batchResults,omitempty"`
	Cards         int             `json:"cards"` // of the passed, the ones whose sorting put a card in the feed
	Dislikes      *int            `json:"dislikes"`
	CostUSD       float64         `json:"costUsd"`
	MedianMs      int64           `json:"medianMs"`
	Via           []string        `json:"via,omitempty"`
}

// FilterReport sums the filter's verdicts of the person's runs since a time, by arm (chat, A, B, addressed).
func (s *Service) FilterReport(ctx context.Context, userID string, since time.Time) ([]FilterArmReport, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT r.filter_verdict,r.status,COALESCE(r.report_outcome,''),COALESCE(receipt.card_hidden,-1),
		r.id,r.watch_item_id,COALESCE(r.skip_reason,''),
		(SELECT COUNT(*) FROM dot_messages m WHERE m.user_id = r.user_id AND r.conversation_id <> '' AND m.worker_chat_id = r.conversation_id)
		FROM dot_worker_runs r LEFT JOIN dot_messages receipt ON receipt.id=substr(r.report_outcome,6)
			AND substr(r.report_outcome,1,5)='card:' AND receipt.user_id=r.user_id AND receipt.role=?
		WHERE r.user_id = ? AND r.created_at >= ? AND r.filter_verdict IS NOT NULL`, RoleDot, userID, store.Ms(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]*FilterArmReport{}
	ms := map[string][]int64{}
	vias := map[string]map[string]bool{}
	batches := map[string]*observedBatch{}
	receipts := map[string]*BatchResult{}
	traces := map[string]queueTrace{}
	for rows.Next() {
		var raw, status, outcome string
		var id, watch, skip string
		var cards, hidden int
		if err := rows.Scan(&raw, &status, &outcome, &hidden, &id, &watch, &skip, &cards); err != nil {
			return nil, err
		}
		var v FilterVerdict
		if json.Unmarshal([]byte(raw), &v) != nil {
			continue
		}
		arm := v.Arm
		if v.Rule != "" {
			arm = v.Rule
		}
		r := by[arm]
		if r == nil {
			r = &FilterArmReport{Arm: arm, Model: v.Model}
			by[arm] = r
			vias[arm] = map[string]bool{}
		}
		r.Events++
		if v.Passed {
			r.Passed++
			if cards > 0 {
				r.Cards++
			}
		}
		r.countFilterDecision(v)
		var counts *BatchResult
		if v.Rule == "batch" {
			counts = observeBatchResult(receipts, v, status, outcome, hidden)
			if v.BatchID != "" {
				observeBatch(batches, v)
			}
		}
		if v.Passed {
			traces[id] = queueTrace{batch: v.BatchID, watch: watch, segment: v.Segment, status: status, outcome: outcome, skip: skip, hidden: hidden, counts: counts}
		}
		r.CostUSD += v.CostUSD
		if v.Ms > 0 {
			ms[arm] = append(ms[arm], v.Ms)
		}
		if v.Via != "" {
			vias[arm][v.Via] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if batch := by["batch"]; batch != nil {
		summarizeSharedReceipts(traces)
		batch.BatchCoverage = summarizeBatches(batches)
		for _, result := range receipts {
			batch.BatchResults = append(batch.BatchResults, *result)
		}
		slices.SortFunc(batch.BatchResults, func(a, b BatchResult) int {
			if a.Input != b.Input {
				return strings.Compare(a.Input, b.Input)
			}
			if a.ScopedQueue != b.ScopedQueue {
				if a.ScopedQueue {
					return 1
				}
				return -1
			}
			return strings.Compare(a.Reason, b.Reason)
		})
	}
	out := make([]FilterArmReport, 0, len(by))
	for _, arm := range []string{dotsignal.ArmChat, dotsignal.ArmA, dotsignal.ArmB, "batch", "addressed", "case", "own", "off"} {
		r := by[arm]
		if r == nil {
			continue
		}
		if l := ms[arm]; len(l) > 0 {
			slices.Sort(l)
			r.MedianMs = l[len(l)/2]
		}
		for v := range vias[arm] {
			r.Via = append(r.Via, v)
		}
		slices.Sort(r.Via)
		out = append(out, *r)
	}
	return out, nil
}

// filterHub is the verdict's machine when the hub judged itself.
const filterHub = "hub"

// answeredBy notes the model that answered: a stand-in when the picked one did not.
func (v *FilterVerdict) answeredBy(ans dotsignal.Answer) {
	if ans.Model != "" {
		v.Model, v.Think = ans.Model, ans.Think
	}
}

// timeForMachine says whether at least half of the filter's time is left.
func timeForMachine(ctx context.Context) bool {
	d, ok := ctx.Deadline()
	return !ok || time.Until(d) >= filterCallMax/2
}

// judgeOnHub asks OpenRouter from the hub: the event's text is in the bus or the event is its facts.
// The model that does not answer is replaced by the next of its chain.
func (s *Service) judgeOnHub(ctx context.Context, v FilterVerdict, eventType, about, text, read string) FilterVerdict {
	key := s.d.FilterKey
	m := dotsignal.Machine{NoSubscription: true, Key: func(context.Context) (string, error) { return key, nil }}
	ans, err := dotsignal.FirstAnswer(ctx, dotsignal.Chain(v.Model, v.Think, dotsignal.Private(eventType)), func(ctx context.Context, c dotsignal.Choice) (dotsignal.Answer, error) {
		return dotsignal.Judge(ctx, m.Ask, c.Model, c.Think, about, text)
	})
	v.Machine, v.Read, v.Ms, v.CostUSD, v.Via = filterHub, read, ans.Ms, ans.CostUSD, ans.Via
	v.TokensIn, v.TokensOut = ans.TokensIn, ans.TokensOut
	if err != nil {
		v.Error = clip(err.Error(), 300)
		return v
	}
	v.answeredBy(ans)
	v.P = ans.P
	return v
}

// eventText is the text of a message in the bus, when its connector puts it there.
func eventText(facts map[string]string) string {
	for _, k := range []string{"text", "body"} {
		if t := strings.TrimSpace(facts[k]); t != "" {
			return t
		}
	}
	return ""
}

// filterPrevious is how many messages before one of a chat the filter reads with it.
const filterPrevious = 5

// hubFilterText is the text the hub can judge itself: an event of a connection by what it says of itself; a chat
// message when the bus carries its text, with the few messages of the chat before it. false: only the machine has it.
func (s *Service) hubFilterText(ctx context.Context, userID string, e BusDeltaContext) (string, string, bool) {
	if e.Type != "chat.message" {
		return dotsignal.EventText(e.Source, e.Type, e.Actor, e.Summary, e.Ext, e.URL, e.Facts), "facts", true
	}
	text := eventText(e.Facts)
	if text == "" {
		text = s.eventContent(ctx, userID, e.EventID)
	}
	if text == "" {
		return "", "", false
	}
	lines := s.previousLines(ctx, userID, e)
	var b strings.Builder
	b.WriteString("Оцени последнее сообщение; предыдущие — его контекст.\n")
	if title := strings.TrimSpace(e.Facts["title"]); title != "" {
		b.WriteString("Чат: " + title + "\n")
	}
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	b.WriteString(e.At + " " + e.Actor + ": " + clip(text, 2000) + "\n")
	return b.String(), "bus", true
}

// skipFiltered marks a run the filter left out as skipped.
func (s *Service) skipFiltered(ctx context.Context, id string) bool {
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, skip_reason = ?, finished_at = ? WHERE id = ? AND status = ?`,
		RunSkipped, filterSkipReason, store.Ms(s.d.Now()), id, RunQueued); err != nil {
		s.d.Log.Warn("dot filter: run not skipped", "run", id, "error", err)
		return false
	}
	return true
}

// ownActor: the event's author is the person themselves — their login in a tracker is their e-mail or its name part.
func (s *Service) ownActor(ctx context.Context, userID, actor string) bool {
	actor = strings.ToLower(strings.TrimSpace(actor))
	if actor == "" {
		return false
	}
	var name, email string
	_ = s.d.DB.QueryRow(ctx, `SELECT COALESCE(name, ''), COALESCE(email, '') FROM users WHERE id = ?`, userID).Scan(&name, &email)
	email = strings.ToLower(strings.TrimSpace(email))
	local, _, _ := strings.Cut(email, "@")
	return actor == email || local != "" && actor == local || strings.EqualFold(strings.TrimSpace(name), actor)
}

const (
	// filterRetries is how many failed calls an event not addressed to the person waits through.
	filterRetries = 6
	// filterPauseAfter failures in a row stop the calls for filterPause.
	filterPauseAfter = 10
	filterPause      = 10 * time.Minute
)

// filterBackoff is the wait before the retry-th call: 1, 2, 4, 8, 16 minutes.
func filterBackoff(retry int) time.Duration {
	return time.Minute << (retry - 1)
}

func (s *Service) noteFilterFailure() {
	if s.filterFails.Add(1) >= filterPauseAfter {
		s.filterFails.Store(0)
		s.filterPauseUntil.Store(store.Ms(s.d.Now().Add(filterPause)))
		s.d.Log.Warn("dot filter: paused after failures in a row", "pause", filterPause)
	}
}

// deferFilter leaves a run in the queue to be judged at retryAt.
func (s *Service) deferFilter(ctx context.Context, runID string, retry int, retryAt int64, why string) {
	s.saveFilterVerdict(ctx, runID, FilterVerdict{Retry: retry, RetryAt: retryAt, Error: clip(why, 300)})
}

// filterRetryOf is how many calls failed for the run so far.
func filterRetryOf(ctx context.Context, s *Service, runID string) int {
	var raw sql.NullString
	if s.d.DB.QueryRow(ctx, `SELECT filter_verdict FROM dot_worker_runs WHERE id = ?`, runID).Scan(&raw) != nil || !raw.Valid {
		return 0
	}
	var p struct {
		Retry int `json:"retry"`
	}
	_ = json.Unmarshal([]byte(raw.String), &p)
	return p.Retry
}

// eventContent is the sealed text of an event, when the bus keeps it.
func (s *Service) eventContent(ctx context.Context, owner, eventID string) string {
	if s.d.EventContent == nil || eventID == "" {
		return ""
	}
	text, err := s.d.EventContent(ctx, owner, eventID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(text)
}

// contentWait is how long after a message the filter waits for its attachments to be read (HRN-2035/2044): the
// connector sends the event after up to 45 s; content=pending means the reading goes on.
const contentWait = 2 * time.Minute

// contentPendingUntil is when the filter judges a message whose attachments are still being read; 0: now.
func contentPendingUntil(e BusDeltaContext) int64 {
	if !strings.Contains(strings.ToLower(e.Facts["content"]), "pending") || e.At == "" {
		return 0
	}
	at, err := time.Parse(time.RFC3339, e.At)
	if err != nil {
		return 0
	}
	return store.Ms(at.Add(contentWait))
}

// previousLines are the few messages of a chat before an event, as the bus keeps them: its context.
func (s *Service) previousLines(ctx context.Context, userID string, e BusDeltaContext) []string {
	if e.Thread == "" || e.At == "" {
		return nil
	}
	at, err := time.Parse(time.RFC3339, e.At)
	if err != nil {
		return nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, COALESCE(actor, ''), at, COALESCE(facts, '') FROM bus_events
		WHERE owner_id = ? AND thread = ? AND type = ? AND source = ? AND connection = ? AND machine_id = ?
		AND at < ? ORDER BY at DESC, seq DESC LIMIT ?`,
		userID, e.Thread, "chat.message", e.Source, e.Connection, e.MachineID, store.Ms(at), filterPrevious)
	if err != nil {
		return nil
	}
	type row struct {
		id, actor, facts string
		ms               int64
	}
	var all []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.id, &r.actor, &r.ms, &r.facts) == nil {
			all = append(all, r)
		}
	}
	rows.Close()
	var lines []string
	for _, r := range all {
		var f map[string]string
		_ = json.Unmarshal([]byte(r.facts), &f)
		t := eventText(f)
		if t == "" {
			t = s.eventContent(ctx, userID, r.id)
		}
		if t != "" {
			lines = append([]string{time.UnixMilli(r.ms).UTC().Format(time.RFC3339) + " " + r.actor + ": " + clip(t, 600)}, lines...)
		}
	}
	return lines
}
