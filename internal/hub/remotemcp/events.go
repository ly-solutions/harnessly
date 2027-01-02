package remotemcp

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/history"
	"github.com/ly-solutions/harnessly/internal/safego"
)

const (
	chatsURI  = "harnessly://me/chats"
	eventsURI = "harnessly://me/events"
)

type eventsInput struct {
	After       *int64   `json:"after,omitempty" jsonschema:"Resume forward after this sequence, including 0. Omit for a snapshot of recent activity."`
	Before      int64    `json:"before,omitempty" jsonschema:"Page backwards before this sequence. Cannot be combined with after."`
	Types       []string `json:"types,omitempty" jsonschema:"Exact event types or domain patterns such as chat.*"`
	Sources     []string `json:"sources,omitempty"`
	Connections []string `json:"connections,omitempty"`
	Thread      string   `json:"thread,omitempty"`
	Limit       int      `json:"limit,omitempty" jsonschema:"Envelopes scanned per page, 1 to 100"`
	WaitSeconds int      `json:"waitSeconds,omitempty" jsonschema:"With after, wait up to 20 seconds for a match."`
}

func (a *account) eventTools() {
	tool(a, "event_types", "Discover your observed event types, sources, connection IDs and latest activity.", auth.ScopeEvents, func(ctx context.Context, _ empty) (any, error) {
		rows, err := a.Bus.Triggers(ctx, a.p.User.ID)
		if err != nil {
			return nil, errUnavailable
		}
		return object{"triggers": rows}, nil
	})
	tool(a, "read_events", "Read personal event metadata. For new events use nextAfter as after. For older pages pass nextBefore as before. Keep paging even on empty filtered pages when more is true.", auth.ScopeEvents, a.events)
}

// Use the last scanned sequence, including non-matching events. Start a
// snapshot at a fixed watermark so an append during a read is never skipped.
func (a *account) events(ctx context.Context, in eventsInput) (any, error) {
	if in.Limit == 0 {
		in.Limit = 30
	}
	if in.Limit < 1 || in.Limit > 100 || in.Before < 0 || len(in.Thread) > 512 || in.WaitSeconds < 0 || in.WaitSeconds > 20 ||
		in.After != nil && (*in.After < 0 || in.Before != 0) || in.After == nil && in.WaitSeconds != 0 {
		return nil, errors.New("invalid cursor, limit, thread or waitSeconds")
	}
	f := eventbus.Filter{Types: in.Types, Sources: in.Sources, Connections: in.Connections}
	until := time.Now().Add(time.Duration(in.WaitSeconds) * time.Second)
	var cursor int64
	if in.After == nil {
		head, err := a.Bus.OwnerHead(ctx, a.p.User.ID)
		if err != nil {
			return nil, errUnavailable
		}
		cursor = head
		if in.Before == 0 {
			in.Before = head + 1
		} else {
			cursor = min(head, in.Before-1)
		}
	} else {
		cursor = *in.After
	}
	for {
		after := int64(0)
		if in.After != nil {
			after = cursor
		}
		events, seen, more, err := a.Bus.OwnerPage(ctx, a.p.User.ID, f, in.Thread, after, in.Before, in.Limit)
		if errors.Is(err, eventbus.ErrInvalid) {
			return nil, errors.New("invalid event filter")
		}
		if err != nil {
			return nil, errUnavailable
		}
		if in.After != nil {
			cursor = max(cursor, seen)
		}
		if len(events) > 0 || more || !time.Now().Before(until) {
			out := object{"events": events, "nextAfter": cursor, "more": more}
			if in.After == nil && more {
				out["nextBefore"] = seen
			}
			return out, nil
		}
		select {
		case <-ctx.Done():
			return nil, errUnavailable
		case <-time.After(min(time.Second, time.Until(until))):
		}
		if !a.active(ctx) {
			return nil, errUnavailable
		}
	}
}

func (a *account) canStream(uri string) bool {
	return uri == chatsURI || uri == eventsURI && a.Bus != nil && a.p.Can(auth.ScopeEvents)
}

func (a *account) resources() {
	for _, r := range []*mcp.Resource{
		{Name: "My chats", URI: chatsURI, MIMEType: "application/json", Description: "Recent chats and attention counts. Subscribe for updates."},
		{Name: "My events", URI: eventsURI, MIMEType: "application/json", Description: "Latest personal events. Subscribe, then resume with read_events after nextAfter."},
	} {
		if !a.canStream(r.URI) {
			continue
		}
		a.server.AddResource(r, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			var out any
			var err error
			if r.URI == chatsURI {
				out, err = a.chats(ctx, chatQuery{})
			} else {
				out, err = a.events(ctx, eventsInput{})
			}
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(out)
			if err != nil {
				return nil, errUnavailable
			}
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: r.URI, MIMEType: r.MIMEType, Text: string(raw)}}}, nil
		})
	}
	a.server.AddPrompt(&mcp.Prompt{Name: "catch_up", Description: "Summarize what needs my attention in Harnessly."}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		text := "List chats needing attention and active work. Read relevant final answers, group by project, distinguish questions from permissions and link each source. Do not send prompts or approve anything."
		if a.canStream(eventsURI) {
			text += " Include recent personal events, with timestamps and source links when available."
		}
		return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}}}, nil
	})
}

func (a *account) version(ctx context.Context, uri string) (string, error) {
	if uri == eventsURI {
		seq, err := a.Bus.OwnerHead(ctx, a.p.User.ID)
		return strconv.FormatInt(seq, 10), err
	}
	return history.ListVersionFiltered(ctx, a.DB, a.p.User.ID, false)
}

func (a *account) subscribe(ctx context.Context, req *mcp.SubscribeRequest) error {
	uri := req.Params.URI
	if !a.canStream(uri) {
		return errors.New("unknown resource")
	}
	if a.legacyID != "" {
		return a.changeSubscription(ctx, uri, true)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.watches[uri] != nil {
		return nil
	}
	last, err := a.version(ctx, uri)
	if err != nil {
		return errUnavailable
	}
	release := a.streamSlot()
	if release == nil {
		return errors.New("too many subscriptions")
	}
	live, cancel := context.WithDeadline(context.Background(), a.expires)
	a.watches[uri] = cancel
	// A subscription outlives its POST. One lightweight version query per
	// tick also sees changes written on another hub replica.
	safego.Go("MCP resource subscription", func() {
		defer cancel()
		defer release()
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-live.Done():
				if errors.Is(live.Err(), context.DeadlineExceeded) {
					_ = req.Session.Close()
				}
				return
			case <-tick.C:
			}
			connected := false
			for session := range a.server.Sessions() {
				if session == req.Session {
					connected = true
					break
				}
			}
			if !connected {
				return
			}
			if !a.active(live) {
				if live.Err() == nil {
					_ = req.Session.Close()
				}
				return
			}
			v, err := a.version(live, uri)
			if err == nil && v != last && live.Err() == nil {
				// The SSE notification carries only the URI. Reading the
				// payload requires a separately authenticated call.
				if a.server.ResourceUpdated(live, &mcp.ResourceUpdatedNotificationParams{URI: uri}) == nil {
					last = v
				}
			}
		}
	})
	return nil
}

func (a *account) unsubscribe(ctx context.Context, req *mcp.UnsubscribeRequest) error {
	if a.legacyID != "" {
		return a.changeSubscription(ctx, req.Params.URI, false)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if cancel := a.watches[req.Params.URI]; cancel != nil {
		cancel()
		delete(a.watches, req.Params.URI)
	}
	return nil
}
