package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// The chat's journal is read when the run starts, so its newest messages can be newer than the event: they are told
// apart from the earlier ones, and «30%» after «10 процентов, вам ок?» reads as the answer.
func TestEventLeadPutsLaterMessagesAfterTheSeries(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	add := func(id, actor string, mine bool, at time.Duration, text string) {
		t.Helper()
		if _, _, err := s.d.Bus.Append(ctx, eventbus.Event{
			ID: id, Owner: "u1", Type: "chat.message", Source: "telegram-account", Via: []string{"connector"},
			Actor: actor, Mine: mine, Thread: "tg:-100500", Ext: "-100500:" + id, At: now.Add(at),
			Facts: map[string]string{"chat": "group", "text": text},
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("old", "Марк", false, -10*time.Minute, "Давай подарок аудитории от Тиксли")
	add("s1", "me", true, -5*time.Minute, "Тип 10 процентов")
	add("s2", "me", true, -4*time.Minute, "Вам ок?")
	add("late1", "Марк", false, -3*time.Minute, "30%")
	add("late2", "Марк", false, -2*time.Minute, "Делай")
	delta := BusDeltaContext{
		EventID: "s2", Type: "chat.message", Source: "telegram-account", Actor: "me", Mine: true, Thread: "tg:-100500",
		At: now.Add(-4 * time.Minute).Format(time.RFC3339), Facts: map[string]string{"text": "Вам ок?"},
		Batch: []BusDeltaContext{{EventID: "s1", Type: "chat.message", Source: "telegram-account", Actor: "me", Mine: true,
			Thread: "tg:-100500", At: now.Add(-5 * time.Minute).Format(time.RFC3339), Facts: map[string]string{"text": "Тип 10 процентов"}}},
	}
	raw, _ := json.Marshal(delta)
	lead := s.eventLead(WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(raw)}, *now)
	beforeAt := strings.Index(lead, "до события")
	afterAt := strings.Index(lead, "после начала этой серии")
	if beforeAt < 0 || afterAt < 0 {
		t.Fatalf("both blocks expected:\n%s", lead)
	}
	before, after := lead[beforeAt:afterAt], lead[afterAt:]
	if !strings.Contains(before, "подарок аудитории") || strings.Contains(before, "30%") || strings.Contains(before, "Делай") {
		t.Errorf("before the series:\n%s", before)
	}
	if !strings.Contains(after, "30%") || !strings.Contains(after, "Делай") || strings.Index(after, "30%") > strings.Index(after, "Делай") {
		t.Errorf("after the series, in order:\n%s", after)
	}

	// The series is not in the journal yet: its time places the rest.
	delta.EventID, delta.Batch[0].EventID = "x2", "x1"
	raw, _ = json.Marshal(delta)
	lead = s.eventLead(WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(raw)}, *now)
	if i := strings.Index(lead, "после начала этой серии"); i < 0 || !strings.Contains(lead[i:], "Делай") {
		t.Errorf("by time:\n%s", lead)
	}
}

// Metis is told to do a promise of the chat only for a person with the switch, and only when it may start work for
// them at all.
func TestPromiseRuleIsForTheSwitchedPerson(t *testing.T) {
	const who = "|alice@example.com"
	run := WorkerRun{ID: "r1", UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft, PromptContext: `{"eventId":"e1","stage":"work"}`}
	for _, c := range []struct {
		name string
		gate mapGate
		told bool
	}{
		{"both", mapGate{SwitchPromises + who: true, SwitchCodeWork + who: true}, true},
		{"no switch", mapGate{SwitchCodeWork + who: true}, false},
		{"no work of its own", mapGate{SwitchPromises + who: true}, false},
	} {
		s, _, _, _ := setupDot(t)
		s.d.Gate = c.gate
		prompt := s.RenderWorkerPrompt(run, mskAt(2026, 12, 11, 23, 3), "")
		if got := strings.Contains(prompt, "[Обещали в переписке"); got != c.told {
			t.Errorf("%s: told %v", c.name, got)
		}
	}
}

// A promise taken up starts a chat with the brief of an errand, the terms Metis found in it; without the switch the
// button stays for a tap and nothing starts.
func TestDeedStartsAnErrandChat(t *testing.T) {
	artifacts := []map[string]any{{"kind": "watch_upsert", "watchKind": "start_deed", "title": "Промокод −30% для Project",
		"notes": "Марк: «30%», «Делай» (Project x Тиксли, 11.12 23:00)"}}
	newReport := func() WorkerReport {
		rep := WorkerReport{Body: "Взялся: завожу промокод −30% для Project"}
		applyReportArtifacts(&rep, artifacts, time.Now())
		enrichTaskWorkAction(&rep, `{"type":"chat.message","url":"https://t.me/c/1/2"}`)
		return rep
	}
	rep := newReport()
	if !rep.AutoStartTask || !rep.Deed || len(rep.Actions) == 0 || rep.Actions[0].Kind != "start_task" {
		t.Fatalf("report: %+v", rep)
	}
	var p taskWorkPayload
	_ = json.Unmarshal([]byte(rep.Actions[0].Payload), &p)
	if p.Kind != payloadDeed || p.Title != "Промокод −30% для Project" || !strings.Contains(p.Brief, "«Делай»") || p.URL != "" {
		t.Fatalf("payload: %+v", p)
	}

	const who = "|alice@example.com"
	run := WorkerRun{ID: "r1", UserID: "u1", MachineID: "m1", TriggerKind: TriggerDelta,
		PromptContext: `{"eventId":"e1","type":"chat.message","actor":"me","mine":true}`}
	for _, on := range []bool{false, true} {
		s, links, _, _ := setupDot(t)
		links.online["m1"] = true
		s.d.Gate = mapGate{SwitchPromises + who: on, SwitchCodeWork + who: true}
		rep := newReport()
		s.maybeAutoStartTask(context.Background(), run, &rep, "dw_1")
		started := false
		for i, op := range links.ops {
			if op != opConversationsStart {
				continue
			}
			started = true
			prompt, _ := links.calls[i]["prompt"].(string)
			for _, want := range []string{"Возьми в работу дело «Промокод −30% для Project»", "harnessly dot chat-search", "только с «да» человека", "«Делай»"} {
				if !strings.Contains(prompt, want) {
					t.Errorf("errand brief misses %q:\n%s", want, prompt)
				}
			}
			if strings.Contains(prompt, "git log") {
				t.Errorf("an errand is not a task of code:\n%s", prompt)
			}
		}
		if started != on || rep.AutoStartTask != on {
			t.Errorf("switch %v: started %v, auto %v", on, started, rep.AutoStartTask)
		}
	}
	if got := claimOnlyStarted("Взялся: завожу промокод", nil); got != "Можно взять в работу завожу промокод" {
		t.Errorf("a claim without a chat: %q", got)
	}
}
