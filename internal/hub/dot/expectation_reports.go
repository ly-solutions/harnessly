package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func (s *Service) finishWatchPlan(ctx context.Context, run WorkerRun, rep WorkerReport) (*Message, error) {
	var plan watchPlan
	body := "Ожидание не включено"
	var id string
	switch {
	case rep.Error != "":
		body += " · " + clip(rep.Error, 200)
	case json.Unmarshal(rep.WatchPlan, &plan) != nil:
		body += " · Дот не вернул план"
	default:
		item, err := s.createExpectation(ctx, run.UserID, run.PromptContext, plan)
		if err == nil {
			body, id = item.Title, item.ID
		} else {
			body += " · " + clip(err.Error(), 200)
		}
	}
	msg, err := s.AppendMessage(ctx, Message{UserID: run.UserID, Role: RoleDot, SourceKind: SourceOwn,
		Body: body, WatchItemID: id})
	return &msg, err
}

func (s *Service) finishWatchRepair(ctx context.Context, run WorkerRun, rep WorkerReport) error {
	w, ref, err := s.loadPendingWatch(ctx, run)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var fix struct {
		Script string `json:"script"`
		Expect string `json:"expect"`
	}
	if rep.Error != "" || json.Unmarshal(rep.WatchPlan, &fix) != nil || fix.Script == "" {
		return s.releaseWatch(ctx, run)
	}
	event, err := s.d.Bus.Get(ctx, run.UserID, ref.Seq)
	if err != nil {
		return s.releaseWatch(ctx, run)
	}
	input, _ := s.watchInput(ctx, w.id, event)
	payload, _ := json.Marshal(input)
	// Preserve every saved example; the failed event becomes part of the new version's regression set.
	if len(w.plan.Examples) >= 24 || (fix.Expect != "match" && fix.Expect != "skip") {
		return s.releaseWatch(ctx, run)
	}
	w.plan.Script = fix.Script
	w.plan.Examples = append(w.plan.Examples, watchExample{Event: payload, Expect: fix.Expect})
	if err := s.checkWatchExamples(ctx, run.UserID, w.id, w.plan); err != nil {
		return s.releaseWatch(ctx, run)
	}
	fixtures, _ := json.Marshal(w.plan.Examples)
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		var next int64
		if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM dot_expectation_versions WHERE item_id = ?`, w.id).Scan(&next); err != nil {
			return err
		}
		res, err := q.Exec(ctx, `UPDATE dot_expectations SET version = ?, pending_run = '', last_seq = ?
			WHERE item_id = ? AND version = ? AND pending_run = ?`, next, ref.Seq-1, w.id, w.version, run.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		_, err = q.Exec(ctx, `INSERT INTO dot_expectation_versions (item_id, version, script, examples, created_at)
			VALUES (?, ?, ?, ?, ?)`, w.id, next, fix.Script, string(fixtures), store.Ms(s.d.Now()))
		return err
	})
	if err != nil {
		return err
	}
	return s.ingestExpectations(ctx, event)
}

func (s *Service) releaseWatch(ctx context.Context, run WorkerRun) error {
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_expectations SET pending_run = '' WHERE item_id = ? AND pending_run = ?`,
		run.WatchItemID, run.ID)
	return err
}

func (s *Service) finishWatchMatch(ctx context.Context, run WorkerRun, rep *WorkerReport) (bool, error) {
	w, ref, err := s.loadPendingWatch(ctx, run)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if rep.Quiet || rep.Error != "" {
		return false, s.releaseWatch(ctx, run)
	}
	now := store.Ms(s.d.Now())
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET status = ?, updated_at = ?
		WHERE id = ? AND user_id = ? AND status = ? AND (expires_at = 0 OR expires_at > ?)
			AND EXISTS (SELECT 1 FROM dot_expectations WHERE item_id = dot_watch_items.id AND pending_run = ?)`,
		StatusDone, now, run.WatchItemID, run.UserID, StatusActive, now, run.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	target := w.plan.ForwardTo
	label := w.plan.ForwardLabel
	if target == "" || w.plan.Type != "chat.message" || w.plan.Source != "telegram-account" || s.d.Sources == nil {
		return true, nil
	}
	event, err := s.d.Bus.Get(ctx, run.UserID, ref.Seq)
	if err == nil && event.Connection == w.plan.ForwardConnection && !event.Mine && event.Facts["bot"] != "true" {
		input, readErr := s.watchInput(ctx, w.id, event)
		if readErr == nil && input.CanForward {
			if err := s.d.Sources.SendWatchTelegram(ctx, run.UserID, event.Connection, run.ID, target, input.Message); err == nil {
				rep.Body = "Переслал сообщение " + label
				rep.Attachment, rep.Actions = nil, nil
				return true, nil
			}
			rep.Body = "Не удалось подтвердить отправку сообщения " + label
			return true, nil
		}
	}
	rep.Body = "Сообщение для пересылки " + label + " недоступно как текст"
	return true, nil
}

func (s *Service) expireExpectations(ctx context.Context) error {
	now := store.Ms(s.d.Now())
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET status = ?, updated_at = ?
		WHERE status = ? AND (expires_at > 0 AND expires_at <= ? OR parent_id <> ''
			AND NOT EXISTS (SELECT 1 FROM dot_watch_items p WHERE p.id = dot_watch_items.parent_id AND p.status = 'active'))
			AND EXISTS (SELECT 1 FROM dot_expectations WHERE item_id = dot_watch_items.id)`,
		StatusDone, now, StatusActive, now)
	return err
}

func (s *Service) rollbackWatch(ctx context.Context, owner, id string, version int64) error {
	var current int64
	var plan, script, fixtures string
	err := s.d.DB.QueryRow(ctx, `SELECT w.version, w.plan, v.script, v.examples
		FROM dot_expectations w JOIN dot_watch_items i ON i.id = w.item_id
		JOIN dot_expectation_versions v ON v.item_id = w.item_id AND v.version = ?
		WHERE i.id = ? AND i.user_id = ? AND i.status = ? AND (i.expires_at = 0 OR i.expires_at > ?)`,
		version, id, owner, StatusActive, store.Ms(s.d.Now())).Scan(&current, &plan, &script, &fixtures)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.New(404, "not_found", "Версия ожидания не найдена")
	}
	if err != nil {
		return err
	}
	var p watchPlan
	if err := json.Unmarshal([]byte(plan), &p); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(fixtures), &p.Examples); err != nil {
		return err
	}
	p.Script = script
	if err := s.checkWatchExamples(ctx, owner, id, p); err != nil {
		return httpx.Invalid("version", "Версия не проходит примеры")
	}
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		r, err := q.Exec(ctx, `UPDATE dot_expectations SET version = ?, pending_run = '', paused = 0
			WHERE item_id = ? AND version = ? AND EXISTS (SELECT 1 FROM dot_watch_items i
				WHERE i.id = dot_expectations.item_id AND i.status = ?)`, version, id, current, StatusActive)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return httpx.New(409, "watch_changed", "Ожидание уже изменилось")
		}
		note := ""
		if len(p.Connections) != 0 {
			note = "Подключения для чтения · " + strings.Join(p.Connections, ", ")
		}
		_, err = q.Exec(ctx, "UPDATE dot_watch_items SET notes = ?, updated_at = ? WHERE id = ?", note, store.Ms(s.d.Now()), id)
		return err
	})
}
