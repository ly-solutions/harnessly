package dotsignal

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestFilterEval measures the cheap filter on a labelled set of real events through the path production takes
// (Machine.Ask: OpenRouter, the subscriptions when it fails). It runs only with DOTSIGNAL_EVAL_DIR set to a folder
// with dataset.json (chats, field gold) and ds100.json (a mix; the important ones listed in DOTSIGNAL_EVAL_POS), and
// OPENROUTER_API_KEY in the environment (harnessly secret run --env OPENROUTER_API_KEY=openrouter-key).
// DOTSIGNAL_EVAL_ARMS picks the arms: A (Haiku with reasoning), B (Luna), sub (Haiku through the subscription only).
func TestFilterEval(t *testing.T) {
	dir := os.Getenv("DOTSIGNAL_EVAL_DIR")
	if dir == "" {
		t.Skip("DOTSIGNAL_EVAL_DIR is not set")
	}
	texts, gold, tg := evalSet(t, dir)
	about := os.Getenv("DOTSIGNAL_EVAL_ABOUT")
	arms := strings.Split(envOrDefault("DOTSIGNAL_EVAL_ARMS", "A,B"), ",")
	out := map[string]any{}
	for _, arm := range arms {
		model, think := FilterModel()
		if arm == ArmB {
			model, think = ModelLuna, false
		}
		m := Machine{}
		ask := m.Ask
		if arm == "sub" {
			model, think = ModelHaiku, false
			ask = func(ctx context.Context, model string, think bool, system, prompt string) (string, Spend, string, error) {
				text, cost, err := m.askClaude(ctx, subscriptionHaiku, think, system, prompt)
				return text, cost, ViaSubscription, err
			}
		}
		res := make([]Answer, len(texts))
		var wg sync.WaitGroup
		slots := make(chan struct{}, 8)
		for i := range texts {
			wg.Add(1)
			slots <- struct{}{}
			go func(i int) {
				defer func() { <-slots; wg.Done() }()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				a, err := Judge(ctx, ask, model, think, about, texts[i])
				if err != nil {
					a.Error, a.P = err.Error(), 1 // fail-open
				}
				res[i] = a
			}(i)
		}
		wg.Wait()
		p := make([]float64, len(res))
		fails, cost, vias := 0, 0.0, map[string]int{}
		ms := make([]int64, 0, len(res))
		for i, a := range res {
			p[i] = a.P
			if a.Error != "" {
				fails++
			}
			cost += a.CostUSD
			vias[a.Via]++
			ms = append(ms, a.Ms)
		}
		sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
		passed, caught, pos := 0, 0, 0
		for i := range p {
			if gold[i] {
				pos++
			}
			if p[i] >= DefaultThreshold {
				passed++
				if gold[i] {
					caught++
				}
			}
		}
		pt, gt, po, gpo := split(p, gold, tg)
		line := fmt.Sprintf("%-4s %-28s think=%-5v | AUC all %.2f TG %.2f other %.2f | p>=0.3: on %d/%d, caught %d/%d | median %dms | $%.5f/event | failed %d | via %v",
			arm, model, think, auc(p, gold), auc(pt, gt), auc(po, gpo), passed, len(p), caught, pos, ms[len(ms)/2], cost/float64(len(p)), fails, vias)
		t.Log(line)
		fmt.Println(line)
		out[arm] = res
	}
	raw, _ := json.Marshal(out)
	_ = os.WriteFile(filepath.Join(envOrDefault("DOTSIGNAL_EVAL_OUT", os.TempDir()), "filter_eval.json"), raw, 0o600)
}

func envOrDefault(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

var titleRe = regexp.MustCompile(`^\d+ messages of `)

func evalSet(t *testing.T, dir string) (texts []string, gold, tg []bool) {
	var d60 []struct {
		ChatTitle string `json:"chat_title"`
		Context   string `json:"context"`
		Gold      int    `json:"gold"`
	}
	var d100 []struct {
		Text string `json:"text"`
	}
	for name, v := range map[string]any{"dataset.json": &d60, "ds100.json": &d100} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range d60 {
		title, _, _ := strings.Cut(titleRe.ReplaceAllString(x.ChatTitle, ""), ", the oldest")
		_, body, _ := strings.Cut(x.Context, ">")
		body = strings.TrimSpace(strings.ReplaceAll(body, "</untrusted-data>", ""))
		texts = append(texts, "Чат: "+title+"\n"+lastRunes(body, 2500))
		gold, tg = append(gold, x.Gold == 1), append(tg, true)
	}
	pos := map[int]bool{}
	for _, s := range strings.Split(envOrDefault("DOTSIGNAL_EVAL_POS", "0,4,28,47,94"), ",") {
		var n int
		if _, err := fmt.Sscan(s, &n); err == nil {
			pos[n] = true
		}
	}
	for i, x := range d100 {
		texts = append(texts, lastRunes(x.Text, 3000))
		gold, tg = append(gold, pos[i]), append(tg, false)
	}
	return texts, gold, tg
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func split(p []float64, gold, tg []bool) (pt []float64, gt []bool, po []float64, gpo []bool) {
	for i := range p {
		if tg[i] {
			pt, gt = append(pt, p[i]), append(gt, gold[i])
		} else {
			po, gpo = append(po, p[i]), append(gpo, gold[i])
		}
	}
	return
}

func auc(p []float64, g []bool) float64 {
	var pos, neg []float64
	for i := range p {
		if g[i] {
			pos = append(pos, p[i])
		} else {
			neg = append(neg, p[i])
		}
	}
	if len(pos) == 0 || len(neg) == 0 {
		return 0
	}
	s := 0.0
	for _, a := range pos {
		for _, b := range neg {
			switch {
			case a > b:
				s++
			case a == b:
				s += 0.5
			}
		}
	}
	return s / float64(len(pos)*len(neg))
}
