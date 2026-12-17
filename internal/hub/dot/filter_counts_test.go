package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

func TestV14BatchFailuresCountEventsWithoutRevealingErrors(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	for i, v := range []FilterVerdict{
		{Rule: "batch", Model: "m1", Passed: true, BatchID: "same", Error: "timed out secret example"},
		{Rule: "batch", Model: "m1", Passed: true, BatchID: "same", Error: "timed out secret example"},
		{Rule: "batch", Model: "m1", Passed: true, P: 1, Why: dotsignal.OmittedReason, Route: dotsignal.RouteNew},
		{Rule: "batch", Model: "m2", Passed: true, P: 1},
		{Rule: "batch", Model: "m2", Passed: false, P: 0},
		{Rule: "batch", Model: "m2", Passed: true, P: 1, Fallback: dotsignal.InvalidProbability},
		{Arm: dotsignal.ArmChat, Model: "m1", Passed: true, Error: "no p in the answer: secret example"},
		{Arm: dotsignal.ArmChat, Model: "m1", RetryAt: 1, Error: "offline secret example"},
		{Rule: "addressed", Passed: true},
	} {
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, fmt.Sprintf("filter-%d", i), "", fmt.Sprintf(`{"eventId":"e%d"}`, i))
		if err != nil || !s.saveFilterVerdict(ctx, r.ID, v) {
			t.Fatal(err)
		}
	}
	got, err := s.FilterReport(ctx, "u1", time.Unix(0, 0))
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "secret") {
		t.Fatal("exposed original error")
	}
	for _, row := range got {
		switch row.Arm {
		case "batch":
			if row.Events != 6 || row.Passed != 5 || row.Failed != 4 || row.Model != "mixed" || row.ModelEvents["m2"] != 3 ||
				row.FailureKinds["timeout"] != 2 || row.FailureKinds["legacy_missing_id"] != 1 || row.FailureKinds[dotsignal.InvalidProbability] != 1 {
				t.Fatal(row)
			}
		case dotsignal.ArmChat:
			if row.Failed != 1 || row.FailureKinds["invalid_answer"] != 1 || row.Model != "m1" {
				t.Fatal(row)
			}
		case "addressed":
			if row.Failed != 0 {
				t.Fatal(row)
			}
		default:
			t.Fatal(row)
		}
	}
}

func TestV14BatchProbabilityRecoveryReachesActualSorting(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	var batch []batchItem
	ids := []string{"zero", "none", "omitted", "yes"}
	for _, id := range ids {
		e := BusDeltaContext{Type: "chat.message", EventID: id, Source: "test", Connection: "one", Thread: "room", Ext: id}
		raw, _ := json.Marshal(e)
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, id, "", string(raw))
		if err != nil {
			t.Fatal(err)
		}
		batch = append(batch, batchItem{run: r, e: e})
	}
	var ans batchAnswer
	segs, err := dotsignal.ParseSegments(`{"segments":[{"ids":["zero"],"p":0},{"ids":["none"]},{"ids":["yes"],"p":0.9}]}`, ids, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ans.Segments = segs
	out := s.applyBatch(ctx, batch, FilterConfig{Threshold: .3}, "example", ans, "")
	if len(out) != 3 {
		t.Fatalf("sortings %d", len(out))
	}
	for _, r := range out {
		if r.ID == batch[0].run.ID {
			t.Fatal("known zero went through")
		}
	}
	report, err := s.FilterReport(ctx, "u1", time.Unix(0, 0))
	if err != nil || len(report) != 1 || report[0].Events != 4 || report[0].Passed != 3 || report[0].Failed != 2 || report[0].FailureKinds[dotsignal.OmittedMessage] != 1 || report[0].FailureKinds[dotsignal.InvalidProbability] != 1 {
		t.Fatal(report, err)
	}
}

func TestV14FilterAndSortingKeepAccountsSeparate(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	base := BusDeltaContext{Type: "chat.message", Source: "telegram-account", Thread: "tg:8", At: now.Format(time.RFC3339), MachineID: "one", Connection: "left"}
	keys := map[string]bool{}
	for i, route := range [][3]string{{"one", "left", "telegram-account"}, {"one", "right", "telegram-account"}, {"two", "left", "telegram-account"}, {"one", "left", "other"}} {
		e := base
		e.EventID, e.MachineID, e.Connection, e.Source = fmt.Sprint(i), route[0], route[1], route[2]
		e.Ext = "8:" + fmt.Sprint(i+1)
		key := joinKey(e)
		if key == "" || keys[key] {
			t.Fatal("two routes share a live sorting")
		}
		keys[key] = true
		raw, _ := json.Marshal(e)
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "queued-"+e.EventID, "", string(raw))
		if err != nil {
			t.Fatal(err)
		}
		s.parkForBatch(ctx, r, e)
		msg := eventbus.Event{Owner: "u1", Type: e.Type, ID: "journal-" + e.EventID, Thread: e.Thread, At: now.Add(-time.Minute), Source: e.Source, Ext: e.Ext,
			Machine: e.MachineID, Connection: e.Connection, Via: []string{"connector"}, Facts: map[string]string{"text": "history-" + e.EventID}}
		if _, _, err := s.d.Bus.Append(ctx, msg); err != nil {
			t.Fatal(err)
		}
		if i != 0 {
			msg.At, msg.ID, msg.Ext, msg.Mine = now.Add(time.Minute), "later-"+e.EventID, fmt.Sprintf("8:%d", i+10), true
			msg.Facts = map[string]string{"text": "foreign-later"}
			if _, _, err := s.d.Bus.Append(ctx, msg); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := s.previousLines(ctx, "u1", base); len(got) != 1 || !strings.Contains(got[0], "history-0") {
		t.Fatalf("filter used foreign history %v", got)
	}
	before, after := s.threadLines(ctx, "u1", base, "", nil, *now, 10, 10)
	if len(before) != 1 || !strings.Contains(before[0], "history-0") || len(after) > 0 || s.userRepliedAfterEvent(ctx, "u1", base) {
		t.Fatal(before, after)
	}
	*now = now.Add(chatBatch.window + time.Second)
	batches := s.readyBatches(ctx)
	if len(batches) != 4 {
		t.Fatalf("got %d distinct batches", len(batches))
	}
	for _, b := range batches {
		if len(b) != 1 {
			t.Fatal("cross-account batch")
		}
	}
}

func TestBatchCoverageSeparatesPartialWindowsAndMissingInputs(t *testing.T) {
	by := map[string]*observedBatch{}
	for _, tag := range []string{"full", "some", "edge", "ok", "error"} {
		for idx := 0; idx < 3; idx++ {
			if tag == "edge" && idx > 0 {
				break
			}
			v := FilterVerdict{BatchID: "private-group-" + tag, Size: 3, Rule: "batch", Read: "bus", Arm: "chat", P: .2}
			switch {
			case tag == "error":
				v.Error = "timeout"
				v.P, v.Passed = 1, true
			case tag == "full" || tag == "edge" || tag == "some" && idx == 0:
				v.P, v.Passed = 1, true
				v.Route, v.Why = dotsignal.RouteNew, dotsignal.OmittedReason
			}
			if v.Passed && acceptedAs(v) != "fail_open" {
				t.Fatal("unjudged input classified as an assessed pass")
			}
			observeBatch(by, v)
		}
	}
	observeBatch(by, FilterVerdict{BatchID: "private-2", Size: 1, Rule: "batch", Read: "chat", Passed: true, P: .5})
	summary := summarizeBatches(by)
	if len(summary) != 2 {
		t.Fatal(summary)
	}
	a := summary[1]
	if a.Size != "02-05" || a.Input != "journal" || a.Batches != 5 || a.Complete != 4 || a.MissingIDs != 5 || a.MissingSome != 1 || a.MissingAll != 1 || a.Events != 13 || a.Unjudged != 8 {
		t.Fatal(a)
	}
	b, _ := json.Marshal(summary)
	if strings.Contains(string(b), "private") {
		t.Fatal("exposed batch identity")
	}
}

func TestV14BatchResultIsAReceiptOfThatRun(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	card := func(hidden bool, role string) string {
		m, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: role, Body: "private content", WorkerChatID: "reused", CardHidden: hidden})
		if err != nil {
			t.Fatal(err)
		}
		return "card:" + m.ID
	}
	shown, hidden, owner := card(false, RoleDot), card(true, RoleDot), card(false, RoleUser)
	for i, r := range []struct{ status, outcome, why string }{
		{RunDone, shown, dotsignal.MissingInput},
		{RunDone, hidden, dotsignal.MissingInput},
		{RunDone, "hold", dotsignal.MissingInput},
		{RunDone, "quiet", dotsignal.MissingInput},
		{RunDone, owner, dotsignal.MissingInput},
		{RunDone, "card:private-unknown", dotsignal.MissingInput},
		{RunDone, "", dotsignal.MissingInput},
		{RunQueued, "", dotsignal.MissingInput},
		{RunFailed, shown, dotsignal.MissingInput},
		{"attention", "", dotsignal.MissingInput},
		{RunSkipped, "", dotsignal.MissingInput},
		{RunDone, shown, ""},
		{RunDone, "quiet", dotsignal.OmittedMessage},
	} {
		run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, fmt.Sprintf("event%d", i), "", fmt.Sprintf(`{"eventId":"e%d"}`, i))
		if err != nil {
			t.Fatal(err)
		}
		if !s.saveFilterVerdict(ctx, run.ID, FilterVerdict{Rule: "batch", Read: "targeted_chat", Passed: true, P: 1, Fallback: r.why}) {
			t.Fatal("failed to admit")
		}
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?,report_outcome=?,conversation_id='reused' WHERE id=?`, r.status, r.outcome, run.ID); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.FilterReport(ctx, "u1", time.Unix(0, 0))
	if err != nil || len(got) != 1 || len(got[0].BatchResults) != 3 {
		t.Fatal(got, err)
	}
	for _, row := range got[0].BatchResults {
		if row.Input != "targeted_chat" || row.Passed != row.Card+row.Hidden+row.Hold+row.Quiet+row.Pending+row.Attention+row.Failed+row.Unknown+row.Skipped {
			t.Fatal("broken accounting", row)
		}
		switch row.Reason {
		case dotsignal.MissingInput:
			if row.Passed != 11 || row.Card != 1 || row.Hidden != 1 || row.Hold != 1 || row.Quiet != 1 || row.Pending != 1 || row.Failed != 1 || row.Attention != 1 || row.Skipped != 1 || row.Unknown != 3 {
				t.Fatal(row)
			}
		case dotsignal.OmittedMessage:
			if row.Passed != 1 || row.Quiet != 1 {
				t.Fatal(row)
			}
		case "scored":
			if row.Passed != 1 || row.Card != 1 {
				t.Fatal(row)
			}
		default:
			t.Fatal(row)
		}
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "reused") || strings.Contains(string(raw), shown[5:]) {
		t.Fatal("receipt data exposed")
	}
}
