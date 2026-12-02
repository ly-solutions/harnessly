package automations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The automations write every event they take to the journal of the bus (docs/hub/event-bus.md) before matching it to
// the rules, so the journal shows what came even when no rule took it, and the bus's subscribers see it. The rules
// still match synchronously here (the /hook answers which runs it queued); a journal that refuses an event does not
// stop the rules.

// journal appends an event to the bus, when there is one.
func (s *Service) journal(ctx context.Context, e eventbus.Event) {
	if s.bus == nil {
		return
	}
	if e.Space != "" && e.Org == "" {
		// The organization of the space: the level an organization's admin reads the journal at.
		if sp, err := s.db.S().SpaceByID(ctx, e.Space); err == nil {
			e.Org = sp.OrgID
		}
	}
	if _, _, err := s.bus.Append(ctx, e); err != nil {
		level := s.log.Warn
		if errors.Is(err, eventbus.ErrOff) {
			level = s.log.Debug // its owner switched the kind off
		} else if errors.Is(err, eventbus.ErrInvalid) {
			level = s.log.Info // a sender's malformed event: the rules may still take it
		}
		level("event not journaled", "source", e.Source, "type", e.Type, "error", err)
	}
}

// hookBusEvent is an event of the deployment's /hook: whatever the sender put, it is a webhook of its source.
func hookBusEvent(owner, source, fingerprint string, ev map[string]any) eventbus.Event {
	e := eventbus.Event{Owner: owner, Source: source, Fingerprint: fingerprint, Via: []string{eventbus.ViaWebhook}}
	e.Type = str(ev, "type")
	if e.Type == "" {
		e.Type = "webhook.received"
	}
	e.Ext, e.URL, e.Actor, e.Thread = str(ev, "id"), str(ev, "url"), str(ev, "actor"), str(ev, "thread")
	e.At = when(ev)
	return e
}

// machineBusEvent is a connector's event of a machine: the envelope of connectors.Envelope.HubEvent, the owner the
// machine's, its text already left on the machine.
func machineBusEvent(m store.Machine, kind, fingerprint string, ev map[string]any) eventbus.Event {
	e := eventbus.Event{Owner: m.CreatedBy, Source: str(ev, "connector"), Type: str(ev, "type"), Connection: str(ev, "connection"),
		Ext: str(ev, "id"), Fingerprint: fingerprint, Actor: str(ev, "actor"), Thread: str(ev, "thread"), Ref: str(ev, "ref"),
		Machine: m.ID, Space: m.SpaceID, Via: []string{eventbus.ViaConnector}}
	if e.Source == "" {
		e.Source = kind
	}
	e.Mine, _ = ev["mine"].(bool)
	e.At = when(ev)
	if f, ok := ev["facts"].(map[string]any); ok {
		e.Facts = map[string]string{}
		for k, v := range f {
			e.Facts[k] = fmt.Sprint(v)
		}
		// A recipe's mode is its trigger's first mode, not a fact of the event.
		if e.Source == "mcp-recipe" {
			e.StartMode = e.Facts["mode"]
			delete(e.Facts, "mode")
		}
	}
	// A recipe asked the service itself: it came by poll, over the machine's link.
	if e.Source == "mcp-recipe" {
		e.Via = append(e.Via, eventbus.ViaPoll)
	}
	return e
}

func str(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

func when(m map[string]any) time.Time {
	t, _ := time.Parse(time.RFC3339, str(m, "at"))
	return t
}

// agentPrompt is what the agent of a trigger in the mode «agent» is told; the event follows it.
const agentPrompt = `Пришло событие, которое ты по настройке триггера берёшь сам. Прочитай его целиком командой из поля ref
(или по ссылке url), пойми, чего от человека ждут, и доведи дело до конца по своим правилам самостоятельности: ничего не
отправляй и не сливай без «ок» человека, черновик и план — можно. Если по событию делать нечего — так и отчитайся.`

// AgentForEvent queues a run for an event whose trigger is in the mode «agent»: one rule per trigger of the
// owner, kept by the catalog (source "bus", so no outside event matches it), the run's fingerprint the event's id so a
// delivery twice queues it once.
func (s *Service) AgentForEvent(ctx context.Context, e eventbus.Event) error {
	if e.Owner == "" {
		return nil
	}
	name := "Триггер · " + e.Source + " · " + e.Type
	if e.Connection != "" {
		name += " · " + e.Connection
	}
	rule, err := scanRule(s.db.QueryRow(ctx, `SELECT `+ruleReadCols+` FROM automation_rules WHERE owner_id = ? AND name = ?`, e.Owner, name))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rule, _, err = s.addRule(ctx, Rule{OwnerID: e.Owner, Name: name, Trigger: Trigger{Source: SourceBus, Filter: map[string]any{"type": e.Type}},
			PromptTemplate: agentPrompt, Model: "sonnet", Enabled: true})
		if err != nil {
			return err
		}
	}
	if !rule.Enabled {
		return nil // the person switched the rule off by hand
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	out, err := s.queueRun(ctx, rule, "bus:"+e.ID, raw)
	if err != nil {
		return err
	}
	s.log.Info("trigger in the mode agent queued a run", "rule", rule.ID, "queued", out.Queued, "reason", out.Reason)
	return nil
}

// APIEvent matches an event a person's own system sent by API (POST /events) to the person's rules, after
// the bus journaled it: a rule takes it by its source ("api:<name>") and a filter on its fields, the facts among them
// ({"type": "deploy.finished", "facts": {"env": "prod"}}). The run's fingerprint is the event's id in the journal,
// so the same event never queues a run twice. It gives how many rules queued a run.
func (s *Service) APIEvent(ctx context.Context, e eventbus.Event) int {
	if !s.Enabled() || e.Owner == "" {
		return 0
	}
	event := map[string]any{"type": e.Type, "source": e.Source, "id": e.Ext, "at": e.At.Format(time.RFC3339)}
	if e.URL != "" {
		event["url"] = e.URL
	}
	if e.Actor != "" {
		event["actor"] = e.Actor
	}
	if e.Thread != "" {
		event["thread"] = e.Thread
	}
	facts := map[string]any{}
	for k, v := range e.Facts {
		facts[k] = v
	}
	event["facts"] = facts
	raw, err := json.Marshal(event)
	if err != nil {
		return 0
	}
	results, _, err := s.take(ctx, e.Owner, e.Source, "bus:"+e.ID, event, raw)
	if err != nil {
		s.log.Warn("api event not taken by the rules", "source", e.Source, "type", e.Type, "error", err)
		return 0
	}
	n := 0
	for _, r := range results {
		if q, _ := r["queued"].(bool); q {
			n++
		}
	}
	return n
}
