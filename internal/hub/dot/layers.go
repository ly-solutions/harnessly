package dot

import (
	"context"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

// The layers of a sorted message (dotreport.Layers) go where Metis keeps what it knows: the cases. A decision,
// a change, a risk or a fact becomes a dated line of its case's notes — the case's living description, its memory (the
// concept of cases) — and the case is touched, so the next message about it binds to it by meaning and the
// next sorting reads the line in the case card. Nothing of it needs a card in the feed: a state change changes what
// Metis knows and recommends, and the feed shows only what asks for the person's attention.

const (
	caseNotesMax   = 4000 // runes of a case's notes; the oldest lines go first
	maxLayerWrites = 6    // lines a report writes into cases
)

// layerLine is one line of a case's notes: «05.12 · решение: …».
func layerLine(it dotreport.Item, layer string, now time.Time) string {
	kind := strings.TrimSpace(it.Kind)
	if kind == "" {
		kind = layer
	}
	return now.In(mskZone).Format("02.01") + " · " + layerKindRu(kind) + ": " + clip(strings.Join(strings.Fields(it.Text), " "), 300)
}

var mskZone = time.FixedZone("MSK", 3*3600)

func layerKindRu(kind string) string {
	switch strings.ToLower(kind) {
	case "decision":
		return "решение"
	case "change":
		return "изменение"
	case "risk":
		return "риск"
	case "blocker":
		return "блокер"
	case "fact", "knowledge":
		return "факт"
	case "entity":
		return "сущность"
	case "relation":
		return "связь"
	case "preference":
		return "предпочтение"
	case "state":
		return "состояние"
	}
	return kind
}

// worthKeeping is an item Metis is sure of, that is new and that concerns the person.
func worthKeeping(it dotreport.Item) bool {
	return strings.TrimSpace(it.Text) != "" && strings.TrimSpace(it.Case) != "" && it.C() >= 0.6 && it.N() >= 0.3 && it.R() >= 0.3
}

// applyLayers writes the State and Knowledge of a report into their cases and gives the cases it touched.
func (s *Service) applyLayers(ctx context.Context, run WorkerRun, artifacts []map[string]any) map[string]bool {
	touched := map[string]bool{}
	l, ok := dotreport.ParseLayers(artifacts)
	if !ok || run.TriggerKind != TriggerDelta {
		return touched
	}
	now := s.d.Now()
	written := 0
	for _, layer := range []struct {
		name  string
		items []dotreport.Item
	}{{"state", l.State}, {"knowledge", l.Knowledge}} {
		for _, it := range layer.items {
			if written >= maxLayerWrites || !worthKeeping(it) {
				continue
			}
			id := s.layerCase(ctx, run, it.Case)
			if id == "" {
				continue
			}
			item, err := s.GetWatchItem(ctx, run.UserID, id)
			if err != nil {
				continue
			}
			line := layerLine(it, layer.name, now)
			_, body, _ := strings.Cut(line, ": ")
			if strings.Contains(item.Notes, body) {
				touched[id] = true
				continue
			}
			notes := trimNotes(strings.TrimSpace(item.Notes+"\n"+line), caseNotesMax)
			if _, err := s.UpdateWatchItem(ctx, run.UserID, id, WatchPatch{Notes: &notes}); err != nil {
				s.d.Log.Warn("dot layers: case not updated", "run", run.ID, "case", id, "error", err)
				continue
			}
			touched[id] = true
			written++
		}
	}
	return touched
}

// layerCase finds the case an item names: its id, or an active case of that title, or a new case of that title.
func (s *Service) layerCase(ctx context.Context, run WorkerRun, ref string) string {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "dw_") {
		if it, err := s.GetWatchItem(ctx, run.UserID, ref); err == nil && it.Kind == KindCase {
			return it.ID
		}
		return ""
	}
	title := clip(ref, 240)
	if title == "" {
		return ""
	}
	var id string
	_ = s.d.DB.QueryRow(ctx, `SELECT id FROM dot_watch_items WHERE user_id = ? AND kind = ? AND status IN (?, ?) AND LOWER(title) = LOWER(?)
		ORDER BY updated_at DESC LIMIT 1`, run.UserID, KindCase, StatusActive, StatusFired, title).Scan(&id)
	if id != "" {
		return id
	}
	it, err := s.CreateWatchItem(ctx, run.UserID, WatchItem{Kind: KindCase, Title: title, SourceKind: run.SourceKind})
	if err != nil {
		s.d.Log.Warn("dot layers: case not created", "run", run.ID, "error", err)
		return ""
	}
	return it.ID
}

// trimNotes keeps the notes within max runes, dropping the oldest dated lines first and keeping the description above
// them.
func trimNotes(notes string, max int) string {
	for len([]rune(notes)) > max {
		lines := strings.Split(notes, "\n")
		drop := -1
		for i, ln := range lines {
			if strings.Contains(ln, " · ") && i < len(lines)-1 {
				drop = i
				break
			}
		}
		if drop < 0 {
			r := []rune(notes)
			return string(r[len(r)-max:])
		}
		notes = strings.Join(append(lines[:drop:drop], lines[drop+1:]...), "\n")
	}
	return notes
}
