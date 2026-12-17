package dot

import (
	"sort"
	"strings"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// BatchCoverage separates missing message IDs from a failed response.
// A reporting window may contain only part of a batch. Only a fully
// observed batch can count towards MissingAll or MissingSome.
type BatchCoverage struct {
	Input       string `json:"input"`
	Size        string `json:"size"`
	Batches     int    `json:"batches"`
	Complete    int    `json:"complete"`
	Events      int    `json:"events"`
	MissingIDs  int    `json:"missingIds"`
	MissingSome int    `json:"missingSome"`
	MissingAll  int    `json:"missingAll"`
	Unjudged    int    `json:"unjudged"`
}

type observedBatch struct {
	input                         string
	size, seen, missing, unjudged int
}

func batchInput(v FilterVerdict) string {
	switch {
	case v.Via == "openrouter-batch" && v.Read == "bus":
		return "async_journal"
	case v.Read == "bus":
		return "journal"
	case v.Read == "targeted_chat":
		return "targeted_chat"
	case v.Read == "chat":
		return "chat"
	case v.Read == "facts":
		return "facts"
	}
	return "unknown"
}

func observeBatch(all map[string]*observedBatch, v FilterVerdict) {
	input := batchInput(v)
	b := all[v.BatchID]
	if b == nil {
		b = &observedBatch{input: input, size: v.Size}
		all[v.BatchID] = b
	}
	if b.input != input {
		b.input = "unknown"
	}
	if b.size != v.Size {
		b.size = 0
	}
	b.seen++
	reason := v.unjudgedReason()
	if reason != "" {
		b.unjudged++
	}
	if reason == dotsignal.OmittedMessage || reason == "legacy_missing_id" {
		b.missing++
	}
}

// BatchResult follows each admitted event to its own stored receipt. Two
// events can update one card. A hold can still produce a later decision.
// The legacy Cards counter uses a chat match and has a different meaning.
type BatchResult struct {
	Input          string         `json:"input"`
	Reason         string         `json:"reason"`
	Passed         int            `json:"passed"`
	Quiet          int            `json:"quiet"`
	Card           int            `json:"card"`
	Hidden         int            `json:"hidden"`
	Hold           int            `json:"hold"`
	Pending        int            `json:"pending"`
	Failed         int            `json:"failed"`
	Attention      int            `json:"attention"`
	Skipped        int            `json:"skipped"`
	Unknown        int            `json:"unknown"`
	ScopedQueue    bool           `json:"scopedQueue"`
	SkipReasons    map[string]int `json:"skipReasons,omitempty"`
	SharedReceipts map[string]int `json:"sharedReceipts,omitempty"`
	OtherCase      int            `json:"otherCase"`
}

func observeBatchResult(all map[string]*BatchResult, v FilterVerdict, status, receipt string, cardHidden int) *BatchResult {
	if !v.Passed {
		return nil
	}
	why := v.unjudgedReason()
	if why == "" {
		why = "scored"
	}
	input := batchInput(v)
	key := input + "/" + why
	if v.ScopedQueue {
		key += "/scoped"
	}
	row := all[key]
	if row == nil {
		row = &BatchResult{Input: input, Reason: why, ScopedQueue: v.ScopedQueue}
		all[key] = row
	}
	row.Passed++
	switch status {
	case RunDone:
		switch {
		case receipt == "quiet":
			row.Quiet++
		case receipt == "hold":
			row.Hold++
		case cardHidden == 0:
			row.Card++
		case cardHidden == 1:
			row.Hidden++
		default:
			row.Unknown++
		}
	case RunFailed:
		row.Failed++
	case "attention":
		row.Attention++
	case RunQueued, RunRunning, "applying":
		row.Pending++
	case RunSkipped:
		row.Skipped++
	default:
		row.Unknown++
	}
	return row
}

// Keep IDs in memory just for this user's query. A shared receipt means
// the leader completed, never that a particular member was understood.
type queueTrace struct {
	batch, watch, status, outcome, skip string
	segment, hidden                     int
	counts                              *BatchResult
}

func summarizeSharedReceipts(traces map[string]queueTrace) {
	for _, current := range traces {
		c := current.counts
		if c == nil || current.status != RunSkipped {
			continue
		}
		if c.SkipReasons == nil {
			c.SkipReasons = map[string]int{}
		}
		if current.skip != "coalesced" {
			kind := "other"
			switch {
			case strings.HasPrefix(current.skip, "case_answered:"):
				kind = "answered"
			case strings.HasPrefix(current.skip, "case_alert") || strings.HasPrefix(current.skip, "alert_"):
				kind = "alert"
			case current.skip == filterSkipReason:
				kind = "filter"
			case current.skip == "stale_delta":
				kind = "stale"
			case current.skip == "paused_by_user":
				kind = "paused"
			}
			c.SkipReasons[kind]++
			continue
		}
		next, ok := current.next(traces)
		switch {
		case !ok:
			c.SkipReasons["unresolved"]++
		case next.batch == "":
			c.SkipReasons["other_path"]++
		case next.batch != current.batch:
			c.SkipReasons["other_batch"]++
		case current.segment == 0 || next.segment == 0:
			c.SkipReasons["unknown_segment"]++
		case current.segment != next.segment:
			c.SkipReasons["other_segment"]++
		default:
			c.SkipReasons["same_segment"]++
		}
		if ok && current.watch != "" && next.watch != "" && current.watch != next.watch {
			c.OtherCase++
		}
		if c.SharedReceipts == nil {
			c.SharedReceipts = map[string]int{}
		}
		c.SharedReceipts[current.leaderResult(traces)]++
	}
}

func (item queueTrace) next(traces map[string]queueTrace) (queueTrace, bool) {
	id, link := strings.CutPrefix(item.outcome, "coalesced:")
	next, found := traces[id]
	return next, link && found && id != ""
}

func (item queueTrace) leaderResult(traces map[string]queueTrace) string {
	// Older queues could merge the head of a group into another group.
	// A broken link, a loop or a leader outside this window stays unknown.
	for range chatCoalesceMax {
		next, ok := item.next(traces)
		if !ok {
			return "unknown"
		}
		if next.status == RunSkipped && next.skip == "coalesced" {
			item = next
			continue
		}
		switch next.status {
		case RunDone:
			switch {
			case next.outcome == "quiet" || next.outcome == "hold":
				return next.outcome
			case next.hidden == 0:
				return "card"
			case next.hidden == 1:
				return "hidden"
			}
		case RunQueued, RunRunning, "applying":
			return "pending"
		case RunSkipped, RunFailed, "attention":
			return next.status
		}
		return "unknown"
	}
	return "unknown"
}

func summarizeBatches(all map[string]*observedBatch) []BatchCoverage {
	type key struct{ input, size string }
	parts := map[key]*BatchCoverage{}
	for _, b := range all {
		size := "unknown"
		switch {
		case b.size == 1:
			size = "01"
		case b.size >= 2 && b.size <= 5:
			size = "02-05"
		case b.size >= 6 && b.size <= 12:
			size = "06-12"
		case b.size >= 13 && b.size <= 20:
			size = "13-20"
		case b.size >= 21 && b.size <= 40:
			size = "21-40"
		case b.size > 40:
			size = "41+"
		}
		k := key{b.input, size}
		a := parts[k]
		if a == nil {
			a = &BatchCoverage{Input: b.input, Size: size}
			parts[k] = a
		}
		a.Batches++
		a.Events += b.seen
		a.MissingIDs += b.missing
		a.Unjudged += b.unjudged
		if b.size == b.seen {
			a.Complete++
			switch {
			case b.missing == b.size:
				a.MissingAll++
			case b.missing > 0:
				a.MissingSome++
			}
		}
	}
	var rows []BatchCoverage
	for _, a := range parts {
		rows = append(rows, *a)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Input != rows[j].Input {
			return rows[i].Input < rows[j].Input
		}
		return rows[i].Size < rows[j].Size
	})
	return rows
}
