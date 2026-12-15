package dot

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// WatcherOps are the operations on watchers, cards and the bus that every surface shares: the CLI (harnessly dot
// watch|card|bus), the MCP tools of a chat, the hub's HTTP API (the page and apps through the SDK). One table, so the
// surfaces cannot drift apart.
var WatcherOps = []string{
	"watcher.check", "watcher.test", "watcher.create", "watcher.list", "watcher.get", "watcher.update", "watcher.stop",
	"watcher.history", "watcher.recipes",
	"card.list", "card.get", "card.set", "events.reference",
	"bus.events", "bus.event", "bus.triggers", "bus.mode", "bus.subscriptions",
	"rule.list", "rule.set", "rule.delete",
}

// WatcherRequest is the body of a watcher operation.
type WatcherRequest struct {
	ID         string          `json:"id,omitempty"`
	Spec       *watchspec.Spec `json:"spec,omitempty"`
	ParentID   string          `json:"parentId,omitempty"`
	Chat       string          `json:"chat,omitempty"`
	All        bool            `json:"all,omitempty"`
	Limit      int             `json:"limit,omitempty"`
	Connection string          `json:"connection,omitempty"`
	Card       *ConnectionCard `json:"card,omitempty"`
	// test: an event to run the spec on (JSON of a bus event) and its content, or seq of a journal event, or the
	// recent events of the journal that pass the keys; poll runs it as a poll.
	Event   json.RawMessage `json:"event,omitempty"`
	Content string          `json:"content,omitempty"`
	Seq     int64           `json:"seq,omitempty"`
	Recent  int             `json:"recent,omitempty"`
	Poll    bool            `json:"poll,omitempty"`
	State   map[string]any  `json:"state,omitempty"`
	// NoModel answers a model check with P instead of asking (a free dry run).
	NoModel bool    `json:"noModel,omitempty"`
	P       float64 `json:"p,omitempty"`
	// bus
	Types   []string `json:"types,omitempty"`
	Sources []string `json:"sources,omitempty"`
	Threads []string `json:"threads,omitempty"`
	Before  int64    `json:"before,omitempty"`
	Source  string   `json:"source,omitempty"`
	Type    string   `json:"type,omitempty"`
	Mode    string   `json:"mode,omitempty"`
	// rule
	Title       string `json:"title,omitempty"`
	Instruction string `json:"instruction,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

// TestRun is one evaluation of a dry run.
type TestRun struct {
	Seq     int64            `json:"seq,omitempty"`
	Event   *eventbus.Event  `json:"event,omitempty"`
	Content string           `json:"content,omitempty"`
	Result  watchspec.Result `json:"result"`
}

// WatcherCall runs one operation for a person. machine is the machine the call came from (a chat's), "" from the page.
func (s *Service) WatcherCall(ctx context.Context, owner, machine, op string, in WatcherRequest) (any, error) {
	switch op {
	case "rule.list":
		return s.ListRules(ctx, owner)
	case "rule.set":
		// The person's word to the agent of their chat. Metis's own hidden runs read other people's words: the
		// read step's guard refuses them this call, as it refuses any that writes.
		return s.UpsertRule(ctx, owner, Rule{Title: in.Title, Instruction: in.Instruction, Scope: in.Scope, Enabled: true})
	case "rule.delete":
		return map[string]bool{"ok": true}, s.DeleteRule(ctx, owner, in.ID)
	}
	needSpec := func() (watchspec.Spec, error) {
		if in.Spec == nil {
			return watchspec.Spec{}, httpx.Invalid("spec", "Нужна спецификация наблюдателя (JSON)")
		}
		spec := *in.Spec
		if s.d.Sources == nil {
			return spec, nil
		}
		// The catalog on the agent's machine presents local publications
		// as mcp-<local id>. Bind a verified alias only on the originating
		// machine. Persist the managed identity so the runner can use it.
		var ids map[string]string
		for i, step := range spec.Steps {
			if step.Call == nil {
				continue
			}
			ref := strings.TrimSpace(step.Call.Connection)
			if !strings.HasPrefix(ref, "mcp-") && !strings.HasPrefix(ref, "hub-conn_") {
				continue
			}
			if ids == nil {
				var err error
				ids, err = s.d.Sources.ManagedIDs(ctx, sources.Caller{User: owner, Machine: machine})
				if err != nil {
					return watchspec.Spec{}, err
				}
				spec.Steps = slices.Clone(spec.Steps)
			}
			id := ids[ref]
			if id == "" {
				return watchspec.Spec{}, httpx.Invalid("spec", "Подключение не найдено среди доступных хабу на этой машине. Проверьте точный ID через connections. Для событий чата достаточно listen.")
			}
			call := *step.Call
			call.Connection = id
			spec.Steps[i].Call = &call
		}
		return spec, nil
	}
	switch op {
	case "watcher.check":
		spec, err := needSpec()
		if err != nil {
			return nil, err
		}
		c, err := s.CheckWatcher(ctx, owner, spec)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "summary": c.Summary(), "spec": c.Spec}, nil
	case "watcher.test":
		spec, err := needSpec()
		if err != nil {
			return nil, err
		}
		return s.TestWatcher(ctx, owner, spec, in)
	case "watcher.create":
		spec, err := needSpec()
		if err != nil {
			return nil, err
		}
		return s.CreateWatcher(ctx, owner, spec, WatcherOrigin{Chat: in.Chat, Machine: machine}, in.ParentID)
	case "watcher.list":
		return s.Watchers(ctx, owner, in.All)
	case "watcher.get":
		w, err := s.Watcher(ctx, owner, in.ID)
		if err != nil {
			return nil, err
		}
		firings, err := s.WatcherFirings(ctx, owner, in.ID, 10)
		if err != nil {
			return nil, err
		}
		return map[string]any{"watcher": w, "firings": firings}, nil
	case "watcher.update":
		spec, err := needSpec()
		if err != nil {
			return nil, err
		}
		return s.UpdateWatcher(ctx, owner, in.ID, spec)
	case "watcher.stop":
		if err := s.StopWatcher(ctx, owner, in.ID); err != nil {
			return nil, err
		}
		return map[string]any{"stopped": in.ID}, nil
	case "watcher.history":
		return s.WatcherFirings(ctx, owner, in.ID, in.Limit)
	case "watcher.recipes":
		return watchspec.Recipes, nil
	case "card.list":
		return s.Cards(ctx, owner)
	case "card.get":
		return s.Card(ctx, owner, in.Connection)
	case "card.set":
		if in.Card == nil {
			return nil, httpx.Invalid("card", "Нужна карточка (JSON)")
		}
		return s.SetCard(ctx, owner, in.Connection, *in.Card)
	case "events.reference":
		cards, err := s.Cards(ctx, owner)
		if err != nil {
			return nil, err
		}
		return map[string]string{"markdown": EventsReference(cards)}, nil
	case "bus.events":
		if s.d.Bus == nil {
			return nil, httpx.New(http.StatusServiceUnavailable, "unavailable", "Шина недоступна")
		}
		q := eventbus.Query{Owner: owner, Before: -1, Limit: in.Limit, Filter: eventbus.Filter{Types: in.Types, Sources: in.Sources}}
		if in.Before > 0 {
			q.Before = in.Before
		}
		if in.Connection != "" {
			q.Connections = []string{in.Connection}
		}
		if q.Limit <= 0 || q.Limit > 200 {
			q.Limit = 30
		}
		events, err := s.d.Bus.List(ctx, q)
		if err != nil {
			return nil, err
		}
		if len(in.Threads) > 0 {
			kept := events[:0]
			for _, e := range events {
				for _, t := range in.Threads {
					if e.Thread == t || (strings.HasSuffix(t, "*") && strings.HasPrefix(e.Thread, strings.TrimSuffix(t, "*"))) {
						kept = append(kept, e)
						break
					}
				}
			}
			events = kept
		}
		return events, nil
	case "bus.event":
		if s.d.Bus == nil {
			return nil, httpx.New(http.StatusServiceUnavailable, "unavailable", "Шина недоступна")
		}
		e, err := s.d.Bus.Get(ctx, owner, in.Seq)
		if err != nil {
			return nil, httpx.New(http.StatusNotFound, "not_found", "Событие не найдено")
		}
		return map[string]any{"event": e, "content": s.watcherContent(ctx, owner, "bus-event", e)}, nil
	case "bus.triggers":
		if s.d.Bus == nil {
			return nil, httpx.New(http.StatusServiceUnavailable, "unavailable", "Шина недоступна")
		}
		return s.d.Bus.Triggers(ctx, owner)
	case "bus.mode":
		if s.d.Bus == nil {
			return nil, httpx.New(http.StatusServiceUnavailable, "unavailable", "Шина недоступна")
		}
		t := eventbus.Trigger{Source: in.Source, Connection: in.Connection, Type: in.Type, Mode: in.Mode}
		if err := s.d.Bus.SetMode(ctx, owner, t); err != nil {
			return nil, err
		}
		return t, nil
	case "bus.subscriptions":
		if s.d.Bus == nil {
			return nil, httpx.New(http.StatusServiceUnavailable, "unavailable", "Шина недоступна")
		}
		return s.d.Bus.Subscriptions(ctx, owner)
	}
	return nil, httpx.New(http.StatusNotFound, "not_found", "Неизвестная операция "+op)
}

// TestWatcher runs a spec without keeping anything and without its actions: on a given event, on a journal event, on
// the recent events that pass its keys, or as a poll. Steps read the connections for real (reads only); a model check
// is asked unless NoModel.
func (s *Service) TestWatcher(ctx context.Context, owner string, spec watchspec.Spec, in WatcherRequest) ([]TestRun, error) {
	c, err := s.CheckWatcher(ctx, owner, spec)
	if err != nil {
		return nil, err
	}
	r := watcherRow{id: "test", owner: owner, spec: c.Spec, createdAt: s.d.Now().UnixMilli()}
	deps := s.watcherDeps(r)
	if in.NoModel {
		p := in.P
		if p == 0 {
			p = 1
		}
		deps.Check = func(context.Context, string, string, string) (float64, error) { return p, nil }
	}
	state := in.State
	if state == nil {
		state = c.Spec.State
	}
	run := func(e *eventbus.Event, content string) TestRun {
		input := watchspec.Input{State: state, Now: s.d.Now(), Content: content}
		if e != nil {
			input.Event = eventMap(*e)
		}
		cctx, cancel := context.WithTimeout(ctx, watcherCallMax)
		defer cancel()
		return TestRun{Event: e, Content: clip(content, 2000), Result: watchspec.Run(cctx, c, input, deps)}
	}
	switch {
	case in.Poll:
		return []TestRun{run(nil, "")}, nil
	case len(in.Event) > 0:
		var e eventbus.Event
		if err := json.Unmarshal(in.Event, &e); err != nil {
			return nil, httpx.Invalid("event", "Событие — JSON события шины")
		}
		if e.Owner == "" {
			e.Owner = owner
		}
		return []TestRun{run(&e, in.Content)}, nil
	case in.Seq > 0:
		if s.d.Bus == nil {
			return nil, httpx.New(http.StatusServiceUnavailable, "unavailable", "Шина недоступна")
		}
		e, err := s.d.Bus.Get(ctx, owner, in.Seq)
		if err != nil {
			return nil, httpx.New(http.StatusNotFound, "not_found", "Событие не найдено")
		}
		content := in.Content
		if content == "" {
			content = s.watcherContent(ctx, owner, "test", e)
		}
		t := run(&e, content)
		t.Seq = e.Seq
		return []TestRun{t}, nil
	}
	if s.d.Bus == nil || c.Spec.Listen == nil {
		return nil, httpx.Invalid("event", "Дайте событие (--event-file, --seq) или --poll")
	}
	n := in.Recent
	if n <= 0 || n > 20 {
		n = 5
	}
	types, srcs, conns, _, _ := c.Spec.Listen.BusFilter()
	events, err := s.d.Bus.List(ctx, eventbus.Query{Owner: owner, Before: -1, Limit: 300,
		Filter: eventbus.Filter{Types: types, Sources: srcs, Connections: conns}})
	if err != nil {
		return nil, err
	}
	out := []TestRun{}
	l := *c.Spec.Listen
	l.Where = ""
	for _, e := range events {
		if len(out) >= n {
			break
		}
		if !l.Match(eventMap(e), nil, nil) {
			continue
		}
		t := run(&e, s.watcherContent(ctx, owner, "test", e))
		t.Seq = e.Seq
		out = append(out, t)
	}
	return out, nil
}

// ---- HTTP

func (s *Service) mountWatchers(mux *http.ServeMux) {
	call := func(op string, fill func(r *http.Request, in *WatcherRequest)) http.Handler {
		return s.d.Require(s.withGate(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
			var in WatcherRequest
			if r.Method == http.MethodPost || r.Method == http.MethodPut {
				if err := readJSON(r, &in); err != nil {
					return err
				}
			}
			if fill != nil {
				fill(r, &in)
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			out, err := s.WatcherCall(ctx, p.User.ID, "", op, in)
			if err != nil {
				return err
			}
			status := http.StatusOK
			if op == "watcher.create" {
				status = http.StatusCreated
			}
			httpx.WriteJSON(w, status, out)
			return nil
		}))
	}
	id := func(r *http.Request, in *WatcherRequest) { in.ID = r.PathValue("id") }
	conn := func(r *http.Request, in *WatcherRequest) { in.Connection = r.PathValue("connection") }
	mux.Handle("GET /api/dot/watchers", call("watcher.list", func(r *http.Request, in *WatcherRequest) {
		in.All = r.URL.Query().Get("all") == "1"
	}))
	mux.Handle("POST /api/dot/watchers", call("watcher.create", nil))
	mux.Handle("POST /api/dot/watchers/check", call("watcher.check", nil))
	mux.Handle("POST /api/dot/watchers/test", call("watcher.test", nil))
	mux.Handle("GET /api/dot/watchers/recipes", call("watcher.recipes", nil))
	mux.Handle("GET /api/dot/watchers/{id}", call("watcher.get", id))
	mux.Handle("PUT /api/dot/watchers/{id}", call("watcher.update", id))
	mux.Handle("DELETE /api/dot/watchers/{id}", call("watcher.stop", id))
	mux.Handle("GET /api/dot/watchers/{id}/firings", call("watcher.history", id))
	mux.Handle("GET /api/dot/cards", call("card.list", nil))
	mux.Handle("GET /api/dot/cards/{connection}", call("card.get", conn))
	mux.Handle("PUT /api/dot/cards/{connection}", call("card.set", conn))
	mux.Handle("GET /api/dot/events/reference", call("events.reference", nil))
}
