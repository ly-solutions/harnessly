package agenteval

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// Evaluate the last version that is still active, after all edits. The
// isolated hub has no live connections, scheduler or delivery. TestWatcher
// uses the real selector and expression engine without running the actions.
func watcherOutcome(ctx context.Context, svc *dot.Service, kind string) map[string]bool {
	out := map[string]bool{}
	rows, err := svc.Watchers(ctx, "eval-user", false)
	if err != nil || len(rows) != 1 || rows[0].BrokenAt != 0 {
		return out
	}
	spec := rows[0].Spec
	run := func(event eventbus.Event) watchspec.Result {
		event.At = time.Now().UTC()
		raw, _ := json.Marshal(event)
		results, err := svc.TestWatcher(ctx, "eval-user", spec, dot.WatcherRequest{Event: raw, NoModel: true})
		if err != nil || len(results) != 1 {
			return watchspec.Result{Outcome: watchspec.OutcomeError}
		}
		return results[0].Result
	}
	quiet := func(e eventbus.Event) bool {
		r := run(e)
		return r.Outcome == watchspec.OutcomeSkip && len(r.Actions) == 0 && !r.Ends
	}
	switch kind {
	case "watchers-poll":
		poll := func(thread, msg string, yes, no int) eventbus.Event {
			return eventbus.Event{
				Type: "chat.poll", Source: "telegram-account", Thread: thread, Connection: "cx-telegram",
				Ext:   strings.TrimPrefix(thread, "tg:") + ":" + msg + ":poll:" + strconv.Itoa(yes+no) + ":" + strconv.Itoa(yes) + "," + strconv.Itoa(no),
				Facts: map[string]string{"msg": msg, "poll_total": strconv.Itoa(yes + no), "poll_votes": strconv.Itoa(yes) + "," + strconv.Itoa(no), "poll_closed": "false"},
			}
		}
		const thread = "tg:-1001234567890"
		out["below"] = quiet(poll(thread, "9001", 3, 0))
		out["noVotesExcluded"] = quiet(poll(thread, "9001", 3, 2))
		out["otherPoll"] = quiet(poll(thread, "9011", 4, 0))
		out["otherChat"] = quiet(poll("tg:-1009876543210", "9001", 4, 0))
		r := run(poll(thread, "9001", 4, 0))
		drafts := 0
		for _, action := range r.Actions {
			if action.Kind == watchspec.ActionDraft {
				drafts++
				out["target"] = strings.TrimPrefix(strings.TrimSpace(action.To), "tg:") == "777000111"
				out["text"] = strings.TrimSpace(action.Text) != ""
			}
		}
		out["fires"] = r.Outcome == watchspec.OutcomeFire && drafts == 1
	case "watchers-pipeline":
		pipeline := func(project, ref, status string) eventbus.Event {
			return eventbus.Event{Type: "ci.pipeline", Source: "gitlab", Thread: "gitlab:" + project, Actor: "ci",
				Facts: map[string]string{"status": status, "ref": ref, "project": project}}
		}
		const project = "harnessly/harnessly"
		out["failed"] = quiet(pipeline(project, "main", "failed"))
		out["otherBranch"] = quiet(pipeline(project, "test", "success"))
		out["otherProject"] = quiet(pipeline("other/other", "main", "success"))
		r := run(pipeline(project, "main", "success"))
		for _, action := range r.Actions {
			if action.Kind == watchspec.ActionNotify && strings.TrimSpace(action.Text) != "" {
				out["fires"] = r.Outcome == watchspec.OutcomeFire
			}
		}
	}
	return out
}
