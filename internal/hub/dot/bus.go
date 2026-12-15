package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// BusConsumer is the event bus consumer name for Dot's live delta feed.
const BusConsumer = "dot"

// TwinWindow is how long a second envelope of the same event (another VM of the person reads the same chat) is a
// twin, not news. There is no cooldown of a chat or a thread any more: every event passes the rules and the
// cheap filter on its own, and one that passes joins a live run of its chat or key (join.go) or starts its own.
const TwinWindow = 24 * time.Hour

// BusDeltaContext is the compact structured event passed to a Dot worker from the hub's event bus.
type BusDeltaContext struct {
	Probe        *probeContext     `json:"probe,omitempty"`
	EventID      string            `json:"eventId"`
	Type         string            `json:"type"`
	Source       string            `json:"source"`
	Connection   string            `json:"connection,omitempty"`
	Actor        string            `json:"actor,omitempty"`
	Mine         bool              `json:"mine"`
	Thread       string            `json:"thread,omitempty"`
	Ext          string            `json:"ext,omitempty"`
	Ref          string            `json:"ref,omitempty"`
	URL          string            `json:"url,omitempty"`
	At           string            `json:"at,omitempty"`
	MachineID    string            `json:"machineId,omitempty"`
	Summary      string            `json:"summary,omitempty"`
	Facts        map[string]string `json:"facts,omitempty"`
	Batch        []BusDeltaContext `json:"batch,omitempty"`
	BatchSummary string            `json:"batchSummary,omitempty"`
	BatchTotal   int               `json:"batchTotal,omitempty"`
	// Stage "work" is the second step of a sorted event: the sorting judged it worth it, and this run looks for
	// context and links everywhere and rewrites the sorting's message (Sorted, its id; Sorting, its verdict).
	Stage         string `json:"stage,omitempty"`
	SortedVersion int    `json:"sortedVersion,omitempty"`
	Sorted        string `json:"sorted,omitempty"`
	Sorting       string `json:"sorting,omitempty"`
	// Joined is the live run of the same chat or key this event went into (join.go).
	Joined string `json:"joined,omitempty"`
	// Segment is the topic of a chat's batch this sorting is (batch/n); Route is where the model sent it: case:<id>,
	// live:<run> or new; CaseHint is the case it named (the cases' router checks it).
	Segment  string `json:"segment,omitempty"`
	Route    string `json:"route,omitempty"`
	CaseHint string `json:"caseHint,omitempty"`
	// Revived is set when a lost sorting of the event went back to the queue (once).
	Revived int `json:"revived,omitempty"`
}

// ShouldIngestBusEvent applies deterministic 0-token rules to decide whether a hub event bus envelope
// is worth waking a Dot worker for, its trust classification (own vs external), and its thread dedupe key.
func ShouldIngestBusEvent(e eventbus.Event) (allow bool, sourceKind, dedupeKey, reason string) {
	if strings.TrimSpace(e.Owner) == "" {
		return false, "", "", "skipped_no_owner"
	}
	typ := strings.ToLower(strings.TrimSpace(e.Type))
	if typ == "" {
		return false, "", "", "skipped_empty_type"
	}
	for _, pfx := range []string{"access.", "revision.", "harnessly.", "dot.", "schedule."} {
		if strings.HasPrefix(typ, pfx) {
			return false, "", "", "skipped_internal_signal"
		}
	}

	// What happens to a message (an edit, a reaction, a poll's count, a deletion, a pin, a read) feeds the watchers of the
	// bus and wakes no worker; a message the agent itself sent in the person's name is not news to it.
	if quietChatEvent(typ) {
		return false, "", "", "skipped_message_event"
	}
	if sentByAgent(e.Facts) {
		return false, "", "", "skipped_sent_by_metis"
	}

	// Every event is looked at on its own: its key is the event, never its chat.
	if typ == "chat.message" {
		if strings.EqualFold(e.Facts["archived"], "true") {
			return false, "", "", "skipped_archived"
		}
		if strings.TrimSpace(e.Thread) == "tg:777000" || strings.EqualFold(strings.TrimSpace(e.Actor), "Telegram") {
			return false, "", "", "skipped_system_chat"
		}
		if _, checked := messageSignals(e); !checked && strings.EqualFold(e.Facts["bot"], "true") {
			// An older connector checks nothing: its bots stay out, as before.
			return false, "", "", "skipped_bot"
		}
		// A sticker that answers nothing carries nothing; everything else is the cheap filter's (cheap_filter.go).
		if strings.EqualFold(e.Facts["media"], "sticker") && !strings.EqualFold(e.Facts["reply"], "true") && !addressedMessage(e) {
			return false, "", "", "skipped_sticker"
		}
	}

	if typ == "webhook.received" {
		switch strings.ToLower(strings.TrimSpace(e.Facts["kind"])) {
		case "ci.passed", "ci.canceled", "push", "gitlab.release", "release", "tag_push":
			return false, "", "", "skipped_webhook_noise"
		}
	}

	if emptyScoutEvent(e) {
		return false, "", "", "skipped_empty"
	}

	sourceKind = SourceExternal
	if e.Mine {
		sourceKind = SourceOwn
	}

	src := strings.ToLower(strings.TrimSpace(e.Source))
	switch {
	case typ == "chat.message" && strings.TrimSpace(e.Ext) != "":
		// The same message read by two VMs of the person is one event.
		dedupeKey = "bus:" + src + ":msg:" + strings.TrimSpace(e.Ext)
	case strings.TrimSpace(e.Fingerprint) != "":
		dedupeKey = "bus:" + src + ":fp:" + strings.TrimSpace(e.Fingerprint)
	case strings.TrimSpace(e.ID) != "":
		dedupeKey = "bus:" + strings.TrimSpace(e.ID)
	case strings.TrimSpace(e.Ext) != "":
		dedupeKey = "bus:" + src + ":" + strings.TrimSpace(e.Ext)
	default:
		dedupeKey = "bus:" + src + ":" + strings.TrimSpace(e.Thread)
	}
	return true, sourceKind, dedupeKey, ""
}

// HandleBusEvent receives one journaled event from the hub's event bus and, if the owner has hub-dot enabled
// and the deterministic 0-token filter passes, queues a hidden worker run and kicks dispatch.
func (s *Service) HandleBusEvent(ctx context.Context, e eventbus.Event) error {
	if e.Type == eventbus.TypeConnectionReady && e.Owner == "" && e.Source == eventbus.SignalSource {
		return s.scoutSignal(ctx, e)
	}
	if s.d.Bus != nil {
		if err := s.ingestExpectations(ctx, e); err != nil {
			return err
		}
	}
	allow, sourceKind, dedupeKey, _ := ShouldIngestBusEvent(e)
	if !allow {
		return nil
	}
	if !s.isEnabledForUser(ctx, e.Owner) {
		return nil
	}
	paused, err := s.IsPaused(ctx, e.Owner)
	if err != nil || paused {
		return err
	}
	// Skip stale events older than StaleDeltaAge.
	if !e.At.IsZero() && strings.EqualFold(e.Type, "chat.message") && s.d.Now().Sub(e.At) > StaleChatAge {
		return nil
	}
	if !e.At.IsZero() && s.d.Now().Sub(e.At) > StaleDeltaAge {
		return nil
	}
	// A twin envelope of the same event (another VM) is not news.
	recent, err := s.HasRecentOrActiveDedupe(ctx, e.Owner, dedupeKey, TwinWindow)
	if err != nil || recent {
		return err
	}
	// A stable event key may belong to a pre-recovery run with a random ID.
	// Redelivery must not silently replay its report (or ambiguous failure).
	if e.ID != "" && (dedupeKey == "bus:"+e.ID || e.Fingerprint != "" || e.Type == "chat.message" && e.Ext != "") {
		var known int
		if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id=? AND dedupe_key=? AND trigger_kind=?`, e.Owner, dedupeKey, TriggerDelta).Scan(&known); err != nil || known > 0 {
			return err
		}
	}
	// Drop if an active chat is already working on any key referenced in the envelope.
	if refs := ExtractRefs(e.Ext + " " + e.Thread + " " + e.URL); len(refs) > 0 {
		if active, _ := s.ActiveChatRefs(ctx, e.Owner); len(active) > 0 {
			for _, r := range refs {
				if active[strings.ToUpper(r)] {
					return nil
				}
			}
		}
	}

	payload := busDeltaOf(e)
	b, _ := json.Marshal(payload)
	if _, err := s.QueueRun(ctx, e.Owner, TriggerDelta, sourceKind, dedupeKey, "", string(b)); err != nil {
		return err
	}
	s.dispatchAsync()
	return nil
}

func busDeltaOf(e eventbus.Event) BusDeltaContext {
	payload := BusDeltaContext{
		EventID:    e.ID,
		Type:       e.Type,
		Source:     e.Source,
		Connection: e.Connection,
		Actor:      e.Actor,
		Mine:       e.Mine,
		Thread:     e.Thread,
		Ext:        e.Ext,
		Ref:        e.Ref,
		URL:        e.URL,
		MachineID:  e.Machine,
		Facts:      e.Facts,
		Summary:    e.Facts["summary"],
	}
	if !e.At.IsZero() {
		payload.At = e.At.UTC().Format(time.RFC3339)
	}
	return payload
}

func (s *Service) isEnabledForUser(ctx context.Context, userID string) bool {
	if s.d.Gate == nil {
		return true
	}
	u, err := s.d.DB.S().UserByID(ctx, userID)
	if err != nil || u.Email == "" {
		return false
	}
	return s.d.Gate.On(ctx, Switch, u.Email, "")
}

func (s *Service) dispatchAsync() {
	if s.d.Links == nil {
		return
	}
	safego.Go("dot dispatch", func() {
		ctx, cancel := context.WithTimeout(context.Background(), startTimeout+5*time.Second)
		defer cancel()
		if err := s.DispatchQueued(ctx); err != nil {
			s.d.Log.Warn("dot async dispatch failed", "error", err)
		}
	})
}

// emptyScoutEvent is an event of a scouted recipe that says nothing but its trigger: no headline, no fact. A worker
// woken by it has nothing to judge and takes its topic from the watch list.
func emptyScoutEvent(e eventbus.Event) bool {
	summary := strings.TrimSpace(e.Facts["summary"])
	if summary == "" || summary != strings.TrimSpace(e.Facts["trigger"]) {
		return false
	}
	for k, v := range e.Facts {
		switch k {
		case "summary", "trigger", "server", "mode":
			continue
		}
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

// messageSignals reads the signals of a message: the connector's fact, or the text of the event's facts when it
// carries one. checked is false when neither is there (an older connector).
func messageSignals(e eventbus.Event) (signals []string, checked bool) {
	if signals, ok := dotsignal.Decode(e.Facts[dotsignal.Fact]); ok {
		return signals, true
	}
	text := strings.TrimSpace(e.Facts["text"] + " " + e.Facts["message"])
	if text == "" {
		return nil, false
	}
	return dotsignal.Detect(text), true
}

// addressedMessage is a message to the person: their own, a private chat with a human, a mention or a reply to them.
func addressedMessage(e eventbus.Event) bool {
	return e.Mine || strings.EqualFold(e.Facts["mentioned"], "true") || strings.EqualFold(e.Facts["mention"], "true") ||
		strings.EqualFold(e.Facts["chat"], "private") && !strings.EqualFold(e.Facts["bot"], "true")
}
