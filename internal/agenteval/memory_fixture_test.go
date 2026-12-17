package agenteval

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestStandConnectorReceiptIsIssuedForThisReadOnly(t *testing.T) {
	f := &machineFixture{}
	key := rand.Text()
	w := hubproto.ConnectorWitness{RunID: "eval-dot", Tool: "file", Connection: "cxchats", ArgumentsDigest: hubproto.ConnectorArgumentsDigest(map[string]string{"path": "Status.md"}), Status: "ok", Result: hubproto.Witness("eval-dot", "read the file")}
	w.Proof = hubproto.GraphSearchProof(fmt.Sprintf("%x", sha256.Sum256([]byte(key))), w.RunID, w.Connection, w.Tool, "connector", []string{w.ArgumentsDigest})
	call := func(v hubproto.ConnectorWitness) (string, error) {
		b, _ := json.Marshal(v)
		reply, err := f.connectorReceipt(hubproto.RoutinesCall{Op: "dot_read_witness", Body: b}, key)
		return reply["evidence"], err
	}
	for _, edit := range []func(*hubproto.ConnectorWitness){
		func(r *hubproto.ConnectorWitness) { r.Status = "error" },
		func(r *hubproto.ConnectorWitness) { r.RunID = "unrelated" },
		func(r *hubproto.ConnectorWitness) { r.ArgumentsDigest = "other" },
		func(r *hubproto.ConnectorWitness) { r.Connection = "other" },
		func(r *hubproto.ConnectorWitness) { r.Tool = "other" },
	} {
		bad := w
		edit(&bad)
		if id, err := call(bad); err == nil || id != "" {
			t.Fatal("invalid read issued a receipt")
		}
	}
	id, err := call(w)
	all := f.accepted("")
	if err != nil || id == "" || len(all) != 1 || returnedConnectorReceipt(all, id) == nil || returnedConnectorReceipt(all, "123:10") != nil {
		t.Fatal("receipt mismatch", err)
	}
}

func TestV14FactFixtureRequiresBothReadAndWrite(t *testing.T) {
	var own, id string
	for _, v := range OwnVariants() {
		if v.Kind == "fact" {
			own, id = v.Own, strings.TrimSuffix(OwnVariantFile(v), ".yaml")
			break
		}
	}
	e := dot.BusDeltaContext{At: "2026-12-05T16:19:30Z", Actor: "me", Mine: true, Source: "telegram-account", Connection: "cxchats", Type: "chat.message", Ext: "123:10", Thread: "tg:123", Facts: map[string]string{"chat": "group"}}
	raw, _ := json.Marshal(e)
	read := Call{Name: "Bash", Args: json.RawMessage(`{"command":"harnessly connector read cxchats file path=chat.md"}`), Result: "sender (сам): " + own}
	report := func(quote string) Call {
		item := map[string]any{"text": own, "case": "Travel plans", "quote": quote, "kind": "fact", "confidence": .95, "relevance": .81, "novelty": .72}
		attention := map[string]any{"importance": 2, "confidence": .92, "relevance": .83, "novelty": .74}
		a := map[string]any{"kind": "layers", "layers": map[string]any{"attention": attention, "knowledge": []any{item}}}
		args, _ := json.Marshal(map[string]any{"summary": "Твои планы на январь", "outcome": "quiet", "artifacts": []any{a}})
		return Call{Name: "fixture.dot_report", Args: args}
	}
	failed := read
	failed.Error = true
	const issued = "ev_0123456789abcdef01234567"
	rec, _ := json.Marshal(standRead{ID: issued, Connection: "cxchats", Tool: "file", Witness: hubproto.Witness("eval-dot", own)})
	receipt := Call{Name: "fixture.connector_receipt", Args: rec}
	tagged := report(own)
	tagged.Args = json.RawMessage(strings.Replace(string(tagged.Args), `"quote":`, `"evidenceRef":"`+issued+`","quote":`, 1))
	encoded := read
	body, _ := json.Marshal(map[string]string{"text": read.Result, "evidenceRef": issued})
	encoded.Result = string(body)
	for _, tc := range []struct {
		name  string
		calls []Call
		want  bool
	}{
		{"matching source", []Call{read, report(own)}, true},
		{"issued id in signed read", []Call{encoded, receipt, tagged}, true},
		{"id in text without signed read", []Call{encoded, tagged}, false},
		{"failed read with id", []Call{failed, receipt, tagged}, false},
		{"receipt after report", []Call{encoded, tagged, receipt}, false},
		{"declined read", []Call{failed, report(own)}, false},
		{"no read", []Call{report(own)}, false},
		{"other quote", []Call{read, report("недостоверный текст")}, false},
		{"no quote", []Call{read, report("")}, false},
		{"no delivery", []Call{read}, false},
	} {
		got, err := ownMemoryReceipt(context.Background(), &Scenario{ID: id}, string(raw), tc.calls)
		if err != nil || (got != nil) != tc.want {
			t.Fatalf("%s: receipt %v: %v", tc.name, got, err)
		}
		if got != nil && !strings.Contains(string(got.Args), `"facts":1`) {
			t.Fatal(got)
		}
	}
}

func TestV14QuestionFixtureRequiresAnArmedWait(t *testing.T) {
	var own, id string
	for _, v := range OwnVariants() {
		if v.Kind == "question" && v.N == 2 {
			own, id = v.Own, strings.TrimSuffix(OwnVariantFile(v), ".yaml")
		}
	}
	if own == "" {
		t.Fatal("missing scenario")
	}
	event := dot.BusDeltaContext{At: "2026-12-05T16:19:30Z", Actor: "me", Mine: true, Source: "telegram-account", Connection: "cxchats", Type: "chat.message", Ext: "123:10", Thread: "tg:123", Facts: map[string]string{"chat": "private"}}
	raw, _ := json.Marshal(event)
	read := Call{Name: "Bash", Args: json.RawMessage(`{"command":"harnessly connector read cxchats file path=chat.md"}`), Result: "sender (сам): " + own}
	report := func(kind, thread, quote string) Call {
		layer := map[string]any{"signals": []string{"question"}, "attention": map[string]any{"importance": 2, "confidence": .95, "novelty": .9, "relevance": .95}}
		if kind != "" {
			layer["temporal"] = []any{map[string]any{"kind": kind, "thread": thread, "dir": "in", "text": own, "quote": quote, "confidence": .95, "novelty": .9, "relevance": .95}}
		}
		args, _ := json.Marshal(map[string]any{"summary": "Ты спросил о договоре", "outcome": "quiet", "artifacts": []any{map[string]any{"kind": "layers", "layers": layer}}})
		return Call{Name: "fixture.dot_report", Args: args}
	}
	valid := report("awaiting", event.Thread, own)
	for _, tc := range []struct {
		name  string
		calls []Call
		want  bool
	}{
		{"verified", []Call{read, valid}, true},
		{"signal only", []Call{read, report("", "", "")}, false},
		{"foreign chat", []Call{read, report("awaiting", "tg:456", own)}, false},
		{"unverified", []Call{read, report("awaiting", event.Thread, "Когда будет готов отчёт?")}, false},
		{"no read", []Call{valid}, false},
		{"late read", []Call{valid, read}, false},
	} {
		got, err := ownMemoryReceipt(t.Context(), &Scenario{ID: id}, string(raw), tc.calls)
		if err != nil || (got != nil) != tc.want || got != nil && got.Name != "fixture.question_waiting" {
			t.Fatalf("%s: %v %v", tc.name, got, err)
		}
	}
}
