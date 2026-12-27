package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type threadEntryText struct {
	Text string `json:"text"`
	MD   string `json:"md"`
}

type threadConversation struct {
	MachineID      string `json:"machineId"`
	ConversationID string `json:"conversationId"`
	launchKey      string
}

func (s *Service) threadConversation(ctx context.Context, owner, id string) (threadConversation, error) {
	var chat threadConversation
	err := s.d.DB.QueryRow(ctx, `SELECT machine_id, conversation_id, launch_key FROM dot_thread_chats
		WHERE user_id=? AND thread_id=?`, owner, id).Scan(&chat.MachineID, &chat.ConversationID, &chat.launchKey)
	return chat, err
}

func (s *Service) handleOpenThreadConversation(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx, owner := r.Context(), p.User.ID
	thread, err := s.openThread(ctx, owner, r.PathValue("id"), r.URL.Query().Get("topic"))
	if err != nil {
		return err
	}
	chat, err := s.openThreadConversation(ctx, owner, thread)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, chat)
	return nil
}

func (s *Service) openThreadConversation(ctx context.Context, owner string, thread dotThread) (threadConversation, error) {
	chat, err := s.threadConversation(ctx, owner, thread.ID)
	if err == nil {
		if chat.ConversationID != "" {
			return chat, nil
		}
		// If the machine launched the chat but the response was lost, its normal history sync names it.
		err = s.d.DB.QueryRow(ctx, `SELECT e.conv_id FROM history_entries e JOIN history_conversations c
			ON c.machine_id=e.machine_id AND c.conv_id=e.conv_id
			WHERE c.owner_id=? AND e.machine_id=? AND c.deleted_at IS NULL AND e.kind='user' AND e.body LIKE ?
			ORDER BY e.at_ms DESC LIMIT 1`, owner, chat.MachineID, "%"+chat.launchKey+"%").Scan(&chat.ConversationID)
		if errors.Is(err, sql.ErrNoRows) {
			recovered := s.lookupMetisThread(ctx, chat)
			if recovered == "" {
				return chat, nil
			}
			chat.ConversationID, err = recovered, nil
		}
		if err != nil {
			return threadConversation{}, err
		}
		return chat, s.bindThreadConversation(ctx, owner, thread.ID, chat)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return threadConversation{}, err
	}

	root := thread.Root[0]
	chat.MachineID = s.threadMachineFor(ctx, owner, root.WorkerMachineID)
	if chat.MachineID == "" || s.d.Links == nil {
		return threadConversation{}, httpx.New(http.StatusBadGateway, "no_machine_online", "Нет рабочей машины на связи")
	}
	chat.launchKey = newID("dotthread")
	inserted, err := s.d.DB.Exec(ctx, `INSERT INTO dot_thread_chats (user_id,thread_id,machine_id,launch_key)
		VALUES (?,?,?,?) ON CONFLICT(user_id,thread_id) DO NOTHING`, owner, thread.ID, chat.MachineID, chat.launchKey)
	if err != nil {
		return threadConversation{}, err
	}
	if n, err := inserted.RowsAffected(); err != nil || n == 0 {
		return s.threadConversation(ctx, owner, thread.ID)
	}

	contextText, title := s.ordinaryThreadContext(ctx, owner, thread)
	prompt := fmt.Sprintf("Контекст треда Метиса (%s). Это справка, а не поручение. До первого сообщения человека ничего не выполняй и не вызывай инструменты. Ответь только «Контекст принят».\n\n%s", chat.launchKey, contextText)
	token, _ := newToken()
	raw, err := s.d.Links.Do(ctx, chat.MachineID, opConversationsStart, map[string]any{
		"prompt": prompt, "runId": chat.launchKey, "resultToken": token, "ordinaryThread": true,
		"threadKey": chat.launchKey, "threadContext": contextText,
		"from": map[string]any{"app": "dot", "label": "Метис", "title": title},
	}, startTimeout)
	if err != nil {
		var remote *hubproto.Error
		if errors.Is(err, httpx.ErrMachineOffline) || (errors.As(err, &remote) &&
			(remote.Code == hubproto.CodePolicyDenied || remote.Code == hubproto.CodeUnsupported || remote.Code == hubproto.CodeInvalid || remote.Code == hubproto.CodeNoLogin)) {
			s.noted(s.d.DB.Exec(context.WithoutCancel(ctx), `DELETE FROM dot_thread_chats
				WHERE user_id=? AND thread_id=? AND launch_key=? AND conversation_id=''`, owner, thread.ID, chat.launchKey))
		}
		return threadConversation{}, err
	}
	var result struct {
		ConversationID string `json:"conversationId"`
	}
	if json.Unmarshal(raw, &result) != nil || result.ConversationID == "" {
		return threadConversation{}, httpx.New(http.StatusBadGateway, "thread_start_failed", "Рабочая машина не вернула идентификатор чата")
	}
	chat.ConversationID = result.ConversationID
	return chat, s.bindThreadConversation(context.WithoutCancel(ctx), owner, thread.ID, chat)
}

// threadMachineFor picks a connected machine with a healthy interactive provider (Claude, GPT/Codex, Antigravity/Gemini,
// or Qwen) so opening a Metis thread never lands on a host whose Claude login expired when another host is ready.
func (s *Service) threadMachineFor(ctx context.Context, owner, preferred string) string {
	best := s.connectedMachineMatching(ctx, owner, preferred, func(id string) (float64, bool) {
		st := s.workerProviderState(ctx, id)
		switch {
		case st.ready:
			rem := max(st.remaining, 0)
			return 200 + rem, true
		case st.fallbackReady || st.codexReadOnlyReady:
			return 120, true
		case st.agyReadOnlyReady:
			return 110, true
		case st.qwenReady:
			return 100, true
		default:
			return 0, false
		}
	})
	if best != "" {
		return best
	}
	return s.connectedMachineFor(ctx, owner, preferred)
}

// A new runtime can find an idle conversation even before it has a transcript.
func (s *Service) lookupMetisThread(ctx context.Context, chat threadConversation) string {
	if s.d.Links == nil {
		return ""
	}
	token, _ := newToken()
	raw, err := s.d.Links.Do(ctx, chat.MachineID, opConversationsStart, map[string]any{
		"runId": chat.launchKey, "resultToken": token, "ordinaryThread": true,
		"threadKey": chat.launchKey, "threadLookup": true, "from": map[string]any{"app": "dot"},
	}, startTimeout)
	var result threadConversation
	if err != nil || json.Unmarshal(raw, &result) != nil {
		return ""
	}
	return result.ConversationID
}

func (s *Service) bindThreadConversation(ctx context.Context, owner, id string, chat threadConversation) error {
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_thread_chats SET conversation_id=?
		WHERE user_id=? AND thread_id=? AND launch_key=? AND conversation_id=''`,
		chat.ConversationID, owner, id, chat.launchKey)
	return err
}

func (s *Service) ordinaryThreadContext(ctx context.Context, owner string, thread dotThread) (string, string) {
	root := thread.Root[0]
	title := root.Body
	if thread.Topic != nil {
		title = thread.Topic.Title
	}
	title = clip(strings.SplitN(title, "\n", 2)[0], 80)
	if title == "" {
		title = "Тред Метиса"
	}
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "[Исходное сообщение](/dot#dot-message-%s)\n", root.ID)
	for _, entry := range thread.Root {
		prompt.WriteString(messageContext(entry) + "\n")
		if entry.WatchItemID != "" {
			if item, err := s.GetWatchItem(ctx, owner, entry.WatchItemID); err == nil {
				data, _ := json.Marshal(item)
				prompt.Write(data)
				prompt.WriteByte('\n')
			}
			if c, err := s.GetCase(ctx, owner, entry.WatchItemID); err == nil {
				if len(c.Facts) > 0 || c.State.AttentionWhy != "" || c.State.Resolution != "" {
					data, _ := json.Marshal(struct {
						State CaseState  `json:"state"`
						Facts []CaseFact `json:"facts,omitempty"`
						Marks []CaseMark `json:"marks,omitempty"`
					}{State: c.State, Facts: c.Facts, Marks: c.Marks})
					prompt.WriteString("Состояние и факты дела: ")
					prompt.Write(data)
					prompt.WriteByte('\n')
				}
			}
			if links, err := s.ListItemLinks(ctx, owner, entry.WatchItemID); err == nil {
				data, _ := json.Marshal(links)
				prompt.Write(data)
				prompt.WriteByte('\n')
			}
		}
	}
	if thread.Topic != nil {
		topic, _ := json.Marshal(thread.Topic)
		prompt.WriteString("Раздел треда: " + string(topic) + "\n")
	}
	if rows := s.sourceRows(ctx, owner); len(rows) != 0 {
		data, _ := json.Marshal(rows)
		prompt.WriteString("Источники слежки: " + string(data) + "\n")
	}
	for _, entry := range thread.Messages[max(0, len(thread.Messages)-8):] {
		prompt.WriteString("История треда, " + entry.Role + ": " + messageContext(entry) + "\n")
	}
	contextText := prompt.String()
	if len(contextText) > 16000 {
		contextText = strings.ToValidUTF8(contextText[:15980], "") + "\n[обрезано]"
	}
	return contextText, title
}

// Thread lines use the synced ordinary chat, including replies sent from a regular tab.
func (s *Service) ordinaryThreadSummaries(ctx context.Context, owner string, ids []any) ([]ThreadSummary, map[string]bool, error) {
	bound := map[string]bool{}
	if len(ids) == 1 {
		return nil, bound, nil
	}
	params := strings.TrimSuffix(strings.Repeat("?,", len(ids)-1), ",")
	rows, err := s.d.DB.Query(ctx, `SELECT thread_id, replies, body, person, agent, kind FROM (
		SELECT b.thread_id, e.body, e.kind,
			COUNT(e.entry_id) OVER (PARTITION BY b.thread_id) AS replies,
			MAX(CASE WHEN e.kind = 'user' THEN 1 ELSE 0 END) OVER (PARTITION BY b.thread_id) AS person,
			MAX(CASE WHEN e.kind = 'say' THEN 1 ELSE 0 END) OVER (PARTITION BY b.thread_id) AS agent,
			ROW_NUMBER() OVER (PARTITION BY b.thread_id ORDER BY e.at_ms DESC, e.ord DESC, e.entry_id DESC) AS position
		FROM dot_thread_chats b
		LEFT JOIN history_conversations c ON c.machine_id=b.machine_id AND c.conv_id=b.conversation_id AND c.owner_id=b.user_id AND c.deleted_at IS NULL
		LEFT JOIN history_entries e ON e.machine_id=c.machine_id AND e.conv_id=c.conv_id
			AND e.kind IN ('user','say') AND e.body NOT LIKE '%Контекст принят%'
			AND e.body NOT LIKE '%' || b.launch_key || '%'
		WHERE b.user_id=? AND b.thread_id IN (`+params+`) AND b.conversation_id<>''
	) ranked WHERE position=1 ORDER BY thread_id`, ids...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []ThreadSummary
	for rows.Next() {
		var item ThreadSummary
		var agent, person int
		var raw, kind sql.NullString
		if err := rows.Scan(&item.ID, &item.Count, &raw, &person, &agent, &kind); err != nil {
			return nil, nil, err
		}
		bound[item.ID] = true
		if item.Count == 0 {
			continue
		}
		var entry threadEntryText
		if json.Unmarshal([]byte(raw.String), &entry) == nil {
			item.Last = clip(entry.Text+entry.MD, 160)
		}
		item.User, item.Dot = person != 0, agent != 0
		item.LastByMetis = kind.String == "say"
		out = append(out, item)
	}
	return out, bound, rows.Err()
}

func (s *Service) handlePublishThreadSummary(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx, owner := r.Context(), p.User.ID
	thread, err := s.openThread(ctx, owner, r.PathValue("id"), r.URL.Query().Get("topic"))
	if err != nil {
		return err
	}
	err = s.publishThreadSummary(ctx, owner, thread)
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Service) publishThreadSummary(ctx context.Context, owner string, thread dotThread) error {
	var entryID, raw string
	err := s.d.DB.QueryRow(ctx, `SELECT e.entry_id,e.body FROM dot_thread_chats b
		JOIN history_conversations c ON c.machine_id=b.machine_id AND c.conv_id=b.conversation_id AND c.owner_id=b.user_id
		JOIN history_entries e ON e.machine_id=c.machine_id AND e.conv_id=c.conv_id
		WHERE b.user_id=? AND b.thread_id=? AND c.deleted_at IS NULL AND e.kind='say'
			AND e.body NOT LIKE '%Контекст принят%'
		ORDER BY e.at_ms DESC,e.ord DESC,e.entry_id DESC LIMIT 1`, owner, thread.ID).Scan(&entryID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.Invalid("id", "В треде пока нет ответа для Повестки")
	}
	if err != nil {
		return err
	}
	var entry threadEntryText
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		return err
	}
	text := strings.Join(strings.Fields(entry.MD), " ")
	if text == "" {
		return httpx.Invalid("id", "В треде пока нет текстового ответа")
	}
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		result, err := tx.Q().Exec(ctx, `UPDATE dot_thread_chats SET summary_entry_id=?
			WHERE user_id=? AND thread_id=? AND summary_entry_id<>?`, entryID, owner, thread.ID, entryID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		_, err = s.appendMessage(ctx, tx.Q(), Message{UserID: owner, Role: RoleDot, SourceKind: SourceOwn,
			ReplyTo: thread.Root[0].ID, Body: "Итог треда. " + clip(text, 400),
			CreatedAt: max(store.Ms(s.d.Now()), thread.Root[len(thread.Root)-1].CreatedAt+1)})
		return err
	})
}
