package proxy

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// desktopLimits uses the same machine-card cache as the web limits. Its input
// is the client API's owned fleet, not the machines a person can administer.
func (s *Service) desktopLimits(ctx context.Context, owner string, machines []string) []hubproto.DesktopLimit {
	if owner == "" || len(machines) == 0 {
		return nil
	}
	args := []any{owner, owner}
	for _, id := range machines {
		args = append(args, id)
	}
	rows, err := s.db.Query(ctx, `SELECT c.machine_id, c.usage FROM machine_cards c JOIN machines m ON m.id = c.machine_id
		WHERE c.usage_owner_id = ? AND m.created_by = ? AND m.revoked_at IS NULL AND m.disabled_at IS NULL
			AND COALESCE(m.keys_by, m.connected_by, m.created_by) = m.created_by AND c.usage IS NOT NULL
			AND c.machine_id IN (?`+strings.Repeat(", ?", len(machines)-1)+`)
		ORDER BY c.machine_id`, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []hubproto.DesktopLimit
	for rows.Next() {
		var machine, usage string
		if rows.Scan(&machine, &usage) != nil {
			return nil
		}
		out = append(out, desktopLimitWindows(machine, json.RawMessage(usage), s.now())...)
		if len(out) >= 24 {
			return out[:24]
		}
	}
	return out
}

func desktopLimitWindows(machine string, raw json.RawMessage, now time.Time) []hubproto.DesktopLimit {
	type window struct {
		UsedPct  *float64 `json:"usedPct"`
		ResetsAt int64    `json:"resetsAt"`
	}
	type providerWindows struct {
		FiveHour window `json:"fiveHour"`
		SevenDay window `json:"sevenDay"`
		Month    window `json:"month"`
		Extra    []struct {
			window
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"extra"`
	}
	var data struct {
		Claude      providerWindows `json:"claude"`
		Codex       providerWindows `json:"codex"`
		Antigravity providerWindows `json:"antigravity"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	var out []hubproto.DesktopLimit
	add := func(provider, model, name string, w window) {
		if w.UsedPct == nil || *w.UsedPct < 0 || w.ResetsAt <= now.Unix() {
			return
		}
		out = append(out, hubproto.DesktopLimit{
			MachineID: machine, Provider: provider, Model: model, Window: name,
			UsedPct: min(100, *w.UsedPct), ResetsAt: time.Unix(w.ResetsAt, 0).UnixMilli(),
		})
	}
	for _, entry := range []struct {
		provider string
		value    providerWindows
	}{{"claude", data.Claude}, {"codex", data.Codex}, {"antigravity", data.Antigravity}} {
		provider, value := entry.provider, entry.value
		for _, model := range value.Extra[:min(len(value.Extra), 8)] {
			if model.Title != "" && model.ID != "" {
				add(provider, clipDesktopTitle(model.Title), clipDesktopTitle(model.ID), model.window)
			}
		}
		add(provider, "", "five_hour", value.FiveHour)
		add(provider, "", "seven_day", value.SevenDay)
		add(provider, "", "month", value.Month)
	}
	return out
}
