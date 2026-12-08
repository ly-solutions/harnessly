package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Joining a live run. An event that passed the rules and the filter, of a chat (or a key) whose sorting
// runs right now, is not a run of its own and does not wait for a pause: it goes into that run's conversation
// (conversations.send, after the turn there, like a routine that continues a chat) as a run of its own row with its
// own token, and the worker sees the new messages and reports again. Its report replaces the live run's card (the
// message of that conversation) instead of adding a second one; when the live run stayed quiet it makes the card.

// liveRunFor is the running sorting of the same person and the same chat or key, with a conversation to join.
func (s *Service) liveRunFor(ctx context.Context, r WorkerRun, e BusDeltaContext) (WorkerRun, bool) {
	key := joinKey(e)
	if e.Segment != "" && !strings.HasPrefix(e.Route, "live:") {
		// The model cut this topic out of its chat's batch as new (or a case's): it does not join the live sorting.
		return WorkerRun{}, false
	}
	want, _ := strings.CutPrefix(e.Route, "live:")
	if r.TriggerKind != TriggerDelta || e.Stage != "" || key == "" || strings.HasPrefix(r.Error, joinFailedPrefix) {
		return WorkerRun{}, false
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, machine_id, conversation_id, prompt_context, safety_mode, source_kind,COALESCE(background_provider,'')
		FROM dot_worker_runs WHERE user_id = ? AND status = ? AND trigger_kind = ? AND conversation_id <> '' AND id <> ?
		ORDER BY started_at DESC LIMIT 50`, r.UserID, RunRunning, TriggerDelta, r.ID)
	if err != nil {
		return WorkerRun{}, false
	}
	defer rows.Close()
	for rows.Next() {
		live := WorkerRun{UserID: r.UserID, TriggerKind: TriggerDelta, Status: RunRunning}
		if rows.Scan(&live.ID, &live.MachineID, &live.ConversationID, &live.PromptContext, &live.SafetyMode, &live.SourceKind, &live.BackgroundProvider) != nil {
			continue
		}
		var le BusDeltaContext
		if json.Unmarshal([]byte(live.PromptContext), &le) != nil || le.Stage != "" || le.Joined != "" || live.SafetyMode != r.SafetyMode || live.MachineID == "" {
			continue
		}
		match := joinKey(le) == key
		for _, b := range le.Batch {
			match = match || joinKey(b) == key
		}
		if match && (want == "" || want == live.ID) && s.liveCanTakeMore(ctx, live) {
			return live, true
		}
	}
	return WorkerRun{}, false
}

// joinLive puts the run's event into the live run's conversation. false when it could not: the run then starts on
// its own.
func (s *Service) joinLive(ctx context.Context, r WorkerRun, e BusDeltaContext, live WorkerRun) bool {
	rawTok, tokHash := newToken()
	nowTime := s.d.Now()
	e.Joined = live.ID
	ctxRaw, _ := json.Marshal(e)
	r.PromptContext = string(ctxRaw)
	policy, checkFeed := feedPolicy(r, nowTime)
	var policyJSON string
	if checkFeed {
		raw, _ := json.Marshal(policy)
		policyJSON = string(raw)
	}
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs
		SET background_provider=?, status = ?, result_token_hash = ?, machine_id = ?, conversation_id = ?, started_at = ?, timeout_at = ?, report_policy = ?, prompt_context = ?
		WHERE id = ? AND status = ? AND COALESCE(recover_at,0)=0`,
		live.BackgroundProvider, RunRunning, tokHash, live.MachineID, live.ConversationID, store.Ms(nowTime), store.Ms(nowTime.Add(WorkerTimeout)), policyJSON, r.PromptContext, r.ID, RunQueued)
	if err != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return true // another dispatch took it
	}
	env := s.workerEnv(r, rawTok)
	if checkFeed {
		env[s.d.EnvPrefix+dotreport.EnvSuffix] = "1"
	}
	params := map[string]any{
		"conversationId": live.ConversationID,
		"prompt":         joinPrompt(e),
		"runId":          r.ID,
		"resultToken":    rawTok,
		"env":            env,
		"from":           map[string]any{"app": "dot", "label": "Дот", "hidden": true},
	}
	if _, err := s.d.Links.Do(ctx, live.MachineID, hubproto.OpConversationsSend, params, startTimeout); err != nil {
		if !strings.HasPrefix(err.Error(), "not_found:") && err.Error() != "conversation gone" { // An unacknowledged send may have started. Keep its lease for a late report.
			s.d.Log.Warn("dot join delivery unconfirmed", "run", r.ID)
			return true
		}
		// The conversation is gone or the machine did not take it: the run goes back to the queue and starts on its own.
		e.Joined = ""
		back, _ := json.Marshal(e)
		_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = '', machine_id = '', conversation_id = '',
			started_at = 0, timeout_at = 0, report_policy = NULL, prompt_context = ?, error = ? WHERE id = ? AND status = ? AND result_token_hash=?`,
			RunQueued, string(back), joinFailedPrefix+clip(err.Error(), 200), r.ID, RunRunning, tokHash)
		s.d.Log.Info("dot join refused, the run starts on its own", "run", r.ID, "live", live.ID, "error", err)
		return false
	}
	s.d.Log.Info("dot event joined a live run", "run", r.ID, "live", live.ID, "conversation", live.ConversationID)
	return true
}

const (
	// joinMax is how many events one live sorting takes; joinAge is how long after its start it takes them. Past
	// that the event waits for the live run to finish instead of piling onto a stale hidden tab.
	joinMax = 3
	joinAge = 5 * time.Minute
)

// hasActiveSortForKey reports whether a delta sorting run (including one still starting without a conversation_id)
// is currently running for the same person and chat/item key.
func (s *Service) hasActiveSortForKey(ctx context.Context, userID, key, excludeID string) bool {
	if s.d.DB == nil || userID == "" || key == "" {
		return false
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, prompt_context FROM dot_worker_runs
		WHERE user_id = ? AND status = ? AND trigger_kind = ? AND id <> ?
		ORDER BY started_at DESC LIMIT 50`, userID, RunRunning, TriggerDelta, excludeID)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		var le BusDeltaContext
		if json.Unmarshal([]byte(raw), &le) != nil || le.Stage != "" || le.Joined != "" {
			continue
		}
		if joinKey(le) == key {
			return true
		}
		for _, b := range le.Batch {
			if joinKey(b) == key {
				return true
			}
		}
	}
	return false
}

// hasStartingSortForKey reports whether a delta sorting for the same chat/key is mid-start (status=running without a
// conversation_id yet), during which liveRunFor cannot see it and would otherwise launch a duplicate tab.
func (s *Service) hasStartingSortForKey(ctx context.Context, userID, key string) bool {
	if s.d.DB == nil || userID == "" || key == "" {
		return false
	}
	rows, err := s.d.DB.Query(ctx, `SELECT prompt_context FROM dot_worker_runs
		WHERE user_id = ? AND status = ? AND trigger_kind = ? AND conversation_id = ''
		ORDER BY started_at DESC LIMIT 50`, userID, RunRunning, TriggerDelta)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var le BusDeltaContext
		if json.Unmarshal([]byte(raw), &le) != nil || le.Stage != "" || le.Joined != "" {
			continue
		}
		if joinKey(le) == key {
			return true
		}
	}
	return false
}

const chatCoalesceMax = 12

// coalesceChatQueued groups queued chat.message delta runs of the same (user, safetyMode, joinKey) into one run and
// applies ChatDebounce so bursts in private chats or live back-and-forth exchanges become a single sorting run.
func (s *Service) coalesceChatQueued(ctx context.Context, queued []WorkerRun) []WorkerRun {
	if len(queued) == 0 {
		return queued
	}
	type chatEntry struct {
		idx int
		run WorkerRun
		e   BusDeltaContext
		key string
	}
	groups := map[string][]chatEntry{}
	var groupOrder []string
	groupedIdx := map[int]string{}
	for i, r := range queued {
		if r.TriggerKind != TriggerDelta || r.RecoverAt != 0 || strings.HasPrefix(r.Error, joinFailedPrefix) {
			continue
		}
		var e BusDeltaContext
		if json.Unmarshal([]byte(r.PromptContext), &e) != nil || e.Type != "chat.message" || e.Stage != "" || e.Joined != "" ||
			strings.EqualFold(e.Facts["urgent"], "true") || strings.Contains(r.PromptContext, `"urgent":true`) {
			continue
		}
		key := joinKey(e)
		if key == "" {
			continue
		}
		gk := r.UserID + "|" + r.SafetyMode + "|" + key
		if _, ok := groups[gk]; !ok {
			groupOrder = append(groupOrder, gk)
		}
		groups[gk] = append(groups[gk], chatEntry{idx: i, run: r, e: e, key: key})
		groupedIdx[i] = gk
	}
	if len(groups) == 0 {
		return queued
	}
	now := s.d.Now()
	nowMs := store.Ms(now)
	leaderByGroup := map[string]*WorkerRun{}
	for _, gk := range groupOrder {
		items := groups[gk]
		first := items[0]
		// If a worker for this chat is mid-start (no conversation_id yet), wait for the next tick so we never race a duplicate.
		if s.hasStartingSortForKey(ctx, first.run.UserID, first.key) {
			continue
		}
		// Short quiet debounce for fresh private/addressed bursts when no live run is already open for this chat.
		if s.d.ChatDebounce > 0 && len(items) < chatCoalesceMax {
			hasLive := s.hasActiveSortForKey(ctx, first.run.UserID, first.key, "")
			if !hasLive {
				oldestAt := items[0].run.CreatedAt
				newestAt := items[len(items)-1].run.CreatedAt
				maxWait := 2 * s.d.ChatDebounce
				if oldestAt > 0 && newestAt > 0 &&
					nowMs-newestAt < s.d.ChatDebounce.Milliseconds() &&
					nowMs-oldestAt < maxWait.Milliseconds() {
					continue
				}
			}
		}
		if len(items) == 1 {
			r := items[0].run
			leaderByGroup[gk] = &r
			continue
		}
		// Keep the newest message as the lead (so authorship reflects whether the person already replied) and attach
		// all earlier messages in chronological order inside Batch.
		lead := items[len(items)-1]
		var batch []BusDeltaContext
		for _, prev := range items[:len(items)-1] {
			p := prev.e
			prevBatch := p.Batch
			p.Batch = nil
			batch = append(batch, prevBatch...)
			batch = append(batch, p)
		}
		leadBatch := lead.e.Batch
		lead.e.Batch = append(batch, leadBatch...)
		raw, err := json.Marshal(lead.e)
		if err != nil {
			r := lead.run
			leaderByGroup[gk] = &r
			continue
		}
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET prompt_context = ? WHERE id = ? AND status = ?`,
			string(raw), lead.run.ID, RunQueued); err != nil {
			r := lead.run
			leaderByGroup[gk] = &r
			continue
		}
		lead.run.PromptContext = string(raw)
		for _, prev := range items[:len(items)-1] {
			_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, skip_reason = 'coalesced', report_outcome = ?, finished_at = ?
				WHERE id = ? AND status = ?`,
				RunSkipped, "coalesced:"+lead.run.ID, nowMs, prev.run.ID, RunQueued)
		}
		r := lead.run
		leaderByGroup[gk] = &r
	}
	emitted := map[string]bool{}
	out := make([]WorkerRun, 0, len(queued))
	for i, r := range queued {
		gk, ok := groupedIdx[i]
		if !ok {
			out = append(out, r)
			continue
		}
		if emitted[gk] {
			continue
		}
		emitted[gk] = true
		if lead := leaderByGroup[gk]; lead != nil {
			out = append(out, *lead)
		}
	}
	return out
}

func (s *Service) liveCanTakeMore(ctx context.Context, live WorkerRun) bool {
	var started int64
	var joined int
	_ = s.d.DB.QueryRow(ctx, `SELECT started_at FROM dot_worker_runs WHERE id = ?`, live.ID).Scan(&started)
	if started == 0 || s.d.Now().Sub(time.UnixMilli(started)) > joinAge {
		return false
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id = ? AND prompt_context LIKE ?`,
		live.UserID, `%"joined":"`+live.ID+`"%`).Scan(&joined)
	return joined < joinMax
}

// joinFailedPrefix marks a run whose join was refused: it is never offered to a live run again.
const joinFailedPrefix = "join refused: "

func joinPrompt(e BusDeltaContext) string {
	clean := e
	clean.Joined, clean.Batch = "", nil
	raw, _ := json.Marshal(clean)
	return fmt.Sprintf(`В тот же чат (или по тому же ключу) пришло новое событие, пока ты его разбирал:
%s
Прочитай его (ref) вместе с тем, что уже знаешь, и обнови итог: отправь harnessly dot report заново со всеми полями, как в первый раз (--summary, --importance, --why, --area, --layers…). Хаб заменит им твою прошлую карточку, а если ты молчал — создаст её; если и теперь важного нет — --outcome quiet.
Это новый запуск со своим токеном: подключи файл в той же команде — . "%s" && harnessly dot report … — и не печатай значения.`, string(raw), hubproto.RunEnvMark)
}

// joinedCard is the message of the conversation a joined run continues: its report replaces it.
func (s *Service) joinedCard(ctx context.Context, run WorkerRun) string {
	var e BusDeltaContext
	if run.TriggerKind != TriggerDelta || json.Unmarshal([]byte(run.PromptContext), &e) != nil || e.Joined == "" || run.ConversationID == "" {
		return ""
	}
	var id string
	_ = s.d.DB.QueryRow(ctx, `SELECT id FROM dot_messages WHERE user_id = ? AND worker_chat_id = ? ORDER BY created_at DESC LIMIT 1`,
		run.UserID, run.ConversationID).Scan(&id)
	return strings.TrimSpace(id)
}
