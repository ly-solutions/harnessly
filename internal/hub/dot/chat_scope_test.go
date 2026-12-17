package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func admittedChats(t *testing.T, s *Service, parts []int, words ...string) []WorkerRun {
	t.Helper()
	ctx := context.Background()
	var items []batchItem
	var response batchAnswer
	response.Read = "targeted_chat"
	for i, body := range words {
		id := fmt.Sprintf("-1001:%d", i+1)
		e := BusDeltaContext{Type: "chat.message", EventID: "fixture-" + id, Source: "telegram-account", Connection: "tg-1", MachineID: "m1",
			Thread: "tg:-1001", Ext: id, At: s.d.Now().Format(time.RFC3339), Facts: map[string]string{"chat": "group", "text": body}}
		raw, _ := json.Marshal(e)
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "input-"+id, "", string(raw))
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, batchItem{run: r, e: e})
		n := parts[i]
		if n == len(response.Segments) {
			response.Segments = append(response.Segments, dotsignal.Segment{P: .9, Route: dotsignal.RouteNew})
		}
		response.Segments[n].IDs = append(response.Segments[n].IDs, id)
		if body == "" {
			response.Segments[n].Fallback = dotsignal.MissingInput
		}
	}
	out := s.applyBatch(ctx, items, FilterConfig{Threshold: .3}, "example", response, "")
	if len(out) != len(items) {
		t.Fatal("lost filter admission", len(out))
	}
	return out
}

func TestV14QueueSeparatesTopicsThroughDispatchAndReport(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	first, second := newCase(t, s, "Mobile"), newCase(t, s, "Contract")
	for i, c := range []Case{first, second} {
		if _, err := s.AddCaseKeys(ctx, "u1", c.ID, []CaseKey{{Kind: KeyIssue, Value: fmt.Sprintf("APP-%d", 71+i)}}); err != nil {
			t.Fatal(err)
		}
	}
	in := admittedChats(t, s, []int{0, 1}, "APP-71 готов", "APP-72 нужна проверка")
	if in[0].WatchItemID != first.ID || in[1].WatchItemID != second.ID {
		t.Fatal("separate cases not bound")
	}
	finished := map[string]bool{}
	for range 2 {
		*now = now.Add(time.Minute)
		from := len(links.ops)
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		for i := from; i < len(links.ops); i++ {
			if links.ops[i] != opConversationsStart && links.ops[i] != hubproto.OpConversationsStartReadOnly {
				continue
			}
			call := links.calls[i]
			id := call["runId"].(string)
			if finished[id] {
				t.Fatal("duplicate dispatch")
			}
			rep := WorkerReport{RunID: id, ResultToken: call["resultToken"].(string), Quiet: true, Body: "Проверено", RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Attention: &dotreport.Attention{Importance: 1, Scores: conf(.9)}})}}
			if _, err := s.HandleReport(ctx, rep); err != nil {
				t.Fatal(err)
			}
			finished[id] = true
		}
	}
	for _, r := range in {
		var phase, outcome, watch string
		if err := s.d.DB.QueryRow(ctx, `SELECT status,COALESCE(report_outcome,''),watch_item_id FROM dot_worker_runs WHERE id=?`, r.ID).Scan(&phase, &outcome, &watch); err != nil {
			t.Fatal(err)
		}
		if !finished[r.ID] || phase != RunDone || outcome != "quiet" || watch != r.WatchItemID {
			t.Fatalf("missing own result or binding: %s %s", phase, outcome)
		}
	}
}

func TestV14QueueKeepsConditionsAndObjectIdentity(t *testing.T) {
	for _, tt := range []struct {
		name, a, b   string
		split, guard bool
	}{
		{"different segments", "Первое сообщение", "Второе сообщение", true, false},
		{"fallback", "", "Обычный разговор", true, false},
		{"same segment different issues", "APP-71", "APP-72", false, false},
		{"similar links", "https://desk.example.org/teams/4/conversations/12", "https://desk.example.org/teams/4/conversations/120", false, false},
		{"condition first", "APP-71 только если не ответили", "APP-71 записал", false, true},
		{"condition last", "APP-71 записал", "APP-71 only if nobody replied", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _, _, _ := setupDot(t)
			part := 0
			if tt.split {
				part = 1
			}
			queued := admittedChats(t, s, []int{0, part}, tt.a, tt.b)
			ctx := context.Background()
			got := s.coalesceChatQueued(ctx, queued)
			if len(got) != 2 {
				t.Fatal("shared a decision", len(got))
			}
			conditions := 0
			for _, r := range got {
				if s.conditionRef(ctx, r) != "" {
					conditions++
				}
			}
			if tt.guard && conditions != 1 {
				t.Fatal("condition dropped")
			}
		})
	}
}

func TestV14QueueKeepsOneBurstAndLinksItsReceipt(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	runs := admittedChats(t, s, []int{0, 0}, "Есть свободное окно", "После обеда")
	ready := s.coalesceChatQueued(ctx, runs)
	if len(ready) != 1 || ready[0].ID != runs[1].ID || !strings.Contains(ready[0].PromptContext, "свободное окно") {
		t.Fatal("lost same-topic context")
	}
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='done',report_outcome='quiet' WHERE id=?`, runs[1].ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.FilterReport(ctx, "u1", time.Unix(0, 0))
	if err != nil || len(got) != 1 || len(got[0].BatchResults) != 1 {
		t.Fatal(got, err)
	}
	a := got[0].BatchResults[0]
	if !a.ScopedQueue || a.Passed != 2 || a.Quiet != 1 || a.Skipped != 1 || a.SkipReasons["same_segment"] != 1 || a.SharedReceipts["quiet"] != 1 {
		t.Fatal(a)
	}
}

func TestV14QueueLostClaimRollsBackWholeBurst(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	runs := admittedChats(t, s, []int{0, 0, 0}, "Первый", "Второй", "Третий")
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='running' WHERE id=?`, runs[2].ID); err != nil {
		t.Fatal(err)
	}
	if got := s.coalesceChatQueued(ctx, runs); len(got) != 0 {
		t.Fatal("dispatched stale snapshot", len(got))
	}
	var count int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE status='queued' AND COALESCE(report_outcome,'')=''`).Scan(&count); err != nil || count != 2 {
		t.Fatal(err, count)
	}
}

func TestV14QueueBoundsContinuationsAndKeepsPersonalReply(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	words := make([]string, chatCoalesceMax+1)
	for i := range words {
		words[i] = fmt.Sprintf("часть %d", i)
	}
	runs := admittedChats(t, s, make([]int, len(words)), words...)
	ready := s.coalesceChatQueued(ctx, runs)
	if len(ready) != 2 {
		t.Fatal("unbounded burst", len(ready))
	}
	var first BusDeltaContext
	if err := json.Unmarshal([]byte(ready[0].PromptContext), &first); err != nil || len(first.Batch) != chatCoalesceMax-1 {
		t.Fatal(err, len(first.Batch))
	}
	if again := s.coalesceChatQueued(ctx, ready); len(again) != 2 {
		t.Fatal("nested batches escaped the limit")
	}
	reply := BusDeltaContext{Mine: true, Facts: map[string]string{"reply_to": "12"}}
	if _, ok := s.chatSubject(ctx, runs[0], reply); ok {
		t.Fatal("an owner's exact reply would lose its parent")
	}
}

func TestV14QueueDoesNotHandAConditionToALiveChat(t *testing.T) {
	s, _, _, _ := setupDot(t)
	liveSorting(t, s, "42:1")
	r := queueMessage(t, s, "tg:42", "42:2")
	var e BusDeltaContext
	if err := json.Unmarshal([]byte(r.PromptContext), &e); err != nil {
		t.Fatal(err)
	}
	e.Facts["text"] = "APP-71 только если вопрос ещё открыт"
	raw, _ := json.Marshal(e)
	r.PromptContext = string(raw)
	if _, ok := s.liveRunFor(context.Background(), r, e); ok {
		t.Fatal("condition bypassed by live chat")
	}
}

func TestV14BatchSharedReceiptCannotClaimAnUnrelatedResult(t *testing.T) {
	r := &BatchResult{}
	source := func(next string, segment int) queueTrace {
		return queueTrace{batch: "one", watch: "private-id", segment: segment, status: RunSkipped, outcome: "coalesced:" + next, skip: "coalesced", counts: r}
	}
	traces := map[string]queueTrace{
		"a": source("b", 1), "b": source("c", 2),
		"c": {batch: "two", status: RunDone, outcome: "card:private", watch: "different", hidden: 0},
		"d": source("nonexistent", 1), "e": source("e", 1),
	}
	summarizeSharedReceipts(traces)
	if r.SkipReasons["other_segment"] != 1 || r.SkipReasons["other_batch"] != 1 || r.SkipReasons["unresolved"] != 1 || r.OtherCase != 1 || r.SharedReceipts["card"] != 2 || r.SharedReceipts["unknown"] != 2 || r.Card != 0 {
		t.Fatal(r)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "private") {
		t.Fatal("a stored ID escaped the aggregate")
	}
}
