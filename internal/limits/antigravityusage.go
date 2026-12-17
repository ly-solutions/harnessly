package limits

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Antigravity subscription usage from the official CLI (`agy usage --json`), polled on its own cadence.
// Primary 5-hour and weekly windows come from the Gemini Models group; third-party model pools (e.g. Claude and GPT
// models) are attached as extra windows even before the first request.

const (
	SourceAntigravityUsage   = "antigravity-usage"
	AntigravityUsageInterval = 3 * time.Minute
	antigravityFiveHourSec   = 5 * 3600
	antigravityWeeklySec     = 7 * 86400
)

// AntigravityUsageArgs is the fixed command line for `agy usage --json`.
var AntigravityUsageArgs = []string{"usage", "--json"}

// AntigravityBin finds the `agy` CLI binary: explicit env path, then ~/.local/bin/agy, then PATH.
func AntigravityBin(explicit, home string) string {
	if explicit != "" {
		if filepath.IsAbs(explicit) {
			if st, err := os.Stat(explicit); err == nil && st.Mode().IsRegular() {
				return explicit
			}
		} else if p, err := exec.LookPath(explicit); err == nil {
			return p
		}
		return ""
	}
	if home != "" {
		local := filepath.Join(home, ".local", "bin", "agy")
		if st, err := os.Stat(local); err == nil && st.Mode().IsRegular() {
			return local
		}
	}
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	return ""
}

type agyUsageBucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
}

type agyUsageGroup struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Buckets     []agyUsageBucket `json:"buckets"`
}

type agyUsageResponse struct {
	Status  string `json:"status"`
	Error   string `json:"error"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []agyUsageGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func agyWindowFromBucket(b agyUsageBucket, period, now float64) (map[string]any, bool) {
	if b.RemainingFraction == nil {
		return nil, false
	}
	rem := *b.RemainingFraction
	if math.IsNaN(rem) || math.IsInf(rem, 0) {
		return nil, false
	}
	rem = min(1, max(0, rem))
	used := jsRound((1 - rem) * 100)
	reset, ok := isoSeconds(b.ResetTime)
	unknown := !ok || reset <= 0
	if unknown {
		// Use a finite freshness horizon internally, never present it as a reset.
		reset = math.Floor(now + period)
	}
	return map[string]any{
		"used_percentage": used,
		"resets_at":       reset,
		"reset_unknown":   unknown,
		"at":              now,
		"source":          SourceAntigravityUsage,
	}, true
}

func isPrimaryAgyGroup(g agyUsageGroup) bool {
	if strings.Contains(strings.ToLower(g.Name), "gemini") {
		return true
	}
	for _, b := range g.Buckets {
		if strings.HasPrefix(strings.ToLower(b.ID), "gemini") {
			return true
		}
	}
	return false
}

func agyExtraTitle(groupName string) string {
	lower := strings.ToLower(groupName)
	if strings.Contains(lower, "claude") {
		return "Claude"
	}
	return Sanitize(groupName)
}

// ParseAntigravityUsage decodes `agy usage --json` stdout into a rate-limits.json provider entry.
func ParseAntigravityUsage(stdout []byte, now float64) (Data, error) {
	var resp agyUsageResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return nil, errors.New("antigravity usage: invalid JSON")
	}
	if resp.Status != "" && !strings.EqualFold(resp.Status, "SUCCESS") {
		if msg := strings.TrimSpace(resp.Error); msg != "" {
			return nil, errors.New("antigravity usage: " + Sanitize(msg))
		}
		return nil, errors.New("antigravity usage: status " + Sanitize(resp.Status))
	}
	if resp.Command == nil || resp.Command.Data == nil || len(resp.Command.Data.Groups) == 0 {
		return nil, errors.New("antigravity usage: no quota groups")
	}
	groups := resp.Command.Data.Groups
	primaryIdx := -1
	for i, g := range groups {
		if len(g.Buckets) > 0 && isPrimaryAgyGroup(g) {
			primaryIdx = i
			break
		}
	}
	if primaryIdx < 0 {
		for i, g := range groups {
			if len(g.Buckets) > 0 {
				primaryIdx = i
				break
			}
		}
	}
	if primaryIdx < 0 {
		return nil, errors.New("antigravity usage: no quota buckets")
	}

	data := Data{
		"ts":            now,
		"five_hour":     nil,
		"seven_day":     nil,
		"source":        SourceAntigravityUsage,
		"codexbarError": nil,
	}
	for _, b := range groups[primaryIdx].Buckets {
		switch strings.ToLower(b.Window) {
		case "5h", "five_hour":
			if w, ok := agyWindowFromBucket(b, antigravityFiveHourSec, now); ok {
				data["five_hour"] = w
			}
		case "weekly", "7d", "seven_day":
			if w, ok := agyWindowFromBucket(b, antigravityWeeklySec, now); ok {
				data["seven_day"] = w
			}
		}
	}
	if data["five_hour"] == nil && data["seven_day"] == nil {
		return nil, errors.New("antigravity usage: no 5h or weekly window")
	}

	extra := []any{}
	for i, g := range groups {
		if i == primaryIdx {
			continue
		}
		title := agyExtraTitle(g.Name)
		if title == "" {
			continue
		}
		for _, b := range g.Buckets {
			kind, period := "seven_day", float64(antigravityWeeklySec)
			switch strings.ToLower(b.Window) {
			case "5h", "five_hour":
				kind, period = "five_hour", antigravityFiveHourSec
			case "weekly", "7d", "seven_day":
			default:
				continue
			}
			if w, ok := agyWindowFromBucket(b, period, now); ok {
				id := b.ID
				if id == "" {
					id = "agy_extra_" + strings.ToLower(title) + "_" + kind
				}
				extra = append(extra, map[string]any{"id": id, "title": title, "kind": kind, "window": w})
			}
		}
	}
	data["extra"] = extra
	return data, nil
}

// PollAntigravityUsageOnce runs `agy usage --json` and writes the parsed entry into cache under "antigravity".
func PollAntigravityUsageOnce(ctx context.Context, bin string, run RunCodexbar, cache *Cache, clock func() float64) (map[string]any, error) {
	if run == nil {
		run = runCodexbarCLI
	}
	stdout, err := run(ctx, bin, AntigravityUsageArgs)
	if err != nil {
		return nil, err
	}
	data, err := ParseAntigravityUsage(stdout, clock())
	if err != nil {
		return nil, err
	}
	return cache.Write("antigravity", data)
}
