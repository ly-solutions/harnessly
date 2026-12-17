package dot

import (
	"context"
	"sort"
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
