package dot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Lose only the confirmation of the start. The worker has the original
// token just as it would when the link closes after delivery.
type replayLostAck struct {
	*fakeLinks
	err error
}

func (l *replayLostAck) Do(ctx context.Context, machine, op string, params any, timeout time.Duration) (json.RawMessage, error) {
	b, err := l.fakeLinks.Do(ctx, machine, op, params, timeout)
	if op == hubproto.OpConversationsStartReadOnly {
		return nil, l.err
	}
	return b, err
}

func TestV14ReplayStartHandover(t *testing.T) {
	for _, tc := range []struct {
		name           string
		err            error
		reject, expire bool
	}{
		{"handover", httpx.ErrMachineOffline, false, false},
		{"slow start", httpx.ErrMachineTimeout, false, false},
		{"rolling update", context.Canceled, false, false},
		{"deadline", context.DeadlineExceeded, false, true},
		{"refusal", errors.New("read only unsupported"), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, links, now, _ := setupDot(t)
			ctx := context.Background()
			links.online["m1"] = true
			s.d.Links = &replayLostAck{links, tc.err}
			s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
			info, err := s.StartReplay(ctx, "u1", ReplayInput{From: now.Add(-time.Hour).Format(time.RFC3339), To: now.Format(time.RFC3339), Set: realDataset, Model: "haiku"})
			if err != nil {
				t.Fatal(err)
			}
			read := func() Replay {
				r, e := s.GetReplay(ctx, "u1", info.ID)
				if e != nil {
					t.Fatal(e)
				}
				return r
			}
			if err = s.tickReplay(ctx); err != nil || len(links.calls) != 1 {
				t.Fatal(err, len(links.calls))
			}
			p := links.calls[0]
			if p["model"] != "haiku" {
				t.Fatal("model changed")
			}
			report := machineReport{RunID: fmt.Sprint(p["runId"]), ResultToken: fmt.Sprint(p["resultToken"]), Summary: "Необходима проверка", Outcome: OutcomeUrgent}
			if !tc.reject {
				if err = s.tickReplay(ctx); err != nil || len(links.calls) != 1 || read().Stats()[RunRunning] != 1 {
					t.Fatal("duplicate start or lease lost")
				}
				if tc.expire {
					*now = now.Add(replayTimeout + time.Second)
					if err = s.tickReplay(ctx); err != nil {
						t.Fatal(err)
					}
				} else {
					if err = s.takeReplayReport(ctx, "wrong", report); err == nil {
						t.Fatal("wrong machine")
					}
					if err = s.takeReplayReport(ctx, "m1", report); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err = s.takeReplayReport(ctx, "m1", report); err == nil {
				t.Fatal("accepted after settlement")
			}
			stats := read().Stats()
			if stats["attempted"] != 1 || stats["admitted"] != 18 || stats["queued"] != 17 {
				t.Fatal(stats)
			}
			if tc.expire || tc.reject {
				if stats["failed"] != 1 || stats["unverified"] != 18 || stats["completed"] != 0 {
					t.Fatal(stats)
				}
			} else if stats["completed"] != 1 || stats["unverified"] != 17 || stats["messages"] != 1 {
				t.Fatal(stats)
			}
		})
	}
}

func TestV14ReplayLimitIsNotAnAttempt(t *testing.T) {
	r := Replay{Events: []ReplayEvent{
		{Filter: "passed", Status: RunDone}, {Filter: "passed", Status: RunQueued}, {Filter: "passed", Status: RunRunning},
		{Filter: "passed", Status: RunSkipped}, {Filter: "passed", Status: RunFailed}, {Filter: "skipped_duplicate", Status: RunSkipped},
	}}
	stats := r.Stats()
	if stats["admitted"] != 5 || stats["attempted"] != 3 || stats["notStarted"] != 1 || stats["completed"] != 1 || stats["unverified"] != 4 || stats["skipped"] != 2 {
		t.Fatal(stats)
	}
}
