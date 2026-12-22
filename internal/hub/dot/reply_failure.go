package dot

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// A person who writes to Metis always gets an answer in the feed. A run of their message that failed for good, or ended
// without a word, used to leave the question hanging: the page stopped waiting after a minute and a half and showed
// nothing.

// replyFailureText is what the person reads instead of the answer. waits: the hub tries again by itself.
func replyFailureText(code string, waits bool) string {
	class, _ := ClassifyRunError(code)
	why := map[string]string{
		"no_ready_machine": "сейчас ни одна ваша машина не готова работать",
		"machine_offline":  "сейчас ни одна ваша машина не готова работать",
		"no_login":         "на машине слетел вход в аккаунт агента",
		"quota":            "закончился лимит подписки",
		"rate_limit":       "провайдер ограничил частоту запросов",
		"timeout":          "не уложился в отведённое время",
		"5xx":              "сервис модели временно не отвечает",
	}[class]
	if waits {
		return "Пока не могу ответить: " + why + ". Отвечу сам, как только получится."
	}
	if code == "" {
		return "Закончил, но ответа не написал. Если он нужен, напишите ещё раз."
	}
	if why == "" {
		return "Не смог ответить: запуск оборвался. Напишите ещё раз, начну заново."
	}
	return "Не смог ответить: " + why + ". Напишите ещё раз, когда это исправится."
}

// tellReplyFailed puts the failure of a run of the person's message into the feed, under that message. A question that
// has an answer, or the same words already, gets nothing.
func (s *Service) tellReplyFailed(ctx context.Context, run WorkerRun, code string) error {
	replyTo, ok := strings.CutPrefix(run.DedupeKey, "reply:")
	if run.TriggerKind != TriggerUserReply || !ok || isWatchRequest(run) {
		return nil
	}
	var thread, accepted string
	var retries int
	var created int64
	err := s.d.DB.QueryRow(ctx, `SELECT COALESCE(m.thread_id,''), COALESCE(r.retry_count,0), COALESCE(r.accepted_as,''), r.created_at
		FROM dot_worker_runs r JOIN dot_messages m ON m.id = ? AND m.user_id = r.user_id WHERE r.id = ? AND r.user_id = ?`,
		replyTo, run.ID, run.UserID).Scan(&thread, &retries, &accepted, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// The same runs requeueStranded gives another chance.
	waits := (code == "no_ready_machine" || code == "no_login") && accepted == "" && retries < strandedMaxRetries &&
		created > store.Ms(s.d.Now().Add(-24*time.Hour)) && !strings.Contains(run.PromptContext, `"eventId"`)
	body := replyFailureText(code, waits)
	var same int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_messages WHERE user_id = ? AND role = ? AND reply_to = ? AND (body = ? OR body NOT LIKE ?)`,
		run.UserID, RoleDot, replyTo, body, "Пока не могу ответить: %").Scan(&same); err != nil || same > 0 {
		return err
	}
	_, err = s.AppendMessage(ctx, Message{UserID: run.UserID, Role: RoleDot, SourceKind: SourceOwn, ReplyTo: replyTo, ThreadID: thread, Body: body})
	return err
}
