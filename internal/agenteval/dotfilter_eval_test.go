package agenteval

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// The cheap filter of Metis on a labelled set: testdata/dotfilter/filter_scenarios.json, 12 scenarios
// (important and noise for each connection) of 25 variants, each with its expected answer (gold: the person needs to
// see it) and why. A variant passes when p >= the threshold exactly for the important ones. The models are called the
// way production calls them (dotsignal.Judge through OpenRouter), so it runs only with
// DOTFILTER_EVAL=1 and OPENROUTER_API_KEY (harnessly secret run --env OPENROUTER_API_KEY=openrouter-key).
// DOTFILTER_EVAL_MODELS picks the models: haiku (chat arm), haiku-think (arm A), luna (arm B), sonnet.

type filterVariant struct {
	Scenario string            `json:"scenario"`
	Gold     int               `json:"gold"`
	Why      string            `json:"why"`
	Context  []string          `json:"context"`
	Event    filterVariantInfo `json:"event"`
}

type filterVariantInfo struct {
	Type   string            `json:"type"`
	Source string            `json:"source"`
	Actor  string            `json:"actor"`
	Ext    string            `json:"ext"`
	Facts  map[string]string `json:"facts"`
}

const dotFilterAbout = "Пользователь — Алексей, владелец ассистента: основатель стартапа по продаже билетов «Билетница» (команда: Миша — бэкенд, Катя — дизайн, Олег — продажи), прод в Kubernetes, ещё учится в магистратуре, есть семья и друзья. Важны его задачи, дела, проекты, учёба, работа и близкие; чужая болтовня в больших группах и автоматика по его же задачам — нет."

var dotFilterModels = map[string]struct {
	model string
	think bool
}{
	"haiku":       {dotsignal.ModelHaiku, false},
	"haiku-think": {dotsignal.ModelHaiku, true},
	"luna":        {dotsignal.ModelLuna, false},
	"sonnet":      {"anthropic/claude-sonnet-5.5", false},
}

// The synthetic fixture keys are useful for failure reports, but e.g.
// cal-imp-01 and cal-noise-01 give away the expected answer to a model.
// Keep equivalent keys stable and preserve ordinary external references.
func filterVariantRef(ext string) string {
	if strings.Contains(ext, "-imp-") || strings.Contains(ext, "-noise-") {
		sum := sha256.Sum256([]byte(ext))
		return fmt.Sprintf("evt-%x", sum[:8])
	}
	return ext
}

// filterVariantText is what the filter reads of a variant, as the hub gives it.
func filterVariantText(v filterVariant) string {
	e := v.Event
	if e.Type != "chat.message" {
		// busDeltaOf promotes the headline to Summary. EventText deliberately
		// skips the duplicate key in Facts, so passing an empty string lost it.
		return dotsignal.EventText(e.Source, e.Type, e.Actor, e.Facts["summary"], filterVariantRef(e.Ext), "", e.Facts)
	}
	var b strings.Builder
	b.WriteString("Оцени последнее сообщение; предыдущие — его контекст.\n")
	kind := e.Facts["chat"]
	if e.Facts["bot"] == "true" {
		kind += ", бот"
	}
	b.WriteString("Чат: " + kind + "\n")
	for _, l := range v.Context {
		b.WriteString(l + "\n")
	}
	text := e.Facts["text"]
	if m := e.Facts["media"]; m != "" {
		text = strings.TrimSpace("[" + m + "] " + text)
	}
	b.WriteString(e.Actor + ": " + text + "\n")
	return b.String()
}

// Admission on an error is a production fallback, not a model prediction.
func filterVariantCorrect(gold int, p float64, failed bool) bool {
	return !failed && (p >= dotsignal.DefaultThreshold) == (gold == 1)
}

func TestFilterVariantMatchesBusInput(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "dotfilter", "filter_scenarios.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set []filterVariant
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	withSummary := 0
	for _, v := range set {
		e := v.Event
		got := filterVariantText(v)
		if strings.Contains(got, "-imp-") || strings.Contains(got, "-noise-") {
			t.Errorf("%s exposes its label in the model input", e.Ext)
		}
		if e.Type == "chat.message" {
			continue
		}
		if title := e.Facts["summary"]; title != "" {
			withSummary++
			if !strings.Contains(got, "\n"+title+"\n") {
				t.Errorf("%s lost its headline", e.Ext)
			}
		}
		v.Gold, v.Scenario, v.Why = 1-v.Gold, "different", "different"
		if got != filterVariantText(v) {
			t.Fatalf("the label changed the prompt for %s", e.Ext)
		}
	}
	if withSummary == 0 {
		t.Fatal("no examples with headlines")
	}
	for _, ext := range []string{"", "APP-104", "123:200", "sales-123"} {
		if filterVariantRef(ext) != ext {
			t.Errorf("changed an ordinary reference %q", ext)
		}
	}
}

func TestFilterVariantRequiresPrediction(t *testing.T) {
	for _, gold := range []int{0, 1} {
		if filterVariantCorrect(gold, float64(gold), true) ||
			!filterVariantCorrect(gold, float64(gold), false) ||
			filterVariantCorrect(gold, float64(1-gold), false) {
			t.Errorf("wrong score for gold %d", gold)
		}
	}
}

func TestDotFilterScenarios(t *testing.T) {
	if os.Getenv("DOTFILTER_EVAL") == "" {
		t.Skip("DOTFILTER_EVAL is not set")
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "dotfilter", "filter_scenarios.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set []filterVariant
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	models := strings.Split(os.Getenv("DOTFILTER_EVAL_MODELS"), ",")
	if models[0] == "" {
		models = []string{"haiku", "sonnet"}
	}
	about := dotFilterAbout
	if a := os.Getenv("DOTFILTER_EVAL_ABOUT"); a != "" {
		about = a
	}
	m := dotsignal.Machine{NoSubscription: true, AnyModel: true}
	var report strings.Builder
	type miss struct {
		scenario, ext, why string
		p                  float64
	}
	for _, name := range models {
		cfg, ok := dotFilterModels[name]
		if !ok {
			t.Fatalf("unknown model %s", name)
		}
		k := 1
		if n, err := strconv.Atoi(os.Getenv("DOTFILTER_EVAL_K")); err == nil && n > 1 {
			k = n
		}
		// Each variant is judged k times: a variant passes a run when its answer is right in that run.
		ps := make([]float64, len(set)*k)
		unavailable := make([]bool, len(set)*k)
		cost := 0.0
		var mu sync.Mutex
		var wg sync.WaitGroup
		slots := make(chan struct{}, 8)
		for i := range ps {
			wg.Add(1)
			slots <- struct{}{}
			go func(i int) {
				defer func() { <-slots; wg.Done() }()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				a, err := dotsignal.JudgeWith(ctx, m.Ask, cfg.model, cfg.think, about, filterVariantText(set[i%len(set)]))
				mu.Lock()
				defer mu.Unlock()
				ps[i], cost = a.P, cost+a.CostUSD
				if err != nil {
					unavailable[i] = true
				}
			}(i)
		}
		wg.Wait()
		byScenario := map[string][2]int{}
		var misses []miss
		failed := 0
		runs := make([]int, k)
		for i := range ps {
			v := set[i%len(set)]
			ok := filterVariantCorrect(v.Gold, ps[i], unavailable[i])
			if ok {
				runs[i/len(set)]++
			}
			c := byScenario[v.Scenario]
			c[1]++
			if ok {
				c[0]++
			} else if !unavailable[i] {
				misses = append(misses, miss{v.Scenario, v.Event.Ext, v.Why, ps[i]})
			}
			byScenario[v.Scenario] = c
			if unavailable[i] {
				failed++
				fmt.Fprintf(&report, "  unavailable %s %s run %d\n", v.Scenario, v.Event.Ext, i/len(set)+1)
			}
		}
		names := make([]string, 0, len(byScenario))
		for k := range byScenario {
			names = append(names, k)
		}
		sort.Strings(names)
		total := 0
		fmt.Fprintf(&report, "\n%s (%s think=%v, prompt %s, k=%d): $%.4f, errors %d, right per run %v of %d\n",
			name, cfg.model, cfg.think, dotsignal.PromptVersion(), k, cost, failed, runs, len(set))
		for _, k := range names {
			c := byScenario[k]
			total += c[0]
			fmt.Fprintf(&report, "  %-20s %2d/%d\n", k, c[0], c[1])
		}
		fmt.Fprintf(&report, "  %-20s %d/%d\n", "all", total, len(ps))
		for _, x := range misses {
			fmt.Fprintf(&report, "  miss %-20s %-12s p=%.2f  %s\n", x.scenario, x.ext, x.p, x.why)
		}
		if failed > 0 {
			t.Errorf("%s: %d of %d filter predictions unavailable, counted as failures", name, failed, len(ps))
		}
	}
	t.Log(report.String())
	if out := os.Getenv("DOTFILTER_EVAL_OUT"); out != "" {
		_ = os.WriteFile(out, []byte(report.String()), 0o600)
	}
}
