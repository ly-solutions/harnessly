package dot

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

type ThreadSummary struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
	Last  string `json:"last"`
	User  bool   `json:"user"`
	Dot   bool   `json:"dot"`
}

type dotThread struct {
	ID       string       `json:"id"`
	Root     []Message    `json:"root"`
	Topic    *ResultTopic `json:"topic,omitempty"`
	Messages []Message    `json:"messages"`
}

func threadID(parent string, topic *int) string {
	if topic == nil {
		return parent
	}
	return parent + ":" + strconv.Itoa(*topic)
}

func (s *Service) openThread(ctx context.Context, owner, parent, index string) (dotThread, error) {
	root, err := s.getMessage(ctx, owner, parent)
	if err != nil {
		return dotThread{}, err
	}
	if root.Role != RoleDot || root.ThreadID != "" {
		return dotThread{}, httpx.Invalid("id", "Тред доступен для сообщения Метиса")
	}
	thread := dotThread{ID: parent, Root: []Message{root}}
	if index != "" {
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || root.Result == nil || root.Result.Kind != "digest" || i >= len(root.Result.Topics) {
			return dotThread{}, httpx.Invalid("topic", "Раздел сообщения не найден")
		}
		thread.ID = threadID(parent, &i)
		thread.Topic = &root.Result.Topics[i]
	} else {
		// Adjacent continuation rows use the same turn identity as the feed.
		recent, err := s.ListMessages(ctx, owner, maxMessagesOut)
		if err != nil {
			return dotThread{}, err
		}
		for i, entry := range recent {
			if entry.ID != root.ID {
				continue
			}
			for j := i + 1; j < len(recent) && sameReplyTurn(recent[j-1], recent[j]); j++ {
				thread.Root = append(thread.Root, recent[j])
			}
			break
		}
	}
	thread.Messages, err = s.listMessages(ctx, `SELECT `+messageColumns+` FROM (
		SELECT * FROM dot_messages WHERE user_id = ? AND thread_id = ?
		ORDER BY created_at DESC, id DESC LIMIT ?
	) sub ORDER BY created_at, id`, owner, thread.ID, maxMessagesOut)
	return thread, err
}

func (s *Service) handleReadThread(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	thread, err := s.openThread(r.Context(), p.User.ID, r.PathValue("id"), r.URL.Query().Get("topic"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, thread)
	return nil
}

func (s *Service) handleWriteThread(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var input struct {
		Body string `json:"body"`
	}
	if err := readJSON(r, &input); err != nil {
		return err
	}
	text := strings.TrimSpace(input.Body)
	if text == "" {
		return httpx.Invalid("body", "Напишите ответ в треде")
	}
	ctx, owner := r.Context(), p.User.ID
	thread, err := s.openThread(ctx, owner, r.PathValue("id"), r.URL.Query().Get("topic"))
	if err != nil {
		return err
	}
	var prompt strings.Builder
	prompt.WriteString("Это ответ в отдельном треде Дота. Исходное сообщение:\n")
	for _, row := range thread.Root {
		prompt.WriteString(messageContext(row))
		prompt.WriteByte('\n')
	}
	if thread.Topic != nil {
		topic, _ := json.Marshal(thread.Topic)
		prompt.WriteString("Выбранный раздел треда: ")
		prompt.Write(topic)
		prompt.WriteByte('\n')
	}
	prompt.WriteString("Последние ответы в треде:\n")
	for _, row := range thread.Messages[max(0, len(thread.Messages)-8):] {
		prompt.WriteString(row.Role + ": " + clip(row.Body, 600) + "\n")
	}
	prompt.WriteString("Ответь в треде. Используй --outcome thread_summary только для краткого итога законченной работы, который должен быть виден и в общей ленте.\nНовое сообщение человека:\n")
	prompt.WriteString(text)
	var message Message
	var run WorkerRun
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		var err error
		message, err = s.appendMessage(ctx, tx.Q(), Message{UserID: owner, ThreadID: thread.ID, Role: RoleUser, Body: text, ReplyTo: thread.Root[0].ID})
		if err != nil {
			return err
		}
		run, err = s.queueRun(ctx, tx.Q(), owner, TriggerUserReply, SourceOwn, "reply:"+message.ID, "", prompt.String())
		return err
	})
	if err != nil {
		return err
	}
	s.dispatchAsync()
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"message": message, "runId": run.ID})
	return nil
}

func (s *Service) threadSummaries(ctx context.Context, owner string, roots []Message) ([]ThreadSummary, error) {
	args := []any{owner}
	for _, m := range roots {
		if m.Role != RoleDot {
			continue
		}
		args = append(args, m.ID)
		if m.Result != nil && m.Result.Kind == "digest" {
			for i := range m.Result.Topics {
				args = append(args, threadID(m.ID, &i))
			}
		}
	}
	if len(args) == 1 {
		return nil, nil
	}
	ordinary, bound, err := s.ordinaryThreadSummaries(ctx, owner, args)
	if err != nil {
		return nil, err
	}
	params := strings.TrimSuffix(strings.Repeat("?,", len(args)-1), ",")
	rows, err := s.d.DB.Query(ctx, `SELECT thread_id, replies, body, person, dot FROM (
		SELECT thread_id, body,
			COUNT(*) OVER (PARTITION BY thread_id) AS replies,
			MAX(CASE WHEN role = 'user' THEN 1 ELSE 0 END) OVER (PARTITION BY thread_id) AS person,
			MAX(CASE WHEN role = 'dot' THEN 1 ELSE 0 END) OVER (PARTITION BY thread_id) AS dot,
			ROW_NUMBER() OVER (PARTITION BY thread_id ORDER BY created_at DESC, id DESC) AS position
		FROM dot_messages WHERE user_id = ? AND thread_id IN (`+params+`)
	) ranked WHERE position = 1 ORDER BY thread_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := ordinary
	for rows.Next() {
		var item ThreadSummary
		var person, dot int
		if err := rows.Scan(&item.ID, &item.Count, &item.Last, &person, &dot); err != nil {
			return nil, err
		}
		if bound[item.ID] {
			continue
		}
		item.User, item.Dot = person != 0, dot != 0
		item.Last = clip(item.Last, 160)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Service) saveReplyWithSummary(ctx context.Context, message Message, summary bool) (Message, error) {
	if message.ThreadID == "" || !summary {
		return s.AppendMessage(ctx, message)
	}
	var reply Message
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		var err error
		reply, err = s.appendMessage(ctx, tx.Q(), message)
		if err != nil {
			return err
		}
		// The feed gets a plain conclusion linked to its root. Actions stay in the thread.
		root, _, _ := strings.Cut(message.ThreadID, ":")
		_, err = s.appendMessage(ctx, tx.Q(), Message{
			UserID: message.UserID, Role: RoleDot, SourceKind: SourceOwn,
			Body: message.Body, ReplyTo: root, CreatedAt: reply.CreatedAt,
		})
		return err
	})
	return reply, err
}
