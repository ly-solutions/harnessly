package dot

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// watchListFixture is a person with many alarms that passed long ago, and a few things that matter now.
func watchListFixture(now time.Time) []WatchItem {
	old := now.Add(-40 * 24 * time.Hour)
	var items []WatchItem
	for i := range 60 {
		items = append(items, WatchItem{ID: fmt.Sprintf("dw_old%d", i), Kind: KindCase, Status: StatusActive,
			Title: fmt.Sprintf("Старое дело номер %d с длинным названием", i), WakeAt: old.Add(time.Duration(i) * time.Hour).UnixMilli(), UpdatedAt: old.UnixMilli()})
	}
	return append(items,
		WatchItem{ID: "dw_soon", Kind: KindReminder, Status: StatusActive, Title: "Созвон", WakeAt: now.Add(3 * time.Hour).UnixMilli(), UpdatedAt: old.UnixMilli()},
		WatchItem{ID: "dw_moving", Kind: KindCase, Status: StatusActive, Title: "Переезд склада", UpdatedAt: now.Add(-time.Hour).UnixMilli()},
		WatchItem{ID: "dw_ref", Kind: KindCase, Status: StatusActive, Title: "Оплата", ExternalRef: "ABC-7", WakeAt: old.UnixMilli(), UpdatedAt: old.UnixMilli()})
}

func issueRun(t *testing.T) WorkerRun {
	t.Helper()
	raw, err := json.Marshal(BusDeltaContext{EventID: "e1", Type: "issue.updated", Source: "mcp:youtrack", Ext: "issue.updated:ABC-7:1", Summary: "ABC-7: статус изменён"})
	if err != nil {
		t.Fatal(err)
	}
	return WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(raw)}
}

func TestWatchListOfAnEventIsBoundedByRelevance(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	items := watchListFixture(now)
	got := renderWatchList(issueRun(t), items, now)
	if strings.Contains(got, "dw_old") {
		t.Fatalf("alarms that passed long ago are in the list:\n%s", got)
	}
	ref, soon, moving := strings.Index(got, "dw_ref"), strings.Index(got, "dw_soon"), strings.Index(got, "dw_moving")
	if ref < 0 || soon < ref || moving < soon {
		t.Fatalf("the case of the event is not first:\n%s", got)
	}
	if !strings.Contains(got, "Не показано ещё 60") || !strings.Contains(got, "harnessly dot case list") {
		t.Fatalf("does not say how many were left out:\n%s", got)
	}
}

func TestWatchListOfAnAnswerToThePersonIsWider(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	got := renderWatchList(WorkerRun{UserID: "u1", TriggerKind: TriggerUserReply}, watchListFixture(now), now)
	if n := strings.Count(got, "[dw_"); n != watchListWide {
		t.Fatalf("%d items", n)
	}
	if !strings.Contains(got, "dw_soon") || !strings.Contains(got, "Не показано ещё 38") {
		t.Fatal(got)
	}
}

func TestWatchListKeepsAChildWithItsParent(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	old := now.Add(-40 * 24 * time.Hour).UnixMilli()
	items := []WatchItem{
		{ID: "dw_p", Kind: KindCase, Status: StatusActive, Title: "Запуск", UpdatedAt: old},
		{ID: "dw_c1", ParentID: "dw_p", Kind: KindReminder, Status: StatusActive, Title: "Старое", UpdatedAt: old},
		{ID: "dw_c2", ParentID: "dw_p", Kind: KindReminder, Status: StatusActive, Title: "Скоро", UpdatedAt: old, WakeAt: now.Add(time.Hour).UnixMilli()},
	}
	got := renderWatchList(issueRun(t), items, now)
	if !strings.Contains(got, "- [dw_p]") || !strings.Contains(got, "  └─ [dw_c2]") || strings.Contains(got, "dw_c1") || !strings.Contains(got, "ещё 1") {
		t.Fatal(got)
	}
}
