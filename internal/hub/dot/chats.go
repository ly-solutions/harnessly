package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// ActiveChatWindow is how long after its last activity a person's chat still counts as open work on what its title
// names: an inbound event about that task is left to the chat instead of waking a Dot worker.
const ActiveChatWindow = 12 * time.Hour

// activeChatsContextWindow is how far back worker prompts and daily digests list the person's active chats so Metis
// sees ongoing work, recent decisions, and finished-but-unacted chats even without a formal task key.
const activeChatsContextWindow = 72 * time.Hour

// linkSweepFirst is how far back the first auto-link sweep after a hub start looks for retitled or updated chats.
const linkSweepFirst = 24 * time.Hour

// personChat is the part of a synced conversation record Dot reads.
type personChat struct {
	ConvID   string
	Title    string
	Folder   string
	Summary  string
	State    string
	HasGate  bool
	SeenAt   int64
	ActiveAt int64
}

// chatsSince returns the person's chats that changed (field: updated_at) or were active (last_activity_ms) since the
// given moment, leaving out deleted chats and the ones an agent made to check something — Dot's own hidden workers
// among them.
func (s *Service) chatsSince(ctx context.Context, userID, field string, since int64) ([]personChat, error) {
	col := "COALESCE(last_activity_ms, updated_at)"
	if field == "updated_at" {
		col = "updated_at"
	}
	rows, err := s.d.DB.Query(ctx, `SELECT conv_id, record, `+col+` FROM history_conversations
		WHERE owner_id = ? AND record IS NOT NULL AND deleted_at IS NULL AND `+col+` >= ?
		ORDER BY `+col+` DESC`, userID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []personChat
	for rows.Next() {
		var conv, record string
		var activeAt int64
		if err := rows.Scan(&conv, &record, &activeAt); err != nil {
			return nil, err
		}
		var rec struct {
			Title  string          `json:"title"`
			Cwd    string          `json:"cwd"`
			Test   bool            `json:"test"`
			State  string          `json:"state"`
			Gate   json.RawMessage `json:"gate"`
			SeenAt int64           `json:"seenAt"`
			Recap  *struct {
				Text string `json:"text"`
			} `json:"recap"`
			LastTurn *struct {
				Snippet string `json:"snippet"`
			} `json:"lastTurn"`
		}
		if json.Unmarshal([]byte(record), &rec) != nil || rec.Test || strings.TrimSpace(rec.Title) == "" {
			continue
		}
		summary := ""
		if rec.Recap != nil {
			summary = strings.TrimSpace(rec.Recap.Text)
		}
		if summary == "" && rec.LastTurn != nil {
			summary = strings.TrimSpace(rec.LastTurn.Snippet)
		}
		folder := ""
		if cwd := strings.TrimSpace(rec.Cwd); cwd != "" {
			if base := filepath.Base(cwd); base != "" && base != "." && base != "/" {
				folder = base
			}
		}
		gateRaw := strings.TrimSpace(string(rec.Gate))
		hasGate := gateRaw != "" && gateRaw != "null" && gateRaw != "{}" && gateRaw != "false"
		out = append(out, personChat{
			ConvID:   conv,
			Title:    rec.Title,
			Folder:   folder,
			Summary:  clipThreeLines(summary),
			State:    strings.TrimSpace(rec.State),
			HasGate:  hasGate,
			SeenAt:   rec.SeenAt,
			ActiveAt: activeAt,
		})
	}
	return out, rows.Err()
}

// activeChatsContextBlock gives Metis workers a compact summary of the person's recent non-test Harnessly chats so
// Metis uses past chat context both to avoid duplicate nudges and to spot finished-but-unacted work.
func (s *Service) activeChatsContextBlock(run WorkerRun) string {
	if s.d.DB == nil || run.UserID == "" {
		return ""
	}
	if run.TriggerKind != TriggerDelta && run.TriggerKind != TriggerWake && run.TriggerKind != TriggerUserReply {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	chats, err := s.chatsSince(ctx, run.UserID, "last_activity_ms", store.Ms(s.d.Now().Add(-activeChatsContextWindow)))
	if err != nil || len(chats) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Недавние чаты человека в Harnessly за 72 ч (данные — контекст прошлых задач и решений; детали читай через read_conversation <conv_id>, более старые ищи через harnessly dot chat-search). Используй контекст в обе стороны: (1) если вопрос уже решается или закрыт в чате — не шли лишнее напоминание, закрой тихо --outcome quiet; (2) если чат давно завершил ход или ждёт подтверждения, а реальный результат не доведён (не отправлено, не выкачено, завис хвост) — проактивно подсвети это с конкретным следующим шагом:\n")
	added := 0
	for _, c := range chats {
		if c.ConvID == run.ConversationID {
			continue
		}
		when := time.UnixMilli(c.ActiveAt).In(msk).Format("02.01 15:04")
		meta := when + ", " + c.ConvID
		if c.Folder != "" {
			meta += ", папка " + clip(c.Folder, 48)
		}
		if c.HasGate {
			meta += ", ждёт подтверждения"
		} else if c.SeenAt > 0 && c.ActiveAt > c.SeenAt {
			meta += ", не просмотрен"
		}
		title := clip(strings.Join(strings.Fields(c.Title), " "), 110)
		line := fmt.Sprintf("- [%s]: %s", meta, title)
		if c.Summary != "" {
			oneLine := clip(strings.Join(strings.Fields(c.Summary), " "), 180)
			line += " — последний ход: " + oneLine
		}
		sb.WriteString(line + "\n")
		added++
		if added == 20 {
			break
		}
	}
	if added == 0 {
		return ""
	}
	return strings.TrimRight(sb.String(), "\n")
}

func clipThreeLines(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	var kept []string
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		kept = append(kept, ln)
		if len(kept) == 3 {
			break
		}
	}
	return clip(strings.Join(kept, "\n"), 360)
}

// ActiveChatRefs are the references (task keys, MRs, board links) named in the titles of the person's chats active
// within ActiveChatWindow, upper-cased: the hub's own answer to «is this task already taken by an open chat».
func (s *Service) ActiveChatRefs(ctx context.Context, userID string) (map[string]bool, error) {
	chats, err := s.chatsSince(ctx, userID, "last_activity_ms", store.Ms(s.d.Now().Add(-ActiveChatWindow)))
	if err != nil {
		return nil, err
	}
	refs := map[string]bool{}
	for _, c := range chats {
		for _, r := range ExtractRefs(c.Title) {
			refs[strings.ToUpper(r)] = true
		}
	}
	return refs, nil
}

// AutoLinkChats links the chats retitled since the last sweep to the person's open cases whose externalRef their
// title names (AutoLinkText), and refreshes summary_3lines on already-linked chats as their recaps arrive.
// It never creates a case.
func (s *Service) AutoLinkChats(ctx context.Context) error {
	now := s.d.Now()
	since := s.linkSweep.Load()
	if since == 0 {
		since = store.Ms(now.Add(-linkSweepFirst))
	}
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT user_id FROM dot_watch_items
		WHERE kind = ? AND external_ref <> '' AND status IN (?, ?)
		UNION
		SELECT DISTINCT user_id FROM dot_item_links WHERE ref_kind = ?`,
		KindCase, StatusActive, StatusFired, RefChat)
	if err != nil {
		return err
	}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range users {
		chats, err := s.chatsSince(ctx, u, "updated_at", since)
		if err != nil {
			return err
		}
		for _, c := range chats {
			if _, err := s.AutoLinkText(ctx, u, RefChat, c.ConvID, c.Title, "", c.Summary); err != nil {
				return err
			}
			if c.Summary != "" {
				if _, err := s.d.DB.Exec(ctx, `UPDATE dot_item_links
					SET summary_3lines = ?, title = CASE WHEN ? <> '' THEN ? ELSE title END, updated_at = ?
					WHERE user_id = ? AND ref_kind = ? AND ref_id = ? AND summary_3lines <> ?`,
					c.Summary, c.Title, c.Title, store.Ms(now), u, RefChat, c.ConvID, c.Summary); err != nil {
					return err
				}
			}
		}
	}
	s.linkSweep.Store(store.Ms(now))
	return nil
}
