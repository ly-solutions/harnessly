package dot

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/orbatch"
)

// Batches of a chat (Sergey's «combo»). A message of a group not addressed to the person does not go to the
// filter alone: it is parked, and the messages of the same chat gather until the chat is quiet for a while, the
// first of them is old enough or there are many. Then the cheap model reads the batch at once and cuts it into
// segments — topics, wherever their messages are — each with p and a route (an open case, the chat's live sorting, a
// new sorting). Each passing segment becomes one sorting of its messages; the others are skipped. Never across chats.
// What is addressed to the person, their own messages and events of open cases do not wait: the rules let them by.
// Muted chats gather longer and are read by a cheaper model.

type batchShape struct {
	quiet, window time.Duration
	max           int
}

var (
	chatBatch  = batchShape{quiet: 3 * time.Minute, window: 10 * time.Minute, max: 20}
	mutedBatch = batchShape{quiet: 15 * time.Minute, window: 45 * time.Minute, max: 40}
)

// parked is the verdict of a message waiting for its batch.
type parked struct {
	Parked  string `json:"parked"` // the batch's key: muted|thread
	Retry   int    `json:"retry,omitempty"`
	RetryAt int64  `json:"retryAt,omitempty"`
	At      int64  `json:"at"` // when it came (Unix ms)
}

func batchKeyOf(e BusDeltaContext) string {
	kind := "chat"
	if strings.EqualFold(e.Facts["muted"], "true") {
		kind = "muted"
	}
	return kind + "|" + localSubjectKey(e)
}

// parkForBatch leaves a message to its chat's batch.
func (s *Service) parkForBatch(ctx context.Context, r WorkerRun, e BusDeltaContext) {
	at := r.CreatedAt
	if at == 0 {
		at = store.Ms(s.d.Now())
	}
	raw, _ := json.Marshal(parked{Parked: batchKeyOf(e), At: at})
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND status = ?`, string(raw), r.ID, RunQueued); err != nil {
		s.d.Log.Warn("dot batch: message not parked", "run", r.ID, "error", err)
	}
}

type batchItem struct {
	run     WorkerRun
	e       BusDeltaContext
	verdict string // the parked verdict, for the claim
	at      int64
	retry   int
}

// readyBatches are the batches of parked messages whose time came, claimed by this dispatch.
func (s *Service) readyBatches(ctx context.Context) [][]batchItem {
	rows, err := s.d.DB.Query(ctx, `SELECT id,user_id,trigger_kind,source_kind,safety_mode,dedupe_key,prompt_context,watch_item_id,created_at,machine_id,
		COALESCE(error,''), filter_verdict FROM dot_worker_runs WHERE status = ? AND trigger_kind = ? AND filter_verdict LIKE '{"parked":%'
		ORDER BY created_at, id LIMIT 2000`, RunQueued, TriggerDelta)
	if err != nil {
		return nil
	}
	type groupKey struct{ owner, parked, safety, audience string }
	groups := map[groupKey][]batchItem{}
	var keys []groupKey
	for rows.Next() {
		var it batchItem
		r := &it.run
		if rows.Scan(&r.ID, &r.UserID, &r.TriggerKind, &r.SourceKind, &r.SafetyMode, &r.DedupeKey, &r.PromptContext, &r.WatchItemID, &r.CreatedAt,
			&r.MachineID, &r.Error, &it.verdict) != nil {
			continue
		}
		var p parked
		if json.Unmarshal([]byte(it.verdict), &p) != nil || json.Unmarshal([]byte(r.PromptContext), &it.e) != nil {
			continue
		}
		if p.RetryAt > store.Ms(s.d.Now()) {
			continue
		}
		it.retry = p.Retry
		it.at = p.At
		// One person, one chat, one trust: never a batch across them.
		// Older parked records only have a room number. Derive the
		// connection and machine from the original event at claim time.
		k := groupKey{r.UserID, p.Parked, r.SafetyMode, joinKey(it.e)}
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], it)
	}
	rows.Close()
	now := store.Ms(s.d.Now())
	var ready [][]batchItem
	for _, k := range keys {
		items := groups[k]
		shape := chatBatch
		if strings.HasPrefix(k.parked, "muted|") {
			shape = mutedBatch
		}
		first, last := items[0].at, items[len(items)-1].at
		reading := false
		for _, it := range items {
			if until := contentPendingUntil(it.e); until > now {
				reading = true // an attachment is still being read: the batch waits for its text
			}
		}
		if reading && len(items) < shape.max {
			continue
		}
		if len(items) < shape.max && now-first < shape.window.Milliseconds() && now-last < shape.quiet.Milliseconds() {
			continue
		}
		if len(items) > shape.max {
			items = items[:shape.max]
		}
		var mine []batchItem
		for _, it := range items {
			claim, _ := json.Marshal(map[string]int64{"pending": now, "retry": int64(it.retry)})
			res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND status = ? AND filter_verdict = ?`,
				string(claim), it.run.ID, RunQueued, it.verdict)
			if err != nil {
				continue
			}
			if n, _ := res.RowsAffected(); n == 1 {
				mine = append(mine, it)
			}
		}
		if len(mine) > 0 {
			ready = append(ready, mine)
		}
	}
	return ready
}

// judgeBatches cuts the ready batches and gives the sortings that go on: one per passing segment.
func (s *Service) judgeBatches(ctx context.Context, cfgs map[string]FilterConfig) []WorkerRun {
	out := s.pollMuted(ctx, cfgs)
	batches := s.readyBatches(ctx)
	if len(batches) == 0 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, filterParallel)
	for _, b := range batches {
		userID := b[0].run.UserID
		mu.Lock()
		if _, ok := cfgs[userID]; !ok {
			cfgs[userID] = s.FilterConfigForUser(ctx, userID)
		}
		cfg := cfgs[userID]
		mu.Unlock()
		wg.Add(1)
		slots <- struct{}{}
		go func(b []batchItem) {
			defer func() { <-slots; wg.Done() }()
			runs := s.judgeBatch(context.WithoutCancel(ctx), b, cfg)
			mu.Lock()
			out = append(out, runs...)
			mu.Unlock()
		}(b)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

func (s *Service) judgeBatch(ctx context.Context, items []batchItem, cfg FilterConfig) []WorkerRun {
	userID, first := items[0].run.UserID, items[0].e
	muted := strings.EqualFold(first.Facts["muted"], "true")
	model := cfg.BatchModel
	if muted {
		model = cfg.MutedModel
	}
	cases := s.openCaseOptions(ctx, userID)
	var live []dotsignal.Option
	if lv, ok := s.liveRunFor(ctx, items[0].run, first); ok {
		live = []dotsignal.Option{{ID: lv.ID, Title: liveTitle(lv)}}
	}
	about := s.filterAbout(ctx, userID)
	if muted && s.submitMuted(ctx, items, model, about, cases, live) {
		return nil // OpenRouter's batch answers later: pollMuted
	}
	ans, err := s.askBatch(ctx, items, model, about, cases, live)
	return s.applyBatch(ctx, items, cfg, model, ans, err)
}

// applyBatch acts on the answer about a batch: skips the topics under the threshold, makes one sorting of each other.
func (s *Service) applyBatch(ctx context.Context, items []batchItem, cfg FilterConfig, model string, ans batchAnswer, err string) []WorkerRun {
	userID, first := items[0].run.UserID, items[0].e
	if err == "" && ans.Model != "" {
		model = ans.Model // a stand-in may have answered (HRN-2111)
	}
	batchID := items[0].run.ID
	byExt := map[string]int{}
	for i, it := range items {
		byExt[it.e.Ext] = i
	}
	v := FilterVerdict{Rule: "batch", Arm: dotsignal.ArmChat, Model: model, Prompt: dotsignal.PromptVersion(), Threshold: cfg.ThresholdFor(first.Source), ScopedQueue: true}
	v.Ms, v.Via, v.Read, v.Machine = ans.Ms, ans.Via, ans.Read, ans.machine
	// One call for the whole batch: one row of spend, by the batch and its attempt.
	if ans.CostUSD > 0 || ans.TokensIn > 0 {
		s.noted(s.RecordCost(ctx, CostEntry{ID: costFiltPref + "batch:" + batchID + ":" + strconv.Itoa(filterRetryOf(ctx, s, batchID)), UserID: userID,
			RunID: batchID, Stage: StageFilter, Arm: dotsignal.ArmChat, Model: model, Via: ans.Via,
			TokensIn: ans.TokensIn, TokensOut: ans.TokensOut, CostUSD: ans.CostUSD}))
	}
	if err == "" {
		s.filterFails.Store(0)
	} else {
		s.noteFilterFailure()
		retry := filterRetryOf(ctx, s, items[0].run.ID) + 1
		if retry < filterRetries {
			for _, it := range items {
				// Back to the batch, judged again later; nothing is let through unjudged yet.
				raw, _ := json.Marshal(parked{Parked: batchKeyOf(it.e), At: it.at, Retry: retry, RetryAt: store.Ms(s.d.Now().Add(filterBackoff(retry)))})
				s.noted(s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND status = ?`, string(raw), it.run.ID, RunQueued))
			}
			return nil
		}
		// Every retry failed: one segment of everything, let through, so nothing is lost.
		ids := make([]string, len(items))
		for i, it := range items {
			ids[i] = it.e.Ext
		}
		ans.Segments = []dotsignal.Segment{{IDs: ids, P: 1, Route: dotsignal.RouteNew, Why: "фильтр не ответил"}}
		v.Error = clip(err, 300)
	}
	var out []WorkerRun
	for n, sg := range ans.Segments {
		var members []batchItem
		for _, id := range sg.IDs {
			if i, ok := byExt[id]; ok {
				members = append(members, items[i])
			}
		}
		if len(members) == 0 {
			continue
		}
		sv := v
		switch sg.Fallback {
		case dotsignal.OmittedMessage, dotsignal.InvalidProbability, dotsignal.MissingInput:
			sv.Fallback = sg.Fallback
		}
		sv.P, sv.Segment, sv.Route, sv.BatchID, sv.Size, sv.Why = sg.P, n+1, sg.Route, batchID, len(items), sg.Why
		sv.Passed = sg.P >= sv.Threshold
		if n == 0 {
			sv.CostUSD = ans.CostUSD
		}
		if !sv.Passed {
			for i, m := range members {
				s.saveFilterVerdict(ctx, m.run.ID, onlyFirstPays(sv, i))
				s.skipFiltered(ctx, m.run.ID)
			}
			continue
		}
		// Persist each admission separately. A short same-topic continuation
		// can later carry a tracked link to its leader's report.
		for i, m := range members {
			e := m.e
			e.Segment = batchID + "/" + strconv.Itoa(sv.Segment)
			e.Route = sv.Route
			e.CaseHint, _ = strings.CutPrefix(sv.Route, "case:")
			if !strings.HasPrefix(sv.Route, "case:") {
				e.CaseHint = ""
			}
			watch := m.run.WatchItemID
			if watch == "" {
				if ids := s.segmentCases(ctx, m.run.UserID, []BusDeltaContext{e}, e.CaseHint); len(ids) > 0 {
					watch = ids[0]
				}
			}
			raw, _ := json.Marshal(e)
			verdict, _ := json.Marshal(onlyFirstPays(sv, i))
			res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET prompt_context=?,watch_item_id=?,filter_verdict=?,accepted_as=? WHERE id=? AND status=? AND COALESCE(accepted_as,'')=''`, string(raw), watch, string(verdict), acceptedAs(sv), m.run.ID, RunQueued)
			if err != nil {
				s.d.Log.Warn("dot: segment member not saved", "run", m.run.ID, "error", err)
				continue
			}
			if n, _ := res.RowsAffected(); n == 1 {
				m.run.PromptContext = string(raw)
				m.run.WatchItemID = watch
				out = append(out, m.run)
			}
		}
	}
	return out
}

// A segment classifier can suggest a case for further reading. Only the
// evidence in this member of the segment can bind its report to a case.
func (s *Service) segmentCases(ctx context.Context, userID string, msgs []BusDeltaContext, _ string) []string {
	return s.RouteSegment(ctx, userID, msgs).CaseIDs
}

// openCaseOptions are the person's open cases the model may route a segment to.
func (s *Service) openCaseOptions(ctx context.Context, userID string) []dotsignal.Option {
	rows, err := s.d.DB.Query(ctx, `SELECT id, title FROM dot_watch_items WHERE user_id = ? AND kind = ? AND status IN (?, ?) ORDER BY updated_at DESC LIMIT 15`,
		userID, KindCase, StatusActive, StatusFired)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []dotsignal.Option
	for rows.Next() {
		var o dotsignal.Option
		if rows.Scan(&o.ID, &o.Title) == nil {
			out = append(out, o)
		}
	}
	return out
}

func liveTitle(live WorkerRun) string {
	var e BusDeltaContext
	_ = json.Unmarshal([]byte(live.PromptContext), &e)
	if t := strings.TrimSpace(e.Summary); t != "" {
		return clip(t, 200)
	}
	if t := eventText(e.Facts); t != "" {
		return clip(t, 200)
	}
	return "разбор сообщений этого чата"
}

type batchAnswer struct {
	dotsignal.Answer
	machine string
}

// askBatch asks the model on the hub when it has the texts, else a machine of the person.
func (s *Service) askBatch(ctx context.Context, items []batchItem, model, about string, cases, live []dotsignal.Option) (batchAnswer, string) {
	cctx, cancel := context.WithTimeout(ctx, filterCallMax)
	defer cancel()
	userID, machine := items[0].run.UserID, ""
	if s.d.Links != nil {
		machine = s.connectedMachineFor(ctx, userID, strings.TrimSpace(items[0].e.MachineID))
	}
	if s.d.FilterKey != "" {
		msgs := make([]dotsignal.BatchMessage, 0, len(items))
		for _, it := range items {
			text := eventText(it.e.Facts)
			if text == "" {
				text = s.eventContent(ctx, userID, it.e.EventID)
			}
			if text == "" {
				msgs = nil
				break
			}
			msgs = append(msgs, dotsignal.BatchMessage{ID: it.e.Ext, At: it.e.At, Actor: it.e.Actor, Text: text})
		}
		if msgs != nil {
			key := s.d.FilterKey
			m := dotsignal.Machine{NoSubscription: true, Key: func(context.Context) (string, error) { return key, nil }}
			chat := strings.TrimSpace(items[0].e.Facts["title"])
			lines := s.previousLines(ctx, userID, items[0].e)
			ans, err := dotsignal.FirstAnswer(cctx, dotsignal.Chain(model, false, true), func(ctx context.Context, c dotsignal.Choice) (dotsignal.Answer, error) {
				return dotsignal.JudgeBatch(ctx, m.Ask, c.Model, c.Think, about, chat, lines, msgs, cases, live)
			})
			ans.Read = "bus"
			if err == nil {
				return batchAnswer{ans, filterHub}, ""
			}
			if machine == "" || !timeForMachine(cctx) {
				return batchAnswer{ans, filterHub}, err.Error()
			}
		}
	}
	if machine == "" {
		return batchAnswer{}, "no machine"
	}
	batch := make([]json.RawMessage, len(items))
	for i, it := range items {
		batch[i], _ = json.Marshal(it.e)
	}
	req, _ := json.Marshal(dotsignal.Request{Model: model, About: about, Event: batch[len(batch)-1], Batch: batch, Cases: cases, Live: live})
	raw, err := s.d.Links.Do(cctx, machine, hubproto.OpRoutineGate, hubproto.GateCall{
		RunID: items[0].run.ID, Command: filterCommand, TimeoutSec: filterGateSec, State: string(req)}, filterCallMax)
	if err != nil {
		return batchAnswer{machine: machine}, clip(err.Error(), 300)
	}
	var gate hubproto.GateAnswer
	var ans dotsignal.Answer
	if json.Unmarshal(raw, &gate) != nil || gate.ExitCode != 0 || json.Unmarshal([]byte(strings.TrimSpace(gate.Stdout)), &ans) != nil {
		return batchAnswer{machine: machine}, clip(strings.TrimSpace("filter did not answer: "+gate.Stderr), 300)
	}
	if ans.Error != "" {
		return batchAnswer{ans, machine}, ans.Error
	}
	return batchAnswer{ans, machine}, ""
}

// onlyFirstPays keeps the batch's cost on one verdict: the report sums verdicts.
func onlyFirstPays(v FilterVerdict, i int) FilterVerdict {
	if i > 0 {
		v.CostUSD = 0
	}
	return v
}

// Muted chats through OpenRouter's Batch API: half the price, the answer in minutes. A muted batch the hub
// has the texts of is sent as a batch and its messages wait with an orbatch verdict; each tick asks for it. When it
// does not come back in mutedBatchWait (or fails), the same request goes as a call.

// mutedBatchWait is how long a muted batch waits for OpenRouter's batch before the call.
const mutedBatchWait = 15 * time.Minute

// orWait is the verdict of a message waiting for OpenRouter's batch.
type orWait struct {
	ORBatch   string `json:"orbatch"`
	Retry     int    `json:"retry,omitempty"`
	Submitted int64  `json:"submitted"`
	Key       string `json:"key"`
	At        int64  `json:"at"`
	Model     string `json:"model"`
}

func (s *Service) orClient() orbatch.Client {
	key := s.d.FilterKey
	return orbatch.Client{BaseURL: dotsignal.OpenRouterURL, Key: func(context.Context) (string, error) { return key, nil }}
}

// hubBatchMessages are the batch's messages with the texts the bus keeps; nil when the hub lacks one.
func (s *Service) hubBatchMessages(ctx context.Context, items []batchItem) []dotsignal.BatchMessage {
	msgs := make([]dotsignal.BatchMessage, 0, len(items))
	for _, it := range items {
		text := eventText(it.e.Facts)
		if text == "" {
			text = s.eventContent(ctx, it.run.UserID, it.e.EventID)
		}
		if text == "" {
			return nil
		}
		msgs = append(msgs, dotsignal.BatchMessage{ID: it.e.Ext, At: it.e.At, Actor: it.e.Actor, Text: text})
	}
	return msgs
}

// submitMuted sends a muted batch to OpenRouter's Batch API; false: it goes as a call now.
func (s *Service) submitMuted(ctx context.Context, items []batchItem, model, about string, cases, live []dotsignal.Option) bool {
	if s.d.FilterKey == "" {
		return false
	}
	msgs := s.hubBatchMessages(ctx, items)
	if msgs == nil {
		return false
	}
	userID := items[0].run.UserID
	system, prompt := dotsignal.SegmentPrompt(about, strings.TrimSpace(items[0].e.Facts["title"]), s.previousLines(ctx, userID, items[0].e), msgs, cases, live)
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id, err := s.orClient().Submit(cctx, model, orbatch.ChatCompletions, []orbatch.Request{
		{CustomID: items[0].run.ID, Body: dotsignal.ChatBody(model, false, system, prompt)}})
	if err != nil {
		s.d.Log.Warn("dot batch: OpenRouter batch not sent, a call instead", "error", err)
		return false
	}
	now := store.Ms(s.d.Now())
	for _, it := range items {
		raw, _ := json.Marshal(orWait{ORBatch: id, Retry: it.retry, Submitted: now, Key: batchKeyOf(it.e), At: it.at, Model: model})
		s.noted(s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND status = ?`, string(raw), it.run.ID, RunQueued))
	}
	return true
}

// pollMuted takes the muted batches whose OpenRouter batch came back, or waited too long.
func (s *Service) pollMuted(ctx context.Context, cfgs map[string]FilterConfig) []WorkerRun {
	rows, err := s.d.DB.Query(ctx, `SELECT id,user_id,trigger_kind,source_kind,safety_mode,dedupe_key,prompt_context,watch_item_id,created_at,machine_id,
		COALESCE(error,''), filter_verdict FROM dot_worker_runs WHERE status = ? AND trigger_kind = ? AND filter_verdict LIKE '{"orbatch":%'
		ORDER BY created_at, id LIMIT 2000`, RunQueued, TriggerDelta)
	if err != nil {
		return nil
	}
	type group struct {
		wait  orWait
		items []batchItem
	}
	groups := map[string]*group{}
	var order []string
	for rows.Next() {
		var it batchItem
		r := &it.run
		if rows.Scan(&r.ID, &r.UserID, &r.TriggerKind, &r.SourceKind, &r.SafetyMode, &r.DedupeKey, &r.PromptContext, &r.WatchItemID, &r.CreatedAt,
			&r.MachineID, &r.Error, &it.verdict) != nil {
			continue
		}
		var w orWait
		if json.Unmarshal([]byte(it.verdict), &w) != nil || json.Unmarshal([]byte(r.PromptContext), &it.e) != nil {
			continue
		}
		it.retry = w.Retry
		it.at = w.At
		g := groups[w.ORBatch]
		if g == nil {
			g = &group{wait: w}
			groups[w.ORBatch] = g
			order = append(order, w.ORBatch)
		}
		g.items = append(g.items, it)
	}
	rows.Close()
	var out []WorkerRun
	now := s.d.Now()
	for _, id := range order {
		g := groups[id]
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		b, err := s.orClient().Get(cctx, id)
		cancel()
		late := now.Sub(time.UnixMilli(g.wait.Submitted)) > mutedBatchWait
		if (err != nil || !b.Done()) && !late {
			continue
		}
		items := s.claimWaiting(ctx, g.items)
		if len(items) == 0 {
			continue
		}
		userID := items[0].run.UserID
		if _, ok := cfgs[userID]; !ok {
			cfgs[userID] = s.FilterConfigForUser(ctx, userID)
		}
		cases := s.openCaseOptions(ctx, userID)
		var live []dotsignal.Option
		if lv, ok := s.liveRunFor(ctx, items[0].run, items[0].e); ok {
			live = []dotsignal.Option{{ID: lv.ID, Title: liveTitle(lv)}}
		}
		if err == nil && b.Status == orbatch.Completed {
			ans, aerr := s.mutedAnswer(ctx, id, items, b, cases, live)
			if aerr == "" {
				out = append(out, s.applyBatch(ctx, items, cfgs[userID], g.wait.Model, ans, "")...)
				continue
			}
			s.d.Log.Warn("dot batch: OpenRouter batch unreadable, a call instead", "batch", id, "error", aerr)
		}
		if late && (err != nil || !b.Done()) {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_ = s.orClient().Cancel(cctx, id) // not to pay twice where the provider lets it go
			cancel()
		}
		// Failed, expired or late: the same request as a call.
		ans, aerr := s.askBatch(ctx, items, g.wait.Model, s.filterAbout(ctx, userID), cases, live)
		out = append(out, s.applyBatch(ctx, items, cfgs[userID], g.wait.Model, ans, aerr)...)
	}
	return out
}

// claimWaiting takes the messages of a returned batch for this dispatch.
func (s *Service) claimWaiting(ctx context.Context, items []batchItem) []batchItem {
	var mine []batchItem
	for _, it := range items {
		claim, _ := json.Marshal(map[string]int64{"pending": store.Ms(s.d.Now()), "retry": int64(it.retry)})
		res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ? AND status = ? AND filter_verdict = ?`,
			string(claim), it.run.ID, RunQueued, it.verdict)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 1 {
			mine = append(mine, it)
		}
	}
	return mine
}

// mutedAnswer reads OpenRouter's batch answer about a muted batch.
func (s *Service) mutedAnswer(ctx context.Context, id string, items []batchItem, b orbatch.Batch, cases, live []dotsignal.Option) (batchAnswer, string) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := s.orClient().Results(cctx, id)
	if err != nil {
		return batchAnswer{}, err.Error()
	}
	r, ok := res[items[0].run.ID]
	if !ok {
		// The first message's run named the request; a claim may have missed it: any answer of the batch is this one.
		for _, x := range res {
			r, ok = x, true
		}
	}
	if !ok {
		return batchAnswer{}, "no answer in the batch"
	}
	text, err := r.Text()
	if err != nil {
		return batchAnswer{}, err.Error()
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.e.Ext
	}
	segs, err := dotsignal.ParseSegments(text, ids, cases, live)
	if err != nil {
		return batchAnswer{}, err.Error()
	}
	ans := batchAnswer{machine: filterHub}
	ans.Segments, ans.Via, ans.Read = segs, "openrouter-batch", "bus"
	ans.CostUSD, ans.TokensIn, ans.TokensOut = b.Usage.Cost, b.Usage.PromptTokens, b.Usage.CompletionTokens
	return ans, ""
}
