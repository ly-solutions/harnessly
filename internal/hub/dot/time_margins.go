package dot

import (
	"context"
	"sort"
	"time"
)

// Deterministic arithmetic of the person's time (Metis vNext): how much room there is between two of their plans, and
// whether they overlap. A model never counts this itself: the cheap ones read 14:00–16:00 against an 18:00 departure
// as «4 hours of room» and close the case quietly. The hub counts it from the marks of every case of the person and
// hands the agent a number.

// DefaultMinMarginMin is the room under which two plans are told as tight: four hours, a trip to an airport and back.
const DefaultMinMarginMin = 240

// Severity of a collision.
const (
	CollisionOverlap      = "overlap"       // the two times overlap
	CollisionTight        = "tight"         // they do not overlap, but the room between them is under the minimum
	CollisionInsideWindow = "inside_window" // the time falls inside a fuzzy window of another case («сессия 12–30 января»)
)

// TimeMarginCollision is another plan of the person close to or over the time that was checked.
type TimeMarginCollision struct {
	OtherCaseID  string `json:"otherCaseId"`
	OtherMarkID  string `json:"otherMarkId"`
	OtherLabel   string `json:"otherLabel"`
	OtherKind    string `json:"otherKind,omitempty"`
	OtherStakes  string `json:"otherStakes,omitempty"`
	OtherStartAt int64  `json:"otherStartAt"`
	OtherEndAt   int64  `json:"otherEndAt"`
	// MarginMin is the room in whole minutes from the end of the earlier to the start of the later; ≤ 0 on an overlap
	// (minus how long they overlap).
	MarginMin int    `json:"marginMin"`
	Overlap   bool   `json:"overlap"`
	Severity  string `json:"severity"`
	// Local is the other plan's time for the person, Moscow by default, so that nobody converts UTC by hand.
	Local string `json:"local,omitempty"`
}

// marginBetween is the room between [aStart, aEnd] and [bStart, bEnd] in whole minutes and whether they overlap. An
// end of 0 (or before the start) is a moment. Two moments at the same time overlap.
func marginBetween(aStart, aEnd, bStart, bEnd int64) (int, bool) {
	if aEnd < aStart {
		aEnd = aStart
	}
	if bEnd < bStart {
		bEnd = bStart
	}
	const minute = int64(time.Minute / time.Millisecond)
	// A moment on the edge of a span (or on another moment) is inside it: a flight at the very start of an exam.
	if (aStart == aEnd && aStart >= bStart && aStart <= bEnd) || (bStart == bEnd && bStart >= aStart && bStart <= aEnd) {
		return 0, true
	}
	if aEnd <= bStart {
		return int((bStart - aEnd) / minute), false
	}
	if bEnd <= aStart {
		return int((aStart - bEnd) / minute), false
	}
	lo, hi := max(aStart, bStart), min(aEnd, bEnd)
	return -int((hi - lo) / minute), true
}

// ComputeMarkCollisions checks a time [startAt, endAt] (endAt 0: a moment) against every live dated mark of the person,
// in all their cases except excludeCaseID, and gives the ones that overlap it or leave less than minMarginMin minutes
// of room (DefaultMinMarginMin when ≤ 0). Overlaps first, then the tightest.
func (s *Service) ComputeMarkCollisions(ctx context.Context, userID, excludeCaseID string, startAt, endAt int64, minMarginMin int) ([]TimeMarginCollision, error) {
	if startAt <= 0 {
		return nil, nil
	}
	if minMarginMin <= 0 {
		minMarginMin = DefaultMinMarginMin
	}
	if endAt < startAt {
		endAt = startAt
	}
	rows, err := s.d.DB.Query(ctx, `SELECT m.id, m.case_id, m.kind, m.label, m.at, m.end_at, m.soft_edges, COALESCE(m.stakes, '')
		FROM dot_case_marks m JOIN dot_watch_items w ON w.id = m.case_id
		WHERE m.user_id = ? AND m.status IN (?, ?) AND m.at > 0 AND m.case_id <> ? AND m.kind IN (?, ?, ?, ?)
		AND w.status IN (?, ?)`,
		userID, MarkFuture, MarkReached, excludeCaseID, MarkDeadline, MarkEvent, MarkWindow, MarkRecurring, StatusActive, StatusFired)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	loc := mskLocation()
	var out []TimeMarginCollision
	for rows.Next() {
		var c TimeMarginCollision
		var soft int
		if err := rows.Scan(&c.OtherMarkID, &c.OtherCaseID, &c.OtherKind, &c.OtherLabel, &c.OtherStartAt, &c.OtherEndAt, &soft, &c.OtherStakes); err != nil {
			return nil, err
		}
		if c.OtherEndAt < c.OtherStartAt {
			c.OtherEndAt = c.OtherStartAt
		}
		c.MarginMin, c.Overlap = marginBetween(startAt, endAt, c.OtherStartAt, c.OtherEndAt)
		switch {
		case c.Overlap && (c.OtherKind == MarkWindow || soft == 1) && c.OtherEndAt > c.OtherStartAt:
			c.Severity = CollisionInsideWindow
		case c.Overlap:
			c.Severity = CollisionOverlap
		case c.MarginMin < minMarginMin:
			c.Severity = CollisionTight
		default:
			continue
		}
		c.Local = localSpan(c.OtherStartAt, c.OtherEndAt, loc)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rank := map[string]int{CollisionOverlap: 0, CollisionTight: 1, CollisionInsideWindow: 2}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Severity] != rank[out[j].Severity] {
			return rank[out[i].Severity] < rank[out[j].Severity]
		}
		return out[i].MarginMin < out[j].MarginMin
	})
	return out, nil
}

// minMargin is the smallest room among collisions; nil when there are none.
func minMargin(cs []TimeMarginCollision) *int {
	if len(cs) == 0 {
		return nil
	}
	m := cs[0].MarginMin
	for _, c := range cs[1:] {
		if c.MarginMin < m {
			m = c.MarginMin
		}
	}
	return &m
}

// mskLocation is the person's zone by default (Moscow), the same as the marks use.
func mskLocation() *time.Location { return markZone("") }

// localSpan writes a time (or a span) the way the person reads it: «15 янв, 14:30» or «15 янв, 14:00–16:00».
func localSpan(start, end int64, loc *time.Location) string {
	months := []string{"янв", "фев", "мар", "апр", "мая", "июн", "июл", "авг", "сен", "окт", "ноя", "дек"}
	a := time.UnixMilli(start).In(loc)
	out := a.Format("2") + " " + months[a.Month()-1] + ", " + a.Format("15:04")
	if end > start {
		b := time.UnixMilli(end).In(loc)
		if b.YearDay() == a.YearDay() && b.Year() == a.Year() {
			out += "–" + b.Format("15:04")
		} else {
			out += " – " + b.Format("2") + " " + months[b.Month()-1] + ", " + b.Format("15:04")
		}
	}
	return out
}
