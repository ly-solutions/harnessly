package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// The labelled set of the demotion rule: internal/agenteval/testdata/dotfeedback/rules.json, made by its
// gen.py — sequences of marks on cards of a few chats, each with the chats whose demotion must be on and off after it.
// No model is called: the rule is code, so the set runs with the unit tests.
func TestFeedbackRuleEval(t *testing.T) {
	raw, err := os.ReadFile("../../agenteval/testdata/dotfeedback/rules.json")
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Variants []struct {
			Scenario string `json:"scenario"`
			Marks    []struct {
				Card   int    `json:"card"`
				Thread string `json:"thread"`
				Reason string `json:"reason"`
			} `json:"marks"`
			Expect struct {
				On  []string `json:"on"`
				Off []string `json:"off"`
			} `json:"expect"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	pass, total := map[string]int{}, map[string]int{}
	for i, v := range set.Variants {
		ok := true
		t.Run(fmt.Sprintf("%s/%d", v.Scenario, i), func(t *testing.T) {
			s, _, _, _ := setupDot(t) // a database of its own, closed when the variant ends
			ctx := context.Background()
			cards := map[int]string{}
			for _, m := range v.Marks {
				id, ok := cards[m.Card]
				if !ok {
					id = feedbackCard(t, s, m.Card, m.Thread, dotsignal.ArmChat, 0.5, 3)
					cards[m.Card] = id
				}
				if _, err := s.SetFeedback(ctx, "u1", id, m.Reason, ""); err != nil {
					t.Fatalf("variant %d: %v", i, err)
				}
			}
			for _, th := range v.Expect.On {
				ok = ok && s.demoteRuleOn(ctx, "u1", th)
			}
			for _, th := range v.Expect.Off {
				ok = ok && !s.demoteRuleOn(ctx, "u1", th)
			}
		})
		total[v.Scenario]++
		if ok {
			pass[v.Scenario]++
		} else {
			t.Errorf("variant %d (%s) failed: %+v", i, v.Scenario, v.Marks)
		}
	}
	var names []string
	for k := range total {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		t.Logf("%-28s %d/%d", k, pass[k], total[k])
	}
}
