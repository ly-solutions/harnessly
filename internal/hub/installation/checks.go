package installation

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/keyshape"
)

// Check is an entry of `checks`: a machine check of the installation's own, or a built-in one with other words, another
// place, or hidden.
type Check struct {
	ID          string `json:"id"`
	Hidden      bool   `json:"hidden,omitempty"`
	Title       Text   `json:"title,omitzero"`
	Description Text   `json:"description,omitzero"`
	// Button is a built-in check's; an own check has it in Fix.
	Button         Text      `json:"button,omitzero"`
	Order          *int      `json:"order,omitempty"`
	Platforms      []string  `json:"platforms,omitempty"`
	TimeoutSeconds int       `json:"timeoutSeconds,omitempty"`
	Secrets        []string  `json:"secrets,omitempty"`
	Check          string    `json:"check,omitempty"`
	Fix            *CheckFix `json:"fix,omitempty"`
}

// CheckFix is what the check's button does.
type CheckFix struct {
	Button         Text   `json:"button"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	Script         string `json:"script"`
}

const (
	linux  = "linux"
	darwin = "darwin"
)

var checksSection = section{
	name: "checks",
	field: &field{kind: kindList, max: hubproto.MaxInstallationChecks, unique: "id",
		doc: "Checks of the machine's page. A new id adds one of your own; with the id of a built-in check: only title, description, button, order and hidden.",
		item: &field{kind: kindObject, required: []string{"id"}, after: checkCheck, props: map[string]*field{
			"id":    {kind: kindString, doc: "What the check is known by: an id of your own, or a built-in one.", check: checkCheckID},
			"title": titleField, "description": descriptionField, "order": orderField, "hidden": hiddenField,
			"button": {kind: kindText, max: hubproto.MaxButton, doc: "For a built-in check: the words on its button. Your own check has them in fix."},
			"platforms": {kind: kindList, max: 2, item: &field{kind: kindEnum, values: []string{linux, darwin}},
				doc: "The systems it is for. Left out: both."},
			"timeoutSeconds": {kind: kindInt, min: 1, max: hubproto.MaxCheckSeconds, doc: fmt.Sprintf("How long the check may take; %d when left out.", hubproto.CheckSeconds)},
			"secrets": {kind: kindList, max: hubproto.MaxCheckSecrets, item: &field{kind: kindString, check: checkSecretName},
				doc: "The NAMES of the secrets the scripts get as variables (npm-token as NPM_TOKEN): in the person's safe, or vault:<path>#<key>."},
			"check": {kind: kindScript, max: hubproto.MaxCheckScript,
				doc: "A bash script that only looks. Exit 0: in order; 3: not for this machine; anything else: not in order, and the last line it printed is shown."},
			"fix": {kind: kindObject, required: []string{"button", "script"}, doc: "What the check's button does. It runs only when a person presses it.", props: map[string]*field{
				"button":         {kind: kindText, max: hubproto.MaxButton, doc: "The words on the button."},
				"timeoutSeconds": {kind: kindInt, min: 1, max: hubproto.MaxFixSeconds, doc: fmt.Sprintf("How long the fix may take; %d when left out.", hubproto.FixSeconds)},
				"script":         {kind: kindScript, max: hubproto.MaxCheckScript, doc: "A bash script, run as the person and never as root."},
			}},
		}}},
	load: func(p *parser, value any, d *Document) {
		decode(value, &d.Checks)
		for i := range d.Checks {
			c := &d.Checks[i]
			if c.Check != "" && c.TimeoutSeconds == 0 {
				c.TimeoutSeconds = hubproto.CheckSeconds
			}
			if c.Fix != nil && c.Fix.TimeoutSeconds == 0 {
				c.Fix.TimeoutSeconds = hubproto.FixSeconds
			}
			// Every rule of the machines has its own check above; this one keeps the two from drifting apart.
			one := hubproto.InstallationBlock{Checks: []hubproto.InstallationCheck{c.wire()}}
			if err := one.Validate(); err != nil {
				path := fmt.Sprintf("checks[%d]", i)
				p.bad(p.line(path), path, "cannot be used: "+err.Error(), "")
			}
		}
	},
	warn: func(d *Document, h Hub) []Problem {
		var out []Problem
		for i, c := range d.Checks {
			shared := slices.ContainsFunc(c.Secrets, func(s string) bool { return strings.HasPrefix(s, "vault:") })
			if why := missing(hubproto.DefaultSafe, d, h); shared && !c.Hidden && why != "" {
				out = append(out, d.warning(fmt.Sprintf("checks[%d]", i), "its secret on the safe's server cannot be read: "+why, ""))
			}
		}
		return out
	},
	explain: explainChecks,
}

func builtinCheck(id string) bool { return slices.Contains(hubproto.BuiltinChecks, id) }

func checkCheckID(s string) (string, string) {
	if builtinCheck(s) || hubproto.InstallationID.MatchString(s) {
		return "", ""
	}
	if near := closest(s, hubproto.BuiltinChecks); near != "" {
		return show(s) + " is not an id", fmt.Sprintf("did you mean the built-in check %q? An id of your own has small latin letters, digits and hyphens", near)
	}
	return show(s) + " is not an id", "write small latin letters, digits and hyphens, 32 at most, for example company-vpn"
}

func checkCheck(p *parser, path string, v map[string]any) {
	id, _ := v["id"].(string)
	if id == "" {
		return
	}
	has := func(name string) bool { _, ok := v[name]; return ok }
	if builtinCheck(id) {
		for _, name := range []string{"platforms", "timeoutSeconds", "secrets", "check", "fix"} {
			if has(name) {
				hint := "remove the line, or give your check an id of its own"
				if name == "fix" {
					hint = "write only button: here; for a script of your own add a check with an id of its own"
				}
				p.bad(p.line(join(path, name)), join(path, name), fmt.Sprintf("%q is a built-in check: only its title, description, button, order and hidden can be written", id), hint)
			}
		}
		if hidden, _ := v["hidden"].(bool); hidden && hubproto.LastingCheck(id) {
			p.bad(p.line(path+".hidden"), path+".hidden", fmt.Sprintf("%q cannot be hidden: it is about the safety of the machine or about the installation itself", id), "remove the line; its words can be changed")
		}
		return
	}
	for _, name := range []string{"title", "check"} {
		if !has(name) {
			hint := "a check of your own says its title and the script that looks"
			if near := closest(id, hubproto.BuiltinChecks); near != "" {
				hint += fmt.Sprintf("; did you mean the built-in check %q?", near)
			}
			p.bad(p.line(path), join(path, name), "is required", hint)
		}
	}
	if has("button") {
		p.bad(p.line(path+".button"), path+".button", "the button of your own check is written in fix", "write fix: {button: ..., script: ...}")
	}
	platforms := words(asList(v["platforms"]))
	fix, _ := v["fix"].(map[string]any)
	for at, script := range map[string]any{path + ".check": v["check"], path + ".fix.script": fix["script"]} {
		if s, _ := script.(string); hubproto.CallsBrew(s) && !slices.Equal(platforms, []string{darwin}) {
			p.bad(p.line(at), at, "calls brew, which machines on Linux do not have", "write platforms: [darwin], or install without brew")
		}
	}
	seen := map[string]string{}
	for i, name := range words(asList(v["secrets"])) {
		variable := hubproto.SecretVar(name)
		if other, twice := seen[variable]; twice {
			at := fmt.Sprintf("%s.secrets[%d]", path, i)
			p.bad(p.line(at), at, fmt.Sprintf("a script gets it as %s, as it does %s", variable, show(other)), "rename one of the secrets")
		}
		seen[variable] = name
	}
}

func asList(v any) []any { l, _ := v.([]any); return l }

func (c Check) wire() hubproto.InstallationCheck {
	out := hubproto.InstallationCheck{ID: c.ID, Hidden: c.Hidden, Title: c.Title, Description: c.Description, Button: c.Button, Order: c.Order,
		Platforms: c.Platforms, Secrets: c.Secrets, Check: c.Check, TimeoutSeconds: c.TimeoutSeconds}
	if c.Fix != nil {
		out.Button = c.Fix.Button
		out.Fix = &hubproto.InstallationFix{Script: c.Fix.Script, TimeoutSeconds: c.Fix.TimeoutSeconds}
	}
	return out
}

// MachineChecks are the checks as the machines get them: one of the installation's own that is hidden is nothing to them.
func (d *Document) MachineChecks() []hubproto.InstallationCheck {
	if d == nil {
		return nil
	}
	var out []hubproto.InstallationCheck
	for _, c := range d.Checks {
		if c.Check == "" || !c.Hidden {
			out = append(out, c.wire())
		}
	}
	return out
}

func explainChecks(d *Document, _ Hub) []Entry {
	if d == nil {
		return nil
	}
	var out []Entry
	for i, c := range d.Checks {
		path := fmt.Sprintf("checks[%d]", i)
		e := Entry{Key: "checks." + c.ID, Value: "shown"}
		if c.Hidden {
			e.Value = "hidden"
		}
		e.Layers = []Layer{{From: d.where(path), Value: e.Value}}
		if c.Check == "" {
			e.Layers = append(e.Layers, Layer{From: "built-in", Value: "shown"})
		}
		say := func(name, text string) {
			if !strings.HasPrefix(text, "\n") {
				text = " " + text
			}
			e.Notes = append(e.Notes, name+":"+text)
		}
		if !c.Title.Empty() {
			say("title", bothTexts(c.Title))
		}
		if !c.Description.Empty() {
			say("description", bothTexts(c.Description))
		}
		if !c.Button.Empty() {
			say("button", bothTexts(c.Button))
		}
		if c.Check != "" {
			platforms := c.Platforms
			if len(platforms) == 0 {
				platforms = []string{linux, darwin}
			}
			say("platforms", strings.Join(platforms, ", "))
			if len(c.Secrets) > 0 {
				say("secrets by name", strings.Join(c.Secrets, ", "))
			}
			say(fmt.Sprintf("check, %d s at most", c.TimeoutSeconds), scriptText(c.Check))
			if c.Fix != nil {
				say(fmt.Sprintf("button «%s» runs, %d s at most", bothTexts(c.Fix.Button), c.Fix.TimeoutSeconds), scriptText(c.Fix.Script))
			}
		}
		switch {
		case c.Hidden && c.Check != "":
			e.Notes = append(e.Notes, "sent to no machine")
		case c.Check == "":
			e.Notes = append(e.Notes, "a built-in check: what it looks at stays as it is; sent to machines whose policy.toml allows setup")
		default:
			e.Notes = append(e.Notes, "sent to machines whose policy.toml allows setup, and run there as the person")
		}
		out = append(out, e)
	}
	return out
}

// scriptText shows a script, unless a word of it may be a key.
func scriptText(s string) string {
	if sure, maybe := keyshape.InScript(s); sure || maybe {
		return "(not shown: a word of it looks like a key)"
	}
	return "\n" + strings.TrimRight(s, "\n")
}
