package state

import (
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func renumber(pane *jsvalue.Object) {
	for i, t := range tabsOf(pane) {
		t.Set("order", i)
	}
}

func firstTabIDOrNull(pane *jsvalue.Object) any {
	if ts := tabsOf(pane); len(ts) > 0 {
		return ts[0].String("id")
	}
	return nil
}

// tabStateDiff is what a tab change set and removed; nil when nothing changed.
func tabStateDiff(before, after *jsvalue.Object) (*jsvalue.Object, []string) {
	set := jsvalue.NewObject()
	var unset []string
	keys := before.Keys()
	for _, k := range after.Keys() {
		if !before.Has(k) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		bv, inAfter := after.Get(k)
		if !inAfter {
			unset = append(unset, k)
			continue
		}
		av, _ := before.Get(k)
		if !before.Has(k) || !jsvalue.Equal(av, bv) {
			set.Set(k, bv)
		}
	}
	if set.Len() == 0 && len(unset) == 0 {
		return nil, nil
	}
	return set, unset
}

func tabBySession(layout *jsvalue.Object, sessionName string) *jsvalue.Object {
	for _, t := range allTabs(root(layout)) {
		if t.String("sessionName") == sessionName {
			return t
		}
	}
	return nil
}

const webBrowser = "web-browser"

// defaultTabName is a new tab's name for its panel type.
func defaultTabName(panelType any) string {
	if panelType == webBrowser {
		return "Web Browser"
	}
	return ""
}

var (
	shellNames        = map[string]bool{"zsh": true, "bash": true, "fish": true, "sh": true, "-zsh": true, "-bash": true, "-fish": true, "-sh": true}
	codexProcessNames = map[string]bool{"codex": true, "Codex": true, "node": true}
	hostPathRe        = regexp.MustCompile(`@[^:]+:\s*(.*)`)
	spaceRe           = regexp.MustCompile(`\s+`)
)

func titleBasename(p string) string {
	if p == "~" || p == "/" {
		return p
	}
	parts := strings.Split(strings.TrimSuffix(p, "/"), "/")
	if last := parts[len(parts)-1]; last != "" {
		return last
	}
	return p
}

func processTitle(title string, panelType any) string {
	if panelType == "codex-cli" && codexProcessNames[title] {
		return "Codex"
	}
	return title
}

// formatTabTitle turns tmux's "<command>|<folder>" (or a terminal title) into a tab title: a shell shows its folder's
// name, another program its own name.
func formatTabTitle(raw string, panelType any) string {
	trimmed := jsvalue.TrimJS(raw)
	if trimmed == "" {
		return ""
	}
	if i := strings.IndexByte(trimmed, '|'); i > 0 {
		cmd := trimmed[:i]
		if shellNames[cmd] {
			return titleBasename(trimmed[i+1:])
		}
		return processTitle(cmd, panelType)
	}
	if m := hostPathRe.FindStringSubmatch(trimmed); m != nil {
		return titleBasename(jsvalue.TrimJS(m[1]))
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~") {
		return titleBasename(trimmed)
	}
	cmd := spaceRe.Split(trimmed, 2)[0]
	if shellNames[cmd] {
		return ""
	}
	return processTitle(cmd, panelType)
}

// FormatTabTitle is a tab's display name from its "<command>|<cwd>" title; panelType "" when the tab has none.
func FormatTabTitle(raw, panelType string) string {
	if panelType == "" {
		return formatTabTitle(raw, nil)
	}
	return formatTabTitle(raw, panelType)
}
