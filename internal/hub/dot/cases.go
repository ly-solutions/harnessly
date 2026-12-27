package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The case of Metis (the concept of cases HRN-1827, architecture section 1). The head of a case
// stays a dot_watch_items row of kind case — its id, title, parent, notes and the wake_at alarm the hub fires — and
// what the concept adds lives in tables of its own beside it: the state (phase, who waits, importance, version for
// compare-and-set, merged_into, the one live card), the members with roles, the keys the router binds events by, the
// knowledge with source, time and confidence, the history with undo, and the time marks (case_marks.go).

// The phases of a case.
const (
	PhaseOpen       = "open"
	PhaseInProgress = "in_progress"
	PhaseWaiting    = "waiting"
	PhaseDormant    = "dormant" // ongoing track quiet between episodes (HRN-2093): hidden from Focus, alive in index
	PhaseResolved   = "resolved"
	PhaseCancelled  = "cancelled"
)

// The lifecycles of a case.
const (
	LifecycleFinite  = "finite"  // one-off goal that resolves or cancels
	LifecycleOngoing = "ongoing" // repeating/continuous track (study, sports, recurring ops): episodes close, case sleeps as dormant
)

// The roles of a member.
const (
	RoleMe          = "me"
	RoleWaitsForMe  = "waits_me" // waits for the person's answer or work
	RoleIWaitFor    = "i_wait"   // the person waits for them
	RoleObserver    = "observer"
	RoleParticipant = "participant"
)

// The kinds of a key.
const (
	KeyThread = "thread" // tg:chat[:topic], a mail thread
	KeyIssue  = "issue"  // a tracker key, HRN-2045
	KeyURL    = "url"
	KeyEntity = "entity" // an id of an MCP entity: order, deal, incident
	KeyPerson = "person"
	KeyOrder  = "order"
	KeyEmail  = "email"
)

var keyKinds = map[string]bool{KeyThread: true, KeyIssue: true, KeyURL: true, KeyEntity: true, KeyPerson: true, KeyOrder: true, KeyEmail: true}

// CaseState is the state of a case beside its head.
type CaseState struct {
	CaseID             string `json:"caseId"`
	Phase              string `json:"phase"`
	Lifecycle          string `json:"lifecycle,omitempty"`      // finite | ongoing
	WaitingOn          string `json:"waitingOn,omitempty"`      // me, others
	Attention          string `json:"attention"`                // waits_me, i_wait, fyi, closed
	AttentionWhy       string `json:"attentionWhy,omitempty"`   // why it waits for the person, one line
	AttentionUntil     int64  `json:"attentionUntil,omitempty"` // the attention expires quietly then
	Importance         int    `json:"importance,omitempty"`
	Version            int64  `json:"version"`
	MergedInto         string `json:"mergedInto,omitempty"`
	CardMessageID      string `json:"cardMessageId,omitempty"`
	Resolution         string `json:"resolution,omitempty"`
	CloseReason        string `json:"closeReason,omitempty"`
	LastEventAt        int64  `json:"lastEventAt,omitempty"`
	LastMachineID      string `json:"lastMachineId,omitempty"`
	LastConversationID string `json:"lastConversationId,omitempty"`
	ReviewedAt         int64  `json:"reviewedAt,omitempty"`
	CreatedAt          int64  `json:"createdAt"`
	UpdatedAt          int64  `json:"updatedAt"`
}

// CaseMember is a person of a case with their role.
type CaseMember struct {
	ID        string `json:"id"`
	PersonRef string `json:"personRef"`
	Name      string `json:"name,omitempty"`
	Role      string `json:"role"`
	Via       string `json:"via,omitempty"`
}

// CaseKey is what the router binds events to a case by.
type CaseKey struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// CaseFact is one piece of knowledge of a case.
type CaseFact struct {
	// Input only, for comparing dates in external reports at event time.
	checkDatesAt time.Time

	ID            string  `json:"id"`
	Kind          string  `json:"kind"`              // fact, decision, change, risk, blocker, preference
	Subject       string  `json:"subject,omitempty"` // what it is about: a newer fact of the same subject replaces it
	Text          string  `json:"text"`
	SourceKind    string  `json:"sourceKind"` // event, message, document, person, agent
	SourceRef     string  `json:"sourceRef,omitempty"`
	Confidence    float64 `json:"confidence"`
	CreatedBy     string  `json:"createdBy"` // agent, person
	EstablishedAt int64   `json:"establishedAt"`
	ReplacedBy    string  `json:"replacedBy,omitempty"`
	ReplacedAt    int64   `json:"replacedAt,omitempty"`
	DisputedWith  string  `json:"disputedWith,omitempty"` // a fact of another source that says otherwise: a question, not a silent choice
	Quote         string  `json:"quote,omitempty"`        // the words of the source the fact stands on
	Status        string  `json:"status,omitempty"`       // input only: supersede (it changed), removed, disputed
	Why           string  `json:"why,omitempty"`          // input only: why it supersedes or removes
}

// CaseLogEntry is one line of the history of a case.
type CaseLogEntry struct {
	ID       string `json:"id"`
	CaseID   string `json:"caseId"`
	At       int64  `json:"at"`
	Actor    string `json:"actor"` // agent, person, hub, maintenance
	Kind     string `json:"kind"`  // created, event, fact, mark, card, decision, unchanged, merge, close, reopen, edit, undo
	Summary  string `json:"summary"`
	Why      string `json:"why,omitempty"`
	Ref      string `json:"ref,omitempty"`
	RunID    string `json:"runId,omitempty"`
	Undoable bool   `json:"undoable,omitempty"`
	UndoneAt int64  `json:"undoneAt,omitempty"`
	undo     string
}

// Case is the whole case: what an agent reads to work inside it.
type Case struct {
	WatchItem
	State   CaseState      `json:"state"`
	Members []CaseMember   `json:"members,omitempty"`
	Keys    []CaseKey      `json:"keys,omitempty"`
	Facts   []CaseFact     `json:"facts,omitempty"`
	Marks   []CaseMark     `json:"marks,omitempty"`
	Time    TimeState      `json:"time"`
	Log     []CaseLogEntry `json:"log,omitempty"`
}

// undoOp is what reverses one change: rows to put back as they were, rows to delete.
type undoOp struct {
	Restore []undoRow `json:"restore,omitempty"`
	Delete  []undoRow `json:"delete,omitempty"`
}

type undoRow struct {
	Table string         `json:"table"`
	ID    string         `json:"id"`
	Set   map[string]any `json:"set,omitempty"`
}

// undoTables are the tables an undo may touch and the column of their id.
var undoTables = map[string]string{
	"dot_case_facts": "id", "dot_case_marks": "id", "dot_case_state": "case_id", "dot_case_keys": "id",
	"dot_case_members": "id", "dot_case_events": "id", "dot_watch_items": "id", "dot_item_links": "id", "dot_messages": "id",
}

// undoColumns are the columns an undo may set, so a stored undo can never write elsewhere.
var undoColumns = map[string]bool{
	"status": true, "superseded_by": true, "replaced_by": true, "replaced_at": true, "phase": true, "merged_into": true,
	"resolution": true, "close_reason": true, "case_id": true, "item_id": true, "parent_id": true, "watch_item_id": true,
	"wake_at": true, "card_message_id": true, "importance": true, "waiting_on": true, "role": true, "done_at": true,
	"at": true, "end_at": true, "title": true, "notes": true, "attention": true, "attention_why": true, "attention_until": true,
	"disputed_with": true, "removed_at": true, "lifecycle": true, "needs_review": true, "revision": true, "anchor_mark": true,
}

// repointAnchors moves the marks anchored on a mark that was replaced to the new one, and says how to undo it.
func repointAnchors(ctx context.Context, q store.Q, userID, from, to string, now int64) ([]undoRow, error) {
	rows, err := q.Query(ctx, `SELECT id FROM dot_case_marks WHERE anchor_mark = ? AND user_id = ?`, from, userID)
	if err != nil {
		return nil, err
	}
	var undo []undoRow
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		undo = append(undo, undoRow{Table: "dot_case_marks", ID: id, Set: map[string]any{"anchor_mark": from}})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(undo) > 0 {
		_, err = q.Exec(ctx, `UPDATE dot_case_marks SET anchor_mark = ?, updated_at = ? WHERE anchor_mark = ? AND user_id = ?`, to, now, from, userID)
	}
	return undo, err
}

func (s *Service) isCase(ctx context.Context, q store.Q, userID, caseID string) (WatchItem, error) {
	var it WatchItem
	err := q.QueryRow(ctx, `SELECT id, user_id, kind, parent_id, title, notes, external_ref, source_kind, status, wake_at, expires_at, created_at, updated_at
		FROM dot_watch_items WHERE id = ? AND user_id = ?`, caseID, userID).Scan(&it.ID, &it.UserID, &it.Kind, &it.ParentID, &it.Title, &it.Notes,
		&it.ExternalRef, &it.SourceKind, &it.Status, &it.WakeAt, &it.ExpiresAt, &it.CreatedAt, &it.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && it.Kind != KindCase) {
		return it, httpx.New(http.StatusNotFound, "case_not_found", "Дело не найдено")
	}
	return it, err
}

// phaseOf is the phase a case head's status implies, for a case carried over from before its state existed.
func phaseOf(status string) string {
	switch status {
	case StatusDone:
		return PhaseResolved
	case StatusArchived:
		return PhaseCancelled
	}
	return PhaseOpen
}

// ensureCaseState gives a case its state row once; the case's own head says the phase.
func (s *Service) ensureCaseState(ctx context.Context, q store.Q, it WatchItem) error {
	now := store.Ms(s.d.Now())
	_, err := q.Exec(ctx, `INSERT INTO dot_case_state (case_id, user_id, phase, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (case_id) DO NOTHING`, it.ID, it.UserID, phaseOf(it.Status), max(it.CreatedAt, 1), now)
	return err
}

func (s *Service) caseState(ctx context.Context, q store.Q, caseID string) (CaseState, error) {
	var st CaseState
	err := q.QueryRow(ctx, `SELECT case_id, phase, COALESCE(lifecycle, 'finite'), waiting_on, attention, attention_why, attention_until, importance, version, merged_into, card_message_id, resolution, close_reason,
		last_event_at, last_machine_id, last_conversation_id, reviewed_at, created_at, updated_at FROM dot_case_state WHERE case_id = ?`, caseID).Scan(
		&st.CaseID, &st.Phase, &st.Lifecycle, &st.WaitingOn, &st.Attention, &st.AttentionWhy, &st.AttentionUntil, &st.Importance, &st.Version, &st.MergedInto, &st.CardMessageID, &st.Resolution, &st.CloseReason,
		&st.LastEventAt, &st.LastMachineID, &st.LastConversationID, &st.ReviewedAt, &st.CreatedAt, &st.UpdatedAt)
	if st.Lifecycle == "" {
		st.Lifecycle = LifecycleFinite
	}
	return st, err
}

// resolveMerged follows merged_into to the case that holds a merged one now (at most a few hops).
func (s *Service) resolveMerged(ctx context.Context, q store.Q, caseID string) string {
	for i := 0; i < 5 && caseID != ""; i++ {
		var into string
		if err := q.QueryRow(ctx, `SELECT merged_into FROM dot_case_state WHERE case_id = ?`, caseID).Scan(&into); err != nil || into == "" {
			return caseID
		}
		caseID = into
	}
	return caseID
}

// GetCase reads the whole case at now; a merged case answers with the case it went into.
func (s *Service) GetCase(ctx context.Context, userID, caseID string) (Case, error) {
	db := s.d.DB
	caseID = s.resolveMerged(ctx, db, strings.TrimSpace(caseID))
	it, err := s.isCase(ctx, db, userID, caseID)
	if err != nil {
		return Case{}, err
	}
	if err := s.ensureCaseState(ctx, db, it); err != nil {
		return Case{}, err
	}
	masks, err := memoryMasks(ctx, db, userID, caseID)
	if err != nil {
		return Case{}, err
	}
	it.Notes = masks.project(caseID, it.Notes)
	c := Case{WatchItem: it}
	if c.State, err = s.caseState(ctx, db, caseID); err != nil {
		return Case{}, err
	}
	if c.Members, err = s.caseMembers(ctx, db, caseID); err != nil {
		return Case{}, err
	}
	if c.Keys, err = s.caseKeys(ctx, db, caseID); err != nil {
		return Case{}, err
	}
	if c.Facts, err = s.caseFacts(ctx, db, caseID, true); err != nil {
		return Case{}, err
	}
	if c.Marks, err = s.caseMarks(ctx, db, caseID); err != nil {
		return Case{}, err
	}
	if c.Log, err = s.CaseLog(ctx, userID, caseID, 30); err != nil {
		return Case{}, err
	}
	closed := !c.activeForTime()
	if closed {
		// Project even older rows consistently. The historical wake and
		// marks remain available for undo and an explicit reopen.
		c.WakeAt = 0
		c.State.WaitingOn, c.State.Attention = "", AttnClosed
		c.State.AttentionWhy, c.State.AttentionUntil = "", 0
	}
	c.Time = DeriveTimeState(c.Marks, c.State.Importance, closed, s.d.Now())
	return c, nil
}

func (c Case) activeForTime() bool {
	return (c.Status == StatusActive || c.Status == StatusFired) && c.State.MergedInto == "" &&
		c.State.Phase != PhaseResolved && c.State.Phase != PhaseCancelled
}

// The SQL equivalent of activeForTime for a row m with case_id and
// user_id. Check the owner and both lifecycle fields, including records
// from before case phases existed. This predicate runs before LIMIT.
const activeTimedCase = `EXISTS (SELECT 1 FROM dot_watch_items head
 LEFT JOIN dot_case_state life ON life.case_id=head.id
 WHERE head.id=m.case_id AND head.user_id=m.user_id AND head.kind='` + KindCase + `'
 AND head.status IN ('` + StatusActive + `','` + StatusFired + `')
 AND COALESCE(life.merged_into,'')='' AND COALESCE(life.phase,'') NOT IN ('` + PhaseResolved + `','` + PhaseCancelled + `'))`

// ListCases gives the person's cases with their state, open ones first; all=false leaves out resolved, cancelled and
// merged ones.
func (s *Service) ListCases(ctx context.Context, userID string, all bool) ([]Case, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT id FROM dot_watch_items WHERE user_id = ? AND kind = ? ORDER BY updated_at DESC LIMIT 500`, userID, KindCase)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	var out []Case
	for _, id := range ids {
		c, err := s.GetCase(ctx, userID, id)
		if err != nil {
			continue
		}
		if c.ID != id { // merged: the receiver is listed by its own id
			continue
		}
		if !all && (c.State.Phase == PhaseResolved || c.State.Phase == PhaseCancelled || c.Status == StatusDone || c.Status == StatusArchived) {
			continue
		}
		c.Log = nil
		out = append(out, c)
	}
	return out, nil
}

func (s *Service) caseMembers(ctx context.Context, q store.Q, caseID string) ([]CaseMember, error) {
	rows, err := q.Query(ctx, `SELECT id, person_ref, name, role, via FROM dot_case_members WHERE case_id = ? ORDER BY created_at`, caseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaseMember
	for rows.Next() {
		var m CaseMember
		if err := rows.Scan(&m.ID, &m.PersonRef, &m.Name, &m.Role, &m.Via); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Service) caseKeys(ctx context.Context, q store.Q, caseID string) ([]CaseKey, error) {
	rows, err := q.Query(ctx, `SELECT kind, value FROM dot_case_keys WHERE case_id = ? ORDER BY kind, value`, caseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaseKey
	for rows.Next() {
		var k CaseKey
		if err := rows.Scan(&k.Kind, &k.Value); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Service) caseFacts(ctx context.Context, q store.Q, caseID string, withReplaced bool) ([]CaseFact, error) {
	query := `SELECT f.id, f.kind, f.subject, f.text, f.source_kind, COALESCE(o.event_ref,f.source_ref), f.confidence, f.created_by,
		f.established_at, f.replaced_by, f.replaced_at, f.disputed_with, f.quote
		FROM dot_case_facts f ` + factOriginJoin + ` WHERE f.case_id = ?`
	if !withReplaced {
		query += ` AND f.replaced_by = ''`
	}
	rows, err := q.Query(ctx, query+` ORDER BY f.established_at, f.created_at`, caseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaseFact
	for rows.Next() {
		var f CaseFact
		if err := rows.Scan(&f.ID, &f.Kind, &f.Subject, &f.Text, &f.SourceKind, &f.SourceRef, &f.Confidence, &f.CreatedBy, &f.EstablishedAt,
			&f.ReplacedBy, &f.ReplacedAt, &f.DisputedWith, &f.Quote); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

const markColumns = `id, case_id, user_id, kind, label, mark_key, at, end_at, soft_edges, rrule, exdates, until_at, anchor_mark, anchor_watch,
	offset_ms, await_from, await_thread, await_message, await_dir, wait_ms, duration_ms, accuracy, tz, source_kind, source_ref, confidence, status,
	superseded_by, watcher_id, created_by, reached_at, done_at, series_id, episode_id, revision, needs_review, stakes, effort, created_at, updated_at`

const markSelectColumns = `id, case_id, user_id, kind, label, mark_key, at, end_at, soft_edges, rrule, exdates, until_at, anchor_mark, anchor_watch,
	offset_ms, await_from, await_thread, await_message, await_dir, wait_ms, duration_ms, accuracy, tz, source_kind, source_ref, confidence, status,
	superseded_by, watcher_id, created_by, reached_at, done_at, COALESCE(series_id, ''), COALESCE(episode_id, ''), COALESCE(revision, 1), COALESCE(needs_review, 0), COALESCE(stakes, ''), COALESCE(effort, ''), created_at, updated_at`

func scanMark(row interface{ Scan(...any) error }) (CaseMark, error) {
	var m CaseMark
	var soft, needsReview int
	var exdates string
	err := row.Scan(&m.ID, &m.CaseID, &m.UserID, &m.Kind, &m.Label, &m.Key, &m.At, &m.EndAt, &soft, &m.RRule, &exdates, &m.Until, &m.AnchorMark,
		&m.AnchorWatch, &m.OffsetMs, &m.AwaitFrom, &m.AwaitThread, &m.AwaitMessage, &m.AwaitDir, &m.WaitMs, &m.DurationMs, &m.Precision, &m.TZ, &m.SourceKind,
		&m.SourceRef, &m.Confidence, &m.Status, &m.SupersededBy, &m.WatcherID, &m.CreatedBy, &m.ReachedAt, &m.DoneAt,
		&m.SeriesID, &m.EpisodeID, &m.Revision, &needsReview, &m.Stakes, &m.Effort, &m.CreatedAt, &m.UpdatedAt)
	m.SoftEdges = soft != 0
	m.NeedsReview = needsReview != 0
	m.Exdates = decodeExdates(exdates)
	return m, err
}

func (s *Service) caseMarks(ctx context.Context, q store.Q, caseID string) ([]CaseMark, error) {
	rows, err := q.Query(ctx, `SELECT `+markSelectColumns+` FROM dot_case_marks WHERE case_id = ? ORDER BY created_at, id`, caseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaseMark
	for rows.Next() {
		m, err := scanMark(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Service) getMark(ctx context.Context, q store.Q, userID, id string) (CaseMark, error) {
	m, err := scanMark(q.QueryRow(ctx, `SELECT `+markSelectColumns+` FROM dot_case_marks WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return m, httpx.New(http.StatusNotFound, "mark_not_found", "Отметка не найдена")
	}
	return m, err
}

// appendCaseLog writes one line of history; undo, when given, is what reverses the change.
func (s *Service) appendCaseLog(ctx context.Context, q store.Q, userID, caseID string, e CaseLogEntry, undo *undoOp) (string, error) {
	id := newID("cl")
	at := e.At
	if at == 0 {
		at = store.Ms(s.d.Now())
	}
	if e.Actor == "" {
		e.Actor = "hub"
	}
	var undoJSON string
	if undo != nil && (len(undo.Restore) > 0 || len(undo.Delete) > 0) {
		b, _ := json.Marshal(undo)
		undoJSON = string(b)
	}
	_, err := q.Exec(ctx, `INSERT INTO dot_case_log (id, case_id, user_id, at, actor, kind, summary, why, ref, run_id, undo_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, caseID, userID, at, e.Actor, e.Kind, clip(e.Summary, 600), clip(e.Why, 600),
		clip(e.Ref, 300), e.RunID, undoJSON)
	return id, err
}

// CaseLog gives the last limit lines of a case's history, oldest first.
func (s *Service) CaseLog(ctx context.Context, userID, caseID string, limit int) ([]CaseLogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, case_id, at, actor, kind, summary, why, ref, run_id, undo_json, undone_at FROM dot_case_log
		WHERE case_id = ? AND user_id = ? ORDER BY at DESC, id DESC LIMIT ?`, caseID, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaseLogEntry
	for rows.Next() {
		var e CaseLogEntry
		if err := rows.Scan(&e.ID, &e.CaseID, &e.At, &e.Actor, &e.Kind, &e.Summary, &e.Why, &e.Ref, &e.RunID, &e.undo, &e.UndoneAt); err != nil {
			return nil, err
		}
		e.Undoable = e.undo != "" && e.UndoneAt == 0
		out = append(out, e)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// UndoCaseLog reverses one change of the history: the rows it changed go back as they were, the rows it added go.
func (s *Service) UndoCaseLog(ctx context.Context, userID, logID, actor string) error {
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		var caseID, raw, summary string
		var undone int64
		err := q.QueryRow(ctx, `SELECT case_id, undo_json, undone_at, summary FROM dot_case_log WHERE id = ? AND user_id = ?`, logID, userID).Scan(&caseID, &raw, &undone, &summary)
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.New(http.StatusNotFound, "log_not_found", "Записи истории нет")
		}
		if err != nil {
			return err
		}
		if raw == "" || undone != 0 {
			return httpx.New(http.StatusConflict, "not_undoable", "Эту запись нельзя откатить или она уже откачена")
		}
		var op undoOp
		if err := json.Unmarshal([]byte(raw), &op); err != nil {
			return err
		}
		if err := applyUndo(ctx, q, userID, op); err != nil {
			return err
		}
		now := store.Ms(s.d.Now())
		if _, err := q.Exec(ctx, `UPDATE dot_case_log SET undone_at = ? WHERE id = ?`, now, logID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE dot_case_state SET version = version + 1, updated_at = ? WHERE case_id = ?`, now, caseID); err != nil {
			return err
		}
		_, err = s.appendCaseLog(ctx, q, userID, caseID, CaseLogEntry{Actor: actor, Kind: "undo", Summary: "откатил: " + summary, Ref: logID}, nil)
		return err
	})
}

func applyUndo(ctx context.Context, q store.Q, userID string, op undoOp) error {
	for _, d := range op.Delete {
		col, ok := undoTables[d.Table]
		if !ok {
			return fmt.Errorf("undo: table %s", d.Table)
		}
		// Nothing of a case's content is deleted (Sergey, 06.12): an item or a mark that is undone keeps its row with
		// the status «undone»; only the bindings (keys, members, event links) go.
		var err error
		switch d.Table {
		case "dot_case_facts":
			_, err = q.Exec(ctx, `UPDATE dot_case_facts SET replaced_by = ?, replaced_at = ? WHERE id = ? AND user_id = ?`, FactUndone, store.Ms(time.Now()), d.ID, userID)
		case "dot_case_marks":
			_, err = q.Exec(ctx, `UPDATE dot_case_marks SET status = ?, superseded_by = ? WHERE id = ? AND user_id = ?`, MarkCancelled, FactUndone, d.ID, userID)
		case "dot_case_events":
			_, err = q.Exec(ctx, `UPDATE dot_case_events SET removed_at = ? WHERE id = ? AND user_id = ?`, store.Ms(time.Now()), d.ID, userID)
		default:
			_, err = q.Exec(ctx, `DELETE FROM `+d.Table+` WHERE `+col+` = ? AND user_id = ?`, d.ID, userID)
		}
		if err != nil {
			return err
		}
	}
	for _, r := range op.Restore {
		col, ok := undoTables[r.Table]
		if !ok {
			return fmt.Errorf("undo: table %s", r.Table)
		}
		cols := make([]string, 0, len(r.Set))
		for c := range r.Set {
			if !undoColumns[c] {
				return fmt.Errorf("undo: column %s", c)
			}
			cols = append(cols, c)
		}
		sort.Strings(cols)
		if len(cols) == 0 {
			continue
		}
		sets := make([]string, len(cols))
		args := make([]any, 0, len(cols)+2)
		for i, c := range cols {
			sets[i] = c + " = ?"
			v := r.Set[c]
			if f, ok := v.(float64); ok && f == float64(int64(f)) {
				v = int64(f)
			}
			args = append(args, v)
		}
		args = append(args, r.ID, userID)
		if _, err := q.Exec(ctx, `UPDATE `+r.Table+` SET `+strings.Join(sets, ", ")+` WHERE `+col+` = ? AND user_id = ?`, args...); err != nil {
			return err
		}
	}
	return nil
}

// normalizeKey makes a key comparable: lower case for everything but URLs, which lose their fragment and trailing
// slash; a tracker key is upper case.
func normalizeKey(k CaseKey) (CaseKey, bool) {
	k.Kind = strings.ToLower(strings.TrimSpace(k.Kind))
	v := strings.TrimSpace(k.Value)
	if !keyKinds[k.Kind] || v == "" || len(v) > 500 {
		return k, false
	}
	switch k.Kind {
	case KeyIssue:
		v = strings.ToUpper(v)
	case KeyURL:
		if i := strings.IndexByte(v, '#'); i > 0 {
			v = v[:i]
		}
		v = strings.TrimRight(v, "/")
	default:
		v = strings.ToLower(v)
	}
	k.Value = v
	return k, true
}

// AddCaseKeys binds keys to a case; a key already there is left as it is. It says how many were new.
func (s *Service) AddCaseKeys(ctx context.Context, userID, caseID string, keys []CaseKey) (int, error) {
	return s.addCaseKeys(ctx, s.d.DB, userID, caseID, keys)
}

func (s *Service) addCaseKeys(ctx context.Context, q store.Q, userID, caseID string, keys []CaseKey) (int, error) {
	now := store.Ms(s.d.Now())
	added := 0
	for _, k := range keys {
		k, ok := normalizeKey(k)
		if !ok {
			continue
		}
		res, err := q.Exec(ctx, `INSERT INTO dot_case_keys (id, case_id, user_id, kind, value, created_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (case_id, kind, value) DO NOTHING`, newID("ck"), caseID, userID, k.Kind, k.Value, now)
		if err != nil {
			return added, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			added++
		}
	}
	return added, nil
}

// UpsertCaseMember adds a person to a case or changes their role.
func (s *Service) UpsertCaseMember(ctx context.Context, userID, caseID string, m CaseMember) error {
	return s.upsertCaseMember(ctx, s.d.DB, userID, caseID, m)
}

func (s *Service) upsertCaseMember(ctx context.Context, q store.Q, userID, caseID string, m CaseMember) error {
	m.PersonRef = strings.ToLower(strings.TrimSpace(m.PersonRef))
	if m.PersonRef == "" {
		return nil
	}
	switch m.Role {
	case RoleMe, RoleWaitsForMe, RoleIWaitFor, RoleObserver, RoleParticipant:
	case "":
		m.Role = RoleParticipant
	default:
		return httpx.New(http.StatusBadRequest, "bad_role", "Роль: me, waits_me, i_wait, observer или participant")
	}
	now := store.Ms(s.d.Now())
	// A plain «participant» never overrides a role that says who waits for whom.
	_, err := q.Exec(ctx, `INSERT INTO dot_case_members (id, case_id, user_id, person_ref, name, role, via, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (case_id, person_ref) DO UPDATE SET
			role = CASE WHEN excluded.role = 'participant' THEN dot_case_members.role ELSE excluded.role END,
			name = CASE WHEN excluded.name = '' THEN dot_case_members.name ELSE excluded.name END,
			via = CASE WHEN excluded.via = '' THEN dot_case_members.via ELSE excluded.via END,
			updated_at = excluded.updated_at`,
		newID("cm"), caseID, userID, m.PersonRef, clip(m.Name, 120), m.Role, clip(m.Via, 200), now, now)
	if err != nil {
		return err
	}
	_, err = s.addCaseKeys(ctx, q, userID, caseID, []CaseKey{{Kind: KeyPerson, Value: m.PersonRef}})
	return err
}

// factSubject is what makes two facts about the same thing: the subject given, else none (then only the same text
// is the same fact).
func factSubject(f CaseFact) string {
	return strings.ToLower(strings.Join(strings.Fields(f.Subject), " "))
}

// AddCaseFact writes a piece of knowledge. The same text again is not a new fact. A fact of the same subject that says
// otherwise is a contradiction: the newer one replaces the older when it is at least as sure, or comes from the
// person; else it is kept beside it as a doubt and the log says so. It gives the id of the fact that counts.
func (s *Service) AddCaseFact(ctx context.Context, userID, caseID string, f CaseFact, runID string) (string, error) {
	var id string
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		var err error
		id, err = s.addCaseFact(ctx, tx.Q(), userID, caseID, f, runID)
		return err
	})
	return id, err
}

func (s *Service) addCaseFact(ctx context.Context, q store.Q, userID, caseID string, f CaseFact, runID string) (string, error) {
	f.Text = clip(strings.Join(strings.Fields(f.Text), " "), 600)
	if f.Text == "" {
		return "", httpx.New(http.StatusBadRequest, "empty_fact", "Пустой факт")
	}
	if f.Kind == "" {
		f.Kind = "fact"
	}
	if f.SourceKind == "" {
		f.SourceKind = "agent"
	}
	if f.CreatedBy == "" {
		f.CreatedBy = "agent"
	}
	if f.CreatedBy == "person" || f.SourceKind == "person" {
		f.Confidence = 1
	}
	if f.Confidence <= 0 || f.Confidence > 1 {
		f.Confidence = 0.6
	}
	now := store.Ms(s.d.Now())
	if f.EstablishedAt == 0 {
		f.EstablishedAt = now
	}
	live, err := s.caseFacts(ctx, q, caseID, false)
	if err != nil {
		return "", err
	}
	subj := factSubject(f)
	var older *CaseFact
	for i := range live {
		if strings.EqualFold(live[i].Text, f.Text) && f.Status != FactRemoved {
			return live[i].ID, nil
		}
		if older == nil && ((subj != "" && factSubject(live[i]) == subj) || (f.Status == FactRemoved && strings.EqualFold(live[i].Text, f.Text))) {
			older = &live[i]
		}
	}
	if f.Status == FactRemoved {
		if older == nil {
			return "", nil
		}
		if _, err := q.Exec(ctx, `UPDATE dot_case_facts SET replaced_by = ?, replaced_at = ? WHERE id = ?`, FactRemoved, now, older.ID); err != nil {
			return "", err
		}
		undo := &undoOp{Restore: []undoRow{{Table: "dot_case_facts", ID: older.ID, Set: map[string]any{"replaced_by": "", "replaced_at": 0}}}}
		_, err := s.appendCaseLog(ctx, q, userID, caseID, CaseLogEntry{Actor: f.CreatedBy, Kind: "fact", Summary: "снято: " + older.Text,
			Why: firstNonEmpty(f.Why, f.Text), Ref: f.SourceRef, RunID: runID}, undo)
		return older.ID, err
	}
	f.ID = newID("cf")
	person := f.CreatedBy == "person" || f.SourceKind == "person"
	// Two sources that say otherwise about the same thing (the chat one thing, the call another) are a conflict and a
	// question to the person, not a silent choice — unless the newer one says the thing changed (supersede, with why)
	// or comes from the person (the roast of 06.12, D.3).
	disputed := older != nil && !person && (f.Status != FactSupersede || conflictingFactDates(*older, f))
	replaces := older != nil && !disputed
	disputedWith := ""
	if disputed {
		disputedWith = older.ID
	}
	if _, err := q.Exec(ctx, `INSERT INTO dot_case_facts (id, case_id, user_id, kind, subject, text, source_kind, source_ref, confidence, created_by,
		established_at, created_at, disputed_with, quote) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, f.ID, caseID, userID, f.Kind, clip(f.Subject, 200), f.Text,
		f.SourceKind, clip(f.SourceRef, 300), f.Confidence, f.CreatedBy, f.EstablishedAt, now, disputedWith, clip(f.Quote, 400)); err != nil {
		return "", err
	}
	undo := &undoOp{Delete: []undoRow{{Table: "dot_case_facts", ID: f.ID}}}
	entry := CaseLogEntry{Actor: f.CreatedBy, Kind: "fact", Summary: layerKindRu(f.Kind) + ": " + f.Text, Ref: f.SourceRef, RunID: runID}
	switch {
	case replaces:
		if _, err := q.Exec(ctx, `UPDATE dot_case_facts SET replaced_by = ?, replaced_at = ? WHERE id = ?`, f.ID, now, older.ID); err != nil {
			return "", err
		}
		undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_facts", ID: older.ID, Set: map[string]any{"replaced_by": "", "replaced_at": 0}})
		entry.Why = strings.TrimSpace("изменилось: было «" + clip(older.Text, 200) + "» " + f.Why)
	case disputed:
		if _, err := q.Exec(ctx, `UPDATE dot_case_facts SET disputed_with = ? WHERE id = ?`, f.ID, older.ID); err != nil {
			return "", err
		}
		undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_facts", ID: older.ID, Set: map[string]any{"disputed_with": older.DisputedWith}})
		entry.Kind = "question"
		entry.Why = fmt.Sprintf("расходится: %s говорит «%s», %s — «%s»; спросить человека", older.SourceKind, clip(older.Text, 200), f.SourceKind, clip(f.Text, 200))
	}
	if _, err := s.appendCaseLog(ctx, q, userID, caseID, entry, undo); err != nil {
		return "", err
	}
	return f.ID, nil
}

// The statuses a fact of a report may carry.
const (
	FactSupersede = "supersede" // the thing changed: the new fact replaces the old one of its subject
	FactRemoved   = "removed"   // the item is off: done, cancelled, no longer true
	FactUndone    = "undone"    // an edit of the agent rolled back; the row stays in the history
	FactDisputed  = "disputed"  // another source says otherwise: a question to the person
)

// casePatch is a change of a case's state under compare-and-set.
type casePatch struct {
	Phase         *string
	Lifecycle     *string
	WaitingOn     *string
	Attention     *string
	AttentionWhy  *string
	AttentionTill *int64
	Importance    *int
	CardMessageID *string
	Resolution    *string
	CloseReason   *string
	LastEventAt   *int64
	LastMachine   *string
	LastConv      *string
	ReviewedAt    *int64
}

// ErrCaseChanged is a compare-and-set that lost: someone changed the case since it was read.
var ErrCaseChanged = httpx.New(http.StatusConflict, "case_changed", "Дело изменилось с тех пор, как его прочитали: прочитай снова")

// patchCaseState changes the state when its version is still expect (0 skips the check) and raises the version. It
// returns the undo of the change.
func (s *Service) patchCaseState(ctx context.Context, q store.Q, caseID string, expect int64, p casePatch) (undoRow, error) {
	cur, err := s.caseState(ctx, q, caseID)
	if err != nil {
		return undoRow{}, err
	}
	if expect != 0 && cur.Version != expect {
		return undoRow{}, ErrCaseChanged
	}
	sets := []string{"version = version + 1", "updated_at = ?"}
	args := []any{store.Ms(s.d.Now())}
	prev := map[string]any{}
	add := func(col string, v any, old any) {
		sets = append(sets, col+" = ?")
		args = append(args, v)
		prev[col] = old
	}
	if p.Phase != nil {
		add("phase", *p.Phase, cur.Phase)
	}
	if p.Lifecycle != nil {
		add("lifecycle", *p.Lifecycle, cur.Lifecycle)
	}
	if p.WaitingOn != nil {
		add("waiting_on", *p.WaitingOn, cur.WaitingOn)
	}
	if p.Attention != nil {
		add("attention", *p.Attention, cur.Attention)
	}
	if p.AttentionWhy != nil {
		add("attention_why", *p.AttentionWhy, cur.AttentionWhy)
	}
	if p.AttentionTill != nil {
		add("attention_until", *p.AttentionTill, cur.AttentionUntil)
	}
	if p.Importance != nil {
		add("importance", *p.Importance, cur.Importance)
	}
	if p.CardMessageID != nil {
		add("card_message_id", *p.CardMessageID, cur.CardMessageID)
	}
	if p.Resolution != nil {
		add("resolution", *p.Resolution, cur.Resolution)
	}
	if p.CloseReason != nil {
		add("close_reason", *p.CloseReason, cur.CloseReason)
	}
	if p.LastEventAt != nil {
		sets = append(sets, "last_event_at = ?")
		args = append(args, *p.LastEventAt)
	}
	if p.LastMachine != nil {
		sets = append(sets, "last_machine_id = ?")
		args = append(args, *p.LastMachine)
	}
	if p.LastConv != nil {
		sets = append(sets, "last_conversation_id = ?")
		args = append(args, *p.LastConv)
	}
	if p.ReviewedAt != nil {
		sets = append(sets, "reviewed_at = ?")
		args = append(args, *p.ReviewedAt)
	}
	args = append(args, caseID, cur.Version)
	res, err := q.Exec(ctx, `UPDATE dot_case_state SET `+strings.Join(sets, ", ")+` WHERE case_id = ? AND version = ?`, args...)
	if err != nil {
		return undoRow{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return undoRow{}, ErrCaseChanged
	}
	return undoRow{Table: "dot_case_state", ID: caseID, Set: prev}, nil
}

// SetCasePhase moves a case to a phase with why; resolving or cancelling closes its head too, so its alarm stops, and
// reopening brings it back. expect is the version read (0: no check).
func (s *Service) SetCasePhase(ctx context.Context, userID, caseID, phase, resolution, why, actor string, expect int64) error {
	switch phase {
	case PhaseOpen, PhaseInProgress, PhaseWaiting, PhaseDormant, PhaseResolved, PhaseCancelled:
	default:
		return httpx.New(http.StatusBadRequest, "bad_phase", "Состояние: open, in_progress, waiting, dormant, resolved или cancelled")
	}
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		return s.setCasePhase(ctx, tx.Q(), userID, caseID, phase, resolution, why, actor, expect, "")
	})
}

// SetCaseLifecycle switches a case between finite and ongoing.
func (s *Service) SetCaseLifecycle(ctx context.Context, userID, caseID, lifecycle, why, actor string) error {
	if lifecycle != LifecycleFinite && lifecycle != LifecycleOngoing {
		return httpx.New(http.StatusBadRequest, "bad_lifecycle", "Тип цикла: finite или ongoing")
	}
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		caseID = s.resolveMerged(ctx, q, caseID)
		it, err := s.isCase(ctx, q, userID, caseID)
		if err != nil {
			return err
		}
		if err := s.ensureCaseState(ctx, q, it); err != nil {
			return err
		}
		u, err := s.patchCaseState(ctx, q, caseID, 0, casePatch{Lifecycle: &lifecycle})
		if err != nil {
			return err
		}
		_, err = s.appendCaseLog(ctx, q, userID, caseID, CaseLogEntry{Actor: actor, Kind: "lifecycle", Summary: "цикл: " + lifecycle, Why: why}, &undoOp{Restore: []undoRow{u}})
		return err
	})
}

func (s *Service) setCasePhase(ctx context.Context, q store.Q, userID, caseID, phase, resolution, why, actor string, expect int64, runID string) error {
	it, err := s.isCase(ctx, q, userID, caseID)
	if err != nil {
		return err
	}
	if err := s.ensureCaseState(ctx, q, it); err != nil {
		return err
	}
	p := casePatch{Phase: &phase}
	closing := phase == PhaseResolved || phase == PhaseCancelled
	if closing {
		empty, attention, zero := "", AttnClosed, int64(0)
		p.WaitingOn, p.Attention, p.AttentionWhy, p.AttentionTill = &empty, &attention, &empty, &zero
		r := clip(strings.TrimSpace(resolution), 600)
		p.Resolution = &r
		reason := clip(why, 300)
		p.CloseReason = &reason
	} else if it.Status == StatusDone || it.Status == StatusArchived {
		attention := AttnFYI
		p.Attention = &attention
	}
	stUndo, err := s.patchCaseState(ctx, q, caseID, expect, p)
	if err != nil {
		return err
	}
	undo := &undoOp{Restore: []undoRow{stUndo}}
	status := StatusActive
	if closing {
		status = StatusDone
		if phase == PhaseCancelled {
			status = StatusArchived
		}
	}
	if status != it.Status || closing && it.WakeAt != 0 {
		now := store.Ms(s.d.Now())
		wake := it.WakeAt
		if closing {
			wake = 0
		}
		if _, err := q.Exec(ctx, `UPDATE dot_watch_items SET status = ?, wake_at = ?, updated_at = ? WHERE id = ?`, status, wake, now, caseID); err != nil {
			return err
		}
		undo.Restore = append(undo.Restore, undoRow{Table: "dot_watch_items", ID: caseID, Set: map[string]any{"status": it.Status, "wake_at": it.WakeAt}})
	}
	kind := "phase"
	switch {
	case closing:
		kind = "close"
	case it.Status == StatusDone || it.Status == StatusArchived:
		kind = "reopen"
	}
	summary := "состояние: " + phaseRu(phase)
	if closing && resolution != "" {
		summary += " — " + clip(resolution, 300)
	}
	_, err = s.appendCaseLog(ctx, q, userID, caseID, CaseLogEntry{Actor: actor, Kind: kind, Summary: summary, Why: why, RunID: runID}, undo)
	return err
}

func phaseRu(p string) string {
	switch p {
	case PhaseOpen:
		return "открыто"
	case PhaseInProgress:
		return "в работе"
	case PhaseWaiting:
		return "ждёт"
	case PhaseDormant:
		return "спит (повторяющийся трек)"
	case PhaseResolved:
		return "решено"
	case PhaseCancelled:
		return "отменено"
	}
	return p
}

// UpsertMark writes a mark into a case. A live mark of the same key (the same plan: «рейс в Сингапур») that says a
// different time is moved: it becomes «moved» with a link to the new version, the new one is written, and the log
// keeps both; the same time again only refreshes its confidence and source. The alarm of the case is recomputed.
func (s *Service) UpsertMark(ctx context.Context, userID, caseID string, in CaseMark, why, runID string) (CaseMark, bool, error) {
	var out CaseMark
	var moved bool
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		var err error
		out, moved, err = s.upsertMark(ctx, tx.Q(), userID, caseID, in, why, runID)
		return err
	})
	if err == nil {
		s.refreshCaseAlarm(ctx, userID, out.CaseID)
		s.afterMarkWritten(ctx, userID, out)
	}
	return out, moved, err
}

func sameTime(a, b CaseMark) bool {
	return a.Kind == b.Kind && a.At == b.At && a.EndAt == b.EndAt && a.RRule == b.RRule && a.Until == b.Until &&
		a.WaitMs == b.WaitMs && a.AwaitDir == b.AwaitDir && a.DurationMs == b.DurationMs && a.OffsetMs == b.OffsetMs && a.AnchorMark == b.AnchorMark &&
		a.AnchorWatch == b.AnchorWatch && encodeExdates(a.Exdates) == encodeExdates(b.Exdates)
}

func (s *Service) upsertMark(ctx context.Context, q store.Q, userID, caseID string, in CaseMark, why, runID string) (CaseMark, bool, error) {
	caseID = s.resolveMerged(ctx, q, caseID)
	it, err := s.isCase(ctx, q, userID, caseID)
	if err != nil {
		return CaseMark{}, false, err
	}
	if err := s.ensureCaseState(ctx, q, it); err != nil {
		return CaseMark{}, false, err
	}
	m, err := normalizeMark(in)
	if err != nil {
		return CaseMark{}, false, httpx.New(http.StatusBadRequest, "bad_mark", err.Error())
	}
	// Ongoing tracks (e.g. recurring trainings/sessions) must never collapse separate-day events into one "moved" mark
	// even if the agent omitted seriesId/episodeId.
	if m.Kind == MarkEvent && m.At > 0 && m.SeriesID == "" && m.EpisodeID == "" {
		if st, serr := s.caseState(ctx, q, caseID); serr == nil && st.Lifecycle == LifecycleOngoing {
			m.EpisodeID = time.UnixMilli(m.At).In(markZone(m.TZ)).Format("2006-01-02")
		}
	}
	m.Key = markKey(m)
	m.CaseID, m.UserID = caseID, userID
	marks, err := s.caseMarks(ctx, q, caseID)
	if err != nil {
		return CaseMark{}, false, err
	}
	now := store.Ms(s.d.Now())
	var prev *CaseMark
	canonNew := canonicalMarkLabel(m.Label)
	for i := range marks {
		if !marks[i].live() {
			continue
		}
		if marks[i].Key == m.Key {
			prev = &marks[i]
			break
		}
		if m.replyOrigin != nil || strings.HasPrefix(marks[i].Key, questionKeyPrefix) {
			continue
		}
		// Rolling-upgrade dedup: match legacy keys (e.g. "deadline:дз-8" vs "deadline:дз8") for non-series marks.
		if m.SeriesID == "" && m.EpisodeID == "" && marks[i].SeriesID == "" && marks[i].EpisodeID == "" &&
			marks[i].Kind == m.Kind && canonNew != "" && canonicalMarkLabel(marks[i].Label) == canonNew {
			prev = &marks[i]
			break
		}
	}
	if prev != nil && conflictsWithDeadline(*prev, m) {
		return CaseMark{}, false, errConflictingDate
	}
	if prev != nil && sameTime(*prev, m) {
		needUpdate := m.Confidence > prev.Confidence ||
			(m.SourceRef != "" && prev.SourceRef == "") ||
			(m.Stakes != "" && m.Stakes != prev.Stakes) ||
			(m.Effort != "" && m.Effort != prev.Effort)
		if needUpdate {
			conf := max(m.Confidence, prev.Confidence)
			src := firstNonEmpty(prev.SourceRef, m.SourceRef)
			stakes := firstNonEmpty(m.Stakes, prev.Stakes)
			effort := firstNonEmpty(m.Effort, prev.Effort)
			if _, err := q.Exec(ctx, `UPDATE dot_case_marks SET confidence = ?, source_ref = ?, stakes = ?, effort = ?, updated_at = ? WHERE id = ?`,
				conf, src, stakes, effort, now, prev.ID); err != nil {
				return CaseMark{}, false, err
			}
			prev.Confidence, prev.SourceRef, prev.Stakes, prev.Effort = conf, src, stakes, effort
		}
		prev.replyOrigin = m.replyOrigin
		return *prev, false, nil
	}
	m.ID = newID("mk")
	m.CreatedAt, m.UpdatedAt = now, now
	if m.Status == "" || m.Status == MarkMoved {
		m.Status = MarkFuture
	}
	if m.WatcherID == "" && prev != nil {
		m.WatcherID = prev.WatcherID
	}
	soft := 0
	if m.SoftEdges {
		soft = 1
	}
	needsRev := 0
	if m.NeedsReview {
		needsRev = 1
	}
	if prev != nil && m.Revision <= prev.Revision {
		m.Revision = prev.Revision + 1
	}
	if _, err := q.Exec(ctx, `INSERT INTO dot_case_marks (`+markColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.CaseID, m.UserID, m.Kind, m.Label, m.Key, m.At, m.EndAt, soft, m.RRule, encodeExdates(m.Exdates), m.Until, m.AnchorMark, m.AnchorWatch,
		m.OffsetMs, m.AwaitFrom, m.AwaitThread, m.AwaitMessage, m.AwaitDir, m.WaitMs, m.DurationMs, m.Precision, m.TZ, m.SourceKind, m.SourceRef, m.Confidence,
		m.Status, "", m.WatcherID, m.CreatedBy, m.ReachedAt, m.DoneAt, m.SeriesID, m.EpisodeID, m.Revision, needsRev, m.Stakes, m.Effort, m.CreatedAt, m.UpdatedAt); err != nil {
		return CaseMark{}, false, err
	}
	undo := &undoOp{Delete: []undoRow{{Table: "dot_case_marks", ID: m.ID}}}
	entry := CaseLogEntry{Actor: m.CreatedBy, Kind: "mark", Summary: "отметка: " + describeMark(m, s.d.Now()), Why: why, Ref: m.SourceRef, RunID: runID}
	if prev != nil {
		// Atomic CAS on the predecessor prevents concurrent transactions in PostgreSQL from creating two live successors.
		res, err := q.Exec(ctx, `UPDATE dot_case_marks SET status = ?, superseded_by = ?, updated_at = ? WHERE id = ? AND status IN (?, ?)`,
			MarkMoved, m.ID, now, prev.ID, MarkFuture, MarkReached)
		if err != nil {
			return CaseMark{}, false, err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return CaseMark{}, false, ErrCaseChanged
		}
		moved, err := repointAnchors(ctx, q, userID, prev.ID, m.ID, now)
		if err != nil {
			return CaseMark{}, false, err
		}
		undo.Restore = append(moved, undoRow{Table: "dot_case_marks", ID: prev.ID, Set: map[string]any{"status": prev.Status, "superseded_by": ""}})
		entry.Summary = "отметка перенесена: " + describeMark(*prev, s.d.Now()) + " → " + describeMark(m, s.d.Now())
	}
	if _, err := s.appendCaseLog(ctx, q, userID, caseID, entry, undo); err != nil {
		return CaseMark{}, false, err
	}
	if _, err := q.Exec(ctx, `UPDATE dot_case_state SET version = version + 1, updated_at = ? WHERE case_id = ?`, now, caseID); err != nil {
		return CaseMark{}, false, err
	}
	return m, prev != nil, nil
}

// MoveMark atomically reschedules an existing live mark in one transaction (Red-Team R08):
// the old mark transitions to MarkMoved pointing at the new mark, revision increments, and dependent open marks of the
// same case can be flagged with needs_review=1 when cascadeReview is true (e.g. flight reschedule -> review hotel).
func (s *Service) MoveMark(ctx context.Context, userID, oldMarkID string, replacement CaseMark, why, runID string, cascadeReview bool) (CaseMark, error) {
	var out CaseMark
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		prev, err := s.getMark(ctx, q, userID, oldMarkID)
		if err != nil {
			return err
		}
		if !prev.live() {
			return httpx.New(http.StatusConflict, "mark_not_live", "Исходная отметка уже закрыта или перенесена")
		}
		if replacement.Kind == "" {
			replacement.Kind = prev.Kind
		}
		if replacement.Label == "" {
			replacement.Label = prev.Label
		}
		if replacement.TZ == "" {
			replacement.TZ = prev.TZ
		}
		if replacement.SeriesID == "" {
			replacement.SeriesID = prev.SeriesID
		}
		if replacement.Key == "" && prev.SeriesID == "" && prev.EpisodeID == "" && prev.Key != "" {
			replacement.Key = prev.Key
		}
		if replacement.WatcherID == "" {
			replacement.WatcherID = prev.WatcherID
		}
		if replacement.Stakes == "" {
			replacement.Stakes = prev.Stakes
		}
		if replacement.Effort == "" {
			replacement.Effort = prev.Effort
		}
		m, err := normalizeMark(replacement)
		if err != nil {
			return httpx.New(http.StatusBadRequest, "bad_mark", err.Error())
		}
		if conflictsWithDeadline(prev, m) {
			return errConflictingDate
		}
		m.ID = newID("mk")
		m.CaseID, m.UserID = prev.CaseID, userID
		m.Key = markKey(m)
		m.Revision = prev.Revision + 1
		now := store.Ms(s.d.Now())
		m.CreatedAt, m.UpdatedAt = now, now
		m.Status = MarkFuture
		soft := 0
		if m.SoftEdges {
			soft = 1
		}
		// Atomic CAS on prev BEFORE inserting m: in PostgreSQL READ COMMITTED, two concurrent MoveMark calls serialize
		// on prev's row lock and the second one sees RowsAffected()==0 -> rolls back cleanly with ErrCaseChanged.
		res, err := q.Exec(ctx, `UPDATE dot_case_marks SET status = ?, superseded_by = ?, updated_at = ? WHERE id = ? AND user_id = ? AND status IN (?, ?)`,
			MarkMoved, m.ID, now, prev.ID, userID, MarkFuture, MarkReached)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return ErrCaseChanged
		}
		if _, err := q.Exec(ctx, `INSERT INTO dot_case_marks (`+markColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.CaseID, m.UserID, m.Kind, m.Label, m.Key, m.At, m.EndAt, soft, m.RRule, encodeExdates(m.Exdates), m.Until, m.AnchorMark, m.AnchorWatch,
			m.OffsetMs, m.AwaitFrom, m.AwaitThread, m.AwaitMessage, m.AwaitDir, m.WaitMs, m.DurationMs, m.Precision, m.TZ, m.SourceKind, m.SourceRef, m.Confidence,
			m.Status, "", m.WatcherID, m.CreatedBy, m.ReachedAt, m.DoneAt, m.SeriesID, m.EpisodeID, m.Revision, 0, m.Stakes, m.Effort, m.CreatedAt, m.UpdatedAt); err != nil {
			return err
		}
		// Dependent conditional marks anchored on prev go with the moved mark.
		moved, err := repointAnchors(ctx, q, userID, prev.ID, m.ID, now)
		if err != nil {
			return err
		}
		undo := &undoOp{
			Delete:  []undoRow{{Table: "dot_case_marks", ID: m.ID}},
			Restore: append(moved, undoRow{Table: "dot_case_marks", ID: prev.ID, Set: map[string]any{"status": prev.Status, "superseded_by": ""}}),
		}
		if cascadeReview {
			rows, err := q.Query(ctx, `SELECT id FROM dot_case_marks WHERE case_id = ? AND user_id = ? AND id NOT IN (?, ?) AND status IN (?, ?)`,
				prev.CaseID, userID, prev.ID, m.ID, MarkFuture, MarkReached)
			if err != nil {
				return err
			}
			var depIDs []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				depIDs = append(depIDs, id)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, did := range depIDs {
				if _, err := q.Exec(ctx, `UPDATE dot_case_marks SET needs_review = 1, updated_at = ? WHERE id = ?`, now, did); err != nil {
					return err
				}
				undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_marks", ID: did, Set: map[string]any{"needs_review": 0}})
			}
		}
		entry := CaseLogEntry{
			Actor:   m.CreatedBy,
			Kind:    "mark",
			Summary: "отметка перенесена: " + describeMark(prev, s.d.Now()) + " → " + describeMark(m, s.d.Now()),
			Why:     why,
			Ref:     m.SourceRef,
			RunID:   runID,
		}
		if _, err := s.appendCaseLog(ctx, q, userID, prev.CaseID, entry, undo); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE dot_case_state SET version = version + 1, updated_at = ? WHERE case_id = ?`, now, prev.CaseID); err != nil {
			return err
		}
		out = m
		return nil
	})
	if err == nil {
		s.refreshCaseAlarm(ctx, userID, out.CaseID)
		s.afterMarkWritten(ctx, userID, out)
	}
	return out, err
}

// SetMarkStatus marks a mark done or cancelled (or back to future) with why; a conditional mark anchored on it gets
// its time.
func (s *Service) SetMarkStatus(ctx context.Context, userID, markID, status, why, actor string) (CaseMark, error) {
	switch status {
	case MarkDone, MarkCancelled, MarkFuture, MarkReached:
	default:
		return CaseMark{}, httpx.New(http.StatusBadRequest, "bad_status", "Статус отметки: done, cancelled, future или reached")
	}
	var out CaseMark
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		var err error
		out, err = s.setMarkStatus(ctx, tx.Q(), userID, markID, status, why, actor, "")
		return err
	})
	if err == nil {
		s.refreshCaseAlarm(ctx, userID, out.CaseID)
	}
	return out, err
}

func (s *Service) setMarkStatus(ctx context.Context, q store.Q, userID, markID, status, why, actor, runID string) (CaseMark, error) {
	m, err := s.getMark(ctx, q, userID, markID)
	if err != nil {
		return m, err
	}
	if m.Status == status {
		return m, nil
	}
	if m.Status == MarkMoved {
		return m, httpx.New(http.StatusConflict, "mark_moved", "Отметка перенесена, меняй её новую версию "+m.SupersededBy)
	}
	now := store.Ms(s.d.Now())
	undo := &undoOp{Restore: []undoRow{{Table: "dot_case_marks", ID: m.ID, Set: map[string]any{"status": m.Status, "done_at": m.DoneAt}}}}
	doneAt := m.DoneAt
	if status == MarkDone {
		doneAt = now
	}
	if _, err := q.Exec(ctx, `UPDATE dot_case_marks SET status = ?, done_at = ?, updated_at = ? WHERE id = ?`, status, doneAt, now, m.ID); err != nil {
		return m, err
	}
	prevStatus := m.Status
	m.Status, m.DoneAt = status, doneAt
	if status == MarkDone || status == MarkReached {
		rows, err := q.Query(ctx, `SELECT `+markSelectColumns+` FROM dot_case_marks WHERE anchor_mark = ? AND user_id = ? AND status = ? AND at = 0`, m.ID, userID, MarkFuture)
		if err != nil {
			return m, err
		}
		var deps []CaseMark
		for rows.Next() {
			d, err := scanMark(rows)
			if err != nil {
				rows.Close()
				return m, err
			}
			deps = append(deps, d)
		}
		rows.Close()
		for _, d := range deps {
			at := now + d.OffsetMs
			if _, err := q.Exec(ctx, `UPDATE dot_case_marks SET at = ?, updated_at = ? WHERE id = ?`, at, now, d.ID); err != nil {
				return m, err
			}
			undo.Restore = append(undo.Restore, undoRow{Table: "dot_case_marks", ID: d.ID, Set: map[string]any{"at": 0}})
		}
	}
	summary := fmt.Sprintf("отметка %s → %s: %s", markStatusRu(prevStatus), markStatusRu(status), describeMark(m, s.d.Now()))
	if _, err := s.appendCaseLog(ctx, q, userID, m.CaseID, CaseLogEntry{Actor: actor, Kind: "mark", Summary: summary, Why: why, RunID: runID}, undo); err != nil {
		return m, err
	}
	_, err = q.Exec(ctx, `UPDATE dot_case_state SET version = version + 1, updated_at = ? WHERE case_id = ?`, now, m.CaseID)
	return m, err
}

// MarkFulfilled is what a watcher on the bus calls when the condition of a mark came true: an awaited reply
// came, the anchor event happened. The mark is done with the evidence in the log; marks anchored on it get their time.
func (s *Service) MarkFulfilled(ctx context.Context, owner, markID, evidence string) error {
	m, err := s.SetMarkStatus(ctx, owner, markID, MarkDone, clip(evidence, 400), "hub")
	if err != nil {
		return err
	}
	if m.Kind == MarkConditional {
		return nil
	}
	// A conditional mark anchored on a watcher of this mark's case resolves too.
	return s.resolveWatchAnchors(ctx, owner, m.WatcherID)
}

// resolveWatchAnchors gives a time to the conditional marks anchored on a watcher that fired.
func (s *Service) resolveWatchAnchors(ctx context.Context, owner, watchID string) error {
	if watchID == "" {
		return nil
	}
	now := store.Ms(s.d.Now())
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_case_marks SET at = ? + offset_ms, updated_at = ? WHERE user_id = ? AND anchor_watch = ? AND status = ? AND at = 0`,
		now, now, owner, watchID, MarkFuture)
	return err
}

// refreshCaseAlarm sets the case head's wake_at to the next alarm of its marks, so FireDueAlarms wakes the case when
// a mark needs it; a case whose alarm had fired becomes active again when a later mark waits. A wake set by hand (a
// snooze, --watch-wake of a report: any future wake_at that is not the alarm the hub computed last) is kept when it
// comes first — the cases of HRN-1916 keep working.
func (s *Service) refreshCaseAlarm(ctx context.Context, userID, caseID string) {
	c, err := s.GetCase(ctx, userID, caseID)
	if err != nil || c.ID != caseID || !c.activeForTime() {
		return
	}
	var lastAlarm int64
	_ = s.d.DB.QueryRow(ctx, `SELECT alarm_at FROM dot_case_state WHERE case_id = ?`, caseID).Scan(&lastAlarm)
	alarm := c.Time.Alarm
	marked := false
	for _, m := range c.Marks {
		if m.live() {
			marked = true
			break
		}
	}
	if !marked && lastAlarm == 0 {
		return // a case without marks keeps the wake_at an agent set by hand
	}
	now := store.Ms(s.d.Now())
	wake := alarm
	if manual := c.WakeAt; manual > now && manual != lastAlarm && (wake == 0 || manual < wake) {
		wake = manual
	}
	status := c.Status
	if wake > 0 && status == StatusFired {
		status = StatusActive
	}
	s.noted(s.d.DB.Exec(ctx, `UPDATE dot_case_state SET alarm_at = ? WHERE case_id = ?`, alarm, caseID))
	if wake == c.WakeAt && status == c.Status {
		return
	}
	// A concurrent close, dismissal or snooze owns the newer state.
	s.noted(s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET wake_at = ?, status = ?, updated_at = ?
		WHERE id = ? AND user_id = ? AND status = ? AND wake_at = ?`, wake, status, now, caseID, userID, c.Status, c.WakeAt))
}

// TickCaseMarks moves marks whose time passed to «reached» (an overdue deadline, an expired wait, a past event) and
// writes it in their case's history once; the alarm of the case already woke it. It runs in the service's tick.
func (s *Service) TickCaseMarks(ctx context.Context) error {
	now := s.d.Now()
	cur := store.Ms(now)
	rows, err := s.d.DB.Query(ctx, `SELECT `+markSelectColumns+` FROM dot_case_marks m WHERE status = ? AND kind IN (?, ?, ?, ?, ?) AND at > 0 AND at <= ? AND `+activeTimedCase+` LIMIT 200`,
		MarkFuture, MarkDeadline, MarkEvent, MarkWindow, MarkAwaiting, MarkConditional, cur)
	if err != nil {
		return err
	}
	var due []CaseMark
	for rows.Next() {
		m, err := scanMark(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if end := m.End(now); end > 0 && end <= cur {
			due = append(due, m)
		}
	}
	rows.Close()
	for _, m := range due {
		res, err := s.d.DB.Exec(ctx, `UPDATE dot_case_marks AS m SET status = ?, reached_at = ?, updated_at = ? WHERE id = ? AND status = ? AND `+activeTimedCase,
			MarkReached, cur, cur, m.ID, MarkFuture)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		summary := "наступило: " + describeMark(m, now)
		switch m.Kind {
		case MarkAwaiting:
			summary = "так и не ответили: " + describeMark(m, now)
		case MarkDeadline:
			summary = "срок прошёл: " + describeMark(m, now)
		}
		s.noted(s.appendCaseLog(ctx, s.d.DB, m.UserID, m.CaseID, CaseLogEntry{Kind: "mark", Summary: summary,
			Ref: m.ID}, &undoOp{Restore: []undoRow{{Table: "dot_case_marks", ID: m.ID, Set: map[string]any{"status": MarkFuture}}}}))
	}
	return nil
}

// caseWakeReason says why a case woke now, from its marks: an awaited reply that never came, a deadline close or past,
// an event about to start or just over. Empty when no mark explains it.
func caseWakeReason(c Case, now time.Time) string {
	var lines []string
	for _, m := range c.Time.Unanswered {
		lines = append(lines, "так и не ответили: "+describeMark(m, now))
	}
	for _, m := range c.Time.Overdue {
		lines = append(lines, "просрочено: "+describeMark(m, now))
	}
	for _, m := range c.Time.DueSoon {
		lines = append(lines, "скоро: "+describeMark(m, now))
	}
	cur := now.UnixMilli()
	for _, m := range c.Marks {
		if m.Kind == MarkEvent && m.EndAt > 0 && m.EndAt <= cur && m.EndAt > cur-int64(6*time.Hour/time.Millisecond) {
			lines = append(lines, "только что прошло: "+describeMark(m, now))
		}
	}
	return strings.Join(lines, "\n")
}

// afterMarkWritten asks a watcher on the bus for a mark that waits for something: an awaited reply, an
// anchor event. Without the watcher engine the alarm of the mark still wakes the case when its wait is over.
func (s *Service) afterMarkWritten(ctx context.Context, userID string, m CaseMark) {
	if caseWatchHook == nil || m.WatcherID != "" || !m.live() {
		return
	}
	var spec caseWatchRequest
	switch m.Kind {
	case MarkAwaiting:
		if m.AwaitThread == "" {
			return
		}
		spec = caseWatchRequest{Kind: "reply", Thread: m.AwaitThread, NotMine: true, AfterMsg: m.AwaitMessage,
			Question: m.Label, Until: m.At + m.WaitMs, MarkID: m.ID}
		if m.replyOrigin != nil {
			spec.origin, spec.Connection = m.replyOrigin, m.replyOrigin.connection
		} else if strings.HasPrefix(m.Key, questionKeyPrefix) {
			return // never turn a scoped subscription into a thread-wide one
		}
	default:
		return
	}
	id, err := caseWatchHook(ctx, s, userID, m.CaseID, spec)
	if err != nil || id == "" {
		if err != nil {
			s.d.Log.Warn("dot case mark: watcher not created", "mark", m.ID, "error", err)
		}
		return
	}
	s.noted(s.d.DB.Exec(ctx, `UPDATE dot_case_marks SET watcher_id = ? WHERE id = ?`, id, m.ID))
}

// caseWatchRequest is what a mark asks of a watcher; HRN-2043 maps it onto its CaseWatchSpec.
type caseWatchRequest struct {
	origin                         *journalKey
	Kind, Thread, Connection, Type string
	NotMine                        bool
	AfterMsg, Question             string
	Until                          int64
	MarkID                         string
}

// caseWatchHook creates a watcher on the bus for a case (HRN-2043 assigns it); nil leaves marks to their alarms.
var caseWatchHook func(ctx context.Context, s *Service, owner, caseID string, spec caseWatchRequest) (string, error)
