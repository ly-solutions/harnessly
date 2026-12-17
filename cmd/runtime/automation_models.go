package main

import (
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/automationdef"
)

// AutomationModels lists the native launch catalog rather than a static set
// of families. The hub separately checks account health and organization policy.
func (a *coreAgents) AutomationModels() []automationdef.ModelChoice {
	var choices []automationdef.ModelChoice
	for _, provider := range []string{agents.Claude, agents.Codex, agents.Antigravity} {
		for _, m := range a.options.Launch(provider).Models {
			add := func(effort string) {
				c := automationdef.ModelChoice{Provider: provider, Model: m.ID, Effort: effort}
				if automationdef.ValidateModels([]automationdef.ModelChoice{c}) == nil {
					choices = append(choices, c)
				}
			}
			if provider != agents.Antigravity || len(m.Efforts) == 0 {
				add("")
			}
			if provider != agents.Claude {
				for _, effort := range m.Efforts {
					add(effort)
				}
			}
		}
	}
	return choices
}
