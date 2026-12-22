package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// RailArtifact is a document, draft, or link shown inside a rail item's hover card.
type RailArtifact struct {
	Title     string `json:"title"`
	Meta      string `json:"meta,omitempty"`
	URL       string `json:"url,omitempty"`
	MessageID string `json:"messageId,omitempty"`
}

// RailPerson is a meeting participant shown in the hover card's avatar stack.
type RailPerson struct {
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	Nick      string `json:"nick,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
}

// RailLink is a join link for a meeting (Google Meet, Tolk, Zoom, Telegram).
type RailLink struct {
	Label    string `json:"label"`
	Provider string `json:"provider,omitempty"`
	URL      string `json:"url"`
}

// RailAlert is an active burning alert shown in the top island of Metis's right column.
type RailAlert struct {
	CaseID        string         `json:"caseId"`
	Title         string         `json:"title"`
	Sub           string         `json:"sub"`
	StartedAt     int64          `json:"startedAt"`
	Text          string         `json:"text,omitempty"`
	CardMessageID string         `json:"cardMessageId,omitempty"`
	Artifacts     []RailArtifact `json:"artifacts,omitempty"`
}

// RailDayItem is one row of the «Сегодня» timeline island (meeting, task, current focus, or parallel item).
type RailDayItem struct {
	ID        string         `json:"id"`
	CaseID    string         `json:"caseId,omitempty"`
	MessageID string         `json:"messageId,omitempty"`
	Kind      string         `json:"kind"` // ev | task | now | par
	Time      string         `json:"time,omitempty"`
	StartAt   int64          `json:"startAt,omitempty"`
	EndAt     int64          `json:"endAt,omitempty"`
	Title     string         `json:"title"`
	Duration  string         `json:"duration,omitempty"`
	Past      bool           `json:"past,omitempty"`
	Done      bool           `json:"done,omitempty"`
	Sub       string         `json:"sub"`
	Text      string         `json:"text,omitempty"`
	Link      *RailLink      `json:"link,omitempty"`
	People    []RailPerson   `json:"people,omitempty"`
	Artifacts []RailArtifact `json:"artifacts,omitempty"`
}

// Rail is the right «Фокус» column of Metis: active alerts, day timeline, and the cases focus.
type Rail struct {
	Date            string        `json:"date"`                      // YYYY-MM-DD in TZ
	TZ              string        `json:"tz"`                        // IANA timezone used for the day window
	IsToday         bool          `json:"isToday"`                   // true when Date matches today in TZ
	CalendarPartial bool          `json:"calendarPartial,omitempty"` // true when an external calendar needs sign-in
	Alerts          []RailAlert   `json:"alerts"`
	Today           []RailDayItem `json:"today"`
	Focus           Focus         `json:"focus"`
}

const alertDismissMarker = "человек: не важно"

// SnoozeAttention hides a case/alert from the rail until the given Unix millisecond timestamp and wakes it then.
func (s *Service) SnoozeAttention(ctx context.Context, userID, caseID string, until int64) error {
	now := s.d.Now()
	if until <= now.UnixMilli() {
		return httpx.Invalid("until", "Время напоминания должно быть в будущем")
	}
	c, err := s.GetCase(ctx, userID, caseID)
	if err != nil {
		return err
	}
	loc := markZone("")
	t := time.UnixMilli(until).In(loc)
	nowLocal := now.In(loc)
	when := t.Format("15:04")
	if t.YearDay() != nowLocal.YearDay() || t.Year() != nowLocal.Year() {
		when = t.Format("02.01 15:04")
	}
	why := "напомню в " + when
	attn := AttnFYI
	return s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		undoState, err := s.patchCaseState(ctx, q, c.ID, 0, casePatch{
			Attention:     &attn,
			AttentionWhy:  &why,
			AttentionTill: &until,
		})
		if err != nil {
			return err
		}
		status := c.Status
		if status == StatusFired {
			status = StatusActive
		}
		if _, err := q.Exec(ctx, `UPDATE dot_watch_items SET status = ?, wake_at = ?, updated_at = ? WHERE id = ?`,
			status, until, store.Ms(now), c.ID); err != nil {
			return err
		}
		_, err = s.appendCaseLog(ctx, q, userID, c.ID, CaseLogEntry{
			Actor:   "person",
			Kind:    "attention",
			Summary: "отложил до " + when,
			Why:     why,
		}, &undoOp{Restore: []undoRow{
			undoState,
			{Table: "dot_watch_items", ID: c.ID, Set: map[string]any{"status": c.Status, "wake_at": c.WakeAt}},
		}})
		return err
	})
}

// CaseRail builds the right «Фокус» column of Metis for today in the default timezone.
func (s *Service) CaseRail(ctx context.Context, userID string) (Rail, error) {
	return s.CaseRailForDate(ctx, userID, "", "")
}

// CaseRailForDate builds the right «Фокус» column of Metis for any calendar date (YYYY-MM-DD in IANA tz, default today MSK).
func (s *Service) CaseRailForDate(ctx context.Context, userID, dateStr, tzStr string) (Rail, error) {
	now := s.d.Now()
	nowMs := now.UnixMilli()
	loc := markZone(tzStr)
	tzName := loc.String()
	nowLocal := now.In(loc)
	todayStr := nowLocal.Format("2006-01-02")

	dayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	isToday := true
	if ds := strings.TrimSpace(dateStr); ds != "" {
		parsed, err := time.ParseInLocation("2006-01-02", ds, loc)
		if err != nil {
			return Rail{}, httpx.Invalid("date", "Ожидается дата в формате YYYY-MM-DD")
		}
		dayStart = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, loc)
		isToday = dayStart.Format("2006-01-02") == todayStr
	}
	dayEnd := dayStart.AddDate(0, 0, 1)
	dayStartMs := dayStart.UnixMilli()
	dayEndMs := dayEnd.UnixMilli()

	allCases, err := s.ListCases(ctx, userID, true)
	if err != nil {
		return Rail{}, err
	}
	focus, err := s.CaseFocus(ctx, userID)
	if err != nil {
		return Rail{}, err
	}

	out := Rail{
		Date:            dayStart.Format("2006-01-02"),
		TZ:              tzName,
		IsToday:         isToday,
		CalendarPartial: s.calendarNeedsSignin(ctx, userID),
		Alerts:          []RailAlert{},
		Today:           []RailDayItem{},
		Focus:           focus,
	}

	caseByID := make(map[string]Case, len(allCases))
	alertCaseIDs := make(map[string]bool)
	for _, c := range allCases {
		caseByID[c.ID] = c
	}

	// 1. Active burning alerts.
	type alertEntry struct {
		item    RailAlert
		isKey   bool
		imp     int
		created int64
	}
	var alerts []alertEntry
	for _, c := range allCases {
		if !caseOpen(c) {
			continue
		}
		isAlertKey := hasKeyKind(c.Keys, KeyAlert)
		dismissed := c.State.Attention == AttnFYI && c.State.Importance <= 2 && strings.Contains(c.State.AttentionWhy, alertDismissMarker)
		snoozed := c.State.Attention == AttnFYI && c.State.AttentionUntil > nowMs
		if dismissed || snoozed {
			continue
		}
		isHotFocus := c.State.Importance >= 5 && c.State.Attention == AttnWaitsMe && (c.State.AttentionUntil == 0 || c.State.AttentionUntil > nowMs)
		if !isAlertKey && (!isHotFocus || outdated(c, now)) {
			continue
		}
		started := firstPositive(c.CreatedAt, c.State.CreatedAt, c.UpdatedAt)
		dur := formatElapsedRu(nowMs - started)
		prefix := "Алерт"
		if isAlertKey {
			prefix = alertSourceLabel(c.Keys)
		}
		sub := prefix
		if dur != "" {
			sub += " · горит " + dur
		}
		alerts = append(alerts, alertEntry{
			item: RailAlert{
				CaseID:        c.ID,
				Title:         c.Title,
				Sub:           sub,
				StartedAt:     started,
				Text:          caseSummaryText(c),
				CardMessageID: c.State.CardMessageID,
				Artifacts:     artifactsOfLinks(c.Links, c.State.CardMessageID),
			},
			isKey:   isAlertKey,
			imp:     c.State.Importance,
			created: started,
		})
		alertCaseIDs[c.ID] = true
	}
	sort.SliceStable(alerts, func(i, j int) bool {
		if alerts[i].isKey != alerts[j].isKey {
			return alerts[i].isKey
		}
		if alerts[i].imp != alerts[j].imp {
			return alerts[i].imp > alerts[j].imp
		}
		return alerts[i].created < alerts[j].created
	})
	seenAlert := map[string]bool{}
	for _, a := range alerts {
		same := false
		for _, k := range focusKeys(caseByID[a.item.CaseID]) {
			same = same || seenAlert[k]
			seenAlert[k] = true
		}
		if !same {
			out.Alerts = append(out.Alerts, a.item)
		}
	}

	// 2. Day timeline items from case marks.
	// Note: an active alert on a case MUST NOT hide meetings/deadlines of that same case.
	seenCaseInToday := make(map[string]bool)
	seenSlot := make(map[string]bool)
	hasLiveEvent := false

	for _, c := range allCases {
		doneCase := c.State.Phase == PhaseResolved || c.Status == StatusDone
		cancelledCase := c.State.Phase == PhaseCancelled || c.Status == StatusArchived
		if cancelledCase {
			continue
		}
		for _, m := range c.Marks {
			if m.Status == MarkCancelled || m.Status == MarkMoved || m.Status == MarkDone {
				continue
			}
			at := m.At
			if at < dayStartMs || at >= dayEndMs {
				continue
			}
			tLocal := time.UnixMilli(at).In(loc)
			hhmm := tLocal.Format("15:04")
			title := stripAlarmPrefix(firstNonEmpty(strings.TrimSpace(m.Label), c.Title))
			canon := canonicalMarkLabel(title)
			if canon == "" {
				canon = strings.ToLower(title)
			}
			slotKey := canon + "|" + hhmm
			if seenSlot[slotKey] {
				continue
			}
			seenSlot[slotKey] = true
			seenCaseInToday[c.ID] = true

			switch m.Kind {
			case MarkEvent, MarkRecurring:
				endAt := m.EndAt
				if endAt <= at && m.DurationMs > 0 {
					endAt = at + m.DurationMs
				}
				past := false
				if endAt > at {
					past = endAt <= nowMs
				} else {
					past = at+30*60_000 <= nowMs
				}
				live := !past && at <= nowMs && (endAt == 0 || nowMs < endAt)
				if live {
					hasLiveEvent = true
				}
				kind := "ev"
				sub := formatEventSub(at, endAt, nowMs, loc)
				out.Today = append(out.Today, RailDayItem{
					ID:        "mark:" + m.ID,
					CaseID:    c.ID,
					MessageID: c.State.CardMessageID,
					Kind:      kind,
					Time:      hhmm,
					StartAt:   at,
					EndAt:     endAt,
					Title:     title,
					Past:      past,
					Done:      doneCase || m.Status == MarkDone,
					Sub:       sub,
					Text:      caseSummaryText(c),
					Link:      meetingLinkOfCase(c),
					People:    peopleOfMembers(c.Members),
					Artifacts: artifactsOfLinks(c.Links, c.State.CardMessageID),
				})
			case MarkDeadline, MarkWindow, MarkAwaiting:
				if m.Precision == PrecWeek || m.Precision == PrecMonth {
					continue
				}
				done := doneCase || m.Status == MarkDone
				past := done || at < nowMs
				sub := hhmm
				if done {
					sub += " · сделано"
				} else if at < nowMs {
					sub += " · просрочено"
				} else {
					sub += " · " + formatRemainingRu(at-nowMs)
				}
				out.Today = append(out.Today, RailDayItem{
					ID:        "mark:" + m.ID,
					CaseID:    c.ID,
					MessageID: c.State.CardMessageID,
					Kind:      "task",
					Time:      hhmm,
					StartAt:   at,
					EndAt:     m.EndAt,
					Title:     title,
					Past:      past,
					Done:      done,
					Sub:       sub,
					Text:      caseSummaryText(c),
					Artifacts: artifactsOfLinks(c.Links, c.State.CardMessageID),
				})
			}
		}
	}

	// 3. Target day's meeting & agenda cards from feed messages (looking back 14 days so meetings announced
	// earlier still appear on their scheduled day).
	lookbackMs := dayStart.AddDate(0, 0, -14).UnixMilli()
	for _, msg := range s.todayFeedResults(ctx, userID, lookbackMs) {
		if msg.Result == nil {
			continue
		}
		if msg.Result.Kind == "meeting" && msg.Result.Meeting != nil {
			mt := msg.Result.Meeting
			if mt.StartsAt < dayStartMs || mt.StartsAt >= dayEndMs {
				continue
			}
			tLocal := time.UnixMilli(mt.StartsAt).In(loc)
			hhmm := tLocal.Format("15:04")
			title := stripAlarmPrefix(firstNonEmpty(strings.TrimSpace(mt.Subject), strings.TrimSpace(msg.Result.Title), "Встреча"))
			canon := canonicalMarkLabel(title)
			if canon == "" {
				canon = strings.ToLower(title)
			}
			slotKey := canon + "|" + hhmm
			if seenSlot[slotKey] {
				continue
			}
			seenSlot[slotKey] = true
			past := false
			if mt.EndsAt > mt.StartsAt {
				past = mt.EndsAt <= nowMs
			} else {
				past = mt.StartsAt+30*60_000 <= nowMs
			}
			if !past && mt.StartsAt <= nowMs {
				hasLiveEvent = true
			}
			var ppl []RailPerson
			for _, p := range mt.Participants {
				if strings.TrimSpace(p.Name) == "" {
					continue
				}
				ppl = append(ppl, RailPerson{Name: p.Name, AvatarURL: p.AvatarURL})
			}
			var arts []RailArtifact
			for _, a := range mt.Artifacts {
				arts = append(arts, RailArtifact{Title: a.Title, Meta: a.Details, URL: a.URL})
			}
			var link *RailLink
			if u := firstNonEmpty(mt.JoinURL, mt.LocationURL); u != "" {
				link = railLinkFromURL(u, mt.Location)
			}
			out.Today = append(out.Today, RailDayItem{
				ID:        "msg:" + msg.ID,
				CaseID:    msg.WatchItemID,
				MessageID: msg.ID,
				Kind:      "ev",
				Time:      hhmm,
				StartAt:   mt.StartsAt,
				EndAt:     mt.EndsAt,
				Title:     title,
				Past:      past,
				Sub:       formatEventSub(mt.StartsAt, mt.EndsAt, nowMs, loc),
				Text:      firstNonEmpty(strings.Join(mt.Prep, " · "), clip(msg.Body, 220)),
				Link:      link,
				People:    ppl,
				Artifacts: arts,
			})
		} else if msg.Result.Kind == "agenda" && len(msg.Result.Agenda) > 0 {
			for idx, ag := range msg.Result.Agenda {
				if ag.StartsAt < dayStartMs || ag.StartsAt >= dayEndMs {
					continue
				}
				tLocal := time.UnixMilli(ag.StartsAt).In(loc)
				hhmm := tLocal.Format("15:04")
				agTitle := stripAlarmPrefix(strings.TrimSpace(ag.Title))
				canon := canonicalMarkLabel(agTitle)
				if canon == "" {
					canon = strings.ToLower(agTitle)
				}
				slotKey := canon + "|" + hhmm
				if seenSlot[slotKey] {
					continue
				}
				seenSlot[slotKey] = true
				kind := "task"
				if ag.Tone == "meeting" {
					kind = "ev"
				}
				past := false
				if ag.EndsAt > ag.StartsAt {
					past = ag.EndsAt <= nowMs
				} else {
					past = ag.StartsAt < nowMs
				}
				out.Today = append(out.Today, RailDayItem{
					ID:        fmt.Sprintf("ag:%s:%d", msg.ID, idx),
					CaseID:    msg.WatchItemID,
					MessageID: msg.ID,
					Kind:      kind,
					Time:      hhmm,
					StartAt:   ag.StartsAt,
					EndAt:     ag.EndsAt,
					Title:     agTitle,
					Past:      past,
					Sub:       firstNonEmpty(ag.Subtitle, hhmm),
					Text:      ag.Subtitle,
				})
			}
		}
	}

	// 4. Current focus & parallel items from Focus cases (ONLY when viewing today — no fake "now" on other dates).
	if isToday {
		nowAdded := hasLiveEvent
		parCount := 0
		for _, f := range focus.Items {
			if alertCaseIDs[f.CaseID] || seenCaseInToday[f.CaseID] {
				continue
			}
			c := caseByID[f.CaseID]
			dur := shortDueLabel(f)
			if !nowAdded {
				nowAdded = true
				sub := "Сейчас"
				if f.DueLabel != "" {
					sub += " · " + f.DueLabel
				}
				out.Today = append(out.Today, RailDayItem{
					ID:        "focus:" + f.CaseID,
					CaseID:    f.CaseID,
					MessageID: f.CardMessageID,
					Kind:      "now",
					Time:      nowLocal.Format("15:04"),
					StartAt:   nowMs,
					Title:     f.Title,
					Duration:  dur,
					Sub:       sub,
					Text:      firstNonEmpty(f.Why, caseSummaryText(c)),
					Artifacts: artifactsOfLinks(c.Links, f.CardMessageID),
				})
				continue
			}
			if parCount >= 3 {
				break
			}
			parCount++
			sub := "параллельно"
			if f.DueLabel != "" {
				sub += " · " + f.DueLabel
			}
			out.Today = append(out.Today, RailDayItem{
				ID:        "par:" + f.CaseID,
				CaseID:    f.CaseID,
				MessageID: f.CardMessageID,
				Kind:      "par",
				StartAt:   nowMs + int64(parCount),
				Title:     f.Title,
				Duration:  dur,
				Sub:       sub,
				Text:      firstNonEmpty(f.Why, caseSummaryText(c)),
				Artifacts: artifactsOfLinks(c.Links, f.CardMessageID),
			})
		}
	}

	sort.SliceStable(out.Today, func(i, j int) bool {
		if out.Today[i].StartAt != out.Today[j].StartAt {
			return out.Today[i].StartAt < out.Today[j].StartAt
		}
		return dayKindRank(out.Today[i].Kind) < dayKindRank(out.Today[j].Kind)
	})

	return out, nil
}

func dayKindRank(k string) int {
	switch k {
	case "ev":
		return 0
	case "task":
		return 1
	case "now":
		return 2
	case "par":
		return 3
	default:
		return 4
	}
}

func caseOpen(c Case) bool {
	return c.State.Phase != PhaseResolved &&
		c.State.Phase != PhaseCancelled &&
		c.Status != StatusDone &&
		c.Status != StatusArchived
}

func hasKeyKind(keys []CaseKey, kind string) bool {
	for _, k := range keys {
		if k.Kind == kind {
			return true
		}
	}
	return false
}

func alertSourceLabel(keys []CaseKey) string {
	for _, k := range keys {
		if k.Kind != KeyAlert {
			continue
		}
		switch {
		case strings.HasPrefix(k.Value, "argo:"):
			return "ArgoCD"
		case strings.HasPrefix(k.Value, "grafana:"):
			return "Grafana"
		case strings.HasPrefix(k.Value, "radar:"):
			return "Radar"
		case strings.HasPrefix(k.Value, "posthog:"):
			return "PostHog"
		}
	}
	return "Прод"
}

func caseSummaryText(c Case) string {
	if s := strings.TrimSpace(c.State.AttentionWhy); s != "" && !strings.HasPrefix(s, "человек:") {
		return s
	}
	for i := len(c.Facts) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(c.Facts[i].Text); s != "" {
			return clip(s, 240)
		}
	}
	return clip(strings.TrimSpace(c.Notes), 240)
}

func firstPositive(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func formatElapsedRu(ms int64) string {
	if ms < 60_000 {
		return "только что"
	}
	mins := int(ms / 60_000)
	if mins < 60 {
		return fmt.Sprintf("%d мин", mins)
	}
	hours := mins / 60
	if hours < 24 {
		return fmt.Sprintf("%d ч", hours)
	}
	days := hours / 24
	return fmt.Sprintf("%d д", days)
}

func formatRemainingRu(ms int64) string {
	if ms <= 0 {
		return "сейчас"
	}
	mins := int((ms + 59_999) / 60_000)
	if mins < 60 {
		return fmt.Sprintf("через %d мин", mins)
	}
	hours := mins / 60
	rem := mins % 60
	if rem == 0 {
		return fmt.Sprintf("через %d ч", hours)
	}
	return fmt.Sprintf("через %d ч %d мин", hours, rem)
}

func formatEventSub(startAt, endAt, nowMs int64, loc *time.Location) string {
	startStr := time.UnixMilli(startAt).In(loc).Format("15:04")
	span := startStr
	if endAt > startAt {
		span += "–" + time.UnixMilli(endAt).In(loc).Format("15:04")
	}
	if endAt > startAt && endAt <= nowMs {
		return span + " · прошла"
	}
	if endAt <= startAt && startAt+30*60_000 <= nowMs {
		return span + " · прошла"
	}
	if startAt <= nowMs {
		return span + " · идёт"
	}
	return span + " · " + formatRemainingRu(startAt-nowMs)
}

func shortDueLabel(f FocusItem) string {
	if f.Overdue {
		return "просрочено"
	}
	if s := strings.TrimSpace(f.DueLabel); s != "" && len([]rune(s)) <= 16 {
		return s
	}
	return ""
}

func peopleOfMembers(members []CaseMember) []RailPerson {
	var out []RailPerson
	for _, m := range members {
		if m.Role == RoleMe {
			continue
		}
		name := firstNonEmpty(strings.TrimSpace(m.Name), strings.TrimSpace(m.PersonRef))
		if name == "" {
			continue
		}
		nick := ""
		if strings.HasPrefix(m.PersonRef, "@") {
			nick = m.PersonRef
		}
		out = append(out, RailPerson{
			Name: name,
			Role: strings.TrimSpace(m.Via),
			Nick: nick,
		})
	}
	return out
}

func meetingLinkOfCase(c Case) *RailLink {
	for _, k := range c.Keys {
		if k.Kind == KeyURL && isCallURL(k.Value) {
			return railLinkFromURL(k.Value, "")
		}
	}
	for _, l := range c.Links {
		if isCallURL(l.RefID) {
			return railLinkFromURL(l.RefID, l.Title)
		}
	}
	return nil
}

func isCallURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	return strings.Contains(u, "meet.google.com") ||
		strings.Contains(u, "telemost.yandex") ||
		strings.Contains(u, "kontur.ru") ||
		strings.Contains(u, "ktalk.ru") ||
		strings.Contains(u, "zoom.us") ||
		strings.Contains(u, "t.me/")
}

func railLinkFromURL(raw, fallback string) *RailLink {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" {
		return nil
	}
	host := strings.ToLower(u.Host)
	provider := fallback
	switch {
	case strings.Contains(host, "meet.google.com"):
		provider = "Google Meet"
	case strings.Contains(host, "telemost.yandex"):
		provider = "Яндекс Телемост"
	case strings.Contains(host, "ktalk.ru") || strings.Contains(host, "kontur.ru"):
		provider = "Контур Толк"
	case strings.Contains(host, "zoom.us"):
		provider = "Zoom"
	case strings.Contains(host, "t.me"):
		provider = "Telegram"
	default:
		if provider == "" {
			provider = host
		}
	}
	label := provider
	if label == "" {
		label = raw
	}
	return &RailLink{Label: label, Provider: provider, URL: raw}
}

func artifactsOfLinks(links []ItemLink, cardMessageID string) []RailArtifact {
	var out []RailArtifact
	for _, l := range links {
		if isCallURL(l.RefID) {
			continue
		}
		title := firstNonEmpty(strings.TrimSpace(l.Title), strings.TrimSpace(l.RefID))
		if title == "" {
			continue
		}
		a := RailArtifact{Title: title, Meta: l.RefKind}
		if strings.HasPrefix(l.RefID, "http://") || strings.HasPrefix(l.RefID, "https://") {
			a.URL = l.RefID
		} else if cardMessageID != "" {
			a.MessageID = cardMessageID
		}
		out = append(out, a)
		if len(out) >= 4 {
			break
		}
	}
	return out
}

func stripAlarmPrefix(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	for _, pfx := range []string{"будильник:", "будильник —", "будильник -", "alarm:"} {
		if strings.HasPrefix(low, pfx) {
			return strings.TrimSpace(s[len(pfx):])
		}
	}
	return s
}

// SourceStatusLine describes one user connection for the dynamic [OK]/[SIGNIN] catalog.
type SourceStatusLine struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Status     string `json:"status"` // OK | SIGNIN
	Detail     string `json:"detail,omitempty"`
	IsCalendar bool   `json:"isCalendar,omitempty"`
}

func (s *Service) userSourceStatuses(ctx context.Context, userID string) []SourceStatusLine {
	if s.d.Sources == nil {
		return nil
	}
	conns, err := s.d.Sources.OwnConnections(ctx, userID)
	if err != nil {
		return nil
	}
	out := make([]SourceStatusLine, 0, len(conns))
	for _, c := range conns {
		low := strings.ToLower(c.Name + " " + c.Kind + " " + c.Origin)
		isCal := strings.Contains(low, "calendar") || strings.Contains(low, "календар") || strings.Contains(low, "gcal") || strings.Contains(low, "caldav")
		st := SourceStatusLine{
			ID:         c.ID,
			Name:       firstNonEmpty(c.Name, c.Kind, c.ID),
			Kind:       c.Kind,
			Status:     "OK",
			IsCalendar: isCal,
		}
		if oa, err := s.d.Sources.OAuth(ctx, c.ID); err == nil {
			oas := strings.ToLower(strings.TrimSpace(oa.Status))
			if oas == "relogin" || oas == "expired" || oas == "disconnected" || oas == "revoked" || oas == "error" || (oas != "" && oas != "connected" && oas != "active" && oas != "ok" && oa.LastError != "") {
				st.Status = "SIGNIN"
				st.Detail = firstNonEmpty(oa.LastError, oa.Status)
			}
		}
		out = append(out, st)
	}
	return out
}

func (s *Service) calendarNeedsSignin(ctx context.Context, userID string) bool {
	partial, _ := s.calendarCoverage(ctx, userID)
	return partial
}

// calendarCoverage returns (partialSignin, missing) for the user's configured calendar connectors.
func (s *Service) calendarCoverage(ctx context.Context, userID string) (bool, bool) {
	if s.d.Sources == nil {
		return false, false
	}
	hasCal := false
	for _, st := range s.userSourceStatuses(ctx, userID) {
		if !st.IsCalendar {
			continue
		}
		hasCal = true
		if st.Status == "SIGNIN" {
			return true, false
		}
	}
	return false, !hasCal
}

func (s *Service) todayFeedResults(ctx context.Context, userID string, sinceMs int64) []Message {
	rows, err := s.d.DB.Query(ctx, `SELECT id, watch_item_id, body, result_json, created_at FROM dot_messages
		WHERE user_id = ? AND role = ? AND created_at >= ? AND result_json <> '' AND COALESCE(card_hidden, 0) = 0 ORDER BY created_at DESC LIMIT 120`,
		userID, RoleDot, sinceMs)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var raw string
		if rows.Scan(&m.ID, &m.WatchItemID, &m.Body, &raw, &m.CreatedAt) != nil {
			continue
		}
		var res Result
		if json.Unmarshal([]byte(raw), &res) != nil {
			continue
		}
		if res.Kind == "meeting" || res.Kind == "agenda" {
			m.Result = &res
			out = append(out, m)
		}
	}
	return out
}
