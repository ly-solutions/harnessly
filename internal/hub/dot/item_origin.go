package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

// An earlier message in a burst can be the source of a fact. Its author,
// timestamp and reference must travel together. The original worker still
// owns the lease and the list of cases it is allowed to change.
type itemOrigin struct {
	run   WorkerRun
	words string
}

func (s *Service) reportOrigins(ctx context.Context, run WorkerRun) func(dotreport.Item) itemOrigin {
	var head BusDeltaContext
	if run.TriggerKind != TriggerDelta || json.Unmarshal([]byte(run.PromptContext), &head) != nil || len(head.Batch) == 0 {
		origin := itemOrigin{run: run, words: s.runEvidence(ctx, run)}
		return func(dotreport.Item) itemOrigin { return origin }
	}
	var available []itemOrigin
	for _, ev := range append([]BusDeltaContext{head}, head.Batch...) {
		if ev.EventID == "" || ev.Source != head.Source || ev.MachineID != head.MachineID ||
			ev.Connection != head.Connection || ev.Thread == "" || ev.Thread != head.Thread || ev.Type != head.Type {
			continue
		}
		if _, err := time.Parse(time.RFC3339, ev.At); err != nil {
			continue
		}
		ev.Batch = nil
		raw, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		single := run
		single.PromptContext = string(raw)
		single.SourceKind = SourceExternal
		if ev.Mine {
			single.SourceKind = SourceOwn
		}
		if body := normalizeEvidence(s.runText(ctx, single)); body != "" {
			available = append(available, itemOrigin{run: single, words: body})
		}
	}
	return func(it dotreport.Item) itemOrigin {
		// With no unique quote, only a separately verified read of this run
		// can support the claim. Never match across message boundaries.
		none := itemOrigin{run: run}
		quote := normalizeEvidence(it.Quote)
		if quote == "" || it.EvidenceRef != "" {
			return none
		}
		found := none
		for _, src := range available {
			if strings.Contains(src.words, quote) {
				if found.words != "" {
					return none
				}
				found = src
			}
		}
		return found
	}
}

func (o itemOrigin) source(it dotreport.Item, proof string) (string, string) {
	src, ref := markSourceOf(o.run)
	if o.run.TriggerKind != TriggerDelta {
		src = firstNonEmpty(it.Source, src)
	} else if proof != "" {
		src, ref = "read", proof
	}
	return src, ref
}
