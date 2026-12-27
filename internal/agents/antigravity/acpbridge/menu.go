package acpbridge

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type choice struct{ label, value string }
type menu struct {
	title, command string
	ask            *pendingAsk
	rows           []choice
	index          int
	moved          bool
	current        int // one-based, zero if unknown
}

func singleLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, s)
}

func permissionMenu(a *pendingAsk) *menu {
	m := &menu{ask: a, title: "Allow this action?"}
	for _, o := range a.options {
		if o.OptionID == "" {
			continue
		}
		switch o.Kind {
		case "allow_once":
			m.rows = append(m.rows, choice{"Allow once  [y]", "allow"})
		case "allow_always":
			m.rows = append(m.rows, choice{"Always allow  [a]", "always"})
		}
	}
	// A stray Enter (including one meant for a draft) must never grant access.
	m.index = len(m.rows)
	m.rows = append(m.rows, choice{"Decline  [n]", "deny"})
	return m
}

func (m *menu) lines(w int) []string {
	lines := []string{focus(clip(" "+singleLine(m.title), w)), ""}
	if m.ask != nil {
		p := m.ask.p
		detail := singleLine(toolLine(toolCall{Name: p.Tool, Kind: p.Kind, Title: p.Title}))
		rule := styleDim(strings.Repeat("╌", w))
		lines = append(lines, rule, clip("  "+detail, w), rule, "")
	}
	if m.command == "/effort" && len(m.rows) > 1 && w >= 12*len(m.rows)+4 {
		step := 12
		margin := strings.Repeat(" ", (w-step*len(m.rows))/2)
		var bar, labels string
		for i, row := range m.rows {
			label := clip(singleLine(row.label), step-2)
			pad := (step - columns(label)) / 2
			label = strings.Repeat(" ", pad) + label + strings.Repeat(" ", step-pad-columns(label))
			if i == m.index {
				bar += focus("──────▲─────")
				labels += focus(label)
			} else {
				bar += styleDim(strings.Repeat("─", step))
				labels += styleDim(label)
			}
		}
		return append(lines, margin+bar, margin+labels, "", styleDim(clip("  ←/→ adjust · enter to save · esc to cancel", w)))
	}
	start := max(0, min(m.index-2, len(m.rows)-5))
	for i := start; i < min(len(m.rows), start+5); i++ {
		label := strconv.Itoa(i+1) + ".  " + singleLine(m.rows[i].label)
		if m.current == i+1 {
			label += " ✔"
		}
		if m.index == i {
			lines = append(lines, focus(clip("  ❯ "+label, w)))
		} else {
			lines = append(lines, clip("    "+label, w))
		}
	}
	lines = append(lines, "")
	hint := " ↑↓ move · enter to confirm · esc to cancel"
	if m.ask != nil {
		hint = " ↑↓ move · enter to confirm · esc to stop"
	}
	return append(lines, styleDim(clip(hint, w)))
}

func (b *Bridge) openMenu(command string) bool {
	key := map[string]string{"/model": "model", "/effort": "thought_level", "/mode": "mode"}[command]
	if key == "" {
		return false
	}
	m := &menu{command: command, title: map[string]string{"/model": "Select model", "/effort": "Reasoning level", "/mode": "Tool permissions"}[command]}
	b.mu.Lock()
	if o := b.option(key); o != nil {
		for _, v := range o.Options {
			if v.Value == "" {
				continue
			}
			label, value := v.Name, v.Value
			if label == "" {
				label = value
			}
			current := value == o.CurrentValue
			if key == "mode" {
				switch value {
				case acpMode[ModeAsk]:
					label, value = "Ask before actions", ModeAsk
				case acpMode[ModePlan]:
					label, value = "Plan", ModePlan
				case acpMode[ModeBypass]:
					label, value = "Auto-approve all tools", ModeBypass
				default:
					continue
				}
				current = value == b.mode
			}
			if current {
				m.index = len(m.rows)
				m.current = len(m.rows) + 1
			}
			m.rows = append(m.rows, choice{label, value})
		}
	}
	b.mu.Unlock()
	t := b.term
	if len(m.rows) == 0 {
		t.log(styleErr(command + " unavailable in this session"))
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.menu == nil {
		t.menu = m
		t.input = nil
		t.eraseLocked()
		t.drawLocked()
	}
	return true
}

// Handle a key against the displayed request, even if a card answers concurrently.
func (b *Bridge) menuKey(key string) bool {
	t := b.term
	t.mu.Lock()
	m := t.menu
	if m == nil {
		t.mu.Unlock()
		return false
	}
	if m.command == "/effort" {
		if key == "left" {
			key = "up"
		} else if key == "right" {
			key = "down"
		}
	}
	confirm := false
	switch key {
	case "up":
		m.index = (m.index + len(m.rows) - 1) % len(m.rows)
	case "down":
		m.index = (m.index + 1) % len(m.rows)
	case "esc":
		if m.ask != nil {
			t.mu.Unlock()
			return false
		}
		t.menu = nil
	case "enter":
		if m.ask != nil && len(t.input) > 0 && !m.moved {
			t.mu.Unlock()
			return true
		}
		confirm = true
	default:
		if n, err := strconv.Atoi(key); err == nil && n > 0 && n <= len(m.rows) && len(t.input) == 0 {
			m.index = n - 1
		} else {
			if m.ask == nil {
				t.mu.Unlock()
				return true
			}
			decision := map[string]string{"y": "allow", "a": "always", "n": "deny"}[strings.ToLower(key)]
			if decision == "" || len(t.input) > 0 {
				t.mu.Unlock()
				return false
			}
			for i, row := range m.rows {
				if row.value == decision {
					m.index = i
					confirm = true
					break
				}
			}
			if !confirm {
				t.mu.Unlock()
				return true
			}
		}
	}
	m.moved = true
	value := m.rows[m.index].value
	if confirm {
		t.menu = nil
	}
	t.eraseLocked()
	t.drawLocked()
	t.mu.Unlock()
	if !confirm {
		return true
	}
	if m.ask != nil {
		if err := b.decide(m.ask.p.ID, value); err != nil {
			t.log(styleErr(err.Error()))
		}
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var model, effort, mode string
	switch m.command {
	case "/model":
		model = value
	case "/effort":
		effort = value
	case "/mode":
		mode = value
	}
	if err := b.configure(ctx, model, effort, mode); err != nil {
		t.log(styleErr(err.Error()))
	} else {
		t.log(styleUser("❯ "+m.command) + "\n" + styleDim("  ⎿  "+singleLine(m.rows[m.index].label)))
	}
	return true
}
