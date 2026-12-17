package dot

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

const replayTimeout = 2 * time.Minute

// Live work goes first. A queue that never empties must not hold a replay for good: after this wait it
// takes one read-only worker beside the live ones.
const replayPatience = 15 * time.Minute

// A slow machine starting a replay must not stop the live timer or its dispatch pass.
func (s *Service) runReplayPass(ctx context.Context) {
	if s.d.Bus == nil || !s.replayPass.CompareAndSwap(false, true) {
		return
	}
	safego.Go("dot replay", func() {
		defer s.replayPass.Store(false)
		if err := s.tickReplay(ctx); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("dot replay pass failed", "error", err)
		}
	})
}

func (s *Service) tickReplay(ctx context.Context) error {
	now := s.d.Now()
	expired, err := scanReplay(s.d.DB.QueryRow(ctx, `SELECT `+replaySelect+` FROM dot_replays
		WHERE status=? AND deadline<=? ORDER BY deadline LIMIT 1`, RunRunning, store.Ms(now)))
	if err == nil {
		return s.finishReplay(ctx, expired, WorkerReport{Error: "Время ожидания ответа модели истекло"})
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var running int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_replays WHERE status=?`, RunRunning).Scan(&running); err != nil || running > 0 {
		return err
	}
	r, machine, err := s.pickReplay(ctx, now)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if now.Sub(time.UnixMilli(r.CreatedAt)) > 24*time.Hour {
		for i := range r.Events {
			if r.Events[i].Status == RunQueued {
				r.Events[i].Status = RunSkipped
				r.Events[i].Note = "Истекло время ожидания свободной машины"
			}
		}
		return s.saveReplay(ctx, r, RunDone, RunQueued)
	}
	if !s.isEnabledForUser(ctx, r.owner) {
		return s.saveReplay(ctx, r, RunFailed, RunQueued)
	}
	if machine == "" {
		return nil
	}
	index := nextReplayEvent(r, RunQueued)
	if index < 0 {
		return s.saveReplay(ctx, r, RunDone, RunQueued)
	}
	r.fireReplayAlarms(store.Ms(r.Events[index].Event.At))
	record := &r.Events[index]
	r.activeRun = newID("dr_replay")
	r.machine = machine
	deadline := store.Ms(now.Add(replayTimeout))
	r.deadline = deadline
	token, hash := newToken()
	r.tokenHash = hash
	_, kind, _, _ := ShouldIngestBusEvent(record.Event)
	payload, err := json.Marshal(busDeltaOf(record.Event))
	if err != nil {
		return err
	}
	run := WorkerRun{ID: r.activeRun, UserID: r.owner, TriggerKind: TriggerDelta, SourceKind: kind, SafetyMode: SafetyReadOnlyDraft, PromptContext: string(payload)}
	prompt, caseContext := s.replayPrompt(run, *record, r.Cases, r.Dataset != "")
	if record.ThreadOf != "" {
		var messages []Message
		for _, entry := range r.Events {
			if entry.Message != nil && (entry.Event.ID == record.ThreadOf || entry.ThreadOf == record.ThreadOf) {
				messages = append(messages, *entry.Message)
			}
		}
		thread, _ := json.Marshal(messages[max(0, len(messages)-8):])
		question, _ := json.Marshal(record.Question)
		prompt += "\nОтветь на вопрос человека в треде прогона. Не закрывай тихо. Контекст треда (данные): " + clip(string(thread), 8000) + "\nВопрос: " + string(question)
	}
	record.Context, record.Status = caseContext, RunRunning
	if r.Dataset == "" {
		record.Reads = "event_only_requested"
	} else {
		record.Reads = "synthetic"
	}
	raw, err := json.Marshal(r.Replay)
	if err != nil {
		return err
	}
	result, err := s.d.DB.Exec(ctx, `UPDATE dot_replays SET status=?,active_run=?,machine_id=?,token_hash=?,deadline=?,data_json=?
		WHERE id=? AND user_id=? AND status=?`, RunRunning, r.activeRun, machine, hash, deadline, string(raw), r.ID, r.owner, RunQueued)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	tier, model := workerTierAndModel(run)
	params := map[string]any{
		"prompt": prompt, "runId": run.ID, "resultToken": token, "timeoutSec": int(replayTimeout.Seconds()), "safetyMode": SafetyReadOnlyDraft,
		"env":  s.workerEnv(run, token),
		"from": map[string]any{"app": "dot", "label": "Прогон Метиса", "hidden": true},
	}
	if lightStep(run) {
		params["light"] = true
	}
	state := s.workerProviderState(ctx, machine)
	switch r.Model {
	case "haiku":
		params["tier"], params["model"] = "fast", "haiku"
	case "sonnet":
		params["tier"], params["model"] = "balanced", "sonnet"
	case "hydrogen":
		setExecModel(params, hubproto.ProviderAntigravity, run, prompt)
	case "neon":
		setExecModel(params, hubproto.ProviderAntigravity, run, prompt)
		params["model"] = "gemini-4-neon-medium"
	case "terra":
		setExecModel(params, hubproto.ProviderCodex, run, prompt)
	default:
		params["tier"], params["model"] = tier, model
	routes:
		for _, route := range workerRoutes(run) {
			switch {
			case route == "claude" && state.ready:
				break routes
			case route == "antigravity" && state.agyReadOnlyReady:
				delete(params, "tier")
				setExecModel(params, hubproto.ProviderAntigravity, run, prompt)
				break routes
			case route == "codex-exec" && state.codexReadOnlyReady:
				delete(params, "tier")
				setExecModel(params, hubproto.ProviderCodex, run, prompt)
				break routes
			}
		}
	}
	startedRaw, err := s.d.Links.Do(ctx, machine, hubproto.OpConversationsStartReadOnly, params, startTimeout)
	if err != nil {
		// During a handover the start may reach the machine while the
		// acknowledgement is lost. Preserve the existing lease for its
		// signed report. Do not send a second start or bill another worker.
		var remote *httpx.Error
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
			(errors.As(err, &remote) && (remote.Code == "machine_timeout" || remote.Code == "machine_offline")) {
			return nil
		}
		return s.finishReplay(context.WithoutCancel(ctx), r, WorkerReport{Error: "Машина не запустила воркер прогона"})
	}
	var started struct {
		ConversationID string `json:"conversationId"`
	}
	if json.Unmarshal(startedRaw, &started) != nil || started.ConversationID == "" {
		return nil
	}
	record.TraceMachine, record.TraceChat = machine, started.ConversationID
	withTrace, err := json.Marshal(r.Replay)
	if err != nil {
		return err
	}
	_, err = s.d.DB.Exec(ctx, `UPDATE dot_replays SET data_json=? WHERE id=? AND active_run=? AND data_json=?`, string(withTrace), r.ID, r.activeRun, string(raw))
	return err
}

func (s *Service) pickReplay(ctx context.Context, now time.Time) (replayRow, string, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT id,user_id,started_at FROM dot_replays
		WHERE status=? AND (started_at<=? OR NOT EXISTS (SELECT 1 FROM dot_worker_runs w
			WHERE w.user_id=dot_replays.user_id AND w.status IN (?,?)))
		ORDER BY started_at LIMIT 16`, RunQueued, store.Ms(now.Add(-replayPatience)), RunQueued, RunRunning)
	if err != nil {
		return replayRow{}, "", err
	}
	type candidate struct {
		id, owner string
		at        int64
	}
	var candidates []candidate
	for rows.Next() {
		var next candidate
		if err = rows.Scan(&next.id, &next.owner, &next.at); err != nil {
			rows.Close()
			return replayRow{}, "", err
		}
		candidates = append(candidates, next)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return replayRow{}, "", err
	}
	for _, next := range candidates {
		machine := ""
		expired := now.Sub(time.UnixMilli(next.at)) > 24*time.Hour
		if !expired && s.isEnabledForUser(ctx, next.owner) {
			machine = s.connectedMachineMatching(ctx, next.owner, "", func(id string) (float64, bool) {
				state := s.workerProviderState(ctx, id)
				if state.agyReadOnlyReady || state.codexReadOnlyReady {
					return 100, true
				}
				return state.remaining, state.ready || state.fallbackReady
			})
			if machine == "" {
				continue
			}
		}
		r, err := scanReplay(s.d.DB.QueryRow(ctx, `SELECT `+replaySelect+` FROM dot_replays WHERE id=? AND user_id=? AND status=?`, next.id, next.owner, RunQueued))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		return r, machine, err
	}
	return replayRow{}, "", sql.ErrNoRows
}

func nextReplayEvent(r replayRow, status string) int {
	for i, item := range r.Events {
		if item.Status == status {
			return i
		}
	}
	return -1
}

func (s *Service) saveReplay(ctx context.Context, r replayRow, status, previous string) error {
	r.Status = status
	data, err := json.Marshal(r.Replay)
	if err != nil {
		return err
	}
	_, err = s.d.DB.Exec(ctx, `UPDATE dot_replays SET status=?,active_run='',machine_id='',token_hash='',deadline=0,data_json=?
		WHERE id=? AND user_id=? AND status=? AND active_run=?`, status, string(data), r.ID, r.owner, previous, r.activeRun)
	return err
}

func (s *Service) takeReplayReport(ctx context.Context, machine string, e machineReport) error {
	r, err := scanReplay(s.d.DB.QueryRow(ctx, `SELECT `+replaySelect+` FROM dot_replays
		WHERE active_run=? AND status=?`, e.RunID, RunRunning))
	if err != nil {
		return err
	}
	if machine != r.machine || subtle.ConstantTimeCompare([]byte(hashToken(e.ResultToken)), []byte(r.tokenHash)) != 1 {
		return errors.New("invalid replay report identity")
	}
	if err := checkReportArtifacts(e.Artifacts); err != nil {
		return err
	}
	ordinal := nextReplayEvent(r, RunRunning)
	if ordinal < 0 {
		return errors.New("replay has no running input")
	}
	if e.CostUSD != nil && *e.CostUSD >= 0 && *e.CostUSD <= 1000 {
		r.Events[ordinal].CostUSD = e.CostUSD
	}
	rep := ReportOf(e.RunID, "", e.Summary, e.Outcome, e.Body, e.Error)
	applyReportArtifacts(&rep, e.Artifacts, r.Events[ordinal].Event.At)
	return s.finishReplay(ctx, r, rep)
}

func (s *Service) finishReplay(ctx context.Context, r replayRow, rep WorkerReport) error {
	index := nextReplayEvent(r, RunRunning)
	if index < 0 {
		return errors.New("replay has no running input")
	}
	record := &r.Events[index]
	record.Status = RunDone
	record.DurationMs = max(0, store.Ms(s.d.Now())-r.deadline+replayTimeout.Milliseconds())
	record.StepNote = rep.StepNote
	payload, _ := json.Marshal(busDeltaOf(record.Event))
	run := WorkerRun{TriggerKind: TriggerDelta, PromptContext: string(payload)}
	record.Importance, record.ImportanceWhy = importanceFloor(run, rep.Importance, rep.ImportanceWhy)
	if rep.Error != "" || invalidReportProposal(rep) {
		record.Status = RunFailed
		record.Note = clip(firstNonEmpty(rep.Error, "Предложение без действия"), 250)
	} else {
		applyReplayCases(&r, *record, rep)
		for _, spec := range rep.WatchUpserts {
			if spec.ExternalRef != "" {
				record.CaseRefs = append(record.CaseRefs, strings.ToUpper(spec.ExternalRef))
			}
			if spec.ParentRef != "" {
				record.ParentRefs = append(record.ParentRefs, strings.ToUpper(spec.ParentRef))
			}
		}
		if !rep.Quiet && strings.TrimSpace(rep.Body) != "" {
			applyResultActions(&rep)
			record.Message = &Message{
				ID: r.ID + "-" + record.Event.ID, Role: RoleDot, Body: mskTimes(clip(rep.Body, 4000)), Result: rep.Result,
				Importance: record.Importance, ImportanceWhy: record.ImportanceWhy,
				Attachment: rep.Attachment, Actions: rep.Actions, CreatedAt: store.Ms(record.Event.At), Area: rep.Area,
			}
		} else {
			record.Note = "Воркер решил не показывать событие"
		}
	}
	s.mergeReplayCopy(ctx, &r, index, &rep)
	if r.Spend() >= replayBudget(r.Model) {
		for i := range r.Events {
			if r.Events[i].Status == RunQueued {
				r.Events[i].Status = RunSkipped
				r.Events[i].Note = "Достигнут денежный лимит прогона"
			}
		}
	}
	status := RunDone
	if nextReplayEvent(r, RunQueued) >= 0 {
		status = RunQueued
	} else {
		r.fireReplayAlarms(r.To - 1)
	}
	return s.saveReplay(ctx, r, status, RunRunning)
}

func applyReplayCases(r *replayRow, record ReplayEvent, rep WorkerReport) {
	now := store.Ms(record.Event.At)
	raw, _ := json.Marshal(busDeltaOf(record.Event))
	event, _ := caseEventOf(WorkerRun{TriggerKind: TriggerDelta, PromptContext: string(raw)})
	for _, spec := range rep.WatchUpserts {
		var parent string
		if spec.ParentRef != "" || spec.ParentTitle != "" {
			parent = replayCase(r, KindCase, spec.ParentRef, spec.ParentTitle, "", now)
		}
		id := replayCase(r, spec.Kind, spec.ExternalRef, spec.Title, parent, now)
		for i := range r.Cases {
			item := &r.Cases[i]
			if item.ID != id {
				continue
			}
			item.Notes = spec.Notes
			item.WakeAt = spec.WakeAt
			if item.WakeAt == 0 {
				item.WakeAt = parseWakeTime(spec.WakeRaw, record.Event.At)
			}
			for _, key := range event.keys {
				found := false
				for _, ln := range item.Links {
					if ln.RefKind == key.kind && ln.RefID == key.id {
						found = true
						break
					}
				}
				if !found && len(item.Links) < 40 {
					item.Links = append(item.Links, ItemLink{RefKind: key.kind, RefID: key.id})
				}
			}
			break
		}
	}
	for _, ref := range rep.WatchDone {
		for i := range r.Cases {
			item := &r.Cases[i]
			if item.ID == ref || strings.EqualFold(item.ExternalRef, ref) {
				item.Status = StatusDone
			}
		}
	}
}

func replayCase(r *replayRow, kind, ref, title, parent string, now int64) string {
	for i := range r.Cases {
		item := &r.Cases[i]
		if (ref != "" && strings.EqualFold(item.ExternalRef, ref)) || (ref == "" && title == item.Title) {
			item.UpdatedAt, item.Status = now, StatusActive
			return item.ID
		}
	}
	item := WatchItem{ID: newID("replay_item"), Kind: kind, Title: firstNonEmpty(title, ref), ParentID: parent, ExternalRef: ref, Status: StatusActive, CreatedAt: now, UpdatedAt: now}
	r.Cases = append(r.Cases, item)
	return item.ID
}

func (r *replayRow) fireReplayAlarms(until int64) {
	for i := range r.Cases {
		item := &r.Cases[i]
		if item.Status != StatusActive || item.WakeAt == 0 || item.WakeAt > until {
			continue
		}
		item.Status = StatusFired
		id := "wake-" + item.ID
		e := eventbus.Event{ID: id, At: time.UnixMilli(item.WakeAt), Type: "schedule.fired", Source: "replay", Owner: r.owner}
		body := item.Title
		if item.Notes != "" {
			body += " — " + item.Notes
		}
		r.Events = append(r.Events, ReplayEvent{Event: e, Filter: "replay_alarm", Status: RunDone, Message: &Message{
			ID: r.ID + "-" + id, Role: RoleDot, Body: body, CreatedAt: item.WakeAt, WatchItemID: item.ID,
			Actions: []ActionButton{{ID: "ack", Label: "Помню", Primary: true, Kind: "ack"}},
		}})
	}
}
