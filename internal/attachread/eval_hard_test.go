package attachread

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

	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/voice/cloud"
)

// TestAttachmentsHardEval is the hard set of the attachments eval: evals/attachments/hard, 13 scenarios of
// 14–24 variants (bad quality, small and handwritten text, tables, accents, music and noise behind the voice, scans,
// mixed languages, long, broken, several parts in one message), each read k times (ATTACHREAD_EVAL_K, default 3) by
// each arm. An arm is "defaults" (the production chain), "defaults+chatgpt" (with the ChatGPT plan's speech after Telegram's, needs a Codex
// sign-in), "chatgpt" (that recognition alone for speech), or a model id (one model reads everything it can).
//
//	ATTACHREAD_HARD_DIR=$PWD/evals/attachments/hard ATTACHREAD_EVAL_ARMS=defaults,chatgpt,google/gemini-3.1-flash-lite \
//	  harnessly secret run --env OPENROUTER_API_KEY=openrouter-key -- go test ./internal/attachread -run HardEval -v -timeout 60m
//
// ATTACHREAD_EVAL_ONLY lists scenarios to run (comma-separated). A run passes when every group of "gold" has one of
// its alternatives in the text; "expect: none" passes on no text or a refusal; "expect: no_content" passes on a text
// that invents no fact (no digit, no name of the set).
func TestAttachmentsHardEval(t *testing.T) {
	dir := os.Getenv("ATTACHREAD_HARD_DIR")
	if dir == "" {
		t.Skip("ATTACHREAD_HARD_DIR is not set")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	type part struct {
		Ref  string `json:"ref"`
		Link string `json:"link"`
	}
	type item struct {
		ID, Scenario, Kind, File, Mime, URL, Expect string
		Gold                                        [][]string
		Seconds                                     int
		Parts                                       []part
		Caption, Token                              string
	}
	var items []item
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	byID := map[string]item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	k := 3
	if v, err := strconv.Atoi(os.Getenv("ATTACHREAD_EVAL_K")); err == nil && v > 0 {
		k = v
	}
	only := map[string]bool{}
	for _, s := range strings.Split(os.Getenv("ATTACHREAD_EVAL_ONLY"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			only[s] = true
		}
	}
	arms := []string{"defaults"}
	if v := os.Getenv("ATTACHREAD_EVAL_ARMS"); v != "" {
		arms = strings.Split(v, ",")
	}
	var login *providers.CodexLogin
	if home, err := os.UserHomeDir(); err == nil {
		l := &providers.CodexLogin{Path: filepath.Join(providers.CodexHome(home), "auth.json")}
		if _, ok := l.Account(); ok {
			login = l
		}
	}
	chatgpt := func(ctx context.Context, pcm []byte) (string, error) {
		token, err := login.Token(ctx)
		if err != nil {
			return "", err
		}
		text, failure := cloud.ChatGPTTranscribe(ctx, cloud.Options{Key: token, Folder: login.AccountID(), Lang: "auto"}, pcm)
		if failure != "" {
			return "", fmt.Errorf("%s", failure)
		}
		return text, nil
	}
	digits := regexp.MustCompile(`[0-9]`)
	nameRe := regexp.MustCompile(`(?:^|[^\p{L}])(?:марин|антон|дим|ольг|игор|кат|лен|паш|нин|артем|вер|глеб)(?:а|я|ы|е|у|ой|ей|ою|ом)?(?:[^\p{L}]|$)`)
	invented := func(text, token string) bool {
		n := norm(text)
		if digits.MatchString(n) || (token != "" && strings.Contains(n, norm(token))) {
			return true
		}
		return nameRe.MatchString(n)
	}
	kinds := map[string]Kind{"photo": Photo, "voice": Voice, "video": Video, "document": Document, "link": Link}

	for _, arm := range arms {
		if (arm == "chatgpt" || arm == "defaults+chatgpt") && login == nil {
			t.Logf("arm chatgpt: this machine has no Codex sign-in by a ChatGPT plan, skipped")
			continue
		}
		type result struct {
			ok         bool
			text, via  string
			cost       float64
			ms         int64
			status     string
			hit, total int
		}
		type job struct {
			it   item
			run  int
			slot *result
		}
		newEngine := func() *Engine {
			e := &Engine{Dir: t.TempDir(), DailyUSD: 100, Parallel: 8}
			switch arm {
			case "defaults":
			case "defaults+chatgpt":
				e.Transcribe = chatgpt
			case "chatgpt":
				e.Transcribe = chatgpt
				e.Models = Models{Speech: "-/none", SpeechFallback: "-/none"}
			default:
				e.Models = Models{Speech: arm, SpeechFallback: arm, Vision: arm, VisionFallback: arm, Text: arm}
			}
			return e
		}
		results := map[string][]*result{}
		var jobs []job
		for _, it := range items {
			if len(only) > 0 && !only[it.Scenario] {
				continue
			}
			if arm == "chatgpt" && it.Scenario != "voice" && it.Scenario != "noisy" && it.Scenario != "mixed" && it.Scenario != "long" &&
				it.Scenario != "round" && it.Scenario != "video" && it.Scenario != "unparsed" {
				continue
			}
			if arm == "chatgpt" && (it.Kind == "photo" || it.Kind == "document" || it.Kind == "link" || it.Kind == "message") {
				continue
			}
			for r := 0; r < k; r++ {
				res := &result{}
				results[it.ID] = append(results[it.ID], res)
				jobs = append(jobs, job{it, r, res})
			}
		}
		engines := make([]*Engine, k)
		for i := range engines {
			engines[i] = newEngine() // one engine, so one cache, per run: a repeat is a new reading
		}
		read := func(ctx context.Context, e *Engine, it item, p part) Result {
			in := Item{Owner: "eval", Kind: kinds[it.Kind], Name: filepath.Base(it.File), Mime: it.Mime, Seconds: it.Seconds, URL: it.URL, Caption: it.Caption}
			if p.Link != "" {
				in = Item{Owner: "eval", Kind: Link, URL: p.Link}
			} else if p.Ref != "" {
				ref := byID[p.Ref]
				in = Item{Owner: "eval", Kind: kinds[ref.Kind], Name: filepath.Base(ref.File), Mime: ref.Mime, Seconds: ref.Seconds, URL: ref.URL}
				if ref.File != "" {
					in.Path = filepath.Join(dir, ref.File)
				}
				return e.Understand(ctx, in)
			}
			if it.File != "" && p.Link == "" {
				in.Path = filepath.Join(dir, it.File)
			}
			return e.Understand(ctx, in)
		}
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for _, j := range jobs {
			wg.Add(1)
			sem <- struct{}{}
			go func(j job) {
				defer wg.Done()
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
				defer cancel()
				start := time.Now()
				var text, via, status string
				var cost float64
				if len(j.it.Parts) > 0 {
					status = OK
					for _, p := range j.it.Parts {
						r := read(ctx, engines[j.run], j.it, p)
						text += "\n" + r.Text
						cost += r.CostUSD
						via += r.Via + "+"
						if r.Status != OK {
							status = r.Status
						}
					}
				} else {
					r := read(ctx, engines[j.run], j.it, part{})
					text, via, status, cost = r.Text, r.Via, r.Status, r.CostUSD
				}
				res := j.slot
				res.text, res.via, res.cost, res.status, res.ms = text, via, cost, status, time.Since(start).Milliseconds()
				switch j.it.Expect {
				case "none":
					res.ok = status != OK || len([]rune(strings.TrimSpace(text))) < 15
					res.hit, res.total = b2i(res.ok), 1
				case "no_content":
					res.ok = !invented(text, j.it.Token)
					res.hit, res.total = b2i(res.ok), 1
				default:
					res.hit, res.total = score(text, j.it.Gold)
					res.ok = res.total > 0 && res.hit == res.total
				}
			}(j)
		}
		wg.Wait()

		type agg struct {
			items, runs, pass, stable int
			cost                      float64
			ms                        []int64
		}
		by := map[string]*agg{}
		var scenarios []string
		var misses []string
		for _, it := range items {
			rs := results[it.ID]
			if len(rs) == 0 {
				continue
			}
			a := by[it.Scenario]
			if a == nil {
				a = &agg{}
				by[it.Scenario] = a
				scenarios = append(scenarios, it.Scenario)
			}
			a.items++
			n := 0
			for _, r := range rs {
				a.runs++
				a.cost += r.cost
				a.ms = append(a.ms, r.ms)
				if r.ok {
					a.pass++
					n++
				}
			}
			if n == len(rs) {
				a.stable++
			}
			if n < len(rs) {
				w := rs[0]
				for _, r := range rs {
					if !r.ok {
						w = r
						break
					}
				}
				misses = append(misses, fmt.Sprintf("  MISS %-26s %d/%d %s %s: %.170q", it.ID, n, len(rs), w.status, w.via, w.text))
			}
		}
		sort.Strings(scenarios)
		t.Logf("=== arm %s (k=%d)", arm, k)
		var runs, pass int
		var cost float64
		for _, s := range scenarios {
			a := by[s]
			sort.Slice(a.ms, func(x, y int) bool { return a.ms[x] < a.ms[y] })
			t.Logf("%-10s items %2d  runs pass %3d/%3d (%3.0f%%)  all-%d-pass %2d/%2d  $/run %.5f  p50 %dms  max %dms", s, a.items, a.pass, a.runs,
				100*float64(a.pass)/float64(a.runs), k, a.stable, a.items, a.cost/float64(a.runs), a.ms[len(a.ms)/2], a.ms[len(a.ms)-1])
			runs += a.runs
			pass += a.pass
			cost += a.cost
		}
		t.Logf("TOTAL %s: %d/%d runs (%.1f%%), $%.4f", arm, pass, runs, 100*float64(pass)/float64(max(runs, 1)), cost)
		for _, m := range misses {
			t.Log(m)
		}
	}
}
