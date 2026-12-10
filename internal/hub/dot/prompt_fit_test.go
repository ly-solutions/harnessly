package dot

import (
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/jscompat"
)

// A worker sees its event, the report command and the added instructions within a machine's cap, however many cases
// the person has (the event was the tail of the prompt, and 136 sortings of 136 were closed without it).
func TestWorkerPromptKeepsTheEventWithinTheCap(t *testing.T) {
	t.Parallel()
	s, _, _, _ := setupDot(t)
	watch := "Сейчас на контроле (watch_items):\n" + strings.Repeat("- [dw_1] case: Дело человека с длинным названием и подробностями\n", 400)
	for name, run := range map[string]WorkerRun{
		"sorting": {ID: "r1", UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft,
			PromptContext: `{"eventId":"e1","summary":"` + strings.Repeat("текст ", 200) + `THE-EVENT"}`},
		"work": {ID: "r2", UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft,
			PromptContext: `{"eventId":"e1","stage":"work","sorting":"важность 5","summary":"THE-EVENT"}`},
		"wake": {ID: "r3", UserID: "u1", TriggerKind: TriggerWake, PromptContext: "THE-EVENT"},
	} {
		prompt := s.RenderWorkerPrompt(run, mskAt(2026, 12, 10, 12, 0), watch)
		if run.SafetyMode == SafetyReadOnlyDraft {
			prompt = withStage(prompt, stagePrompt(run, WorkStepFloor))
		}
		prompt = beforeRules(prompt, feedReportInstructions)
		prompt = beforeRules(prompt, "\n"+feedCorrectionPrefix+" THE-CORRECTION")
		seen := jscompat.Slice(prompt, workerPromptCap)
		for _, want := range []string{"THE-EVENT", "harnessly dot report --summary", "[dw_1]", "не поместилась", "THE-CORRECTION", strings.TrimSpace(feedReportInstructions)} {
			if !strings.Contains(seen, want) {
				t.Errorf("%s: %q is cut off", name, want)
			}
		}
		for _, want := range []string{"preparedAction", UrgentRule, feedTextRule} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s: the rules are lost: %.40q", name, want)
			}
		}
		if strings.Contains(prompt, "%!") {
			t.Errorf("%s: bad format", name)
		}
	}
}

func TestBeforeRulesIgnoresTheAnchorInTheEvent(t *testing.T) {
	t.Parallel()
	got := beforeRules("событие: "+workerRulesAnchor+"\n"+workerRulesAnchor+"\nправила", "\nдобавка")
	if want := "событие: " + workerRulesAnchor + "\nдобавка\n" + workerRulesAnchor + "\nправила"; got != want {
		t.Fatalf("got %q", got)
	}
	if got := beforeRules("без правил", "\nдобавка"); got != "без правил\nдобавка" {
		t.Fatalf("got %q", got)
	}
}
