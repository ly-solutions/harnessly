package agenteval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/orbatch"
)

// The regression of Metis's cheap filter and batch cutting. testdata/dotfilter/baseline.json keeps the
// prompts' versions, the models of every role and their scores on the whole labelled set (every filter_*.json — the
// golden day joins as one more such file — and batch_scenarios.json). A change of a prompt or a default model fails
// TestDotFilterBaselineIsCurrent until the regression runs:
//
//	harnessly secret run --env OPENROUTER_API_KEY=openrouter-key -- env DOTFILTER_REGRESSION=1 DOTFILTER_REGRESSION_WRITE=1 \
//	  go test ./internal/agenteval -run TestDotFilterRegression -count=1 -v -timeout 3h
//
// It sends the whole set through OpenRouter's Batch API (half the price; what does not come back in
// DOTFILTER_REGRESSION_WAIT, 45m by default, goes as calls), compares each role with the baseline and fails when it is
// worse: the share of right answers falls by more than 2 points overall or 12 in a scenario (3 of 25 variants). Not
// worse and DOTFILTER_REGRESSION_WRITE=1: the new baseline is written, to commit with the change.

const (
	regressionAllDrop      = 0.02
	regressionScenarioDrop = 0.12
)

type regressionBaseline struct {
	FilterPrompt  string                        `json:"filterPrompt"`
	FilterInputs  string                        `json:"filterInputs,omitempty"`
	SegmentPrompt string                        `json:"segmentPrompt"`
	Models        map[string]string             `json:"models"`
	K             int                           `json:"k"`
	Scores        map[string]map[string]float64 `json:"scores"`
	CostUSD       float64                       `json:"costUsd"`
	At            string                        `json:"at"`
}

var baselinePath = filepath.Join("testdata", "dotfilter", "baseline.json")

// regressionRoles are the models production uses now, by role: the filter's arms and the cutting of batches.
func regressionRoles() map[string]string {
	roles := map[string]string{}
	m, think := dotsignal.FilterModel() // the chats' default is the same
	if think {
		m += "+think"
	}
	roles["filter:"+dotsignal.ArmA] = m
	roles["batch:chat"] = dotsignal.DefaultBatchModel
	roles["batch:muted"] = dotsignal.DefaultMutedModel
	return roles
}

func TestDotFilterBaselineIsCurrent(t *testing.T) {
	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("no baseline of the filter's regression (%v): run TestDotFilterRegression with DOTFILTER_REGRESSION_WRITE=1", err)
	}
	var b regressionBaseline
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	var changed []string
	if b.FilterInputs == "" {
		t.Log("historical filter scores predate input tracking; rerun before comparing model quality")
	} else if b.FilterInputs != filterInputsHash(regressionFilterSet(t)) {
		changed = append(changed, "the rendered filter scenarios or their labels")
	}
	if b.FilterPrompt != dotsignal.PromptVersion() {
		changed = append(changed, "the filter's prompt "+b.FilterPrompt+" → "+dotsignal.PromptVersion())
	}
	if b.SegmentPrompt != dotsignal.SegmentPromptVersion() {
		changed = append(changed, "the cutting's prompt "+b.SegmentPrompt+" → "+dotsignal.SegmentPromptVersion())
	}
	for role, m := range regressionRoles() {
		if b.Models[role] != m {
			changed = append(changed, role+" "+b.Models[role]+" → "+m)
		}
	}
	if len(changed) > 0 {
		sort.Strings(changed)
		t.Fatalf("the filter changed without its regression run (%s): run TestDotFilterRegression with DOTFILTER_REGRESSION_WRITE=1 "+
			"(see dotfilter_regression_test.go) and commit testdata/dotfilter/baseline.json", strings.Join(changed, "; "))
	}
}

// regCall is one model call of the set; its key names it in the batch.
type regCall struct {
	model         string
	think         bool
	system, input string
}

func (c regCall) key() string {
	h := sha256.Sum256([]byte(c.model + "\x00" + strconv.FormatBool(c.think) + "\x00" + c.system + "\x00" + c.input))
	return hex.EncodeToString(h[:12])
}

var errRecorded = errors.New("recorded")

// regItem is one variant judged by one role in one run.
type regItem struct {
	role, scenario string
	judge          func(ask dotsignal.Asker) (bool, error)
}

func TestDotFilterRegression(t *testing.T) {
	if os.Getenv("DOTFILTER_REGRESSION") == "" {
		t.Skip("DOTFILTER_REGRESSION is not set")
	}
	key := os.Getenv("OPENROUTER_API_KEY")
	if key == "" {
		t.Fatal("no OPENROUTER_API_KEY")
	}
	k := 3
	if n, err := strconv.Atoi(os.Getenv("DOTFILTER_REGRESSION_K")); err == nil && n > 0 {
		k = n
	}
	wait := 45 * time.Minute
	if d, err := time.ParseDuration(os.Getenv("DOTFILTER_REGRESSION_WAIT")); err == nil {
		wait = d
	}
	items := regressionItems(t, k)

	// 1. Every call the set makes, without making it.
	calls := map[string]regCall{}
	for _, it := range items {
		_, _ = it.judge(func(_ context.Context, model string, think bool, system, prompt string) (string, dotsignal.Spend, string, error) {
			c := regCall{model, think, system, prompt}
			calls[c.key()] = c
			return "", dotsignal.Spend{}, "", errRecorded
		})
	}
	// k runs of one prompt are k requests of the batch: the same key with the run's number.
	byModel := map[string][]orbatch.Request{}
	for id, c := range calls {
		for run := 0; run < k; run++ {
			byModel[c.model] = append(byModel[c.model], orbatch.Request{CustomID: id + "-" + strconv.Itoa(run), Body: dotsignal.ChatBody(c.model, c.think, c.system, c.input)})
		}
	}

	// 2. One OpenRouter batch per model, in parallel; what does not come back goes as calls.
	cl := orbatch.Client{BaseURL: dotsignal.OpenRouterURL, Key: func(context.Context) (string, error) { return key, nil }}
	answers := map[string]string{}
	cost := 0.0
	var mu sync.Mutex
	var wg sync.WaitGroup
	for model, reqs := range byModel {
		wg.Add(1)
		go func(model string, reqs []orbatch.Request) {
			defer wg.Done()
			res, usage, err := cl.Run(context.Background(), model, orbatch.ChatCompletions, reqs, wait)
			mu.Lock()
			cost += usage.Cost
			for id, r := range res {
				if text, err := r.Text(); err == nil {
					answers[id] = text
				}
			}
			mu.Unlock()
			t.Logf("%s: %d requests, batch %v, $%.4f", model, len(reqs), err, usage.Cost)
		}(model, reqs)
	}
	wg.Wait()
	m := dotsignal.Machine{NoSubscription: true, AnyModel: true}
	var missing []orbatch.Request
	for _, reqs := range byModel {
		for _, r := range reqs {
			if _, ok := answers[r.CustomID]; !ok {
				missing = append(missing, r)
			}
		}
	}
	if len(missing) > 0 {
		t.Logf("%d answers did not come back by batch: calls", len(missing))
		slots := make(chan struct{}, 8)
		for _, r := range missing {
			wg.Add(1)
			slots <- struct{}{}
			go func(r orbatch.Request) {
				defer func() { <-slots; wg.Done() }()
				c := calls[r.CustomID[:strings.LastIndex(r.CustomID, "-")]]
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				defer cancel()
				text, sp, _, err := m.Ask(ctx, c.model, c.think, c.system, c.input)
				mu.Lock()
				defer mu.Unlock()
				cost += sp.CostUSD
				if err == nil {
					answers[r.CustomID] = text
				}
			}(r)
		}
		wg.Wait()
	}

	// 3. The scores: each item judged by the answers of its run.
	right := map[string]map[string][2]int{}
	for i, it := range items {
		run := strconv.Itoa(i % k)
		ok, err := it.judge(func(_ context.Context, model string, think bool, system, prompt string) (string, dotsignal.Spend, string, error) {
			text, found := answers[regCall{model, think, system, prompt}.key()+"-"+run]
			if !found {
				return "", dotsignal.Spend{}, "", errors.New("no answer")
			}
			return text, dotsignal.Spend{}, "batch", nil
		})
		if err != nil {
			ok = false // no answer is a wrong one: the run must not look better by losing answers
		}
		if right[it.role] == nil {
			right[it.role] = map[string][2]int{}
		}
		for _, sc := range []string{it.scenario, "all"} {
			c := right[it.role][sc]
			c[1]++
			if ok {
				c[0]++
			}
			right[it.role][sc] = c
		}
	}
	now := regressionBaseline{FilterPrompt: dotsignal.PromptVersion(), FilterInputs: filterInputsHash(regressionFilterSet(t)), SegmentPrompt: dotsignal.SegmentPromptVersion(), Models: regressionRoles(),
		K: k, Scores: map[string]map[string]float64{}, CostUSD: math.Round(cost*10000) / 10000, At: time.Now().UTC().Format(time.RFC3339)}
	for role, sc := range right {
		now.Scores[role] = map[string]float64{}
		for name, c := range sc {
			now.Scores[role][name] = math.Round(float64(c[0])/float64(c[1])*1000) / 1000
		}
	}

	// 4. Against the baseline.
	var old regressionBaseline
	if raw, err := os.ReadFile(baselinePath); err == nil {
		_ = json.Unmarshal(raw, &old)
	}
	report, worse := compareRegression(old, now)
	t.Log("\n" + report)
	if out := os.Getenv("DOTFILTER_REGRESSION_OUT"); out != "" {
		_ = os.WriteFile(out, []byte(report), 0o600)
	}
	if len(worse) > 0 {
		t.Fatalf("worse than the baseline: %s", strings.Join(worse, "; "))
	}
	if os.Getenv("DOTFILTER_REGRESSION_WRITE") != "" {
		raw, _ := json.MarshalIndent(now, "", "  ")
		if err := os.WriteFile(baselinePath, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// compareRegression is the report of a run against the baseline and what got worse.
func compareRegression(old, now regressionBaseline) (string, []string) {
	var b strings.Builder
	if old.FilterInputs == "" || now.FilterInputs != old.FilterInputs {
		fmt.Fprintln(&b, "Filter inputs changed or were not tracked. Keep the regression limits, but do not attribute score changes to the model alone.")
	}
	fmt.Fprintf(&b, "prompts: filter %s (was %s), cutting %s (was %s); k=%d, $%.4f\n", now.FilterPrompt, old.FilterPrompt, now.SegmentPrompt, old.SegmentPrompt, now.K, now.CostUSD)
	var worse []string
	roles := make([]string, 0, len(now.Scores))
	for r := range now.Scores {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, role := range roles {
		fmt.Fprintf(&b, "%s: %s (was %s)\n", role, now.Models[role], old.Models[role])
		names := make([]string, 0, len(now.Scores[role]))
		for n := range now.Scores[role] {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			v := now.Scores[role][n]
			was, had := old.Scores[role][n]
			mark := ""
			if had {
				limit := regressionScenarioDrop
				if n == "all" {
					limit = regressionAllDrop
				}
				if was-v > limit+1e-9 {
					mark = "  WORSE"
					worse = append(worse, fmt.Sprintf("%s %s %.3f → %.3f", role, n, was, v))
				}
				fmt.Fprintf(&b, "  %-22s %.3f (was %.3f)%s\n", n, v, was, mark)
			} else {
				fmt.Fprintf(&b, "  %-22s %.3f (new)\n", n, v)
			}
		}
	}
	return b.String(), worse
}

func regressionFilterSet(t *testing.T) []filterVariant {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("testdata", "dotfilter", "filter_*.json"))
	var filterSet []filterVariant
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var set []filterVariant
		if err := json.Unmarshal(raw, &set); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		filterSet = append(filterSet, set...)
	}
	if len(filterSet) == 0 {
		t.Fatal("empty filter regression set")
	}
	return filterSet
}

// PromptVersion describes the production template. It cannot catch dropped
// evidence or accidental hints introduced by the scenario adapter.
func filterInputsHash(set []filterVariant) string {
	h := sha256.New()
	for _, v := range set {
		fmt.Fprintf(h, "%q %d %q %q\n", v.Scenario, v.Gold, dotFilterAbout, filterVariantText(v))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestFilterInputsHashTracksEvidence(t *testing.T) {
	set := []filterVariant{{Event: filterVariantInfo{Facts: map[string]string{"summary": "First"}}}}
	before := filterInputsHash(set)
	set[0].Why = "a change to the author's explanation"
	if filterInputsHash(set) != before {
		t.Fatal("the model does not see the explanation")
	}
	set[0].Event.Facts["summary"] = "Second"
	after := filterInputsHash(set)
	set[0].Gold = 1
	if before == after || after == filterInputsHash(set) {
		t.Fatal("a change to the headline or the expected decision went unnoticed")
	}
}

// regressionItems are the whole labelled set judged by every role, k times.
func regressionItems(t *testing.T, k int) []regItem {
	filterSet := regressionFilterSet(t)
	raw, err := os.ReadFile(filepath.Join("testdata", "dotfilter", "batch_scenarios.json"))
	if err != nil {
		t.Fatal(err)
	}
	var batchSet []batchCase
	if err := json.Unmarshal(raw, &batchSet); err != nil {
		t.Fatal(err)
	}
	var base []regItem
	for role, model := range regressionRoles() {
		m, think := strings.CutSuffix(model, "+think")
		if strings.HasPrefix(role, "filter:") {
			for _, v := range filterSet {
				base = append(base, regItem{role, v.Scenario, func(ask dotsignal.Asker) (bool, error) {
					a, err := dotsignal.JudgeWith(context.Background(), ask, m, think, dotFilterAbout, filterVariantText(v))
					return filterVariantCorrect(v.Gold, a.P, err != nil), err
				}})
			}
			continue
		}
		for _, c := range batchSet {
			base = append(base, regItem{role, c.Kind, func(ask dotsignal.Asker) (bool, error) {
				msgs, live := batchArgs(c)
				a, err := dotsignal.JudgeBatch(context.Background(), ask, m, false, dotFilterAbout, c.Chat, c.Context, msgs, c.Cases, live)
				return err == nil && len(checkBatch(c, a.Segments)) == 0, err
			}})
		}
	}
	// Item i belongs to run i % k.
	items := make([]regItem, 0, len(base)*k)
	for _, it := range base {
		for run := 0; run < k; run++ {
			items = append(items, it)
		}
	}
	return items
}
