package dot

// Keep the original order of execution and the original budget. For a live
// replay, take the chronological prefix. The synthetic day contains 216
// repetitions of eight phrases in three bursts. A prefix spends almost all
// the budget on chatter before rare sources have a turn. Reserve one slot
// per distinct source/type/text first, without consulting the answer key.
func (r *Replay) planWorkers() {
	var allowed []int
	for i, e := range r.Events {
		if e.Filter == "passed" {
			allowed = append(allowed, i)
		}
	}
	capacity := min(replayWorkers(r.Model), len(allowed))
	if capacity == 0 {
		return
	}
	r.Status = RunQueued
	if r.Dataset == replayDataset && len(allowed) > capacity {
		var distinct, rest []int
		type template struct{ source, kind, text string }
		seen := map[template]bool{}
		for _, i := range allowed {
			e := r.Events[i].Event
			key := template{e.Source, e.Type, firstNonEmpty(e.Facts["text"], e.Facts["summary"])}
			if seen[key] {
				rest = append(rest, i)
				continue
			}
			seen[key] = true
			distinct = append(distinct, i)
		}
		if len(distinct) <= capacity {
			allowed = append(distinct, spreadAcrossDay(rest, capacity-len(distinct))...)
		} else {
			allowed = spreadAcrossDay(distinct, capacity)
		}
	} else {
		allowed = allowed[:capacity]
	}
	for _, i := range allowed {
		r.Events[i].Status = RunQueued
	}
	for i := range r.Events {
		if r.Events[i].Filter == "passed" && r.Events[i].Status == RunSkipped {
			r.Events[i].Note = "Лимит запусков модели для прогона"
		}
	}
}

func spreadAcrossDay(items []int, n int) []int {
	selected := make([]int, 0, n)
	for i := range n {
		selected = append(selected, items[(2*i+1)*len(items)/(2*n)])
	}
	return selected
}
