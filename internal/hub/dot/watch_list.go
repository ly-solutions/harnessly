package dot

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The list of what is on watch in a worker's prompt. It is a reference: a run on an event gets what the event may be
// about and what is alive now, not every alarm that passed long ago; a run that answers the person gets more.
const (
	watchListEvent = 8
	watchListWide  = 25
	watchListSoon  = 48 * time.Hour
)

// The ranks of an item in the list, the nearest to the run first.
const (
	watchRelated = iota // the event names it, or the run is about it
	watchSoon           // its alarm rings soon
	watchMoving         // something happened to it lately
	watchRest           // overdue long ago, or lying still
)

// watchRanks ranks the items of a person for a run.
func watchRanks(run WorkerRun, items []WatchItem, now time.Time) map[string]int {
	ranks := make(map[string]int, len(items))
	for _, it := range items {
		wake := time.UnixMilli(it.WakeAt)
		switch {
		case run.WatchItemID != "" && (it.ID == run.WatchItemID || it.ParentID == run.WatchItemID):
			ranks[it.ID] = watchRelated
		case it.WakeAt > 0 && !wake.Before(now) && wake.Sub(now) <= watchListSoon:
			ranks[it.ID] = watchSoon
		case now.Sub(time.UnixMilli(it.UpdatedAt)) <= caseActiveWindow:
			ranks[it.ID] = watchMoving
		default:
			ranks[it.ID] = watchRest
		}
	}
	if ev, ok := caseEventOf(run); ok {
		for _, h := range matchCases(ev, items) {
			ranks[h.item.ID] = watchRelated
		}
	}
	return ranks
}

// formatActiveWatchList is what is on watch for a worker's prompt, bounded by what matters to the run; it says how many
// were left out and where to read them.
func (s *Service) formatActiveWatchList(run WorkerRun) string {
	if run.UserID == "" || s.d.DB == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	all, err := s.ListWatchItems(ctx, run.UserID)
	if err != nil {
		return "На контроле сейчас пусто."
	}
	items := slices.DeleteFunc(all, func(it WatchItem) bool { return it.Status != StatusActive && it.Status != StatusFired })
	if len(items) == 0 {
		return "На контроле сейчас пусто."
	}
	return renderWatchList(run, items, s.d.Now())
}

func renderWatchList(run WorkerRun, items []WatchItem, now time.Time) string {
	limit, floor := watchListWide, watchRest
	if run.TriggerKind == TriggerDelta || run.TriggerKind == TriggerWake {
		limit, floor = watchListEvent, watchMoving
	}
	ranks := watchRanks(run, items, now)
	byID := map[string]bool{}
	for _, it := range items {
		byID[it.ID] = true
	}
	type group struct {
		root     WatchItem
		children []WatchItem
		rank     int
	}
	var groups []*group
	of := map[string]*group{}
	for _, it := range items {
		if it.ParentID == "" || !byID[it.ParentID] {
			g := &group{root: it, rank: ranks[it.ID]}
			of[it.ID] = g
			groups = append(groups, g)
		}
	}
	for _, it := range items {
		if g := of[it.ParentID]; g != nil && it.ID != g.root.ID {
			g.children = append(g.children, it)
			g.rank = min(g.rank, ranks[it.ID])
		}
	}
	// Stable: within a rank the items keep the order of ListWatchItems, the nearest alarm first.
	slices.SortStableFunc(groups, func(a, b *group) int { return a.rank - b.rank })

	var sb strings.Builder
	shown := 0
	write := func(prefix string, it WatchItem) {
		fmt.Fprintf(&sb, "%s[%s] %s: %s", prefix, it.ID, it.Kind, it.Title)
		if it.ExternalRef != "" {
			fmt.Fprintf(&sb, " (ref: %s)", it.ExternalRef)
		}
		if it.WakeAt > 0 {
			fmt.Fprintf(&sb, " (будильник: %s)", time.UnixMilli(it.WakeAt).UTC().Format(time.RFC3339))
		}
		sb.WriteString("\n")
		shown++
	}
	for _, g := range groups {
		if g.rank > floor || shown >= limit {
			break
		}
		write("- ", g.root)
		slices.SortStableFunc(g.children, func(a, b WatchItem) int { return ranks[a.ID] - ranks[b.ID] })
		for _, ch := range g.children {
			if ranks[ch.ID] > floor || shown >= limit {
				break
			}
			write("  └─ ", ch)
		}
	}
	left := len(items) - shown
	if shown == 0 {
		return fmt.Sprintf("Сейчас на контроле (watch_items): к этому событию ничего близкого, не показано %d (все: harnessly dot case list).", left)
	}
	if left > 0 {
		fmt.Fprintf(&sb, "Не показано ещё %d: к этому запуску они не относятся (все: harnessly dot case list).\n", left)
	}
	return "Сейчас на контроле (watch_items):\n" + strings.TrimRight(sb.String(), "\n")
}
