package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The shared queue of Metis's questions to the person (the decisions of 06.12). A worker asks only after it
// looked for the answer itself; the hub keeps the questions of every run in one queue and asks them together:
//   - at most QuestionsPerDay separate messages a day (the person's day in MSK), the last one kept for the evening;
//   - at most one open question per case, and one per subject: a second one merges into the first;
//   - every question carries its default («молчишь — считаю X»), taken after AnswerWait of silence;
//   - urgent ones go at once (still inside the day's limit), the others wait GatherWindow for company;
//   - questions about connections and access are never asked;
//   - an answer is knowledge: dot_knowledge with confidence 1 (and a fact of its case), newer and surer wins.
// Nothing is deleted: merged, dropped, defaulted and stale are statuses with a reason.

const (
	QuestionQueued    = "queued"
	QuestionAsked     = "asked"
	QuestionAnswered  = "answered"
	QuestionDefaulted = "defaulted"
	QuestionMerged    = "merged"
	QuestionDropped   = "dropped"
	QuestionStale     = "stale"

	QuestionsPerDay     = 3
	QuestionsPerMessage = 5
	GatherWindow        = 45 * time.Minute
	AnswerWait          = 48 * time.Hour
	QueuedStale         = 7 * 24 * time.Hour
	questionSweepEvery  = time.Minute
	questionSourceRun   = "worker"
	questionSourceCase  = "conflict"
	knowledgeConfidence = 1.0
	defaultConfidence   = 0.6
)

// Question is one question of the queue.
type Question struct {
	ID         string   `json:"id"`
	UserID     string   `json:"-"`
	CaseID     string   `json:"caseId,omitempty"`
	Subject    string   `json:"subject,omitempty"`
	Text       string   `json:"text"`
	Why        string   `json:"why,omitempty"`
	Default    string   `json:"default,omitempty"`
	Tried      []string `json:"tried,omitempty"`
	Facts      []string `json:"facts,omitempty"` // a conflict of the case: the facts it settles
	Urgent     bool     `json:"urgent,omitempty"`
	Source     string   `json:"source"`
	RunID      string   `json:"runId,omitempty"`
	Status     string   `json:"status"`
	Reason     string   `json:"reason,omitempty"`
	MergedInto string   `json:"mergedInto,omitempty"`
	MessageID  string   `json:"messageId,omitempty"`
	Answer     string   `json:"answer,omitempty"`
	AnswerVia  string   `json:"answerVia,omitempty"`
	CreatedAt  int64    `json:"createdAt"`
	AskedAt    int64    `json:"askedAt,omitempty"`
	AnsweredAt int64    `json:"answeredAt,omitempty"`
}

// Knowledge is what Metis knows from the person (or took by default), by subject.
type Knowledge struct {
	ID         string  `json:"id"`
	Subject    string  `json:"subject"`
	Text       string  `json:"text"`
	SourceKind string  `json:"sourceKind"` // person, default
	SourceRef  string  `json:"sourceRef,omitempty"`
	Confidence float64 `json:"confidence"`
	CaseID     string  `json:"caseId,omitempty"`
	CreatedAt  int64   `json:"createdAt"`
}

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// subjectKey folds a subject for matching: case, punctuation and the order of words do not matter.
func subjectKey(s string) string {
	words := strings.Fields(nonWord.ReplaceAllString(strings.ToLower(strings.ReplaceAll(s, "ё", "е")), " "))
	sort.Strings(words)
	return strings.Join(words, " ")
}

const questionColumns = `id, user_id, case_id, subject, text, why, default_answer, tried_json, facts_json, urgent, source, run_id,
	status, reason, merged_into, message_id, answer, answer_via, created_at, asked_at, answered_at`

func scanQuestion(sc interface{ Scan(...any) error }) (Question, error) {
	var q Question
	var tried, facts string
	var urgent int
	err := sc.Scan(&q.ID, &q.UserID, &q.CaseID, &q.Subject, &q.Text, &q.Why, &q.Default, &tried, &facts, &urgent, &q.Source, &q.RunID,
		&q.Status, &q.Reason, &q.MergedInto, &q.MessageID, &q.Answer, &q.AnswerVia, &q.CreatedAt, &q.AskedAt, &q.AnsweredAt)
	_ = json.Unmarshal([]byte(tried), &q.Tried)
	_ = json.Unmarshal([]byte(facts), &q.Facts)
	q.Urgent = urgent != 0
	return q, err
}

func (s *Service) queryQuestions(ctx context.Context, where string, args ...any) ([]Question, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT `+questionColumns+` FROM dot_questions WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Question
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Service) getQuestion(ctx context.Context, userID, id string) (Question, error) {
	qs, err := s.queryQuestions(ctx, `user_id = ? AND id = ?`, userID, id)
	if err != nil {
		return Question{}, err
	}
	if len(qs) == 0 {
		return Question{}, fmt.Errorf("вопрос %s не найден", id)
	}
	return qs[0], nil
}

// ListQuestions are the open questions (queued and asked), or all of the last 30 days.
func (s *Service) ListQuestions(ctx context.Context, userID string, all bool) ([]Question, error) {
	if all {
		return s.queryQuestions(ctx, `user_id = ? AND created_at >= ? ORDER BY created_at DESC`, userID, store.Ms(s.d.Now().Add(-30*24*time.Hour)))
	}
	return s.queryQuestions(ctx, `user_id = ? AND status IN (?, ?) ORDER BY created_at`, userID, QuestionQueued, QuestionAsked)
}

func (s *Service) insertQuestion(ctx context.Context, db store.Q, q Question) error {
	tried, _ := json.Marshal(nonNil(q.Tried))
	facts, _ := json.Marshal(nonNil(q.Facts))
	urgent := 0
	if q.Urgent {
		urgent = 1
	}
	_, err := db.Exec(ctx, `INSERT INTO dot_questions (id, user_id, case_id, subject, subject_key, text, why, default_answer, tried_json,
		facts_json, urgent, source, run_id, status, reason, merged_into, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		q.ID, q.UserID, q.CaseID, q.Subject, subjectKey(firstNonEmpty(q.Subject, q.Text)), q.Text, q.Why, q.Default, string(tried), string(facts),
		urgent, q.Source, q.RunID, q.Status, q.Reason, q.MergedInto, q.CreatedAt, q.CreatedAt)
	return err
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (s *Service) setQuestion(ctx context.Context, db store.Q, id string, set map[string]any) error {
	keys := slices.Sorted(maps.Keys(set))
	parts := make([]string, 0, len(keys)+1)
	args := make([]any, 0, len(keys)+2)
	for _, k := range keys {
		parts = append(parts, k+" = ?")
		args = append(args, set[k])
	}
	parts = append(parts, "updated_at = ?")
	args = append(args, store.Ms(s.d.Now()), id)
	_, err := db.Exec(ctx, `UPDATE dot_questions SET `+strings.Join(parts, ", ")+` WHERE id = ?`, args...)
	return err
}

// EnqueueQuestion puts a question into the person's queue, by the rules above. The question comes back with its
// status: queued, merged into it (the older one is merged), or dropped with the reason.
func (s *Service) EnqueueQuestion(ctx context.Context, userID string, q Question) (Question, error) {
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" {
		return Question{}, fmt.Errorf("пустой вопрос")
	}
	q.UserID, q.Subject, q.Default = userID, strings.TrimSpace(q.Subject), strings.TrimSpace(q.Default)
	if q.ID == "" {
		q.ID = newID("q")
	}
	if q.Source == "" {
		q.Source = questionSourceRun
	}
	if q.CreatedAt == 0 {
		q.CreatedAt = store.Ms(s.d.Now())
	}
	q.Status = QuestionQueued
	key := subjectKey(firstNonEmpty(q.Subject, q.Text))
	switch {
	case dotreport.TechnicalQuestion(q.Text):
		q.Status, q.Reason = QuestionDropped, "technical"
	case q.Source != questionSourceCase && s.knows(ctx, userID, key):
		q.Status, q.Reason = QuestionDropped, "known"
	}
	if q.Status == QuestionDropped {
		return q, s.insertQuestion(ctx, s.d.DB, q)
	}
	open, err := s.queryQuestions(ctx, `user_id = ? AND status IN (?, ?) AND ((case_id <> '' AND case_id = ?) OR subject_key = ?) ORDER BY created_at`,
		userID, QuestionQueued, QuestionAsked, q.CaseID, key)
	if err != nil {
		return Question{}, err
	}
	for _, o := range open {
		if o.Status == QuestionAsked {
			if q.Source == questionSourceCase {
				return Question{}, nil // the conflict waits for the case's question to be answered
			}
			q.Status, q.Reason, q.MergedInto = QuestionDropped, "waiting", o.ID
			return q, s.insertQuestion(ctx, s.d.DB, q)
		}
	}
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		db := tx.Q()
		for _, o := range open {
			// The newer question carries the older one's company: urgency, where it looked, its case.
			q.Urgent = q.Urgent || o.Urgent
			q.Tried = mergeStrings(o.Tried, q.Tried)
			q.CaseID = firstNonEmpty(q.CaseID, o.CaseID)
			if o.Default != "" && q.Default != "" && !strings.EqualFold(o.Default, q.Default) && (o.Source == questionSourceCase || q.Source == questionSourceCase) {
				q.Default = o.Default + "; " + q.Default
			}
			q.Default = firstNonEmpty(q.Default, o.Default)
			switch {
			case o.Source == questionSourceCase && q.Source != questionSourceCase:
				// The conflict of the case leads; the worker's question rides along.
				q.Source, q.Facts, q.Subject = questionSourceCase, o.Facts, o.Subject
				q.Text = o.Text + " И ещё: " + q.Text
			case q.Source == questionSourceCase && o.Source != questionSourceCase:
				q.Text = q.Text + " И ещё: " + o.Text
			case !strings.EqualFold(o.Text, q.Text) && subjectKey(o.Subject) != key:
				q.Text = strings.TrimRight(o.Text, " ?") + "; " + lowerFirst(q.Text)
			}
			if o.CreatedAt < q.CreatedAt {
				q.CreatedAt = o.CreatedAt // it keeps its place in the queue
			}
			if err := s.setQuestion(ctx, db, o.ID, map[string]any{"status": QuestionMerged, "merged_into": q.ID, "reason": "same case or subject"}); err != nil {
				return err
			}
		}
		return s.insertQuestion(ctx, db, q)
	})
	return q, err
}

func mergeStrings(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range append(append([]string{}, a...), b...) {
		if v = strings.TrimSpace(v); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func lowerFirst(s string) string {
	r := []rune(s)
	if len(r) > 1 && unicode.IsUpper(r[0]) && !unicode.IsUpper(r[1]) {
		r[0] = unicode.ToLower(r[0])
	}
	return string(r)
}

// knows says Metis already holds a sure answer about the subject.
func (s *Service) knows(ctx context.Context, userID, key string) bool {
	if key == "" {
		return false
	}
	var n int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_knowledge WHERE user_id = ? AND subject_key = ? AND replaced_by = '' AND confidence >= 0.9`,
		userID, key).Scan(&n)
	return n > 0
}

// dayStart is the start of the person's day (MSK) that holds t.
func dayStart(t time.Time) time.Time {
	l := t.In(msk)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, msk)
}

// askedMessagesSince counts the separate messages of questions sent since a moment.
func (s *Service) askedMessagesSince(ctx context.Context, userID string, since time.Time) (n int, err error) {
	err = s.d.DB.QueryRow(ctx, `SELECT COUNT(DISTINCT message_id) FROM dot_questions WHERE user_id = ? AND asked_at >= ? AND message_id <> ''`,
		userID, store.Ms(since)).Scan(&n)
	return n, err
}

// QuestionsDue says whether the queue goes out now and which questions; the rules of the day in one place.
func QuestionsDue(queued []Question, sentToday int, now time.Time) []Question {
	if len(queued) == 0 || sentToday >= QuestionsPerDay {
		return nil
	}
	sort.SliceStable(queued, func(i, j int) bool {
		if queued[i].Urgent != queued[j].Urgent {
			return queued[i].Urgent
		}
		return queued[i].CreatedAt < queued[j].CreatedAt
	})
	urgent := queued[0].Urgent
	local := now.In(msk)
	minutes := local.Hour()*60 + local.Minute()
	awake := minutes >= 9*60 && minutes < 21*60+30
	if !urgent {
		oldest := queued[0].CreatedAt
		for _, q := range queued {
			oldest = min(oldest, q.CreatedAt)
		}
		if !awake || now.Sub(time.UnixMilli(oldest)) < GatherWindow {
			return nil
		}
		// The day's last message waits for the evening, so the questions of the day go together.
		if sentToday == QuestionsPerDay-1 && minutes < 18*60 {
			return nil
		}
	}
	if len(queued) > QuestionsPerMessage {
		queued = queued[:QuestionsPerMessage]
	}
	return queued
}

// ComposeQuestions writes the one message of several questions, each with its default.
func ComposeQuestions(qs []Question) string {
	if len(qs) == 1 {
		q := qs[0]
		body := "Вопрос, чтобы дальше не дёргать: " + q.Text
		if q.Default != "" {
			body += "\nМолчишь — считаю: " + strings.TrimSuffix(q.Default, ".") + "."
		}
		return body
	}
	var b strings.Builder
	b.WriteString("Несколько вопросов, чтобы дальше не дёргать — ответь коротко, можно номерами («ок» — всё по умолчанию):")
	for i, q := range qs {
		fmt.Fprintf(&b, "\n%d. %s", i+1, q.Text)
		if q.Default != "" {
			fmt.Fprintf(&b, " — молчишь: %s", strings.TrimSuffix(q.Default, "."))
		}
	}
	return b.String()
}

// FlushQuestions sends the person's due questions as one message.
func (s *Service) FlushQuestions(ctx context.Context, userID string) (*Message, error) {
	now := s.d.Now()
	queued, err := s.queryQuestions(ctx, `user_id = ? AND status = ? ORDER BY created_at`, userID, QuestionQueued)
	if err != nil {
		return nil, err
	}
	queued = s.dropSettledConflicts(ctx, queued)
	sent, err := s.askedMessagesSince(ctx, userID, dayStart(now))
	if err != nil {
		return nil, err
	}
	due := QuestionsDue(queued, sent, now)
	if len(due) == 0 {
		return nil, nil
	}
	var msg Message
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		db := tx.Q()
		var err error
		msg, err = s.appendMessage(ctx, db, Message{UserID: userID, Role: RoleDot, Body: ComposeQuestions(due), SourceKind: SourceOwn,
			Importance: 3, ImportanceWhy: "вопросы Метиса: ответ пригодится дальше"})
		if err != nil {
			return err
		}
		for _, q := range due {
			if err := s.setQuestion(ctx, db, q.ID, map[string]any{"status": QuestionAsked, "message_id": msg.ID, "asked_at": store.Ms(now)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if msg.ID != "" {
		s.ringPhone(ctx, userID, "dot-q:"+msg.ID, "Метис · вопрос", msg.Body)
	}
	return &msg, nil
}

var (
	numbered = regexp.MustCompile(`^\s*(\d{1,2})\s*(?:[).:\-–—]\s*|\s+)(.+)$`)
	// inline cuts «1) да 2) нет» written in one line before each number with a bracket.
	inline   = regexp.MustCompile(`\s+(\d{1,2}\s*\))`)
	splitter = regexp.MustCompile(`[\n;]+`)
	yesWords = map[string]bool{"да": true, "ок": true, "окей": true, "ok": true, "okay": true, "+": true, "ага": true, "угу": true, "yes": true,
		"верно": true, "все верно": true, "всё верно": true, "так": true, "да да": true, "конечно": true, "согласен": true, "пойдет": true, "пойдёт": true, "👍": true}
	noWords = map[string]bool{"нет": true, "неа": true, "no": true, "-": true, "не": true, "не так": true, "неверно": true}
)

func shortAnswer(text string) string {
	t := strings.ToLower(strings.TrimSpace(strings.Trim(text, " .!,")))
	switch {
	case yesWords[t]:
		return "да"
	case noWords[t]:
		return "нет"
	}
	return ""
}

// MatchAnswers reads the person's reply to a message of questions: «ок» confirms every default, numbered lines answer
// their questions, as many lines as questions answer in order, a single question takes the whole reply. ok is false
// when the reply cannot be matched — the reply run reads it then.
func MatchAnswers(qs []Question, reply string) (map[string]string, bool) {
	reply = strings.TrimSpace(reply)
	if reply == "" || len(qs) == 0 {
		return nil, false
	}
	out := map[string]string{}
	if len(qs) == 1 {
		out[qs[0].ID] = reply
		return out, true
	}
	if shortAnswer(reply) == "да" {
		for _, q := range qs {
			out[q.ID] = "да"
		}
		return out, true
	}
	var lines []string
	for _, l := range splitter.Split(inline.ReplaceAllString(reply, "\n$1"), -1) {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	allNumbered := len(lines) > 0
	for _, l := range lines {
		m := numbered.FindStringSubmatch(l)
		if m == nil {
			allNumbered = false
			break
		}
		n, _ := strconv.Atoi(m[1])
		if n < 1 || n > len(qs) {
			return nil, false
		}
		out[qs[n-1].ID] = strings.TrimSpace(m[2])
	}
	if allNumbered {
		return out, true
	}
	out = map[string]string{}
	if len(lines) == len(qs) {
		for i, l := range lines {
			out[qs[i].ID] = l
		}
		return out, true
	}
	return nil, false
}

// answerFromReply answers the questions of the message the person replied to; it says whether every question of it
// got its answer, with the line Metis replies.
func (s *Service) answerFromReply(ctx context.Context, userID, messageID, reply string) (string, bool) {
	if messageID == "" {
		return "", false
	}
	qs, err := s.queryQuestions(ctx, `user_id = ? AND message_id = ? AND status = ? ORDER BY created_at`, userID, messageID, QuestionAsked)
	if err != nil || len(qs) == 0 {
		return "", false
	}
	sort.SliceStable(qs, func(i, j int) bool { // the order of the message
		if qs[i].Urgent != qs[j].Urgent {
			return qs[i].Urgent
		}
		return qs[i].CreatedAt < qs[j].CreatedAt
	})
	answers, ok := MatchAnswers(qs, reply)
	if !ok {
		return "", false
	}
	var saved []string
	for _, q := range qs {
		if a, ok := answers[q.ID]; ok {
			if _, err := s.AnswerQuestion(ctx, userID, q.ID, a, "reply"); err == nil {
				saved = append(saved, firstNonEmpty(q.Subject, clip(q.Text, 60)))
			}
		}
	}
	if len(saved) < len(qs) {
		return "", false
	}
	return "Записал: " + strings.Join(saved, ", ") + ".", true
}

// AnswerQuestion records the person's answer: it is knowledge with confidence 1, and a fact of the question's case.
func (s *Service) AnswerQuestion(ctx context.Context, userID, id, text, via string) (Question, error) {
	q, err := s.getQuestion(ctx, userID, id)
	if err != nil {
		return Question{}, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return Question{}, fmt.Errorf("пустой ответ")
	}
	if q.Status != QuestionQueued && q.Status != QuestionAsked && q.Status != QuestionDefaulted {
		return q, fmt.Errorf("вопрос уже %s", q.Status)
	}
	return q, s.settleQuestion(ctx, q, text, via, QuestionAnswered)
}

// settleQuestion closes a question with its answer (the person's or the default) and writes what it learnt.
func (s *Service) settleQuestion(ctx context.Context, q Question, text, via, status string) error {
	now := store.Ms(s.d.Now())
	known := text
	switch shortAnswer(text) {
	case "да":
		known = firstNonEmpty(q.Default, "да")
	case "нет":
		if q.Default != "" {
			known = "неверно: " + q.Default
		}
	}
	confidence, sourceKind := knowledgeConfidence, "person"
	if status == QuestionDefaulted {
		confidence, sourceKind = defaultConfidence, "default"
	}
	if q.Source == questionSourceCase && q.CaseID != "" {
		keep := ""
		if status == QuestionDefaulted && len(q.Facts) > 1 {
			keep = s.newerFact(ctx, q.UserID, q.CaseID, q.Facts[0], q.Facts[1]) // newer and surer wins
		}
		answer := text
		if status == QuestionDefaulted || shortAnswer(text) != "" {
			answer = ""
		}
		if err := s.AnswerCaseQuestion(ctx, q.UserID, q.CaseID, keep, answer); err != nil {
			s.d.Log.Warn("dot question: case conflict not settled", "question", q.ID, "error", err)
		}
	} else {
		k := Knowledge{Subject: firstNonEmpty(q.Subject, clip(q.Text, 80)), Text: clip(q.Text, 200) + " — " + known, SourceKind: sourceKind,
			SourceRef: q.ID, Confidence: confidence, CaseID: q.CaseID}
		if _, err := s.AddKnowledge(ctx, q.UserID, k); err != nil {
			return err
		}
		if q.CaseID != "" {
			if _, err := s.AddCaseFact(ctx, q.UserID, q.CaseID, CaseFact{Kind: "fact", Subject: k.Subject, Text: known, SourceKind: sourceKind,
				SourceRef: "question:" + q.ID, Confidence: confidence, CreatedBy: map[bool]string{true: "person", false: "agent"}[sourceKind == "person"],
				Quote: clip(text, 300)}, ""); err != nil {
				s.d.Log.Warn("dot question: case fact not written", "question", q.ID, "error", err)
			}
		}
	}
	return s.setQuestion(ctx, s.d.DB, q.ID, map[string]any{"status": status, "answer": text, "answer_via": via, "answered_at": now})
}

// AddKnowledge writes what Metis knows about a subject. A newer fact replaces the old ones of its subject when it is
// at least as sure; a less sure one stays beside them, replaced at once (the person's word is not overruled by a default).
func (s *Service) AddKnowledge(ctx context.Context, userID string, k Knowledge) (Knowledge, error) {
	if k.ID == "" {
		k.ID = newID("kn")
	}
	if k.CreatedAt == 0 {
		k.CreatedAt = store.Ms(s.d.Now())
	}
	key := subjectKey(k.Subject)
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		db := tx.Q()
		var stronger string
		_ = db.QueryRow(ctx, `SELECT id FROM dot_knowledge WHERE user_id = ? AND subject_key = ? AND replaced_by = '' AND confidence > ? ORDER BY created_at DESC LIMIT 1`,
			userID, key, k.Confidence).Scan(&stronger)
		replacedBy, replacedAt := "", int64(0)
		if stronger != "" {
			replacedBy, replacedAt = stronger, k.CreatedAt
		} else if _, err := db.Exec(ctx, `UPDATE dot_knowledge SET replaced_by = ?, replaced_at = ? WHERE user_id = ? AND subject_key = ? AND replaced_by = ''`,
			k.ID, k.CreatedAt, userID, key); err != nil {
			return err
		}
		_, err := db.Exec(ctx, `INSERT INTO dot_knowledge (id, user_id, subject, subject_key, text, source_kind, source_ref, confidence, case_id,
			replaced_by, replaced_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			k.ID, userID, k.Subject, key, k.Text, k.SourceKind, k.SourceRef, k.Confidence, k.CaseID, replacedBy, replacedAt, k.CreatedAt)
		return err
	})
	return k, err
}

// ListKnowledge is what Metis holds now (not replaced), newest first.
func (s *Service) ListKnowledge(ctx context.Context, userID string, limit int) ([]Knowledge, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT id, subject, text, source_kind, source_ref, confidence, case_id, created_at FROM dot_knowledge
		WHERE user_id = ? AND replaced_by = '' ORDER BY created_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Knowledge
	for rows.Next() {
		var k Knowledge
		if err := rows.Scan(&k.ID, &k.Subject, &k.Text, &k.SourceKind, &k.SourceRef, &k.Confidence, &k.CaseID, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// tickQuestions keeps the queue moving: conflicts of cases come in, silence turns into the default, old queued
// questions go stale, due ones are sent.
func (s *Service) tickQuestions(ctx context.Context) {
	if s.d.DB == nil {
		return
	}
	now := s.d.Now()
	last := s.questionSweep.Load()
	if last != 0 && now.Sub(time.UnixMilli(last)) < questionSweepEvery {
		return
	}
	if !s.questionSweep.CompareAndSwap(last, now.UnixMilli()) {
		return
	}
	if err := s.syncCaseConflicts(ctx); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("dot questions: case conflicts", "error", err)
	}
	if err := s.defaultSilentQuestions(ctx); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("dot questions: defaults", "error", err)
	}
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_questions SET status = ?, reason = ?, updated_at = ? WHERE status = ? AND created_at < ?`,
		QuestionStale, "not asked in a week", store.Ms(now), QuestionQueued, store.Ms(now.Add(-QueuedStale))); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("dot questions: stale", "error", err)
	}
	s.sendEvenings(ctx)
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT user_id FROM dot_questions WHERE status = ?`, QuestionQueued)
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
		if _, err := s.FlushQuestions(ctx, u); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("dot questions: flush", "user", u, "error", err)
		}
	}
}

// syncCaseConflicts puts the open question of every case whose sources disagree into the queue (the cases of HRN-2045
// say «a question, not a silent choice»); the newer fact is its default.
func (s *Service) syncCaseConflicts(ctx context.Context) error {
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT user_id FROM dot_case_facts WHERE disputed_with <> '' AND replaced_by = ''`)
	if err != nil {
		return err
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
		cqs, err := s.CaseQuestions(ctx, u)
		if err != nil {
			continue
		}
		for _, cq := range cqs {
			facts, _ := json.Marshal(cq.Facts)
			var n int
			_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_questions WHERE user_id = ? AND case_id = ? AND source = ? AND facts_json = ? AND status <> ?`,
				u, cq.CaseID, questionSourceCase, string(facts), QuestionMerged).Scan(&n)
			if n > 0 {
				continue
			}
			if _, err := s.EnqueueQuestion(ctx, u, Question{CaseID: cq.CaseID, Subject: cq.Title, Text: cq.Text, Facts: cq.Facts,
				Source: questionSourceCase, Default: "верно более свежее", Why: "источники дела расходятся"}); err != nil {
				s.d.Log.Warn("dot questions: conflict not queued", "case", cq.CaseID, "error", err)
			}
		}
	}
	return nil
}

// defaultSilentQuestions takes the default of every question the person left without an answer for AnswerWait.
func (s *Service) defaultSilentQuestions(ctx context.Context) error {
	qs, err := s.queryQuestions(ctx, `status = ? AND asked_at > 0 AND asked_at < ? LIMIT 200`, QuestionAsked, store.Ms(s.d.Now().Add(-AnswerWait)))
	if err != nil {
		return err
	}
	for _, q := range s.dropSettledConflicts(ctx, qs) {
		if q.Default == "" {
			if err := s.setQuestion(ctx, s.d.DB, q.ID, map[string]any{"status": QuestionStale, "reason": "no answer, no default"}); err != nil {
				return err
			}
			continue
		}
		if err := s.settleQuestion(ctx, q, q.Default, "default", QuestionDefaulted); err != nil {
			return err
		}
	}
	return nil
}

// enqueueReportQuestions queues the questions of a worker's report and records the answers a reply run read.
func (s *Service) enqueueReportQuestions(ctx context.Context, run WorkerRun, artifacts []map[string]any) {
	for _, rq := range dotreport.ParseQuestions(artifacts) {
		caseID := ""
		if strings.HasPrefix(strings.TrimSpace(rq.Case), "dw_") {
			caseID = strings.TrimSpace(rq.Case)
		}
		q, err := s.EnqueueQuestion(ctx, run.UserID, Question{CaseID: caseID, Subject: rq.Subject, Text: rq.Text, Why: rq.Why,
			Default: rq.Default, Tried: rq.Tried, Urgent: rq.Urgent, RunID: run.ID})
		if err != nil {
			s.d.Log.Warn("dot question not queued", "run", run.ID, "error", err)
			continue
		}
		if q.Status == QuestionDropped {
			s.d.Log.Info("dot question dropped", "run", run.ID, "reason", q.Reason)
		}
	}
	// Only the person's own words answer a question: never an external event.
	if run.SourceKind != SourceOwn || run.TriggerKind != TriggerUserReply {
		return
	}
	for id, text := range dotreport.ParseAnswers(artifacts) {
		if _, err := s.AnswerQuestion(ctx, run.UserID, id, text, "reply"); err != nil {
			s.d.Log.Warn("dot answer not recorded", "run", run.ID, "question", id, "error", err)
		}
	}
}

// questionsBlock tells a worker what is already asked and what Metis knows that touches its event.
func (s *Service) questionsBlock(run WorkerRun) string {
	ctx := context.Background()
	var b strings.Builder
	if run.TriggerKind == TriggerWake {
		// A case woke by its time mark, without a new event: continue it, ask how it went only when it matters.
		b.WriteString(dotreport.ProactiveRule + "\n")
	}
	b.WriteString(dotreport.AskRule)
	if open, err := s.ListQuestions(ctx, run.UserID, false); err == nil && len(open) > 0 {
		b.WriteString("\nВопросы человеку уже в очереди или ждут ответа — не задавай их снова")
		if run.TriggerKind == TriggerUserReply {
			b.WriteString(`; если человек в сообщении отвечает на них, передай ответы --answers '{"<id>":"ответ"}'`)
		}
		b.WriteString(":")
		for i, q := range open {
			if i == 10 {
				break
			}
			state := "в очереди"
			if q.Status == QuestionAsked {
				state = "ждёт ответа"
			}
			fmt.Fprintf(&b, "\n- %s [%s] %s", q.ID, state, clip(q.Text, 160))
		}
	}
	if known, err := s.ListKnowledge(ctx, run.UserID, 200); err == nil && len(known) > 0 {
		hay := strings.ToLower(run.PromptContext)
		var lines []string
		for _, k := range known {
			if len(lines) == 12 {
				break
			}
			if sub := strings.ToLower(strings.TrimSpace(k.Subject)); sub != "" && strings.Contains(hay, sub) {
				src := "ответ человека"
				if k.SourceKind == "default" {
					src = "по умолчанию, человек промолчал"
				}
				lines = append(lines, fmt.Sprintf("- %s: %s (%s, уверенность %.1f)", k.Subject, clip(k.Text, 200), src, k.Confidence))
			}
		}
		if len(lines) > 0 {
			b.WriteString("\nЧто Метис знает (об этом событии):\n" + strings.Join(lines, "\n"))
		}
	}
	return b.String()
}

// newerFact is the one of two facts of a case that holds when the person stays silent: the newer, then the surer.
func (s *Service) newerFact(ctx context.Context, userID, caseID, a, b string) string {
	c, err := s.GetCase(ctx, userID, caseID)
	if err != nil {
		return b
	}
	var fa, fb *CaseFact
	for i := range c.Facts {
		switch c.Facts[i].ID {
		case a:
			fa = &c.Facts[i]
		case b:
			fb = &c.Facts[i]
		}
	}
	switch {
	case fa == nil || fb == nil:
		return b
	case fa.EstablishedAt != fb.EstablishedAt:
		return map[bool]string{true: a, false: b}[fa.EstablishedAt > fb.EstablishedAt]
	case fa.Confidence > fb.Confidence:
		return a
	}
	return b
}

// dropSettledConflicts takes off the conflicts of cases the person settled another way (the case's own answer): the
// question is dropped with its reason, never deleted.
func (s *Service) dropSettledConflicts(ctx context.Context, qs []Question) []Question {
	out := qs[:0:0]
	for _, q := range qs {
		if q.Source == questionSourceCase && q.CaseID != "" {
			c, err := s.GetCase(ctx, q.UserID, q.CaseID)
			if _, open := caseQuestion(c); err == nil && !open {
				s.noted(s.setQuestion(ctx, s.d.DB, q.ID, map[string]any{"status": QuestionDropped, "reason": "settled in the case"}))
				continue
			}
		}
		out = append(out, q)
	}
	return out
}
