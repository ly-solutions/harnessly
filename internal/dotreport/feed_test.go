package dotreport

import (
	"strings"
	"testing"
)

func TestInspectNamesAllCorrections(t *testing.T) {
	_, problems := Inspect(Policy{}, Report{
		Summary: "PVC почти полон",
		Artifacts: []map[string]any{
			{"kind": MetadataKind, "action": "Проверь диск и освободи место"},
			{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"invented": true}}},
		},
	})
	got := strings.Join(problems, "\n")
	for _, want := range []string{"PVC", "два действия", "нет источника", "нет времени источника", "Работа/Жизнь", "invented"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestInspectAcceptsOneCardAndActionWithEventSource(t *testing.T) {
	policy := Policy{Source: "https://monitor.example.com/db", At: "2026-12-04T21:07:00Z"}
	report := Report{Summary: "Диск базы входа почти полон.", Artifacts: []map[string]any{
		{"kind": MetadataKind, "action": "Проверь диск базы входа"},
		{"kind": "area", "value": "work"},
		{"kind": "dot_result", "result": map[string]any{
			"type": "alert", "version": float64(1), "props": map[string]any{"title": "Диск базы входа"},
		}},
	}}
	meta, problems := Inspect(policy, report)
	if len(problems) != 0 || meta.Source != policy.Source || meta.At != policy.At || meta.Action == "" {
		t.Fatalf("valid report rejected: %+v %v", meta, problems)
	}
	report.Outcome = "quiet"
	if _, problems := Inspect(policy, report); len(problems) != 1 || !strings.Contains(problems[0], "тихий отчёт") {
		t.Fatalf("quiet with a card must be rejected: %v", problems)
	}
}

// An infinitive at the start of a sentence is narration, not a second call (06.12: «Сверить по Argo нечем» in the body
// refused a report as «two actions»); an imperative still is one.
func TestSummaryActionImperativeOnly(t *testing.T) {
	if summaryAction.MatchString("Сверить по Argo и Kubernetes нечем: подключений нет. Проверить поды не смог.") {
		t.Fatal("an infinitive in narration is no action")
	}
	if !summaryAction.MatchString("Прод деградировал. Проверь поды прямо сейчас.") {
		t.Fatal("an imperative in the summary is a second action")
	}
	policy := Policy{Source: "https://monitor.example.com/ingest", At: "2026-12-06T10:00:00Z"}
	if _, problems := Inspect(policy, Report{
		Summary: "Сверить по Argo и Kubernetes нечем: подключений нет.",
		Artifacts: []map[string]any{
			{"kind": MetadataKind, "action": "Проверить поды ingest-prod"},
			{"kind": "area", "value": "work"},
			{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"title": "Поды ingest-prod"}}},
		},
	}); len(problems) != 0 {
		t.Fatalf("a button's infinitive must open an action: %v", problems)
	}
}

func TestInspectAcceptsValidActionOutsideHardcodedVerbList(t *testing.T) {
	policy := Policy{Source: "https://chat.example.com/poll/1", At: "2026-12-06T10:00:00Z"}
	report := Report{Summary: "В чате открыли опрос по игре на вторник.", Artifacts: []map[string]any{
		{"kind": MetadataKind, "action": "Проголосуй в опросе по баскетболу"},
		{"kind": "area", "value": "life"},
		{"kind": "dot_result", "result": map[string]any{
			"type": "alert", "version": float64(1), "props": map[string]any{"title": "Опрос по игре"},
		}},
	}}
	if _, problems := Inspect(policy, report); len(problems) != 0 {
		t.Fatalf("valid natural-language action was rejected: %v", problems)
	}
}

// Nothing for the person to do is a report too: checking and fixing is Metis's own work, not a call to them.
func TestInspectAcceptsAReportWithoutAction(t *testing.T) {
	policy := Policy{Source: "https://monitor.example.com/db", At: "2026-12-04T21:07:00Z"}
	report := Report{Summary: "Бэкап базы входа не идёт с 3 декабря, чиню.", Artifacts: []map[string]any{
		{"kind": "area", "value": "work"},
		{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"title": "Бэкап базы входа"}}},
	}}
	if _, problems := Inspect(policy, report); len(problems) != 0 {
		t.Fatal(problems)
	}
	report.Summary = "Бэкап базы входа не идёт. Проверь диск сервера."
	if _, problems := Inspect(policy, report); len(problems) != 1 || !strings.Contains(problems[0], "призыв в --summary") {
		t.Fatal(problems)
	}
}
