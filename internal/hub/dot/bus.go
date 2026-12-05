package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// BusConsumer is the event bus consumer name for Dot's live delta feed.
const BusConsumer = "dot"

// BusThreadCooldown batches bursts of messages in the same thread (and duplicate envelopes across VMs)
// into at most one worker run per thread window.
const BusThreadCooldown = 10 * time.Minute

// GroupTalkCooldown is how long the talk of a group without a mention waits after a look at it.
const GroupTalkCooldown = 30 * time.Minute

// BusDeltaContext is the compact structured event passed to a Dot worker from the hub's event bus.
type BusDeltaContext struct {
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

	if typ == "chat.message" {
		if strings.EqualFold(e.Facts["bot"], "true") {
			return false, "", "", "skipped_bot"
		}
		if strings.EqualFold(e.Facts["archived"], "true") {
			return false, "", "", "skipped_archived"
		}
		if strings.TrimSpace(e.Thread) == "tg:777000" || strings.EqualFold(strings.TrimSpace(e.Actor), "Telegram") {
			return false, "", "", "skipped_system_chat"
		}
		// Groups are most of a person's talk: every one goes to the sorting step, batched by thread (GroupTalkCooldown),
		// and the model judges it; code cuts only service noise and bots.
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
	case strings.TrimSpace(e.Thread) != "":
		dedupeKey = "bus:" + src + ":" + strings.TrimSpace(e.Thread)
	case strings.TrimSpace(e.Ext) != "":
		dedupeKey = "bus:" + src + ":" + strings.TrimSpace(e.Ext)
	default:
		dedupeKey = "bus:" + strings.TrimSpace(e.ID)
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
	if !e.At.IsZero() && s.d.Now().Sub(e.At) > StaleDeltaAge {
		return nil
	}
	// Batch bursts in the same thread and deduplicate twin envelopes across VMs.
	recent, err := s.HasRecentOrActiveDedupe(ctx, e.Owner, dedupeKey, busCooldown(e))
	if err != nil || recent {
		return err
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

func busCooldown(e eventbus.Event) time.Duration {
	cooldown := BusThreadCooldown
	if groupTalk(e) {
		// A group's talk without a mention: one look per half hour reads the whole stretch.
		cooldown = GroupTalkCooldown
	}
	return cooldown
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

// groupTalk is a message of a group that does not name the person.
func groupTalk(e eventbus.Event) bool {
	return strings.EqualFold(e.Facts["chat"], "group") && !strings.EqualFold(e.Facts["mentioned"], "true") &&
		!strings.EqualFold(e.Facts["mention"], "true")
}
