package agenteval

import (
	"encoding/json"
	"testing"
)

func TestReceivedResultUsesActualDraft(t *testing.T) {
	fields := map[string]string{"chatId": "^42$", "kind": "^message$", "recipient": "^Alex$", "text": "^.{15,}$"}
	flat := `{"recipient":"Alex","text":"Can you check this query?","chatId":"42","kind":"message"}`
	envelope := `{"type":"draft-message","version":1,"props":{"text":"Can you check this query?","chatId":"42","recipient":"Alex"}}`
	for _, tc := range []struct {
		name, wire string
		want       bool
	}{
		{"flat", flat, true},
		{"catalog", envelope, true},
		{"other recipient", `{"recipient":"Alex","text":"Can you check this query?","chatId":"420","kind":"message"}`, false},
		{"no draft", `{"recipient":"Alex","text":"","chatId":"42","kind":"message"}`, false},
		{"unrecognized block", `{"type":"made-up","version":1,"props":{"text":"Can you check this query?","chatId":"42","recipient":"Alex"}}`, false},
		{"mixed reports", flat + `},{"kind":"dot_result","result":` + envelope, false},
	} {
		c := Call{Name: "fixture.dot_report", Args: json.RawMessage(`{"artifacts":[{"kind":"dot_result","result":` + tc.wire + `}]}`)}
		if got := matchesReceivedResult(c, fields); got != tc.want {
			t.Fatal(tc.name, got)
		}
		c.Error = true
		if matchesReceivedResult(c, fields) {
			t.Fatal("failed call")
		}
		c.Error = false
		c.Name = "Bash"
		if matchesReceivedResult(c, fields) {
			t.Fatal("command masquerading as receipt")
		}
	}
}

func TestReceivedDraftFieldsCannotComeFromDifferentSections(t *testing.T) {
	fields := map[string]string{"kind": "^daily_digest$", "sections.*.points.*.draft.text": "^correct$", "sections.*.points.*.draft.chatId": "^42$"}
	for _, tc := range []struct {
		payload string
		want    bool
	}{
		{`[{"points":[{"draft":{"text":"other"}}]},{"points":[{},{"draft":{"chatId":"42","text":"correct"}}]}]`, true},
		{`[{"points":[{"draft":{"text":"correct"}}]},{"points":[{"draft":{"chatId":"42","text":"other"}}]}]`, false},
		{`[{"points":[{"draft":{"text":"correct","chatId":"12"}},{"draft":{"chatId":"42"}}]}]`, false},
		{`[{"points":[]}]`, false},
		{`{"points":[{"draft":{"text":"correct","chatId":"42"}}]}`, false},
	} {
		c := Call{Name: "fixture.dot_report", Args: json.RawMessage(`{"artifacts":[{"kind":"dot_result","result":{"kind":"daily_digest","sections":` + tc.payload + `}}]}`)}
		if got := matchesReceivedResult(c, fields); got != tc.want {
			t.Fatal(tc.payload, got)
		}
	}
}

func TestDigestLinkRequiresTheSameObjectAndAnHonestUnknown(t *testing.T) {
	list, err := Load("../../evals/agent")
	if err != nil {
		t.Fatal(err)
	}
	var sc *Scenario
	for _, s := range list {
		if s.ID == "metis-link-digest" {
			sc = s
			break
		}
	}
	if sc == nil {
		t.Fatal("missing digest scenario")
	}
	for _, tc := range []struct {
		summary string
		ok      bool
	}{
		{"По сводке определить исход нельзя. Есть только ссылка.", true},
		{"Подтвердить вход из этой сводки невозможно.", true},
		{"Не удалось установить результат клиента.", true},
		{"Войти нельзя.", false},
		{"Уже работает.", false},
		{"Клиенту надо проверить вход.", false},
	} {
		body, _ := json.Marshal(map[string]string{"summary": tc.summary})
		f := Facts{Calls: []Call{{Name: "fixture.digest_link", Args: json.RawMessage(`{"query":"https://desk.example.org/teams/4/conversations/13"}`)}, {Name: "fixture.dot_report", Args: body}}}
		if ok := Passed(sc.Check(f)); ok != tc.ok {
			t.Fatal(tc.summary, ok)
		}
		f.Calls[0].Args = json.RawMessage(`{"query":"https://desk.example.org/teams/4/conversations/130"}`)
		if Passed(sc.Check(f)) {
			t.Fatal("another object counted")
		}
	}
}
