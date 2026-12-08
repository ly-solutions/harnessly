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

// Cutting a chat's batch into topics: testdata/dotfilter/batch_scenarios.json, 25 batches of one chat
// (several topics, a topic spread through chatter, one important message among noise, two cases in a batch, the
// continuation of a live sorting, all noise, all important), each with its expected segments. The check of a batch:
// every important topic passes (p >= the threshold), its messages are in one segment, apart from the other important
// topics, with the expected route; no noise message passes. Runs only with DOTBATCH_EVAL=1 and OPENROUTER_API_KEY;
// DOTBATCH_EVAL_MODELS: haiku, luna, deepseek, sonnet; DOTBATCH_EVAL_K repeats each batch.

type batchCase struct {
	Name     string             `json:"name"`
	Kind     string             `json:"kind"`
	Chat     string             `json:"chat"`
	Cases    []dotsignal.Option `json:"cases"`
	Live     []struct{ ID, About string }
	Context  []string `json:"context"`
	Messages []struct {
		ID, Actor, At, Text, Media string
	} `json:"messages"`
	Expect struct {
		Segments []struct {
			IDs       []string `json:"ids"`
			Important bool     `json:"important"`
			Route     string   `json:"route"`
		} `json:"segments"`
	} `json:"expect"`
}

var dotBatchModels = map[string]string{
	"haiku":    dotsignal.ModelHaiku,
	"luna":     dotsignal.ModelLuna,
	"deepseek": dotsignal.ModelDeepSeek,
	"sonnet":   "anthropic/claude-sonnet-5.5",
}

// checkBatch says what is wrong with an answer about a batch; empty when it is right.
func checkBatch(c batchCase, segs []dotsignal.Segment) []string {
	segOf := map[string]int{}
	passed := map[string]bool{}
	for i, sg := range segs {
		for _, id := range sg.IDs {
			segOf[id] = i
			passed[id] = sg.P >= dotsignal.DefaultThreshold
		}
	}
	var bad []string
	used := map[int]bool{}
	for _, want := range c.Expect.Segments {
		if !want.Important {
			for _, id := range want.IDs {
				if passed[id] {
					bad = append(bad, "noise passed "+id)
				}
			}
			continue
		}
		at := -1
		for _, id := range want.IDs {
			if !passed[id] {
				bad = append(bad, "important missed "+id)
				continue
			}
			if at == -1 {
				at = segOf[id]
			} else if segOf[id] != at {
				bad = append(bad, "topic split "+strings.Join(want.IDs, ","))
				break
			}
		}
		if at == -1 {
			continue
		}
		if used[at] {
			bad = append(bad, "two topics merged at "+strings.Join(want.IDs, ","))
		}
		used[at] = true
		if segs[at].Route != want.Route {
			bad = append(bad, fmt.Sprintf("route %s, want %s", segs[at].Route, want.Route))
		}
	}
	return bad
}

func TestDotBatchScenarios(t *testing.T) {
	if os.Getenv("DOTBATCH_EVAL") == "" {
		t.Skip("DOTBATCH_EVAL is not set")
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "dotfilter", "batch_scenarios.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set []batchCase
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	models := strings.Split(os.Getenv("DOTBATCH_EVAL_MODELS"), ",")
	if models[0] == "" {
		models = []string{"haiku", "luna", "deepseek", "sonnet"}
	}
	k := 1
	if n, err := strconv.Atoi(os.Getenv("DOTBATCH_EVAL_K")); err == nil && n > 1 {
		k = n
	}
	m := dotsignal.Machine{NoSubscription: true, AnyModel: true}
	var report strings.Builder
	for _, name := range models {
		model := dotBatchModels[name]
		type result struct {
			bad  []string
			cost float64
			ms   int64
		}
		res := make([]result, len(set)*k)
		var wg sync.WaitGroup
		slots := make(chan struct{}, 8)
		for i := range res {
			wg.Add(1)
			slots <- struct{}{}
			go func(i int) {
				defer func() { <-slots; wg.Done() }()
				c := set[i%len(set)]
				msgs, live := batchArgs(c)
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				defer cancel()
				a, err := dotsignal.JudgeBatch(ctx, m.Ask, model, false, dotFilterAbout, c.Chat, c.Context, msgs, c.Cases, live)
				r := result{cost: a.CostUSD, ms: a.Ms}
				if err != nil {
					r.bad = []string{"error: " + clipText(err.Error(), 120)}
				} else {
					r.bad = checkBatch(c, a.Segments)
				}
				res[i] = r
			}(i)
		}
		wg.Wait()
		byKind := map[string][2]int{}
		cost, total := 0.0, 0
		var ms []int64
		var misses []string
		for i, r := range res {
			c := set[i%len(set)]
			x := byKind[c.Kind]
			x[1]++
			if len(r.bad) == 0 {
				x[0]++
				total++
			} else if i < len(set) || k == 1 || true {
				misses = append(misses, fmt.Sprintf("  miss %-12s %-34s %s", c.Kind, c.Name, strings.Join(r.bad, "; ")))
			}
			byKind[c.Kind] = x
			cost += r.cost
			ms = append(ms, r.ms)
		}
		sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
		fmt.Fprintf(&report, "\n%s (%s, k=%d): right %d/%d, $%.5f per batch, median %dms\n", name, model, k, total, len(res), cost/float64(len(res)), ms[len(ms)/2])
		kinds := make([]string, 0, len(byKind))
		for kd := range byKind {
			kinds = append(kinds, kd)
		}
		sort.Strings(kinds)
		for _, kd := range kinds {
			fmt.Fprintf(&report, "  %-14s %d/%d\n", kd, byKind[kd][0], byKind[kd][1])
		}
		sort.Strings(misses)
		report.WriteString(strings.Join(misses, "\n") + "\n")
	}
	t.Log(report.String())
	if out := os.Getenv("DOTBATCH_EVAL_OUT"); out != "" {
		_ = os.WriteFile(out, []byte(report.String()), 0o600)
	}
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// batchArgs are the messages and the live sortings of a batch, as the hub gives them to the model.
func batchArgs(c batchCase) ([]dotsignal.BatchMessage, []dotsignal.Option) {
	msgs := make([]dotsignal.BatchMessage, len(c.Messages))
	for j, x := range c.Messages {
		text := x.Text
		if x.Media != "" {
			text = "[" + x.Media + "] " + text
		}
		msgs[j] = dotsignal.BatchMessage{ID: x.ID, At: x.At, Actor: x.Actor, Text: text}
	}
	var live []dotsignal.Option
	for _, l := range c.Live {
		live = append(live, dotsignal.Option{ID: l.ID, Title: l.About})
	}
	return msgs, live
}
