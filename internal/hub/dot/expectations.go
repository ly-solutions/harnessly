package dot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

const (
	triggerPlanWatch   = "watch_plan"
	triggerWatchMatch  = "watch_match"
	triggerWatchRepair = "watch_repair"
	triggerWatchReview = "watch_review"
	watchRepairLimit   = 3
)

type watchExample struct {
	Event  json.RawMessage `json:"event"`
	Expect string          `json:"expect"`
}

type watchPlan struct {
	Condition         string         `json:"condition"`
	Action            string         `json:"action"`
	Type              string         `json:"type"`
	Source            string         `json:"source"`
	Connection        string         `json:"connection,omitempty"`
	Entity            string         `json:"entity,omitempty"`
	Recipe            string         `json:"recipe,omitempty"`
	Connections       []string       `json:"connections,omitempty"`
	ExpiresAt         int64          `json:"expiresAt,omitempty"`
	ForwardConnection string         `json:"forwardConnection,omitempty"`
	ForwardTo         string         `json:"forwardTo,omitempty"`
	ForwardLabel      string         `json:"forwardLabel,omitempty"`
	ParentID          string         `json:"parentId,omitempty"`
	Script            string         `json:"script,omitempty"`
	Examples          []watchExample `json:"examples,omitempty"`
	// Watcher marks a deterministic watcher (watchers.go): Listen picks its events, dot_watchers keeps it.
	Watcher bool              `json:"watcher,omitempty"`
	Listen  *watchspec.Select `json:"listen,omitempty"`
}

func (p watchPlan) matches(e eventbus.Event) bool {
	if p.Watcher {
		// The keys only: where, the condition and the content are the evaluation's.
		if p.Listen == nil {
			return false
		}
		if selfCaused(e, p.Listen) {
			return false // Metis's own doing does not wake a watcher (a loop guard)
		}
		l := *p.Listen
		l.Where = ""
		return l.Match(eventMap(e), nil, nil)
	}
	return p.Type == e.Type && p.Source == e.Source &&
		(p.Connection == "" || p.Connection == e.Connection) &&
		(p.Entity == "" || p.Entity == e.Ext) &&
		(p.Recipe == "" || p.Recipe == e.Facts["trigger"])
}

// RequestWatch asks a hidden Dot worker to assemble an expectation from the person's words.
func (s *Service) RequestWatch(ctx context.Context, owner, text string) (WorkerRun, error) {
	if !s.isEnabledForUser(ctx, owner) {
		return WorkerRun{}, httpx.New(404, "not_found", "Ожидания Дота пока недоступны")
	}
	text = strings.TrimSpace(text)
	if len(text) == 0 || len(text) > 4000 {
		return WorkerRun{}, httpx.Invalid("text", "Опишите, чего дождаться и что сделать")
	}
	switch strings.ToLower(text) {
	case "--help", "-h", "help", "--version", "-v":
		return WorkerRun{}, httpx.Invalid("text", "Укажите, какого события ждать и что сделать, а не флаг справки")
	}
	run, err := s.QueueRun(ctx, owner, triggerPlanWatch, SourceExternal, "", "", text)
	if err == nil {
		s.dispatchAsync()
	}
	return run, err
}

func (s *Service) runWatchFilter(ctx context.Context, owner, id string, plan watchPlan, event json.RawMessage) (scriptbox.FilterResult, error) {
	var broker scriptbox.FilterBroker
	if s.d.Sources != nil {
		broker = s.d.Sources.WatchBroker(owner, id, plan.Connections)
	}
	out, err := scriptbox.RunFilter(ctx, scriptbox.Options{}, plan.Script, event, broker)
	if err == nil && out.Decision == "unknown" {
		err = errors.New("filter returned unknown")
	}
	return out, err
}

func (s *Service) checkWatchExamples(ctx context.Context, owner, id string, p watchPlan) error {
	if len(p.Examples) < 2 || len(p.Examples) > 24 {
		return errors.New("filter requires 2–24 examples")
	}
	hasMatch, hasSkip := false, false
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for i, example := range p.Examples {
		hasMatch = hasMatch || example.Expect == "match"
		hasSkip = hasSkip || example.Expect == "skip"
		var event eventbus.Event
		if len(example.Event) > 8192 || json.Unmarshal(example.Event, &event) != nil || !p.matches(event) {
			return fmt.Errorf("example %d does not conform to the source selector", i+1)
		}
		out, err := s.runWatchFilter(ctx, owner, id, p, example.Event)
		if err != nil {
			return fmt.Errorf("example %d: %w", i+1, err)
		}
		if out.Decision != example.Expect {
			return fmt.Errorf("example %d: expected %s, got %s", i+1, example.Expect, out.Decision)
		}
	}
	if !hasMatch || !hasSkip {
		return errors.New("examples must cover match and skip")
	}
	return nil
}

func (s *Service) createExpectation(ctx context.Context, owner, request string, p watchPlan) (WatchItem, error) {
	if p.Type == "" || p.Source == "" || strings.TrimSpace(p.Condition) == "" || strings.TrimSpace(p.Action) == "" ||
		len(p.Condition) > 240 || len(p.Action) > 240 || len(p.Connections) > 8 || s.d.Bus == nil {
		return WatchItem{}, errors.New("invalid or unavailable watch source")
	}
	now := store.Ms(s.d.Now())
	if p.ExpiresAt != 0 && p.ExpiresAt <= now {
		return WatchItem{}, errors.New("watch deadline has passed")
	}
	for _, id := range p.Connections {
		if s.d.Sources == nil {
			return WatchItem{}, errors.New("watch connections unavailable")
		}
		c, err := s.d.Sources.Connection(ctx, id)
		if err != nil || c.Owner != owner || !c.Managed {
			return WatchItem{}, errors.New("watch connection unavailable")
		}
	}
	id := newID("dw")
	if err := s.checkWatchExamples(ctx, owner, id, p); err != nil {
		return WatchItem{}, err
	}
	query := eventbus.Query{Owner: owner, Before: -1, Limit: 30, Filter: eventbus.Filter{
		Types: []string{p.Type}, Sources: []string{p.Source},
	}}
	events, err := s.d.Bus.List(ctx, query)
	if err != nil {
		return WatchItem{}, err
	}
	p.ForwardTo, p.ForwardLabel, p.ForwardConnection = "", "", ""
	found := false
	for _, event := range events {
		if !p.matches(event) {
			continue
		}
		input, err := s.watchInput(ctx, id, event)
		if err != nil {
			return WatchItem{}, fmt.Errorf("source probe: %w", err)
		}
		sample, err := json.Marshal(input)
		if err != nil {
			return WatchItem{}, err
		}
		out, err := s.runWatchFilter(ctx, owner, id, p, sample)
		if err != nil {
			return WatchItem{}, fmt.Errorf("source probe: %w", err)
		}
		p.Examples = append(p.Examples, watchExample{Event: sample, Expect: out.Decision})
		p.ForwardTo, p.ForwardLabel = s.pinWatchRecipient(ctx, id, request, event)
		if p.ForwardLabel != "" && p.ForwardTo == "" {
			p.Action = "подготовлю черновик пересылки · уточните получателя " + p.ForwardLabel
		}
		if p.ForwardTo != "" {
			p.ForwardConnection = event.Connection
		}
		found = true
		break
	}
	if !found {
		return WatchItem{}, errors.New("source has no recent event to use as a probe")
	}
	item := WatchItem{
		ID: id, UserID: owner, Kind: KindCase, ParentID: p.ParentID, Title: "Жду " + p.Condition + " → сделаю " + p.Action,
		SourceKind: SourceOwn, Status: StatusActive, ExpiresAt: p.ExpiresAt, CreatedAt: now, UpdatedAt: now,
	}
	if len(p.Connections) != 0 {
		item.Notes = "Подключения для чтения · " + strings.Join(p.Connections, ", ")
	}
	script, examples := p.Script, p.Examples
	p.Script, p.Examples = "", nil
	plan, _ := json.Marshal(p)
	fixtures, _ := json.Marshal(examples)
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		if item.ParentID != "" {
			var parent string
			if err := q.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items WHERE id = ? AND user_id = ? AND status = ?`,
				item.ParentID, owner, StatusActive).Scan(&parent); err != nil || parent != "" {
				return errors.New("parent case unavailable")
			}
		}
		if _, err := q.Exec(ctx, `INSERT INTO dot_watch_items
			(id, user_id, kind, parent_id, title, notes, status, expires_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, owner, item.Kind, item.ParentID, item.Title, item.Notes,
			item.Status, item.ExpiresAt, now, now); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO dot_expectations (item_id, request, plan, last_seq) VALUES (?, ?, ?, ?)`,
			id, request, string(plan), events[0].Seq); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `INSERT INTO dot_expectation_versions (item_id, version, script, examples, created_at)
			VALUES (?, 1, ?, ?, ?)`, id, script, string(fixtures), now)
		return err
	})
	return item, err
}
