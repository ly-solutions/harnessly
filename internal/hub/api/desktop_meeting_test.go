package api

import (
	"context"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

func TestDesktopMeetingRequiresOneOwnersEnabledCalendar(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	bus := eventbus.New(storetest.Open(t), nil, func() time.Time { return now })
	start := now.Add(8 * time.Minute)
	end := start.Add(30 * time.Minute)

	add := func(owner, id, connection, link string, starts, ends time.Time) {
		t.Helper()
		_, _, err := bus.Append(ctx, eventbus.Event{
			Owner: owner, Ext: id, Connection: connection, Source: "caldav", Type: "calendar.starting",
			URL: link, Via: []string{eventbus.ViaConnector}, Facts: map[string]string{"startsAt": starts.Format(time.RFC3339), "endsAt": ends.Format(time.RFC3339)},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	add("other", "other", "calendar-other", "https://example.com/other", start.Add(-2*time.Minute), end)
	add("owner", "disabled", "calendar-off", "https://example.com/disabled", start.Add(-time.Minute), end)
	add("owner", "expired", "calendar-on", "https://example.com/expired", now.Add(-time.Hour), now)
	add("owner", "live", "calendar-on", "https://example.com/meeting", start, end)

	meeting := desktopMeeting(ctx, bus, "owner", now, func(id string) bool { return id == "calendar-on" })
	if meeting == nil || meeting.Start != start.UnixMilli() || meeting.URL != "https://example.com/meeting" {
		t.Fatalf("unexpected desktop meeting: %+v", meeting)
	}
	if got := desktopMeeting(ctx, bus, "owner", now, func(string) bool { return false }); got != nil {
		t.Fatalf("disabled calendars must not be shown: %+v", got)
	}
}
