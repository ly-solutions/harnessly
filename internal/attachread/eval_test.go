package attachread

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAttachmentsEval measures the readers on the 30 synthetic attachments of evals/attachments: does the
// date of a screenshot, the words of a voice and an item of a pdf come out as text; what it costs; how long it takes.
// It runs only with ATTACHREAD_EVAL_DIR=evals/attachments and OPENROUTER_API_KEY in the environment
// (harnessly secret run --env OPENROUTER_API_KEY=openrouter-key -- go test ./internal/attachread -run Eval -v).
// ATTACHREAD_EVAL_MODELS lists the models to compare, each one reading everything it can (speech, pictures, scans, gists);
// without it the defaults run, with their fallbacks, as production does.
func TestAttachmentsEval(t *testing.T) {
	dir := os.Getenv("ATTACHREAD_EVAL_DIR")
	if dir == "" {
		t.Skip("ATTACHREAD_EVAL_DIR is not set")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var items []struct {
		ID          string     `json:"id"`
		Kind        string     `json:"kind"`
		File        string     `json:"file"`
		Gold        [][]string `json:"gold"`
		Mime        string     `json:"mime"`
		Seconds     int        `json:"seconds"`
		URL         string     `json:"url"`
		ExpectEmpty bool       `json:"expect_empty"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	arms := []string{""}
	if m := os.Getenv("ATTACHREAD_EVAL_MODELS"); m != "" {
		arms = strings.Split(m, ",")
	}
	only := os.Getenv("ATTACHREAD_EVAL_ONLY") // a kind: photo, voice, video, document, link
	type row struct {
		ID, Kind, Via, Status string
		OK                    bool
		Hit, Of               int
		Cost                  float64
		Ms                    int64
		Text                  string
	}
	for _, arm := range arms {
		e := &Engine{Dir: t.TempDir(), DailyUSD: 100, Parallel: 4}
		name := arm
		if arm == "" {
			name = "defaults"
		} else {
			e.Models = Models{Speech: arm, SpeechFallback: arm, Vision: arm, VisionFallback: arm, Text: arm}
		}
		rows := make([]row, len(items))
		var wg sync.WaitGroup
		for i := range items {
			it := items[i]
			if only != "" && it.Kind != only {
				continue
			}
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
				defer cancel()
				kind := map[string]Kind{"photo": Photo, "voice": Voice, "video": Video, "document": Document, "link": Link}[it.Kind]
				in := Item{Owner: "eval", Kind: kind, Name: filepath.Base(it.File), Mime: it.Mime, Seconds: it.Seconds, URL: it.URL}
				if it.File != "" {
					in.Path = filepath.Join(dir, it.File)
				}
				start := time.Now()
				r := e.Understand(ctx, in)
				hit, of := score(r.Text, it.Gold)
				ok := hit == of && of > 0
				if it.ExpectEmpty {
					ok = r.Status != OK || len([]rune(r.Text)) < 15
					hit, of = b2i(ok), 1
				}
				rows[i] = row{ID: it.ID, Kind: it.Kind, Via: r.Via, Status: r.Status, OK: ok, Hit: hit, Of: of, Cost: r.CostUSD,
					Ms: time.Since(start).Milliseconds(), Text: r.Text}
				if r.Status != OK {
					rows[i].Text = "[" + r.Status + ": " + r.Why + "]"
				}
			}(i)
		}
		wg.Wait()
		byKind := map[string][]row{}
		for _, r := range rows {
			if r.ID != "" {
				byKind[r.Kind] = append(byKind[r.Kind], r)
			}
		}
		var kinds []string
		for k := range byKind {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		t.Logf("=== arm %s", name)
		var total, totalCost float64
		var all int
		for _, k := range kinds {
			var pass, hit, of int
			var cost float64
			var ms []int64
			for _, r := range byKind[k] {
				if r.OK {
					pass++
				}
				hit, of, cost = hit+r.Hit, of+r.Of, cost+r.Cost
				ms = append(ms, r.Ms)
			}
			sort.Slice(ms, func(a, b int) bool { return ms[a] < ms[b] })
			t.Logf("%-9s items %2d  pass %2d  facts %2d/%2d  cost/item $%.5f  p50 %dms  max %dms", k, len(byKind[k]), pass, hit, of,
				cost/float64(len(byKind[k])), ms[len(ms)/2], ms[len(ms)-1])
			total += float64(pass)
			all += len(byKind[k])
			totalCost += cost
		}
		t.Logf("TOTAL %s: %.0f/%d pass, $%.4f for the set", name, total, all, totalCost)
		for _, r := range rows {
			if r.ID != "" && !r.OK {
				t.Logf("  MISS %-18s %s %s: %.200q", r.ID, r.Status, r.Via, r.Text)
			}
		}
		if os.Getenv("ATTACHREAD_EVAL_DUMP") != "" {
			for _, r := range rows {
				if r.ID != "" {
					t.Logf("  %-18s ok=%v $%.5f %dms %s: %.160q", r.ID, r.OK, r.Cost, r.Ms, r.Via, r.Text)
				}
			}
		}
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// norm lowers a text and drops what a model may write differently: ё, the spaces, the quotes.
func norm(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("ё", "е", " ", " ", " ", " ", "«", "", "»", "", "\"", "", "*", "", "–", "-", "—", "-").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// score counts the groups of gold of which one alternative is in the text.
func score(text string, gold [][]string) (hit, of int) {
	t := norm(text)
	for _, group := range gold {
		of++
		for _, alt := range group {
			if strings.Contains(t, norm(alt)) {
				hit++
				break
			}
		}
	}
	return hit, of
}

func TestScoreNormalizes(t *testing.T) {
	hit, of := score("Отчёт: срок 12 декабря", [][]string{{"отчет"}, {"12 декабря"}, {"пятниц"}})
	if hit != 2 || of != 3 {
		t.Fatalf("%d/%d", hit, of)
	}
	_ = fmt.Sprint()
}
