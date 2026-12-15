package automationdef

import (
	"encoding/json"
	"strings"
	"testing"
)

func sampleWorkflow() *Workflow {
	return &Workflow{Version: 1, Description: "**Сводка** [источник](https://example.com/doc)\n\n```text\ninput -> check -> report\n```",
		Steps:   []Step{{Title: "Проверка", Detail: "Compare `x < y`."}},
		Example: "| Name | Status |\n| --- | --- |\n| Release | Pending |",
		Sources: []Source{{Label: "Docs", URL: "https://example.com/doc?a=1&b=2"}},
		Grants:  []Grant{{Connection: "docs", Tools: []string{"read"}, Resources: []string{"doc:42"}}},
		Listen:  &Listen{Connection: "chat-1", Types: []string{"chat.message"}, Threads: []string{"tg:-42"}}, Session: "partitioned"}
}

func TestWorkflowValidation(t *testing.T) {
	for _, w := range []*Workflow{nil, sampleWorkflow()} {
		if err := Validate(w); err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(*Workflow){
		"version":     func(w *Workflow) { w.Version++ },
		"steps":       func(w *Workflow) { w.Steps = nil },
		"detail":      func(w *Workflow) { w.Steps[0].Detail = "   " },
		"size":        func(w *Workflow) { w.Description = strings.Repeat("x", maxText+1) },
		"html":        func(w *Workflow) { w.Format = "<svg onload='alert(1)'></svg>" },
		"inline":      func(w *Workflow) { w.Steps[0].Title = "See <a href='x'>this</a>" },
		"link":        func(w *Workflow) { w.OnFailure = "[open](javascript:alert(1))" },
		"image":       func(w *Workflow) { w.Example = "![remote](https://example.com/pixel)" },
		"unclosed":    func(w *Workflow) { w.Description = "```text\nunfinished" },
		"credentials": func(w *Workflow) { w.Sources[0].URL = "https://owner:secret@example.com" },
		"relative":    func(w *Workflow) { w.Sources[0].URL = "//example.com" },
		"nested":      func(w *Workflow) { w.Description = strings.Repeat("> ", 18) + "deep" },
		"wildcard":    func(w *Workflow) { w.Grants[0].Tools = []string{"*"} },
		"traversal":   func(w *Workflow) { w.Grants[0].Resources = []string{"../secret"} },
		"thread":      func(w *Workflow) { w.Listen.Threads = []string{} },
		"filter":      func(w *Workflow) { w.Listen.Types = []string{"chat.*"} },
		"duplicates":  func(w *Workflow) { w.Listen.Types = []string{"chat.message", "chat.message"} },
		"session":     func(w *Workflow) { w.Session = "shared" },
		"execution":   func(w *Workflow) { w.Execution = "shell" },
	} {
		t.Run(name, func(t *testing.T) {
			w := sampleWorkflow()
			change(w)
			if Validate(w) == nil {
				t.Fatal("accepted invalid workflow")
			}
		})
	}
}

func TestWorkflowJSONShape(t *testing.T) {
	raw, err := json.Marshal(sampleWorkflow())
	if err != nil {
		t.Fatal(err)
	}
	var w Workflow
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`"version":1,"version":1`, `"Version":1`, `"version":1,"extra":false`, `"version":1,"format":null`,
	} {
		if json.Unmarshal([]byte(strings.Replace(string(raw), `"version":1`, bad, 1)), &w) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if json.Unmarshal([]byte(strings.Replace(string(raw), `"title":`, `"send":true,"title":`, 1)), &w) == nil {
		t.Fatal("unknown step field")
	}
}

func TestModelChoices(t *testing.T) {
	m := ModelChoice{Provider: "codex", Model: "example-1", Effort: "high"}
	for _, c := range [][]ModelChoice{nil, {}, {m}, {m, {Provider: "qwen", Model: "qwen/example"}}} {
		if err := ValidateModels(c); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][]ModelChoice{{m, m}, {{Provider: "other", Model: "x"}}, {{Provider: "claude", Model: " "}}, {{Provider: "qwen", Model: "x", Effort: "*"}}, make([]ModelChoice, maxModels+1)} {
		if ValidateModels(c) == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	var models []ModelChoice
	if json.Unmarshal([]byte(`[{"provider":"claude","model":"x","override":true}]`), &models) == nil {
		t.Fatal("unknown model field")
	}
}
