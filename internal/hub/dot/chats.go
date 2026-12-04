package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// ActiveChatWindow is how long after its last activity a person's chat still counts as open work on what its title
// names: an inbound event about that task is left to the chat instead of waking a Dot worker.
const ActiveChatWindow = 12 * time.Hour

// linkSweepFirst is how far back the first auto-link sweep after a hub start looks for retitled or updated chats.
const linkSweepFirst = 24 * time.Hour

// personChat is the part of a synced conversation record Dot reads.
type personChat struct {
	ConvID  string
	Title   string
	Summary string
}

// chatsSince returns the person's chats that changed (field: updated_at) or were active (last_activity_ms) since the
// given moment, leaving out deleted chats and the ones an agent made to check something — Dot's own hidden workers
// among them.
func (s *Service) chatsSince(ctx context.Context, userID, field string, since int64) ([]personChat, error) {
	col := "COALESCE(last_activity_ms, updated_at)"
	if field == "updated_at" {
		col = "updated_at"
	}
	rows, err := s.d.DB.Query(ctx, `SELECT conv_id, record FROM history_conversations
		WHERE owner_id = ? AND record IS NOT NULL AND deleted_at IS NULL AND `+col+` >= ?`, userID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []personChat
	for rows.Next() {
		var conv, record string
		if err := rows.Scan(&conv, &record); err != nil {
			return nil, err
		}
		var rec struct {
			Title string `json:"title"`
			Test  bool   `json:"test"`
			Recap *struct {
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
		out = append(out, personChat{ConvID: conv, Title: rec.Title, Summary: clipThreeLines(summary)})
	}
	return out, rows.Err()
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
