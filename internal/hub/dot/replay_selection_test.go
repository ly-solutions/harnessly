package dot

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

func TestSyntheticDayContainsRareInputsWithoutConsultingLabels(t *testing.T) {
	for _, model := range []string{"haiku", ""} {
		t.Run("budget-"+model, func(t *testing.T) {
			s, _, now, _ := setupDot(t)
			s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
			ctx := context.Background()
			info, err := s.StartReplay(ctx, "u1", ReplayInput{From: now.Add(-24 * time.Hour).Format(time.RFC3339), To: now.Format(time.RFC3339), Set: replayDataset, Model: model})
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.GetReplay(ctx, "u1", info.ID)
			if err != nil {
				t.Fatal(err)
			}
			capacity := replayWorkers(model)
			stats := r.Stats()
			if stats["admitted"] != 239 || stats[RunQueued] != capacity || stats["unverified"] != 239 || stats["attempted"] != 0 || stats["notStarted"] != 239-capacity || stats["expectedVisible"] != 10 || stats["unverifiedVisible"] != 10 || stats["noData"] != 1 {
				t.Fatal(stats)
			}
			duplicate := func() Replay {
				v := Replay{ReplayInfo: r.ReplayInfo}
				for _, e := range r.Events {
					e.Expected = nil
					e.Status = RunSkipped
					e.Note = ""
					v.Events = append(v.Events, e)
				}
				return v
			}
			selection := func(test Replay) []int {
				var out []int
				for i, e := range test.Events {
					if i > 0 && e.Event.At.Before(test.Events[i-1].Event.At) {
						t.Fatal("input order changed")
					}
					if e.Status == RunQueued {
						out = append(out, i)
					}
				}
				return out
			}
			blind := duplicate()
			blind.planWorkers()
			if !slices.Equal(selection(blind), selection(r)) {
				t.Fatal("selected by answer key")
			}
			live := duplicate()
			live.Dataset = ""
			live.planWorkers()
			seen, oldVisible, chosen := 0, 0, 0
			for i, e := range r.Events {
				if e.Filter != "passed" {
					if e.Status != RunSkipped || live.Events[i].Status != RunSkipped {
						t.Fatal("filter bypassed")
					}
					continue
				}
				seen++
				if (live.Events[i].Status == RunQueued) != (seen <= capacity) {
					t.Fatal("non-synthetic selection changed")
				}
				if e.Expected.Show {
					if live.Events[i].Status == RunQueued {
						oldVisible++
					}
					if e.Status == RunQueued {
						chosen++
					}
				}
			}
			if chosen != 10 || capacity == 150 && oldVisible != 1 {
				t.Fatal("coverage", oldVisible, chosen)
			}
			t.Logf("capacity=%d admitted=%d chronologicalVisible=%d selectedVisible=%d unfinished=%d", capacity, seen, oldVisible, chosen, stats["notStarted"])
		})
	}
}

func TestReplayVisibilityDenominators(t *testing.T) {
	var r Replay
	for _, want := range []bool{false, true} {
		for i, status := range []string{RunDone, RunDone, RunFailed, RunSkipped} {
			e := ReplayEvent{Filter: "passed", Status: status, Expected: &ReplayExpectation{Filter: "passed", Show: want}}
			if i == 0 {
				e.Message = &Message{Body: "shown"}
			}
			r.Events = append(r.Events, e)
		}
	}
	s := r.Stats()
	for k, n := range map[string]int{"expectedQuiet": 4, "expectedVisible": 4, "unverifiedQuiet": 2, "unverifiedVisible": 2, "correctQuiet": 1, "correctVisible": 1, "missedVisible": 1, "extraVisible": 1, "visibilityMismatches": 2, "unverified": 4, "regressions": 2, "completed": 4} {
		if s[k] != n {
			t.Errorf("%s %d expected %d", k, s[k], n)
		}
	}
}
