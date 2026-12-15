package automations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Only the user's signed in web session can consent to this action. Nothing
// supplied to the agent API, including an autonomy string, grants that right.
type replyTransport interface {
	Connection(context.Context, string) (sources.Connection, error)
	ReplyAutomation(context.Context, string, string, int64, string, string, string, string) (string, error)
}

type replyPermit struct {
	Approved   bool   `json:"approved"`
	Available  bool   `json:"available"`
	Revision   string `json:"revision"`
	UpdatedAt  string `json:"updatedAt"`
	Connection string `json:"connection"`
	Thread     string `json:"thread"`
	Reason     string `json:"reason,omitempty"`
	version    int64
	granted    int64
}

func replyScope(r Rule) bool {
	if r.Routine == nil || r.Routine.Workflow == nil || r.Routine.Autonomy != "act" {
		return false
	}
	w := r.Routine.Workflow
	if w.Listen == nil || w.Execution == "script" || len(w.Listen.Threads) != 1 || len(w.Listen.Types) != 1 || w.Listen.Types[0] != "chat.message" {
		return false
	}
	group, ok := strings.CutPrefix(w.Listen.Threads[0], "tg:")
	id, err := strconv.ParseInt(group, 10, 64)
	return ok && err == nil && id < 0 && strconv.FormatInt(id, 10) == group
}

func (s *Service) permitFor(ctx context.Context, r Rule) replyPermit {
	view := replyPermit{UpdatedAt: r.UpdatedAt, Reason: "Для автоответа требуется одна группа управляемого Telegram-бота"}
	if !replyScope(r) || s.replies == nil || s.bus == nil {
		return view
	}
	l := r.Routine.Workflow.Listen
	view.Connection, view.Thread = l.Connection, l.Threads[0]
	c, err := s.replies.Connection(ctx, l.Connection)
	if err != nil || c.Owner != r.OwnerID || c.ID != l.Connection || c.Scope != sources.ScopeUser || !c.Managed || c.Kind != "connector" || c.Config["connector"] != "telegram-bot" || c.Version <= 0 {
		return view
	}
	view.version = c.Version
	// Bind approval to the complete definition and all source identities.
	revisions := map[string]int64{c.ID: c.Version}
	for _, g := range r.Routine.Workflow.Grants {
		src, err := s.replies.Connection(ctx, g.Connection)
		if err != nil || src.Owner != r.OwnerID || !src.Managed {
			return view
		}
		revisions[g.Connection] = src.Version
	}
	raw, _ := json.Marshal([]any{r.ID, r.OwnerID, r.UpdatedAt, r.Name, r.PromptTemplate, r.Model, r.Trigger, r.Routine, revisions})
	view.Revision = fmt.Sprintf("%x", sha256.Sum256(raw))
	if !r.Enabled || !s.ExplicitEnabled(ctx, r.OwnerID) {
		view.Reason = "Автоматизация остановлена"
		return view
	}
	view.Available = true
	view.Reason = ""
	err = s.db.QueryRow(ctx, `SELECT granted_at FROM automation_reply_consents WHERE rule_id=? AND owner_id=? AND revision=?`, r.ID, r.OwnerID, view.Revision).Scan(&view.granted)
	view.Approved = err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		view.Available = false
		view.Reason = "Не удалось проверить разрешение"
	}
	return view
}

func (s *Service) replyConsent(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if p.Token != nil || p.Session.Kind != auth.KindHub || p.Session.UserID != p.User.ID {
		return httpx.ErrUnauthenticated
	}
	ctx := r.Context()
	rule, err := s.ruleOf(ctx, r.PathValue("id"), p.User.ID)
	if err != nil {
		return noRule(err)
	}
	v := s.permitFor(ctx, rule)
	if r.Method == http.MethodPost {
		var in struct {
			Approved *bool  `json:"approved"`
			Revision string `json:"revision"`
		}
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
		if in.Approved == nil {
			return invalid("Укажите решение")
		}
		if *in.Approved {
			if !v.Available || v.Revision == "" || v.Revision != in.Revision {
				return errRevision
			}
			ms := store.Ms(s.now())
			_, err = s.db.Exec(ctx, `INSERT INTO automation_reply_consents(rule_id,owner_id,revision,granted_at) VALUES(?,?,?,?)
     ON CONFLICT(rule_id) DO UPDATE SET revision=excluded.revision,granted_at=excluded.granted_at
     WHERE automation_reply_consents.revision<>excluded.revision`, rule.ID, p.User.ID, v.Revision, ms)
		} else {
			_, err = s.db.Exec(ctx, `DELETE FROM automation_reply_consents WHERE rule_id=? AND owner_id=?`, rule.ID, p.User.ID)
		}
		if err != nil {
			return err
		}
		v = s.permitFor(ctx, rule)
	}
	httpx.WriteJSON(w, http.StatusOK, v)
	return nil
}

func noRule(err error) error {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, store.ErrNotFound) {
		return errNoRule
	}
	return err
}

type replyIntent struct {
	key, revision string
	granted       int64
}

const maxReplyAge = 15 * time.Minute

func (s *Service) replyIntent(ctx context.Context, r Rule, run Run, revision, answer string) *replyIntent {
	if revision == "" || answer == "" || len([]rune(answer)) > 600 || !replyScope(r) {
		return nil
	}
	permit := s.permitFor(ctx, r)
	if !permit.Approved || permit.Revision != revision {
		return nil
	}
	e, err := s.loadEvent(ctx, r, run)
	if err != nil || e.Source != "telegram-bot" || e.Mine || e.Type != "chat.message" || e.Ext == "" || e.At.IsZero() || e.At.After(s.now()) || s.now().Sub(e.At) > maxReplyAge || e.Received.UnixMilli() <= permit.granted || e.At.UnixMilli() <= permit.granted {
		return nil
	}
	identity, _ := json.Marshal([]string{e.Owner, e.Connection, e.Thread, e.Ext})
	return &replyIntent{key: fmt.Sprintf("auto-%x", sha256.Sum256(identity)), revision: permit.Revision, granted: permit.granted}
}

func (s *Service) putReply(ctx context.Context, q store.Q, r Rule, runID string, reply *replyIntent) (bool, error) {
	now := store.Ms(s.now())
	res, err := q.Exec(ctx, `INSERT INTO automation_reply_outbox(effect_key,run_id,rule_id,owner_id,revision,granted_at,created_at,changed_at,status)
  SELECT ?,?,?,?,?,?,?,?,'pending' WHERE EXISTS (
   SELECT 1 FROM automation_reply_consents c JOIN automation_rules ar ON c.rule_id=ar.id
    WHERE c.rule_id=? AND c.owner_id=? AND c.revision=? AND c.granted_at=? AND ar.enabled=1)
    ON CONFLICT DO NOTHING`, reply.key, runID, r.ID, r.OwnerID, reply.revision, reply.granted, now, now, r.ID, r.OwnerID, reply.revision, reply.granted)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// One durable claim before the network call. An uncertain write is never
// replayed. A process killed after claim leaves an explicit review obligation.
func (s *Service) dispatchReply(ctx context.Context) error {
	if s.replies == nil {
		return nil
	}
	now := s.now()
	if _, err := s.db.Exec(ctx, `UPDATE automation_reply_outbox SET status='unconfirmed',changed_at=? WHERE status='sending' AND changed_at<?`, store.Ms(now), store.Ms(now.Add(-2*time.Minute))); err != nil {
		return err
	}
	var key, runID, owner, ruleID, revision string
	var granted int64
	err := s.db.QueryRow(ctx, `SELECT effect_key,run_id,owner_id,rule_id,revision,granted_at FROM automation_reply_outbox WHERE status='pending' ORDER BY created_at,run_id LIMIT 1`).Scan(&key, &runID, &owner, &ruleID, &revision, &granted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	mark := func(from, to, receipt string) error {
		_, err := s.db.Exec(context.WithoutCancel(ctx), `UPDATE automation_reply_outbox SET status=?,receipt=?,changed_at=? WHERE effect_key=? AND status=?`, to, receipt, store.Ms(s.now()), key, from)
		if err == nil {
			s.wakeDispatcher()
		}
		return err
	}
	rule, err := s.ruleOf(ctx, ruleID, owner)
	if err != nil {
		return mark("pending", "cancelled", "")
	}
	run, err := s.runByID(ctx, runID)
	var result RoutineResult
	if err != nil || run.RuleID != ruleID || run.Outcome != OutcomeOK || json.Unmarshal(run.Result, &result) != nil {
		return mark("pending", "cancelled", "")
	}
	intent := s.replyIntent(ctx, rule, run, revision, result.Body)
	if intent == nil || intent.key != key || intent.granted != granted {
		return mark("pending", "cancelled", "")
	}
	e, err := s.loadEvent(ctx, rule, run)
	if err != nil {
		return mark("pending", "cancelled", "")
	}
	permit := s.permitFor(ctx, rule)
	if !permit.Approved || permit.Revision != revision || permit.granted != granted {
		return mark("pending", "cancelled", "")
	}
	res, err := s.db.Exec(ctx, `UPDATE automation_reply_outbox SET status='sending',changed_at=?
  WHERE effect_key=? AND status='pending' AND EXISTS (SELECT 1 FROM automation_reply_consents c JOIN automation_rules ar ON ar.id=c.rule_id
  WHERE c.rule_id=? AND c.owner_id=? AND c.revision=? AND c.granted_at=? AND ar.enabled=1)`, store.Ms(now), key, ruleID, owner, revision, granted)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return err
	}
	send, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	receipt, err := s.replies.ReplyAutomation(send, owner, permit.Connection, permit.version, strings.TrimPrefix(key, "auto-"), e.Thread, e.Ext, result.Body)
	if err != nil || receipt == "" {
		s.ring(context.WithoutCancel(ctx), rule, "reply:"+runID, "Отправка не подтверждена", "Проверьте исходную ветку. Повтор заблокирован.", "alert-triangle")
		return mark("sending", "unconfirmed", "")
	}
	return mark("sending", "accepted", clip(receipt, 96))
}

// Keep the overview, counts and run detail consistent during delivery.
func replyStatus(delivery, status, outcome, code string) (string, string, string) {
	switch delivery {
	case "pending", "sending":
		return StatusRunning, "", ""
	case "unconfirmed":
		return status, OutcomeFailed, "effect_unconfirmed"
	case "cancelled":
		return StatusSkipped, "", "delivery_cancelled"
	}
	return status, outcome, code
}
