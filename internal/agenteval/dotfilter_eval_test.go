package agenteval

import (
	"context"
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

// filterVariantText is what the filter reads of a variant, as the hub gives it.
func filterVariantText(v filterVariant) string {
	e := v.Event
	if e.Type != "chat.message" {
		return dotsignal.EventText(e.Source, e.Type, e.Actor, "", e.Ext, "", e.Facts)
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
		errs := make([]string, len(set)*k)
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
					ps[i], errs[i] = 1, err.Error() // fail-open, like production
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
			ok := (ps[i] >= dotsignal.DefaultThreshold) == (v.Gold == 1)
			if ok {
				runs[i/len(set)]++
			}
			c := byScenario[v.Scenario]
			c[1]++
			if ok {
				c[0]++
			} else {
				misses = append(misses, miss{v.Scenario, v.Event.Ext, v.Why, ps[i]})
			}
			byScenario[v.Scenario] = c
			if errs[i] != "" {
				failed++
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
	}
	t.Log(report.String())
	if out := os.Getenv("DOTFILTER_EVAL_OUT"); out != "" {
		_ = os.WriteFile(out, []byte(report.String()), 0o600)
	}
}
