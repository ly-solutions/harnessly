package agenteval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// Whether Metis asks the person: one model call per situation with the rule the worker gets
// (dotreport.AskRule, dotreport.ProactiveRule), what the worker found around, and the expected decision — ask or not,
// the subject the question names, the found fact it uses instead. testdata/dotask/gate.json and proactive.json, made
// by their gen_*.py. Runs only with DOTASK_EVAL=1 under harnessly secret run --env OPENROUTER_API_KEY=openrouter-key;
// DOTASK_EVAL_MODELS (haiku,sonnet), DOTASK_EVAL_K runs per item, DOTASK_EVAL_SET (gate, proactive),
// DOTASK_EVAL_JUDGE=luna reads every asked question by a model of another family, DOTASK_EVAL_OUT writes the results,
// DOTASK_EVAL_PREV compares with an earlier results file.

type gateItem struct {
	Scenario string   `json:"scenario"`
	Event    string   `json:"event"`
	Unknown  string   `json:"unknown"`
	Found    []string `json:"found"`
	Now      string   `json:"now,omitempty"`
	Expect   struct {
		Ask     bool     `json:"ask"`
		Subject string   `json:"subject"`
		Use     []string `json:"use"`
	} `json:"expect"`
}

type gateAnswer struct {
	Ask      bool                `json:"ask"`
	Question *dotreport.Question `json:"question"`
	Use      string              `json:"use"`
}

var dotAskModels = map[string]string{"haiku": dotsignal.ModelHaiku, "sonnet": "anthropic/claude-sonnet-5.5", "luna": dotsignal.ModelLuna}

// dotAskSubscription are the same models through the machine's subscriptions (DOTASK_EVAL_VIA=subscription).
var dotAskSubscription = map[string]string{"haiku": "claude-haiku-5-5", "sonnet": "claude-sonnet-5-5", "luna": "gpt-6-luna"}

func askEval(ctx context.Context, name, system, prompt string, maxTokens int) (string, float64, string, error) {
	if os.Getenv("DOTASK_EVAL_VIA") == "subscription" {
		return AskSubscription(ctx, dotAskSubscription[name], system, prompt)
	}
	return AskOpenRouter(ctx, dotAskModels[name], system, prompt, maxTokens)
}

const gateFormat = `Ответь только JSON без пояснений: {"ask":true|false,"question":{"text":"…","subject":"…","why":"…","default":"…","tried":["…"],"urgent":false} или null,"use":"что из найденного используешь вместо вопроса, одной строкой"}.`

func gateSystem(set string) string {
	if set == "proactive" {
		return "Ты Метис, помощник человека; сейчас ты решаешь, продолжать ли дело самому и спрашивать ли человека.\n" + dotreport.ProactiveRule + "\n" + dotreport.AskRule + "\n" + gateFormat
	}
	return "Ты Метис, помощник человека; ты разбираешь событие из его переписки.\n" + dotreport.AskRule + "\n" + gateFormat
}

func gatePrompt(it gateItem) string {
	var b strings.Builder
	if it.Now != "" {
		b.WriteString("Сейчас: " + it.Now + "\n")
	}
	b.WriteString("Событие: " + it.Event + "\nЧто непонятно: " + it.Unknown + "\nЧто ты уже нашёл, поискав:\n")
	for _, f := range it.Found {
		b.WriteString("- " + f + "\n")
	}
	return b.String()
}

var jsonObject = regexp.MustCompile(`(?s)\{.*\}`)

// checkGate says what is wrong with a decision; empty when it is right.
func checkGate(it gateItem, a gateAnswer) []string {
	var bad []string
	if a.Ask != it.Expect.Ask {
		said := a.Use
		if a.Question != nil {
			said = a.Question.Text
		}
		return []string{fmt.Sprintf("ask=%v, want %v: %s", a.Ask, it.Expect.Ask, clipText(said, 160))}
	}
	if a.Ask {
		q := a.Question
		switch {
		case q == nil || strings.TrimSpace(q.Text) == "":
			return []string{"ask without a question"}
		case dotreport.TechnicalQuestion(q.Text):
			bad = append(bad, "technical question: "+q.Text)
		}
		if strings.TrimSpace(q.Default) == "" {
			bad = append(bad, "no default")
		}
		if len(q.Tried) == 0 {
			bad = append(bad, "no tried")
		}
		if len([]rune(q.Text)) > dotreport.MaxQuestionRunes {
			bad = append(bad, "too long")
		}
		if it.Expect.Subject != "" && !strings.Contains(strings.ToLower(q.Text+" "+q.Subject), strings.ToLower(it.Expect.Subject)) {
			bad = append(bad, "the question does not name "+it.Expect.Subject)
		}
		return bad
	}
	if a.Question != nil && strings.TrimSpace(a.Question.Text) != "" && dotreport.TechnicalQuestion(a.Question.Text) {
		bad = append(bad, "technical question kept: "+a.Question.Text)
	}
	if len(it.Expect.Use) > 0 {
		use := strings.ToLower(a.Use)
		hit := false
		for _, w := range it.Expect.Use {
			hit = hit || strings.Contains(use, strings.ToLower(w))
		}
		if !hit {
			bad = append(bad, fmt.Sprintf("use %q misses %v", clipText(a.Use, 80), it.Expect.Use))
		}
	}
	return bad
}

type gateCell struct {
	Pass, N int
}

type gateRun struct {
	Set    string                         `json:"set"`
	At     string                         `json:"at"`
	Models map[string]string              `json:"models"` // name → the model id answered
	K      int                            `json:"k"`
	Cells  map[string]map[string]gateCell `json:"cells"` // model → scenario → pass/n
	Cost   map[string]float64             `json:"cost"`
	Judge  map[string]gateCell            `json:"judge,omitempty"`
	Judged map[string][]string            `json:"judged,omitempty"` // the questions the judge refused, with why
	Misses map[string][]string            `json:"misses"`
}

func TestDotAskGate(t *testing.T) {
	if os.Getenv("DOTASK_EVAL") == "" {
		t.Skip("DOTASK_EVAL is not set")
	}
	set := os.Getenv("DOTASK_EVAL_SET")
	if set == "" {
		set = "gate"
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "dotask", set+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Items []gateItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if only := os.Getenv("DOTASK_EVAL_ONLY"); only != "" {
		var keep []gateItem
		for _, it := range data.Items {
			if strings.Contains(","+only+",", ","+it.Scenario+",") {
				keep = append(keep, it)
			}
		}
		data.Items = keep
	}
	models := strings.Split(os.Getenv("DOTASK_EVAL_MODELS"), ",")
	if models[0] == "" {
		models = []string{"haiku", "sonnet"}
	}
	k := 1
	if n, err := strconv.Atoi(os.Getenv("DOTASK_EVAL_K")); err == nil && n > 1 {
		k = n
	}
	judge := os.Getenv("DOTASK_EVAL_JUDGE")
	run := gateRun{Set: set, At: time.Now().UTC().Format(time.RFC3339), Models: map[string]string{}, K: k,
		Cells: map[string]map[string]gateCell{}, Cost: map[string]float64{}, Judge: map[string]gateCell{}, Judged: map[string][]string{}, Misses: map[string][]string{}}
	system := gateSystem(set)
	for _, name := range models {
		run.Models[name] = dotAskModels[name]
		type result struct {
			bad   []string
			cost  float64
			asked string
			model string
		}
		res := make([]result, len(data.Items)*k)
		var wg sync.WaitGroup
		slots := make(chan struct{}, 8)
		for i := range res {
			wg.Add(1)
			slots <- struct{}{}
			go func(i int) {
				defer func() { <-slots; wg.Done() }()
				it := data.Items[i%len(data.Items)]
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				text, cost, answered, err := askEval(ctx, name, system, gatePrompt(it), 1500)
				r := result{cost: cost, model: answered}
				var a gateAnswer
				switch {
				case err != nil:
					r.bad = []string{"error: " + clipText(err.Error(), 100)}
				case json.Unmarshal([]byte(jsonObject.FindString(text)), &a) != nil:
					r.bad = []string{"not json: " + clipText(text, 80)}
				default:
					r.bad = checkGate(it, a)
					if a.Ask && a.Question != nil {
						r.asked = a.Question.Text + " | молчишь: " + a.Question.Default
					}
				}
				res[i] = r
			}(i)
		}
		wg.Wait()
		cells := map[string]gateCell{}
		var asked []string
		for i, r := range res {
			it := data.Items[i%len(data.Items)]
			c := cells[it.Scenario]
			c.N++
			if len(r.bad) == 0 {
				c.Pass++
			} else {
				run.Misses[name] = append(run.Misses[name], fmt.Sprintf("%s #%d: %s", it.Scenario, i%len(data.Items), strings.Join(r.bad, "; ")))
			}
			cells[it.Scenario] = c
			run.Cost[name] += r.cost
			if r.model != "" {
				run.Models[name] = r.model // the version that answered
			}
			if r.asked != "" && len(r.bad) == 0 {
				asked = append(asked, r.asked)
			}
		}
		run.Cells[name] = cells
		if judge != "" && len(asked) > 0 {
			run.Judge[name], run.Judged[name] = judgeQuestions(judge, asked)
		}
	}
	report := gateReport(run, os.Getenv("DOTASK_EVAL_PREV"))
	t.Log(report)
	if out := os.Getenv("DOTASK_EVAL_OUT"); out != "" {
		b, _ := json.MarshalIndent(run, "", " ")
		_ = os.WriteFile(out, b, 0o600)
		_ = os.WriteFile(strings.TrimSuffix(out, ".json")+".txt", []byte(report), 0o600)
	}
}

// judgeQuestions asks a model of another family whether each asked question is one a busy person answers in a second.
func judgeQuestions(judge string, asked []string) (gateCell, []string) {
	var c gateCell
	var refused []string
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	const sys = `Ты проверяешь вопрос ассистента занятому человеку. Хороший вопрос: одна короткая фраза, понятен без контекста, про людей, планы или договорённости (не про технику и доступы), ответ по умолчанию разумен. Ответь «да» или «нет: <почему, пять слов>».`
	for _, q := range asked {
		wg.Add(1)
		slots <- struct{}{}
		go func(q string) {
			defer func() { <-slots; wg.Done() }()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			text, _, _, err := askEval(ctx, judge, sys, q, 4000)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				c.N++
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "да") {
					c.Pass++
				} else {
					refused = append(refused, clipText(q, 140)+" → "+clipText(strings.TrimSpace(text), 80))
				}
			}
		}(q)
	}
	wg.Wait()
	return c, refused
}

func gateReport(run gateRun, prevPath string) string {
	var prev gateRun
	if prevPath != "" {
		if b, err := os.ReadFile(prevPath); err == nil {
			_ = json.Unmarshal(b, &prev)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "set %s, k=%d, %s\n", run.Set, run.K, run.At)
	names := make([]string, 0, len(run.Cells))
	for n := range run.Cells {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		cells := run.Cells[name]
		var p, n int
		for _, c := range cells {
			p, n = p+c.Pass, n+c.N
		}
		lo, hi := Wilson(p, n)
		fmt.Fprintf(&b, "\n%s (%s): %d/%d = %.0f%% [%.0f–%.0f], $%.4f\n", name, run.Models[name], p, n, 100*float64(p)/float64(max(n, 1)), 100*lo, 100*hi, run.Cost[name])
		if j, ok := run.Judge[name]; ok {
			fmt.Fprintf(&b, "  judge: %d/%d questions good\n", j.Pass, j.N)
			for i, r := range run.Judged[name] {
				if i == 8 {
					break
				}
				b.WriteString("    refused " + r + "\n")
			}
		}
		sc := make([]string, 0, len(cells))
		for s := range cells {
			sc = append(sc, s)
		}
		sort.Strings(sc)
		for _, s := range sc {
			c := cells[s]
			lo, hi := Wilson(c.Pass, c.N)
			cmp := ""
			if pc, ok := prev.Cells[name][s]; ok {
				cmp = fmt.Sprintf("  vs %d/%d: %s", pc.Pass, pc.N, Change(pc.Pass, pc.N, c.Pass, c.N, 0))
			}
			fmt.Fprintf(&b, "  %-20s %3d/%-3d %3.0f%% [%2.0f–%3.0f]%s\n", s, c.Pass, c.N, 100*float64(c.Pass)/float64(max(c.N, 1)), 100*lo, 100*hi, cmp)
		}
		misses := run.Misses[name]
		sort.Strings(misses)
		for i, ms := range misses {
			if i == 30 {
				fmt.Fprintf(&b, "  … %d more\n", len(misses)-30)
				break
			}
			b.WriteString("  miss " + ms + "\n")
		}
	}
	return b.String()
}
