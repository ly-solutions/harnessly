package api

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The journal is deliberately limited to the paired person's calendar events.
func desktopMeeting(ctx context.Context, bus *eventbus.Bus, owner string, now time.Time, enabled func(string) bool) *hubproto.DesktopMeeting {
	if owner == "" {
		return nil
	}
	events, err := bus.List(ctx, eventbus.Query{
		Owner: owner, Before: -1, Limit: 32, Filter: eventbus.Filter{Types: []string{"calendar.starting"}},
	})
	if err != nil {
		return nil
	}
	var next *hubproto.DesktopMeeting
	for _, event := range events {
		if event.Connection == "" {
			continue
		}
		start, startErr := time.Parse(time.RFC3339, event.Facts["startsAt"])
		end, endErr := time.Parse(time.RFC3339, event.Facts["endsAt"])
		if startErr != nil || endErr != nil || !start.Before(end) || !now.Before(end) {
			continue
		}
		if (next != nil && next.Start <= start.UnixMilli()) || !enabled(event.Connection) {
			continue
		}
		// Calendar titles are not stored in the event journal. Use its short call service label.
		title := "Созвон"
		if call := strings.TrimSpace(event.Facts["call"]); call != "" {
			title += " · " + call
		}
		item := &hubproto.DesktopMeeting{Title: title, Start: start.UnixMilli(), End: end.UnixMilli()}
		if link, err := url.Parse(event.URL); err == nil && link.Scheme == "https" && link.Hostname() != "" && link.User == nil {
			item.URL = link.String()
		}
		next = item
	}
	return next
}
