package dot

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// UTCSlotOverlap describes one existing live mark that intersects a proposed interval in UTC.
type UTCSlotOverlap struct {
	CaseID    string `json:"caseId"`
	CaseTitle string `json:"caseTitle"`
	MarkID    string `json:"markId"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	StartAt   int64  `json:"startAt"`
	EndAt     int64  `json:"endAt"`
	TZ        string `json:"tz,omitempty"`
}

// UTCSlotCheck is the deterministic hub check of a proposed meeting/event interval across all active and dormant cases
// of the user (Red-Team R07). When CalendarCoverage is "partial_signin" or "none", no external calendar was reachable,
// so even zero internal overlaps never mean the user is guaranteed free.
type UTCSlotCheck struct {
	Status           string           `json:"status"` // free | overlap | unknown
	StartAt          int64            `json:"startAt"`
	EndAt            int64            `json:"endAt"`
	Overlaps         []UTCSlotOverlap `json:"overlaps,omitempty"`
	CalendarCoverage string           `json:"calendarCoverage"` // full | partial_signin | none
}

// CheckUTCSlotOverlaps inspects all open and dormant cases of userID and detects any live event mark overlapping
// [startAt, endAt) in UTC milliseconds, regardless of each mark's local IANA timezone.
func (s *Service) CheckUTCSlotOverlaps(ctx context.Context, userID string, startAt, endAt int64, excludeMarkID string, calendarPartial bool) (UTCSlotCheck, error) {
	return s.checkUTCSlotOverlapsWithCoverage(ctx, userID, startAt, endAt, excludeMarkID, calendarPartial, false)
}

func (s *Service) checkUTCSlotOverlapsWithCoverage(ctx context.Context, userID string, startAt, endAt int64, excludeMarkID string, calendarPartial, calendarMissing bool) (UTCSlotCheck, error) {
	coverage := "full"
	if calendarPartial {
		coverage = "partial_signin"
	} else if calendarMissing {
		coverage = "none"
	}
	incomplete := calendarPartial || calendarMissing
	if startAt <= 0 {
		return UTCSlotCheck{Status: "unknown", CalendarCoverage: coverage}, nil
	}
	if endAt <= startAt {
		endAt = startAt + int64(time.Hour/time.Millisecond)
	}
	cases, err := s.ListCases(ctx, userID, true)
	if err != nil {
		return UTCSlotCheck{Status: "unknown", StartAt: startAt, EndAt: endAt, CalendarCoverage: coverage}, err
	}
	var overlaps []UTCSlotOverlap
	for _, c := range cases {
		if c.State.MergedInto != "" || c.State.Phase == PhaseCancelled || c.Status == StatusArchived {
			continue
		}
		// Include open, active, waiting, in_progress AND dormant cases (a dormant ongoing track like trainings holds live events).
		if c.State.Phase == PhaseResolved && c.State.Lifecycle != LifecycleOngoing {
			continue
		}
		for _, m := range c.Marks {
			if !m.live() || (excludeMarkID != "" && m.ID == excludeMarkID) {
				continue
			}
			if m.Kind != MarkEvent && m.Kind != MarkRecurring {
				continue
			}
			mStart := m.At
			if mStart <= 0 {
				continue
			}
			mEnd := m.EndAt
			if mEnd <= mStart {
				if m.DurationMs > 0 {
					mEnd = mStart + m.DurationMs
				} else {
					mEnd = mStart + int64(time.Hour/time.Millisecond)
				}
			}
			if mStart < endAt && startAt < mEnd {
				overlaps = append(overlaps, UTCSlotOverlap{
					CaseID:    c.ID,
					CaseTitle: c.Title,
					MarkID:    m.ID,
					Label:     firstNonEmpty(m.Label, c.Title),
					Kind:      m.Kind,
					StartAt:   mStart,
					EndAt:     mEnd,
					TZ:        m.TZ,
				})
			}
		}
	}
	sort.Slice(overlaps, func(i, j int) bool { return overlaps[i].StartAt < overlaps[j].StartAt })
	status := "free"
	if len(overlaps) > 0 {
		status = "overlap"
	} else if incomplete {
		status = "unknown"
	}
	return UTCSlotCheck{
		Status:           status,
		StartAt:          startAt,
		EndAt:            endAt,
		Overlaps:         overlaps,
		CalendarCoverage: coverage,
	}, nil
}

// ImportanceCapOverrideInput holds objective telemetry fields checked deterministically by the hub before any chronic
// importance_caps rule can cap an alert (Red-Team R05/R05b).
type ImportanceCapOverrideInput struct {
	Severity         string  `json:"severity,omitempty"`
	UtilizationPct   float64 `json:"utilizationPct,omitempty"`
	PredictedFullMin int     `json:"predictedFullMin,omitempty"` // <=0 means unknown/not provided
	PodRestarts      int     `json:"podRestarts,omitempty"`
}

var (
	reTelemetryPct      = regexp.MustCompile(`(?i)(?:used|utilization|disk|pvc|cpu|mem|заполн\S*)\s*[:=]?\s*(\d{2,3}(?:\.\d+)?)\s*%`)
	reTelemetryFullMin  = regexp.MustCompile(`(?i)(?:predicted_full(?:_in)?|full_in|заполн\S*\s+через)\s*[:=]?\s*(\d+)\s*(m|min|мин|h|hr|ч)`)
	reTelemetryRestarts = regexp.MustCompile(`(?i)(?:pod_restarts|restarts|рестарт\S*)\s*[:=]?\s*(\d+)`)
)

// ExtractTelemetryOverride parses objective failure telemetry cues (severity, >=90% utilization, predicted_full <=2h,
// pod_restarts > 0) from alert/event text so the hub enforces ShouldOverrideImportanceCap deterministically.
func ExtractTelemetryOverride(text string) ImportanceCapOverrideInput {
	var in ImportanceCapOverrideInput
	low := strings.ToLower(text)
	for _, sev := range []string{"severity=critical", "severity: critical", "[critical]", "sev1", "fatal"} {
		if strings.Contains(low, sev) {
			in.Severity = "critical"
			break
		}
	}
	if m := reTelemetryPct.FindStringSubmatch(text); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			in.UtilizationPct = v
		}
	}
	if m := reTelemetryFullMin.FindStringSubmatch(text); len(m) == 3 {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 {
			unit := strings.ToLower(m[2])
			if strings.HasPrefix(unit, "h") || strings.HasPrefix(unit, "ч") {
				in.PredictedFullMin = v * 60
			} else {
				in.PredictedFullMin = v
			}
		}
	}
	if m := reTelemetryRestarts.FindStringSubmatch(text); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			in.PodRestarts = v
		}
	}
	return in
}

// ShouldOverrideImportanceCap returns true when confirmed telemetry indicates imminent production failure, overriding
// any chronic importance_caps ceiling (e.g. max_importance=3 for recurring PVC forecasts).
func ShouldOverrideImportanceCap(in ImportanceCapOverrideInput) bool {
	sev := strings.ToLower(strings.TrimSpace(in.Severity))
	if sev == "critical" || sev == "fatal" || sev == "p0" || sev == "sev1" {
		return true
	}
	if in.UtilizationPct >= 90.0 {
		return true
	}
	if in.PredictedFullMin > 0 && in.PredictedFullMin <= 120 {
		return true
	}
	if in.PodRestarts > 0 {
		return true
	}
	return false
}
