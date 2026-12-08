package dot

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Auto-start of a coding chat by Dot. On 4.12 it opened 13 chats in three days for one person: eight in one
// minute for tasks HRN-1964…1971 that the person's own chat had just made and was doing, and OPS-508 and HRN-536
// twice. A chat starts on its own only for a task someone else gave the person, at most autoStartsPerHour an hour,
// once per task a day.
const (
	autoStartsPerHour = 3
	autoStartKeep     = 24 * time.Hour
)

type autoStarts struct {
	mu  sync.Mutex
	at  map[string]time.Time
	seq int
}

// take reserves the start of key for user: false when it started already within a day, or the hour's starts are used.
func (a *autoStarts) take(user, key string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.at == nil {
		a.at = map[string]time.Time{}
	}
	hour := 0
	for k, t := range a.at {
		if now.Sub(t) >= autoStartKeep {
			delete(a.at, k)
			continue
		}
		if strings.HasPrefix(k, user+"|") && now.Sub(t) < time.Hour {
			hour++
		}
	}
	id := user + "|" + key
	if _, ok := a.at[id]; ok && key != "" {
		return false
	}
	if hour >= autoStartsPerHour {
		return false
	}
	if key == "" {
		a.seq++
		id += "#" + strconv.Itoa(a.seq)
	}
	a.at[id] = now
	return true
}

func (a *autoStarts) release(user, key string) {
	if key == "" {
		return
	}
	a.mu.Lock()
	delete(a.at, user+"|"+key)
	a.mu.Unlock()
}

// autoStartRefusal says why the event of run must not start a chat by itself ("" — it may).
func (s *Service) autoStartRefusal(ctx context.Context, run WorkerRun) string {
	var e BusDeltaContext
	if run.TriggerKind != TriggerDelta || json.Unmarshal([]byte(run.PromptContext), &e) != nil {
		return ""
	}
	if s.isPersonOwnActor(ctx, run.UserID, e.Actor) && !hasAgentConsentTag(e.Facts) {
		return "the person gave the task themselves: their own chat is likely doing it"
	}
	for _, v := range e.Facts {
		was, now, ok := strings.Cut(v, " → ")
		if ok && closedStatuses[strings.ToLower(strings.TrimSpace(was))] && !closedStatuses[strings.ToLower(strings.TrimSpace(now))] {
			return "the task came back from a closed status: a reconciliation, not new work"
		}
	}
	return ""
}

// reconciliationToNew recognizes a state-only return from a closed task to the backlog.
func reconciliationToNew(run WorkerRun) bool {
	var event BusDeltaContext
	if run.TriggerKind != TriggerDelta || json.Unmarshal([]byte(run.PromptContext), &event) != nil ||
		!strings.HasPrefix(strings.ToLower(event.Ext), "issue.") || len(event.Batch) != 0 {
		return false
	}
	for key, value := range event.Facts {
		if strings.EqualFold(key, "changed") && strings.Contains(strings.ToLower(value), "assignee") {
			return false
		}
		if (strings.EqualFold(key, "assignee") || strings.EqualFold(key, "customFields.Assignee")) && strings.Contains(value, " → ") {
			return false
		}
	}
	for key, value := range event.Facts {
		if strings.EqualFold(key, "state") || strings.EqualFold(key, "status") || strings.EqualFold(key, "customFields.State") {
			was, now, ok := strings.Cut(value, " → ")
			if ok && closedStatuses[strings.ToLower(strings.TrimSpace(was))] && strings.EqualFold(strings.TrimSpace(now), "new") {
				return true
			}
		}
	}
	return false
}

// isPersonOwnActor: the actor of an event is the person (their login is the name part of their email, or the email).
func (s *Service) isPersonOwnActor(ctx context.Context, user, actor string) bool {
	actor = strings.ToLower(strings.TrimSpace(actor))
	if actor == "" || s.d.DB == nil {
		return false
	}
	u, err := s.d.DB.S().UserByID(ctx, user)
	if err != nil || u.Email == "" {
		return false
	}
	email := strings.ToLower(u.Email)
	login, _, _ := strings.Cut(email, "@")
	return actor == email || actor == login
}

// hasAgentConsentTag checks whether the tracker event carries an explicit «agent» tag/label (HRN-1358 / HRN-2063),
// meaning the person explicitly asked the agent to pick up their own task.
func hasAgentConsentTag(facts map[string]string) bool {
	for k, v := range facts {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl != "tags" && kl != "tag" && kl != "labels" && kl != "label" && kl != "customfields.tags" {
			continue
		}
		for _, part := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '[' || r == ']' || r == '"' || r == '\''
		}) {
			if part == "agent" {
				return true
			}
		}
	}
	return false
}

// claimOnlyStarted keeps «Взял в работу X» only when a chat did start: a start refused (or never asked) leaves the
// task's own words and the button to start it.
func claimOnlyStarted(body string, actions []ActionButton) string {
	for _, a := range actions {
		if a.Kind == "start_task" && a.Done {
			return body
		}
	}
	trimmed := strings.TrimSpace(body)
	for _, claim := range []string{"Взял в работу ", "Взяла в работу ", "Беру в работу "} {
		if rest, ok := strings.CutPrefix(trimmed, claim); ok {
			return "Можно взять в работу " + rest
		}
	}
	return body
}

// ownTaskEvent: an event about the person's own task (given to them, or by them) gets no «Не моё».
func (s *Service) ownTaskEvent(ctx context.Context, user string, e BusDeltaContext) bool {
	return strings.HasPrefix(strings.ToLower(e.Ext), "issue.assigned") || s.isPersonOwnActor(ctx, user, e.Actor)
}
