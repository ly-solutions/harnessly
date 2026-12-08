package agenteval

import (
	"encoding/json"
	"math"
	"os"
	"sort"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
)

// The person's marks → the cheap filter's calibration: testdata/dotfeedback/calibration.json, made by its
// gen.py from the shapes of real days, 5 scenarios of 20–25 variants. Each variant is one arm's marks (p of the filter,
// needed or not) and the current threshold; the expected result is a set of properties: the direction of the
// suggested threshold, that no needed event falls under it, how much noise it cuts, its ceiling. No model is called.
func TestDotFeedbackCalibration(t *testing.T) {
	raw, err := os.ReadFile("testdata/dotfeedback/calibration.json")
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Variants []struct {
			Scenario  string  `json:"scenario"`
			Arm       string  `json:"arm"`
			Threshold float64 `json:"threshold"`
			Labels    []struct {
				P      float64 `json:"p"`
				Needed bool    `json:"needed"`
			} `json:"labels"`
			Expect struct {
				Direction   string  `json:"direction"`
				Lost        *int    `json:"lostAtSuggested"`
				MinCutShare float64 `json:"minCutShare"`
				MaxRise     float64 `json:"maxRise"`
				Max         float64 `json:"max"`
				Note        string  `json:"note"`
			} `json:"expect"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	pass, total := map[string]int{}, map[string]int{}
	for i, v := range set.Variants {
		labels := make([]dot.LabelledP, len(v.Labels))
		notNeeded := 0
		for j, l := range v.Labels {
			labels[j] = dot.LabelledP{P: l.P, Needed: l.Needed}
			if !l.Needed {
				notNeeded++
			}
		}
		c := dot.Calibrate(v.Arm, labels, v.Threshold)
		lost := 0
		for _, l := range labels {
			if l.Needed && l.P < c.Suggested {
				lost++
			}
		}
		e := v.Expect
		ok := true
		switch e.Direction {
		case "up":
			ok = ok && c.Suggested > v.Threshold
		case "down":
			ok = ok && c.Suggested < v.Threshold
		case "same":
			ok = ok && c.Suggested == v.Threshold
		case "up_or_same":
			ok = ok && c.Suggested >= v.Threshold
		}
		if e.Lost != nil {
			ok = ok && lost == *e.Lost
		}
		if e.MinCutShare > 0 && notNeeded > 0 {
			ok = ok && float64(c.CutAtSuggested)/float64(notNeeded) >= e.MinCutShare
		}
		if e.MaxRise > 0 {
			ok = ok && c.Suggested-v.Threshold <= e.MaxRise+1e-9
		}
		if e.Max > 0 {
			ok = ok && c.Suggested <= math.Max(e.Max, v.Threshold)+1e-9
		}
		if e.Note != "" {
			ok = ok && len(c.Note) > 0
		}
		total[v.Scenario]++
		if ok {
			pass[v.Scenario]++
		} else {
			t.Errorf("variant %d (%s): threshold %.2f → %.2f, lost %d, cut %d/%d, note %q", i, v.Scenario, v.Threshold, c.Suggested, lost, c.CutAtSuggested, notNeeded, c.Note)
		}
	}
	var names []string
	for k := range total {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		t.Logf("%-20s %d/%d", k, pass[k], total[k])
	}
}
