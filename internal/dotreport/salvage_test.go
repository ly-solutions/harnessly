package dotreport

import "testing"

func TestSalvageKeepsNewsWithABrokenCard(t *testing.T) {
	policy := Policy{Source: "https://grafana.example/alert/1", At: "2026-12-10T12:00:00Z"}
	broken := map[string]any{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1),
		"props": map[string]any{"title": "Бэкап", "metric": map[string]any{"label": "x", "value": "1"}}}}
	report := Report{Summary: "Бэкап не проходит с утра", Outcome: "urgent",
		Artifacts: []map[string]any{{"kind": "area", "value": "work"}, broken}}
	if _, problems := Inspect(policy, report); len(problems) == 0 {
		t.Fatal("the card should not pass")
	}
	saved, ok := Salvage(policy, report)
	if !ok || len(saved.Artifacts) != 1 || saved.Summary != report.Summary {
		t.Fatalf("saved %+v, %v", saved, ok)
	}
	if _, ok := Salvage(policy, Report{Outcome: "urgent", Artifacts: []map[string]any{broken}}); ok {
		t.Fatal("a report with no text was taken")
	}
	report.Summary = "Метис не смог завершить проверку"
	if _, ok := Salvage(policy, report); ok {
		t.Fatal("a failed check was taken for news")
	}
}
