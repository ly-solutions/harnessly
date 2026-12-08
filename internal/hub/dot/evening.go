package dot

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The evening insurance «могло потеряться» (the roast of 06.12, E.2): once a day after EveningAt (MSK) Metis writes
// one deterministic message — no model — with what could slip by: deadlines of the next 7 days from every case, the
// person's own promises that are due or late, important cases whose attention ran out without an answer, and questions
// the person has not answered for a day. Nothing new — no message. Each line can be marked «пропустил» on the card's
// menu: the mark is the labelling of a miss.

const (
	EveningHour      = 20
	EveningMinute    = 30
	eveningPrefix    = "Могло потеряться"
	eveningMaxLines  = 10
	eveningHorizon   = 48 * time.Hour
	eveningQuestionT = 24 * time.Hour
)

// EveningLine is one line of the evening list.
type EveningLine struct {
	Kind   string `json:"kind"` // deadline, promise, missed, question
	CaseID string `json:"caseId,omitempty"`
	Text   string `json:"text"`
	At     int64  `json:"at,omitempty"`
}

// EveningLines gathers the evening list of the person at a moment.
func (s *Service) EveningLines(ctx context.Context, userID string, now time.Time) ([]EveningLine, error) {
	cur := store.Ms(now)
	var out []EveningLine
	rows, err := s.d.DB.Query(ctx, `SELECT m.case_id, m.kind, m.label, m.at, m.await_dir, m.status, w.title FROM dot_case_marks m
		JOIN dot_watch_items w ON w.id = m.case_id
		WHERE m.user_id = ? AND w.status IN (?, ?) AND (
			(m.kind = ? AND m.status = ? AND m.at > ? AND m.at <= ?) OR
			(m.kind = ? AND m.await_dir = 'out' AND m.status IN (?, ?) AND m.at > 0 AND m.at + m.wait_ms <= ?))
		ORDER BY m.at`,
		userID, StatusActive, StatusFired, MarkDeadline, MarkFuture, cur, store.Ms(now.Add(eveningHorizon)),
		MarkAwaiting, MarkFuture, MarkReached, store.Ms(now.Add(24*time.Hour)))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var caseID, kind, label, dir, status, title string
		var at int64
		if rows.Scan(&caseID, &kind, &label, &at, &dir, &status, &title) != nil {
			continue
		}
		when := time.UnixMilli(at).In(msk).Format("02.01 15:04")
		main := firstNonEmpty(label, title)
		if kind == MarkDeadline {
			text := fmt.Sprintf("срок %s — %s", when, main)
			if title != "" && !strings.Contains(strings.ToLower(main), strings.ToLower(title)) {
				text += fmt.Sprintf(" (%s)", title)
			}
			out = append(out, EveningLine{Kind: "deadline", CaseID: caseID, At: at, Text: text})
		} else {
			text := fmt.Sprintf("ты обещал: %s", main)
			if title != "" && !strings.Contains(strings.ToLower(main), strings.ToLower(title)) {
				text += fmt.Sprintf(" (%s, с %s)", title, when)
			} else {
				text += fmt.Sprintf(" (с %s)", when)
			}
			out = append(out, EveningLine{Kind: "promise", CaseID: caseID, At: at, Text: text})
		}
	}
	rows.Close()
	if missed, err := s.MissedCases(ctx, userID, now.Add(-24*time.Hour)); err == nil {
		for _, m := range missed {
			out = append(out, EveningLine{Kind: "missed", CaseID: m.CaseID, Text: "осталось без ответа: " + m.Title + firstNonEmpty(map[bool]string{true: " — " + m.Why}[m.Why != ""], "")})
		}
	}
	if qs, err := s.queryQuestions(ctx, `user_id = ? AND status = ? AND asked_at > 0 AND asked_at <= ? ORDER BY asked_at`,
		userID, QuestionAsked, store.Ms(now.Add(-eveningQuestionT))); err == nil {
		for _, q := range qs {
			line := "мой вопрос без ответа: " + clip(q.Text, 140)
			if q.Default != "" {
				line += " (молчишь — " + strings.TrimSuffix(q.Default, ".") + ")"
			}
			out = append(out, EveningLine{Kind: "question", CaseID: q.CaseID, Text: line})
		}
	}
	// A case appears once, by its most pressing line: missed, then a promise, then a deadline, then a question.
	rank := map[string]int{"missed": 0, "promise": 1, "deadline": 2, "question": 3}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Kind] < rank[out[j].Kind] })
	seen := map[string]bool{}
	seenText := map[string]bool{}
	lines := out[:0:0]
	for _, l := range out {
		if l.CaseID != "" && seen[l.CaseID] {
			continue
		}
		norm := strings.ToLower(strings.TrimSpace(l.Text))
		if norm != "" && seenText[norm] {
			continue
		}
		seen[l.CaseID] = l.CaseID != ""
		seenText[norm] = true
		lines = append(lines, l)
	}
	if len(lines) > eveningMaxLines {
		lines = lines[:eveningMaxLines]
	}
	return lines, nil
}

// ComposeEvening writes the evening message.
func ComposeEvening(lines []EveningLine) string {
	var b strings.Builder
	b.WriteString(eveningPrefix + " — проверь, ничего ли не забыто:")
	for _, l := range lines {
		b.WriteString("\n• " + l.Text)
	}
	b.WriteString("\nЧто-то из этого ты и правда пропустил — отметь карточку «Пропустил»: так я научусь не терять такое.")
	return b.String()
}

// SendEvening writes the evening list once a day after EveningAt; it says what it sent.
func (s *Service) SendEvening(ctx context.Context, userID string) (*Message, error) {
	now := s.d.Now()
	l := now.In(msk)
	if l.Hour()*60+l.Minute() < EveningHour*60+EveningMinute {
		return nil, nil
	}
	var n int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_messages WHERE user_id = ? AND role = ? AND created_at >= ? AND body LIKE ?`,
		userID, RoleDot, store.Ms(dayStart(now)), eveningPrefix+"%").Scan(&n)
	if n > 0 {
		return nil, nil
	}
	lines, err := s.EveningLines(ctx, userID, now)
	if err != nil || len(lines) == 0 {
		return nil, err
	}
	msg, err := s.AppendMessage(ctx, Message{UserID: userID, Role: RoleDot, Body: ComposeEvening(lines), SourceKind: SourceOwn,
		Importance: 3, ImportanceWhy: "вечерняя проверка: что могло потеряться"})
	if err != nil {
		return nil, err
	}
	return &msg, nil
}

// sendEvenings runs the evening list for every person with live cases or open questions.
func (s *Service) sendEvenings(ctx context.Context) {
	l := s.d.Now().In(msk)
	if l.Hour()*60+l.Minute() < EveningHour*60+EveningMinute {
		return
	}
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT user_id FROM dot_case_marks WHERE status IN (?, ?)
		UNION SELECT DISTINCT user_id FROM dot_questions WHERE status = ?`, MarkFuture, MarkReached, QuestionAsked)
	if err != nil {
		return
	}
	var users []string
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			users = append(users, u)
		}
	}
	rows.Close()
	for _, u := range users {
		if _, err := s.SendEvening(ctx, u); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("dot evening list failed", "user", u, "error", err)
		}
	}
}
