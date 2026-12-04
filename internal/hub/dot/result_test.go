package dot

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestDotResultRoundTrip(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	report := WorkerReport{}
	applyReportArtifacts(&report, []map[string]any{{"kind": "dot_result", "result": map[string]any{
		"kind": "ticket", "title": "Example Air", "from": "DPS", "to": "SIN", "url": "javascript:alert(1)",
	}}}, time.Now())
	if report.Result == nil || report.Result.Kind != "ticket" || report.Result.URL != "" {
		t.Fatalf("unexpected result: %+v", report.Result)
	}
	msg, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "Нашёл рейс.", Result: report.Result})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.getMessage(ctx, "u1", msg.ID)
	if err != nil || got.Result == nil || got.Result.From != "DPS" || got.Result.To != "SIN" {
		t.Fatalf("stored result: %+v (%v)", got.Result, err)
	}
	items, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(items) != 1 || items[0].Result == nil {
		t.Fatalf("feed: %+v (%v)", items, err)
	}
}

func TestDotDraftResultKeepsSendingExplicit(t *testing.T) {
	report := WorkerReport{Result: &Result{Kind: "message", Recipient: "Test Recipient", Text: "Draft", ChatID: "123"}}
	applyResultActions(&report)
	if report.Attachment == nil || len(report.Actions) != 2 || report.Actions[0].Kind != "send_tg" ||
		report.Attachment.Meta["telegramChat"] != "123" || report.Actions[0].Done {
		t.Fatalf("draft action missing: %+v", report)
	}
}

func TestDocumentAndMetricPointsRoundTrip(t *testing.T) {
	doc := decodeResult(`{"kind":"doc","period":"1–7 June","title":"Weekly digest","url":"https://example.com/doc","storyCount":6,"readingMinutes":5,"points":[{"title":" ","meaning":"Skip"},{"title":" Faster imports ","meaning":" Shorter refresh window "},{"title":"Fewer errors","meaning":"Less manual work"},{"title":"More tests","meaning":"Safer releases"},{"title":"Omitted","meaning":"Preview limit"}]}`)
	if doc == nil || doc.StoryCount != 6 || doc.ReadingMinutes != 5 || len(doc.DocPoints) != 3 || doc.DocPoints[0] != (DocumentPoint{Title: "Faster imports", Meaning: "Shorter refresh window"}) {
		t.Fatalf("document: %+v", doc)
	}
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	for _, result := range []*Result{doc, decodeResult(`{"kind":"metric","points":[0,1.5,2]}`)} {
		msg, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "Preview", Result: result})
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.getMessage(ctx, "u1", msg.ID)
		if err != nil || !reflect.DeepEqual(got.Result, result) {
			t.Fatalf("stored result: %+v, want %+v (%v)", got.Result, result, err)
		}
	}
}

func TestDotProcessResultKeepsStagesAndRejectsInvalidPreview(t *testing.T) {
	result := decodeResult(`{"kind":"process","title":"Сборка","process":{"stages":[{"label":"Образ","progress":105,"weight":0},{"label":"Тесты","progress":46,"weight":4}],"now":"Тесты 46%","eta":"~2 мин","preview":{"kind":"frame","url":"javascript:alert(1)"},"meta":[{"kind":"machine","text":"worker-1"}]}}`)
	if result == nil || result.Process == nil {
		t.Fatal("process missing")
	}
	process := result.Process
	if len(process.Stages) != 2 || process.Stages[0].Progress != 100 || process.Stages[0].Weight != 1 ||
		process.Stages[1].Weight != 4 || process.Preview != nil || process.Now != "Тесты 46%" || len(process.Meta) != 1 {
		t.Fatalf("process: %+v", process)
	}
}
