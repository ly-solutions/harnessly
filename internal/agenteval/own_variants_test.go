package agenteval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
)

func TestOwnVariantsIncludeAuthorshipInTheActualPrompt(t *testing.T) {
	svc := dot.New(dot.Deps{PersonName: person})
	for _, v := range OwnVariants() {
		sc, err := ParseScenario(OwnVariantFile(v), []byte(RenderOwnVariant(v)))
		if err != nil {
			t.Fatal(err)
		}
		var event dot.BusDeltaContext
		if err := json.Unmarshal([]byte(sc.Prompt), &event); err != nil {
			t.Fatal(err)
		}
		input := standChatEvent(sc.Prompt, event)
		now, err := time.Parse(time.RFC3339, event.At)
		if err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal([]byte(input), &event) != nil || event.EventID == "" || input != standChatEvent(input, event) {
			t.Fatalf("unstable event ID %s", sc.ID)
		}
		run := dot.WorkerRun{TriggerKind: dot.TriggerDelta, SafetyMode: dot.SafetyReadOnlyDraft, PromptContext: input}
		prompt := svc.SortingPrompt(run, now.Add(time.Minute), sc.Setup.DotWatch)
		if !strings.Contains(prompt, "Это написал сам "+person) {
			t.Fatalf("missing authorship for %s", sc.ID)
		}
		if v.Kind == "question" && v.Group != "saved" && !strings.Contains(prompt, "kind=awaiting, dir=in") {
			t.Fatalf("missing answer wait instructions for %s", sc.ID)
		}
	}
	existing := `{"eventId":"preserve","type":"chat.message","other":[1,2]}`
	if standChatEvent(existing, dot.BusDeltaContext{Type: "chat.message", EventID: "preserve"}) != existing {
		t.Fatal("recorded event changed")
	}
	raw := `{"type":"chat.message","other":[1,2]}`
	if !strings.Contains(standChatEvent(raw, dot.BusDeltaContext{Type: "chat.message"}), `"other":[1,2]`) {
		t.Fatal("lost unknown fields")
	}
	if standChatEvent(raw, dot.BusDeltaContext{Type: "issue.updated"}) != raw {
		t.Fatal("modified non-chat input")
	}
}

// The scenario files of the own-message variants are the table, rendered. HRN_UPDATE_VARIANTS=1 writes them.
func TestOwnVariantsAreInSync(t *testing.T) {
	dir := filepath.Join("..", "..", "evals", "agent")
	files := OwnVariantFiles()
	if len(files) < 125 {
		t.Fatalf("the table holds %d variants", len(files))
	}
	for name, want := range files {
		path := filepath.Join(dir, name)
		if os.Getenv("HRN_UPDATE_VARIANTS") == "1" {
			if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s differs from the table: HRN_UPDATE_VARIANTS=1 go test ./internal/agenteval -run OwnVariants", name)
		}
	}
}

// Every kind has its twenty or more, each with a check, and the cases that must not react are in too.
func TestOwnVariantsCoverTheKinds(t *testing.T) {
	per := map[string]int{}
	closes, keeps := 0, 0
	for _, v := range OwnVariants() {
		per[v.Kind]++
		if v.Group == "group" {
			fixture := RenderOwnVariant(v)
			if !strings.Contains(fixture, `"ext":"-`) || !strings.Contains(fixture, `"thread":"tg:-`) {
				t.Fatalf("group message does not use a marked peer in %s", OwnVariantFile(v))
			}
		}
		if v.Kind == "close" {
			if v.Closes {
				closes++
			} else {
				keeps++
			}
		}
		if !strings.Contains(RenderOwnVariant(v), "expect:") {
			t.Errorf("%s has no check", OwnVariantFile(v))
		}
	}
	for _, kind := range []string{"promise", "question", "fact", "close", "noise"} {
		if per[kind] < 25 {
			t.Errorf("%s: %d variants", kind, per[kind])
		}
	}
	if closes < 5 || keeps < 5 {
		t.Errorf("close: %d closing, %d staying open", closes, keeps)
	}
}
