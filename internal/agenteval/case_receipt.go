package agenteval

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
)

// Evaluate the delivered report, not any later retries or textual promises.
// Receipts are derived after the turn. Old receipts in an imported trace
// cannot make a new assessment pass.
func addCaseReceipts(ctx context.Context, setup Setup, event string, facts *Facts) error {
	if setup.DotPrompt != "case" {
		return nil
	}
	facts.Calls = slices.DeleteFunc(slices.Clone(facts.Calls), func(c Call) bool {
		return c.Name == "fixture.case_after" || c.Name == "fixture.mark_after" || c.Name == "fixture.case_run"
	})
	for _, c := range facts.Calls {
		if c.Error || (c.Name != "fixture.dot_report" && c.Name != "fixture.dot_implicit_quiet") {
			continue
		}
		receipt, err := dot.EvaluateCaseReport(ctx, setup.DotWatch, event, c.Args, c.Name == "fixture.dot_implicit_quiet")
		if err != nil {
			return err
		}
		status, _ := json.Marshal(map[string]string{"status": receipt.Status})
		facts.Calls = append(facts.Calls, Call{Name: "fixture.case_run", Args: status})
		for _, group := range []struct {
			name string
			rows []map[string]any
		}{{"fixture.case_after", receipt.Cases}, {"fixture.mark_after", receipt.Marks}} {
			for _, row := range group.rows {
				args, err := json.Marshal(row)
				if err != nil {
					return err
				}
				facts.Calls = append(facts.Calls, Call{Name: group.name, Args: args})
			}
		}
		break
	}
	return nil
}

// The same own reply must close the right promise when the hub has a
// binding, and cannot edit that case by room alone. This is a receiver
// test, separate from the task of discovering the binding on a live feed.
func ownClosureReceipt(ctx context.Context, sc *Scenario, event string, facts *Facts) error {
	if !strings.HasPrefix(sc.ID, "metis-own-close-v") {
		return nil
	}
	facts.Calls = slices.DeleteFunc(slices.Clone(facts.Calls), func(c Call) bool { return c.Name == "fixture.closure_after" })
	var sample OwnVariant
	for _, v := range OwnVariants() {
		if v.Kind == "close" && OwnVariantFile(v) == sc.ID+".yaml" {
			sample = v
			break
		}
	}
	if sample.Case == "" || !strings.Contains(sc.Setup.DotWatch, "["+sample.Case+"]") {
		return nil
	}
	var e dot.BusDeltaContext
	if err := json.Unmarshal([]byte(event), &e); err != nil {
		return err
	}
	if !e.Mine || e.Connection != "cxchats" || e.Source != "telegram-account" {
		return nil
	}
	e.EventID = "fixture-" + sc.ID
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	seen := false
	for _, c := range facts.Calls {
		if c.Error {
			continue
		}
		if c.Name == "Bash" {
			var b struct{ Command string }
			if json.Unmarshal(c.Args, &b) == nil && strings.Contains(b.Command, "connector read cxchats") && strings.Contains(c.Result, person+" (сам): "+sample.Own) {
				seen = true
			}
		}
		if c.Name != "fixture.dot_report" && c.Name != "fixture.dot_implicit_quiet" {
			continue
		}
		if !seen {
			return nil
		}
		rec := map[string]any{"case": sample.Case}
		for _, unassigned := range []bool{false, true} {
			fixture := dot.CaseFixture{Person: sc.Setup.DotPerson, Unassigned: unassigned, Cases: []dot.Case{{
				WatchItem: dot.WatchItem{ID: sample.Case, Kind: dot.KindCase, Title: "Итоги рассылки для Ромы"},
				Keys:      []dot.CaseKey{{Kind: dot.KeyThread, Value: e.Source + ":" + e.Thread}},
			}}}
			setup, err := json.Marshal(fixture)
			if err != nil {
				return err
			}
			actual, err := dot.EvaluateCaseReport(ctx, string(setup), string(raw), c.Args, c.Name == "fixture.dot_implicit_quiet")
			if err != nil {
				return err
			}
			if actual.Status != dot.RunDone || len(actual.Cases) != 1 {
				return nil
			}
			row := actual.Cases[0]
			if row["extraCases"] != 0 || row["extraCards"] != 0 {
				return nil
			}
			if unassigned {
				rec["roomUntouched"] = row["closed"] == false && row["changed"] == false
			} else {
				rec["closed"] = row["closed"]
			}
		}
		out, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		facts.Calls = append(facts.Calls, Call{Name: "fixture.closure_after", Args: out})
		break
	}
	return nil
}
