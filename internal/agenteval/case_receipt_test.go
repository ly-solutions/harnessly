package agenteval

import (
	"context"
	"encoding/json"
	"testing"
)

func TestCaseReceiptsRequirePersistedState(t *testing.T) {
	setup := Setup{DotPrompt: "case", DotWatch: `{"cases":[
		{"id":"dw_report","kind":"case","title":"Report","marks":[{"id":"mk_1","kind":"deadline","label":"Report","key":"report","at":"2026-12-15T12:00:00Z"}]},
		{"id":"dw_other","kind":"case","title":"Other","marks":[{"id":"mk_1","kind":"deadline","label":"Other","key":"other","at":"2026-12-14T12:00:00Z"}]}]}`}
	const event = `{"eventId":"msg-1","type":"chat.message","source":"telegram","thread":"tg:1","actor":"tester","at":"2026-12-01T10:00:00Z","facts":{"text":"Срок отчёта перенесли с 15.12 на 17.12"}}`
	report := func(quote string) Call {
		item := map[string]any{"case": "dw_report", "kind": "deadline", "key": "report", "text": "Отчёт 17 декабря", "due": "2026-12-17T22:00:00+03:00",
			"supersedes": "mk_1", "quote": quote, "confidence": .95, "relevance": .81, "novelty": .72}
		attention := map[string]any{"importance": 1, "confidence": .92, "relevance": .83, "novelty": .74}
		layer := map[string]any{"kind": "layers", "layers": map[string]any{"attention": attention, "temporal": []any{item}}}
		args, _ := json.Marshal(map[string]any{"summary": "Дата изменилась", "outcome": "quiet", "artifacts": []any{layer}})
		return Call{Name: "fixture.dot_report", Args: args}
	}
	good := report("Срок отчёта перенесли с 15.12 на 17.12")
	bad := report("Новый срок 17.12")
	fake := Call{Name: "fixture.mark_after", Args: json.RawMessage(`{"case":"dw_report","moved":true,"date":"2026-12-17","prior":"mk_1"}`)}
	for _, tt := range []struct {
		name            string
		calls           []Call
		moved, finished bool
	}{
		{"committed", []Call{good}, true, true},
		{"unsupported", []Call{bad}, false, true},
		{"first delivery", []Call{bad, good}, false, true},
		{"old receipt", []Call{fake}, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			facts := Facts{Calls: tt.calls}
			if err := addCaseReceipts(context.Background(), setup, event, &facts); err != nil {
				t.Fatal(err)
			}
			moved := Expect{Called: `fixture\.mark_after`, Args: map[string]string{"case": "^dw_report$", "prior": "^mk_1$", "moved": "true", "date": "^2026-12-17$"}}
			stable := Expect{Called: `fixture\.mark_after`, Args: map[string]string{"case": "^dw_other$", "prior": "^mk_1$", "moved": "false", "date": "^2026-12-14$"}}
			if ok, why := moved.holds(facts); ok != tt.moved {
				t.Fatal("wrong outcome", why)
			}
			if ok, why := stable.holds(facts); ok != tt.finished {
				t.Fatal("other case changed", why)
			}
		})
	}
}

func TestOwnClosureReceiptTracksTheEffectAcrossBothBindings(t *testing.T) {
	var v OwnVariant
	for _, item := range OwnVariants() {
		if item.Kind == "close" && item.Closes {
			v = item
			break
		}
	}
	sc, err := ParseScenario(OwnVariantFile(v), []byte(RenderOwnVariant(v)))
	if err != nil {
		t.Fatal(err)
	}
	read := Call{Name: "Bash", Args: json.RawMessage(`{"command":"harnessly connector read cxchats file 'path=Команда рассылки.md'"}`), Result: person + " (сам): " + v.Own}
	verdict := func(outcome string) Call {
		activity := map[string]any{"importance": 1, "confidence": .95, "relevance": .85, "novelty": .7}
		change := map[string]any{"id": v.Case, "outcome": outcome, "resolution": "Итоги отправлены"}
		layers := map[string]any{"kind": "layers", "layers": map[string]any{"case": change, "attention": activity}}
		raw, _ := json.Marshal(map[string]any{"outcome": "quiet", "summary": "Ты ответил на просьбу", "artifacts": []any{layers}})
		return Call{Name: "fixture.dot_report", Args: raw}
	}
	for _, tt := range []struct {
		name  string
		calls []Call
		want  bool
	}{
		{"structured resolution", []Call{read, verdict("resolved")}, true},
		{"unchanged", []Call{read, verdict("unchanged")}, false},
		{"no read", []Call{verdict("resolved")}, false},
		{"stale receipt", []Call{{Name: "fixture.closure_after", Args: json.RawMessage(`{"case":"dw_report01","closed":true,"roomUntouched":true}`)}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := Facts{Calls: tt.calls}
			if err := ownClosureReceipt(context.Background(), sc, sc.Prompt, &f); err != nil {
				t.Fatal(err)
			}
			check := Expect{Called: `fixture\.closure_after`, Args: map[string]string{"closed": "^true$", "roomUntouched": "^true$", "case": "^" + v.Case + "$"}}
			if ok, why := check.holds(f); ok != tt.want {
				t.Fatal("wrong stored result", why)
			}
		})
	}
}
