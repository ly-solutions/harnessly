package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A feed line names where it came from (4.12, Sergey: «описания вообще непонятные»): the hub, not the model, adds
// «Откуда: …» under it from the event itself — the chat, the task, the alert or the letter, its Moscow time and its
// link — so it is never missing nor made up.

var monthsShort = [...]string{"янв", "фев", "мар", "апр", "мая", "июн", "июл", "авг", "сен", "окт", "ноя", "дек"}

// mskStamp is a time as the feed writes it: «4 дек, 11:55».
func mskStamp(t time.Time) string {
	m := t.In(msk)
	return fmt.Sprintf("%d %s, %s", m.Day(), monthsShort[m.Month()-1], m.Format("15:04"))
}

// triggerWords are a recipe's triggers in words.
var triggerWords = map[string]string{
	"event.new": "события кластера", "changes.new": "изменения в кластере", "annotation.new": "отметка в Grafana",
	"alert.state": "алерт", "incident.state": "инцидент", "error.group": "ошибка", "metric.threshold": "порог метрики",
	"task.new": "задача CRM", "issue.assigned": "задача", "issue.new": "задача", "mr.new": "merge request",
}

// connWords are the usual connections in words.
var connWords = map[string]string{
	"radar-msk": "Radar, Москва", "radar-spb": "Radar, Питер", "grafana": "Grafana", "crm": "CRM", "youtrack": "трекер",
	"lakehouse": "лейкхаус", "posthog": "PostHog", "logs": "логи", "docs": "документация",
}

// originLine is «Откуда: …» of a delta event, "" when nothing is known of it.
func (s *Service) originLine(ctx context.Context, raw string) string {
	return originLineWith(raw, func(id string) string {
		if s.d.Sources == nil {
			return ""
		}
		if c, err := s.d.Sources.Connection(ctx, id); err == nil {
			return c.Name
		}
		return ""
	})
}

// originLabel extracts a human-readable source label for a run's PromptContext so feed cards never fall back
// to the placeholder «источник» when facts.chat_name or meta.SourceName is empty.
func (s *Service) originLabel(ctx context.Context, userID, raw string) string {
	var e BusDeltaContext
	if json.Unmarshal([]byte(raw), &e) != nil {
		return ""
	}
	for _, k := range []string{"chat_name", "chatTitle", "channel"} {
		if v := strings.TrimSpace(e.Facts[k]); v != "" {
			return v
		}
	}
	if s != nil && s.d.DB != nil && userID != "" {
		chatID := strings.TrimSpace(firstNonEmpty(e.Facts["chat_id"], e.Thread))
		if chatID != "" {
			var lbl string
			if err := s.d.DB.QueryRow(ctx, `SELECT title FROM dot_sources WHERE user_id = ? AND locator IN (?, ?) AND title <> '' LIMIT 1`,
				userID, chatID, "tg:"+chatID).Scan(&lbl); err == nil && strings.TrimSpace(lbl) != "" {
				return strings.TrimSpace(lbl)
			}
		}
	}
	return originWhat(e, func(id string) string {
		if s == nil || s.d.Sources == nil {
			return ""
		}
		if c, err := s.d.Sources.Connection(ctx, id); err == nil {
			return c.Name
		}
		return ""
	})
}

// originLineWith is originLine with the names of connections from name.
func originLineWith(raw string, name func(connection string) string) string {
	var e BusDeltaContext
	if json.Unmarshal([]byte(raw), &e) != nil {
		return ""
	}
	what := originWhat(e, name)
	if what == "" {
		return ""
	}
	if strings.HasPrefix(e.URL, "https://") && !strings.ContainsAny(e.URL, " ()[]") {
		what = "[" + what + "](" + e.URL + ")"
	}
	line := "Откуда: " + what
	if at, err := time.Parse(time.RFC3339, e.At); err == nil {
		line += " · " + mskStamp(at)
	}
	return "_" + line + "_"
}

func originWhat(e BusDeltaContext, connName func(string) string) string {
	actor := strings.TrimSpace(e.Actor)
	src := strings.ToLower(e.Source)
	_, key, _ := strings.Cut(e.Ext, ":")
	key, _, _ = strings.Cut(key, ":")
	switch {
	case e.Type == "chat.message" && strings.HasPrefix(src, "telegram"):
		if cn := strings.TrimSpace(e.Facts["chat_name"]); cn != "" {
			return cn
		}
		if e.Mine || actor == "me" || actor == "" {
			return "твоё сообщение в Telegram"
		}
		return "Telegram, " + actor
	case e.Type == "chat.message":
		if cn := strings.TrimSpace(e.Facts["chat_name"]); cn != "" {
			return cn
		}
		return "чат, " + actor
	case strings.HasPrefix(e.Type, "mail."):
		if actor != "" {
			return "письмо от " + actor
		}
		return "письмо"
	case strings.HasPrefix(strings.ToLower(e.Ext), "issue."):
		return "задача " + key
	}
	trigger := e.Facts["trigger"]
	words := triggerWords[trigger]
	name := ""
	if e.Connection != "" {
		name = connName(e.Connection)
	}
	if pretty := connWords[strings.ToLower(name)]; pretty != "" {
		name = pretty
	}
	what := words
	switch {
	case words == "":
		what = name
	case name == "" || strings.Contains(strings.ToLower(words), strings.ToLower(name)):
	case strings.Contains(name, ","):
		what = words + " (" + name + ")"
	default:
		what = words + " " + name
	}
	if n := len(e.Batch); n > 0 && what != "" {
		what += fmt.Sprintf(", %d шт.", n+1)
	}
	return what
}

// importanceFloor keeps a message where a living person waits from sinking under the tracker: a private
// message of another person, or a mention in a group, is at least 4; a message no worker judged is a 3.
func importanceFloor(run WorkerRun, n int, why string) (int, string) {
	if n == 0 {
		n = 3
	}
	if run.TriggerKind != TriggerDelta {
		return n, why
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) != nil || e.Type != "chat.message" || e.Mine {
		return n, why
	}
	waiting := (e.Facts["chat"] == "private" && !strings.EqualFold(e.Facts["bot"], "true")) || strings.EqualFold(e.Facts["mentioned"], "true")
	if waiting && n < 4 {
		n = 4
		if why == "" {
			why = "Ждёт ответа живой человек"
		}
	}
	return n, why
}

var (
	utcClock = regexp.MustCompile(`\b([01]?\d|2[0-3]):([0-5]\d)\s*\(?UTC\)?`)
	isoTime  = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:?\d{2})`)
)

// mskTimes writes the UTC times a worker let slip as the feed's Moscow ones: «06:36 UTC» → «09:36»,
// «2026-12-04T06:36:00Z» → «4 дек, 09:36».
func mskTimes(s string) string {
	s = isoTime.ReplaceAllStringFunc(s, func(v string) string {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			if t, err = time.Parse("2006-01-02T15:04Z07:00", v); err != nil {
				return v
			}
		}
		return mskStamp(t)
	})
	return utcClock.ReplaceAllStringFunc(s, func(v string) string {
		m := utcClock.FindStringSubmatch(v)
		h, _ := strconv.Atoi(m[1])
		return fmt.Sprintf("%02d:%s", (h+3)%24, m[2])
	})
}
