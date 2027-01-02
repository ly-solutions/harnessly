package remotemcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/notices"
)

const bellConsumer = "mcp-notify"

func (s *service) bellOn(ctx context.Context, p *auth.Principal) bool {
	return s.Notices != nil && s.Notices.Notices != nil && s.Notices.OnFor != nil && s.Notices.OnFor(ctx, p.User.Email, "")
}

type noticeInput struct {
	Title    string `json:"title" jsonschema:"Short title, at most 100 characters"`
	Text     string `json:"text" jsonschema:"Plain text, at most 600 characters"`
	ClientID string `json:"clientId" jsonschema:"Unique notification ID. Repeat it only to retry the same notice."`
}

type alertInput struct {
	Slot       int    `json:"slot" jsonschema:"Free slot number 1 through 5 from list_alerts"`
	Type       string `json:"type" jsonschema:"One exact observed type from event_types, such as issue.assigned"`
	Source     string `json:"source" jsonschema:"One exact source from event_types"`
	Connection string `json:"connection,omitempty" jsonschema:"Optionally restrict to one connection"`
}

func (a *account) bellTools() {
	tool(a, "notify_me", "Send a personal notification to your own Harnessly bell, only on explicit request. No third-party recipients.", scopeNotify, func(ctx context.Context, in noticeInput) (any, error) {
		if !idOK(in.ClientID) || strings.TrimSpace(in.Title) == "" || utf8.RuneCountInString(in.Title) > 100 || utf8.RuneCountInString(in.Text) > 600 {
			return nil, errors.New("invalid notice title, text or clientId")
		}
		key := "mcp:" + a.p.Token.ID + ":" + store.HashToken(in.ClientID)
		fresh, err := a.ring(ctx, a.p, key, in.Title, in.Text, "")
		if err != nil {
			return nil, errUnavailable
		}
		return object{"created": fresh, "destination": "Harnessly"}, nil
	})
	if a.Bus == nil || !a.p.Can(auth.ScopeEvents) {
		return
	}
	tool(a, "list_alerts", "List this connection's persistent Harnessly bell alerts and occupied slots.", scopeNotify, func(ctx context.Context, _ empty) (any, error) {
		rows, err := a.Bus.Subscriptions(ctx, a.p.User.ID)
		if err != nil {
			return nil, errUnavailable
		}
		out := []object{}
		for _, row := range rows {
			if a.owns(row) {
				out = append(out, alertView(row))
			}
		}
		return object{"alerts": out, "slots": 5}, nil
	})
	tool(a, "create_alert", "Notify your Harnessly bell about future matching events even when the MCP client disconnects. Requires explicit permission. Use a free slot.", scopeNotify, a.addAlert)
	tool(a, "remove_alert", "Delete one persistent alert created through this connection, by ID from list_alerts.", scopeNotify, func(ctx context.Context, in struct {
		ID string `json:"id"`
	}) (any, error) {
		sub, err := a.Bus.Subscription(ctx, a.p.User.ID, in.ID)
		if err != nil || !a.owns(sub) {
			return nil, errors.New("alert not found")
		}
		if err = a.Bus.Unsubscribe(ctx, a.p.User.ID, sub.ID); err != nil {
			return nil, errUnavailable
		}
		return object{"removed": true}, nil
	})
}

func (a *account) owns(sub eventbus.Subscription) bool {
	return sub.Owner == a.p.User.ID && sub.Consumer == bellConsumer && strings.HasPrefix(sub.Name, a.p.Token.ID+":")
}

func alertView(sub eventbus.Subscription) object {
	return object{"id": sub.ID, "slot": sub.Name[len(sub.Name)-1] - '0', "filter": sub.Filter, "state": sub.State, "cursor": sub.Cursor}
}

func (a *account) addAlert(ctx context.Context, in alertInput) (any, error) {
	if in.Slot < 1 || in.Slot > 5 || in.Type == "" || in.Source == "" || !a.bellOn(ctx, a.p) {
		return nil, errors.New("select a slot from 1 to 5, source and event type with hub notices enabled")
	}
	rows, err := a.Bus.Triggers(ctx, a.p.User.ID)
	if err != nil {
		return nil, errUnavailable
	}
	match := false
	for _, r := range rows {
		if r.Type == in.Type && r.Source == in.Source && (in.Connection == "" || in.Connection == r.Connection) && r.Mode != eventbus.ModeOff && r.Seen > 0 {
			match = true
			break
		}
	}
	if !match {
		return nil, errors.New("choose an observed and enabled source and type from event_types")
	}
	f := eventbus.Filter{Types: []string{in.Type}, Sources: []string{in.Source}}
	if in.Connection != "" {
		f.Connections = []string{in.Connection}
	}
	sub, err := a.Bus.Subscribe(ctx, eventbus.Subscription{Owner: a.p.User.ID, Consumer: bellConsumer, Name: fmt.Sprintf("%s:%d", a.p.Token.ID, in.Slot), Filter: f}, eventbus.FromEnd)
	if err != nil {
		return nil, errUnavailable
	}
	if !reflect.DeepEqual(f, sub.Filter) {
		return nil, errors.New("slot occupied, see list_alerts")
	}
	return alertView(sub), nil
}

func (s *service) ring(ctx context.Context, p *auth.Principal, key, title, text, link string) (bool, error) {
	if !s.bellOn(ctx, p) {
		return false, errUnavailable
	}
	at := s.Now().UnixMilli()
	doc, err := json.Marshal(object{"key": key, "chatId": "", "kind": "access", "icon": "bell", "title": "MCP · " + p.Token.Client + " · " + title, "text": text, "link": link, "at": at})
	if err != nil {
		return false, err
	}
	return s.Notices.Notices.Add(ctx, p.User.ID, notices.Item{Key: key, At: at, Doc: doc}, "")
}

// The hub's durable dispatcher handles retries. Recheck the grant and the
// subscription at delivery time. A replay or overlapping filters for the
// same grant cannot create a second notice for one event.
func (s *service) deliver(ctx context.Context, sub eventbus.Subscription, e eventbus.Event) error {
	id, _, ok := strings.Cut(sub.Name, ":")
	if !ok || sub.Owner == "" || sub.Owner != e.Owner {
		return nil
	}
	p, err := s.grant(ctx, id)
	if errors.Is(err, errInvalidGrant) {
		return s.Bus.Unsubscribe(ctx, sub.Owner, sub.ID)
	}
	if err != nil {
		return err
	}
	if p.User.ID != e.Owner || !p.Can(scopeNotify) || !p.Can(auth.ScopeEvents) || !s.bellOn(ctx, p) {
		return nil
	}
	active, err := s.Bus.Subscription(ctx, sub.Owner, sub.ID)
	if errors.Is(err, eventbus.ErrNoSubscription) {
		return nil
	}
	if err != nil {
		return err
	}
	if active.State == eventbus.StatePaused {
		return nil
	}
	key := "mcp-event:" + id + ":" + e.ID
	_, err = s.ring(ctx, p, key, e.Type+" · "+e.Source, e.At.Format(time.RFC3339), s.base+"/events")
	return err
}
