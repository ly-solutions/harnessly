package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// A connection's card says what a watcher can know of its events: the types it gives and what they mean,
// their facts, the keys to pick them by, whether they come by themselves (push) or by the hub's poll and how often,
// and how to expand an event into its full content (a deterministic call of a read-only tool). The hub has built-in
// cards of the sources it knows; Metis's runners write the card of a newly connected service in the background and
// check it on a real event; the reference of events for agents is made of the cards.

// The card types and the built-in cards live in watchspec (the CLI and MCP read them without the hub).
type (
	ConnectionCard = watchspec.ConnectionCard
	CardEvent      = watchspec.CardEvent
	CardExpand     = watchspec.CardExpand
)

const (
	CardBuiltin  = watchspec.CardBuiltin
	CardDraft    = watchspec.CardDraft
	CardVerified = watchspec.CardVerified
	CardFailed   = watchspec.CardFailed
)

// BuiltinCards are the cards of the sources the hub knows.
var BuiltinCards = watchspec.BuiltinCards

func builtinCard(source string) (ConnectionCard, bool) {
	for _, c := range BuiltinCards {
		if c.Source == source {
			return c, true
		}
	}
	return ConnectionCard{}, false
}

var cardTypeRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z0-9_-]+)+$`)

// validCard checks a card an agent wrote.
func validCard(c ConnectionCard) error {
	if strings.TrimSpace(c.Source) == "" || len(c.Source) > 64 {
		return httpx.Invalid("source", "Источник событий карточки: telegram-account, mcp:<сервер>…")
	}
	if c.Delivery != "push" && c.Delivery != "poll" {
		return httpx.Invalid("delivery", "push или poll")
	}
	if c.Delivery == "poll" && c.Every != "" {
		if _, err := watchspec.ParseDuration(c.Every); err != nil {
			return httpx.Invalid("every", "Период опроса: 10m, 1h")
		}
	}
	if len(c.Events) == 0 || len(c.Events) > 40 {
		return httpx.Invalid("events", "От 1 до 40 типов событий")
	}
	for _, e := range c.Events {
		if !cardTypeRe.MatchString(e.Type) || strings.TrimSpace(e.Meaning) == "" {
			return httpx.Invalid("events", fmt.Sprintf("Тип %q: <домен>.<что>, и его смысл", e.Type))
		}
	}
	if x := c.Expand; x != nil {
		if (x.Tool == "") == (x.Path == "") {
			return httpx.Invalid("expand", "Развёртка: тул или GET-путь, одно из двух")
		}
		if x.Pick != "" {
			if _, err := watchspec.Parse(x.Pick); err != nil {
				return httpx.Invalid("expand.pick", err.Error())
			}
		}
	}
	raw, _ := json.Marshal(c)
	if len(raw) > 32<<10 {
		return httpx.Invalid("card", "Карточка больше 32 КБ")
	}
	return nil
}

// Cards are the cards a person's watchers can use: the built-in ones and those of their connections.
func (s *Service) Cards(ctx context.Context, owner string) ([]ConnectionCard, error) {
	out := slices.Clone(BuiltinCards)
	rows, err := s.d.DB.Query(ctx, `SELECT connection_id, card, status, error, checked_at FROM dot_connection_cards WHERE user_id = ?
		ORDER BY connection_id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		var c ConnectionCard
		var status, cerr string
		var checked int64
		if err := rows.Scan(&id, &raw, &status, &cerr, &checked); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(raw), &c) != nil {
			continue
		}
		c.Connection, c.Status, c.Error, c.CheckedAt = id, status, cerr, checked
		out = append(out, c)
	}
	return out, rows.Err()
}

// Card is the card of one of a person's connections, else the built-in card of a source.
func (s *Service) Card(ctx context.Context, owner, connectionOrSource string) (ConnectionCard, error) {
	var raw, status, cerr string
	var checked int64
	err := s.d.DB.QueryRow(ctx, `SELECT card, status, error, checked_at FROM dot_connection_cards WHERE user_id = ? AND connection_id = ?`,
		owner, connectionOrSource).Scan(&raw, &status, &cerr, &checked)
	if err == nil {
		var c ConnectionCard
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return c, err
		}
		c.Connection, c.Status, c.Error, c.CheckedAt = connectionOrSource, status, cerr, checked
		return c, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ConnectionCard{}, err
	}
	if c, ok := builtinCard(connectionOrSource); ok {
		return c, nil
	}
	return ConnectionCard{}, httpx.New(http.StatusNotFound, "not_found", "Карточки этого подключения пока нет")
}

// SetCard keeps the card of a connection and checks it on the connection's latest event: its expansion must give a
// text. A card that cannot be checked yet (no event so far) stays a draft.
func (s *Service) SetCard(ctx context.Context, owner, connection string, c ConnectionCard) (ConnectionCard, error) {
	if err := validCard(c); err != nil {
		return c, err
	}
	if s.d.Sources == nil {
		return c, httpx.New(http.StatusServiceUnavailable, "unavailable", "Подключения хаба недоступны")
	}
	conn, err := s.d.Sources.Connection(ctx, connection)
	if err != nil || conn.Owner != owner {
		return c, httpx.Invalid("connection", "Подключение не найдено среди ваших")
	}
	c.Connection, c.Status, c.Error = connection, CardDraft, ""
	sample := ""
	if c.Expand != nil && s.d.Bus != nil {
		events, err := s.d.Bus.List(ctx, eventbus.Query{Owner: owner, Before: -1, Limit: 5,
			Filter: eventbus.Filter{Connections: []string{connection}}})
		if err == nil && len(events) > 0 {
			text, err := s.expandWith(ctx, owner, "card-"+connection, c, events[0])
			switch {
			case err != nil:
				c.Status, c.Error = CardFailed, clip(err.Error(), 500)
			case strings.TrimSpace(text) == "":
				c.Status, c.Error = CardFailed, "развёртка вернула пустой текст"
			default:
				c.Status, sample = CardVerified, text
			}
		}
	} else if c.Expand == nil {
		c.Status = CardVerified // nothing to expand: the event is all there is
	}
	now := store.Ms(s.d.Now())
	checked := int64(0)
	if c.Status != CardDraft {
		checked = now
	}
	c.CheckedAt = checked
	stored := c
	stored.Connection, stored.Status, stored.Error, stored.CheckedAt = "", "", "", 0
	raw, _ := json.Marshal(stored)
	_, err = s.d.DB.Exec(ctx, `INSERT INTO dot_connection_cards (user_id, connection_id, card, status, error, checked_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (user_id, connection_id) DO UPDATE SET card = excluded.card,
		status = excluded.status, error = excluded.error, checked_at = excluded.checked_at, updated_at = excluded.updated_at`,
		owner, connection, string(raw), c.Status, c.Error, checked, now)
	if err != nil {
		return c, err
	}
	if sample != "" {
		c.Notes = strings.TrimSpace(c.Notes + "\nПроверено на событии: " + clip(sample, 300))
	}
	return c, nil
}

// expandByCard expands an event by the card of its connection or of its source.
func (s *Service) expandByCard(ctx context.Context, owner, id string, e eventbus.Event) string {
	if s.d.Sources == nil || e.Connection == "" {
		return ""
	}
	c, err := s.Card(ctx, owner, e.Connection)
	if err != nil {
		var ok bool
		if c, ok = builtinCard(e.Source); !ok {
			return ""
		}
	}
	if c.Expand == nil || c.Status == CardFailed {
		return ""
	}
	if c.Source == "telegram-account" {
		return "" // its own reader (watchInput) knows the message tool's shapes
	}
	text, err := s.expandWith(ctx, owner, id, c, e)
	if err != nil {
		return ""
	}
	return text
}

// expandWith runs a card's expansion on an event through the read broker of the event's connection.
func (s *Service) expandWith(ctx context.Context, owner, id string, c ConnectionCard, e eventbus.Event) (string, error) {
	if s.d.Sources == nil || e.Connection == "" {
		return "", errors.New("the event names no connection")
	}
	env := watchspec.Env(watchspec.Input{Event: eventMap(e), Now: s.d.Now()})
	call := watchspec.Call{Connection: e.Connection, Tool: c.Expand.Tool, Path: watchspec.RenderText(c.Expand.Path, env)}
	if c.Expand.Args != nil {
		args := map[string]any{}
		for k, v := range c.Expand.Args {
			if str, ok := v.(string); ok {
				args[k] = watchspec.RenderText(str, env)
			} else {
				args[k] = v
			}
		}
		call.Args = args
	}
	caller := brokerCaller(s.d.Sources.WatchBroker(owner, id, []string{e.Connection}))
	if s.d.WatcherCall != nil {
		caller = s.d.WatcherCall
	}
	out, err := caller(ctx, call)
	if err != nil {
		return "", err
	}
	answer := watchspec.Normalize(out)
	if c.Expand.Pick == "" {
		if str, ok := answer.(string); ok {
			return clip(str, 8000), nil
		}
		raw, _ := json.Marshal(answer)
		return clip(string(raw), 8000), nil
	}
	expr, err := watchspec.Parse(c.Expand.Pick)
	if err != nil {
		return "", err
	}
	v, err := expr.Eval(map[string]any{"answer": answer, "event": eventMap(e)})
	if err != nil {
		return "", err
	}
	return clip(watchspec.Str(v), 8000), nil
}

// EventsReference is the reference of events for agents, made of the cards.
func EventsReference(cards []ConnectionCard) string { return watchspec.EventsReference(cards) }
