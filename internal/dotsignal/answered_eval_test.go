package dotsignal

import (
	"bufio"
	"context"
	"encoding/json"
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
)

// TestAnsweredEval measures the watcher check «ответили на мой вопрос» (the roast of 06.12, C.5) on
// testdata/answered_eval.jsonl: a question of the owner and the next messages of the chat, and which of them is the
// first real answer (-1: none). A watcher asks a cheap model about each message in turn and closes on the first yes;
// the strategies are one model, or one model confirmed by a second (both must say yes). The bar: false closes ≤1%.
//
// Runs only with DOTSIGNAL_ANSWERED_EVAL=1 and OPENROUTER_API_KEY (harnessly secret run --env
// OPENROUTER_API_KEY=openrouter-key -- go test ./internal/dotsignal -run TestAnsweredEval -v). DOTSIGNAL_EVAL_K
// repeats each case (default 3); DOTSIGNAL_ANSWERED_STRATEGIES picks them (default all); DOTSIGNAL_EVAL_OUT keeps
// the results (answered_eval.json), compared with the previous run there.

type answeredCase struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Question struct {
		Text string `json:"text"`
	} `json:"question"`
	After []struct {
		From string `json:"from"`
		Text string `json:"text"`
	} `json:"after"`
	Answer int `json:"answer"`
}

func loadAnswered(t *testing.T) []answeredCase {
	f, err := os.Open(filepath.Join("testdata", "answered_eval.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []answeredCase
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var c answeredCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

// TestAnsweredDataset keeps the dataset sound without models: every case parses, its answer is in range, the hard
// negatives are there.
func TestAnsweredDataset(t *testing.T) {
	cases := loadAnswered(t)
	if len(cases) < 200 {
		t.Fatalf("%d cases, want 200+", len(cases))
	}
	cats := map[string]int{}
	for _, c := range cases {
		if c.Question.Text == "" || len(c.After) == 0 || c.Answer < -1 || c.Answer >= len(c.After) {
			t.Fatalf("bad case %s", c.ID)
		}
		cats[c.Category]++
	}
	for _, hard := range []string{"ok_plus", "two_questions", "third_party", "other_topic", "sarcasm", "voice", "deferral", "counter_question", "partial"} {
		if cats[hard] < 15 {
			t.Errorf("only %d cases of %s", cats[hard], hard)
		}
	}
}

type strategy struct {
	Name           string
	First, Confirm string
}

var answeredStrategies = []strategy{
	{"jev", ModelJev, ""}, {"deepseek", ModelDeepSeek, ""}, {"haiku", ModelHaiku, ""}, {"luna", ModelLuna, ""},
	{"jev+deepseek", ModelJev, ModelDeepSeek}, {"jev+luna", ModelJev, ModelLuna}, {"luna+deepseek", ModelLuna, ModelDeepSeek},
	{"haiku+deepseek", ModelHaiku, ModelDeepSeek},
}

// wilson is the 95% interval of a share.
func wilson(k, n int) (lo, hi float64) {
	if n == 0 {
		return 0, 1
	}
	z, p, nf := 1.96, float64(k)/float64(n), float64(n)
	d := 1 + z*z/nf
	c := (p + z*z/(2*nf)) / d
	h := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf)) / d
	return math.Max(0, c-h), math.Min(1, c+h)
}

type answeredScore struct {
	Strategy  string         `json:"strategy"`
	Models    []string       `json:"models"`
	Runs      int            `json:"runs"`
	Correct   int            `json:"correct"`
	False     int            `json:"falseClose"`
	Missed    int            `json:"missed"`
	Errors    int            `json:"errors"`
	CostUSD   float64        `json:"costUsd"`
	Calls     int            `json:"calls"`
	FalseBy   map[string]int `json:"falseByCategory"`
	MissedBy  map[string]int `json:"missedByCategory"`
	FalseIDs  []string       `json:"falseIds"`
	MissedIDs []string       `json:"missedIds"`
}

func TestAnsweredEval(t *testing.T) {
	if os.Getenv("DOTSIGNAL_ANSWERED_EVAL") == "" {
		t.Skip("DOTSIGNAL_ANSWERED_EVAL is not set")
	}
	cases := loadAnswered(t)
	k, _ := strconv.Atoi(envOrDefault("DOTSIGNAL_EVAL_K", "3"))
	pick := map[string]bool{}
	for _, s := range strings.Split(os.Getenv("DOTSIGNAL_ANSWERED_STRATEGIES"), ",") {
		if s != "" {
			pick[s] = true
		}
	}
	m := Machine{}
	// One answer per (model, case, message, run): strategies that share a model share its answers.
	type key struct {
		model     string
		c, msg, r int
	}
	var mu sync.Mutex
	memo := map[key]Answer{}
	ask := func(model string, ci, mi, r int) Answer {
		k := key{model, ci, mi, r}
		mu.Lock()
		if a, ok := memo[k]; ok {
			mu.Unlock()
			return a
		}
		mu.Unlock()
		c := cases[ci]
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		var between []string
		if os.Getenv("DOTSIGNAL_ANSWERED_NO_CONTEXT") == "" {
			for _, b := range c.After[:mi] {
				between = append(between, b.From+": "+b.Text)
			}
		}
		a, err := JudgeQuestion(ctx, m.Ask, model, false, "", AnsweredText(c.Question.Text, between, c.After[mi].From, c.After[mi].Text), AnsweredQuestion)
		if err != nil {
			a.Error, a.P = err.Error(), 0 // a failed check never closes
		}
		mu.Lock()
		memo[k] = a
		mu.Unlock()
		return a
	}
	var scores []answeredScore
	thresholds := []float64{DefaultCheckThreshold}
	for _, v := range strings.Split(os.Getenv("DOTSIGNAL_ANSWERED_THRESHOLDS"), ",") {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f != DefaultCheckThreshold {
			thresholds = append(thresholds, f)
		}
	}
	for _, th := range thresholds {
		for _, base := range answeredStrategies {
			if len(pick) > 0 && !pick[base.Name] {
				continue
			}
			st := base
			if th != DefaultCheckThreshold {
				st.Name = fmt.Sprintf("%s@%.2f", base.Name, th)
			}
			sc := answeredScore{Strategy: st.Name, Models: []string{st.First}, FalseBy: map[string]int{}, MissedBy: map[string]int{}}
			if st.Confirm != "" {
				sc.Models = append(sc.Models, st.Confirm)
			}
			type outcome struct {
				closed  int
				errs    int
				cost    float64
				calls   int
				ci, run int
			}
			results := make(chan outcome, len(cases)*k)
			slots := make(chan struct{}, 8)
			var wg sync.WaitGroup
			for ci := range cases {
				for r := range k {
					wg.Add(1)
					slots <- struct{}{}
					go func(ci, r int) {
						defer func() { <-slots; wg.Done() }()
						o := outcome{closed: -1, ci: ci, run: r}
						for mi := range cases[ci].After {
							a := ask(st.First, ci, mi, r)
							o.cost, o.calls = o.cost+a.CostUSD, o.calls+1
							if a.Error != "" {
								o.errs++
							}
							if a.P < th {
								continue
							}
							if st.Confirm != "" {
								b := ask(st.Confirm, ci, mi, r)
								o.cost, o.calls = o.cost+b.CostUSD, o.calls+1
								if b.Error != "" {
									o.errs++
								}
								if b.P < th {
									continue
								}
							}
							o.closed = mi
							break
						}
						results <- o
					}(ci, r)
				}
			}
			wg.Wait()
			close(results)
			for o := range results {
				c := cases[o.ci]
				sc.Runs++
				sc.CostUSD += o.cost
				sc.Calls += o.calls
				sc.Errors += o.errs
				switch {
				case o.closed == c.Answer:
					sc.Correct++
				case o.closed >= 0 && (c.Answer < 0 || o.closed < c.Answer):
					sc.False++
					sc.FalseBy[c.Category]++
					sc.FalseIDs = append(sc.FalseIDs, c.ID)
				default:
					sc.Missed++
					sc.MissedBy[c.Category]++
					sc.MissedIDs = append(sc.MissedIDs, c.ID)
				}
			}
			sort.Strings(sc.FalseIDs)
			sort.Strings(sc.MissedIDs)
			lo, hi := wilson(sc.False, sc.Runs)
			line := fmt.Sprintf("%-15s right %5.1f%% | false close %4.1f%% [%.1f–%.1f] | missed %4.1f%% | errors %d | $%.4f per 100 checks | models %v",
				st.Name, pct(sc.Correct, sc.Runs), pct(sc.False, sc.Runs), lo*100, hi*100, pct(sc.Missed, sc.Runs), sc.Errors,
				sc.CostUSD/float64(max(sc.Calls, 1))*100, sc.Models)
			t.Log(line)
			fmt.Println(line)
			fmt.Printf("    false by category %v; missed by category %v\n", sc.FalseBy, sc.MissedBy)
			scores = append(scores, sc)
		}
	}
	out := envOrDefault("DOTSIGNAL_EVAL_OUT", os.TempDir())
	path := filepath.Join(out, "answered_eval.json")
	if raw, err := os.ReadFile(path); err == nil {
		var prev struct{ Scores []answeredScore }
		if json.Unmarshal(raw, &prev) == nil {
			for _, p := range prev.Scores {
				for _, s := range scores {
					if s.Strategy == p.Strategy && p.Runs > 0 {
						fmt.Printf("vs previous %-15s right %+.1f pp, false close %+.1f pp\n", s.Strategy,
							pct(s.Correct, s.Runs)-pct(p.Correct, p.Runs), pct(s.False, s.Runs)-pct(p.False, p.Runs))
					}
				}
			}
		}
	}
	raw, _ := json.MarshalIndent(map[string]any{"at": time.Now().UTC(), "k": k, "cases": len(cases), "question": AnsweredQuestion, "Scores": scores}, "", "  ")
	_ = os.WriteFile(path, raw, 0o600)
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return 100 * float64(a) / float64(b)
}
