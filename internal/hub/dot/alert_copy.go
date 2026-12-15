package dot

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// A monitoring bot may post an alert to a room, then mirror it to another
// room with an explicit escalation. Keep all measured values, timestamps,
// destinations and links in the signature. Only elapsed time and a separate,
// recognised request for attention may vary. Never match by title alone.
const alertCopyWindow = 10 * time.Minute

var mirrorTime = regexp.MustCompile(`(?i)^((?:[^·\n]{1,80} · )?(?:crit|critical|warn|warning) · (?:[01][0-9]|2[0-3]):[0-5][0-9]) · ([0-9]+[ms](?: [0-9]+s)?)$`)

func monitoringCopy(e BusDeltaContext, owner, text string, urgent bool) *publication {
	if e.Type != "chat.message" || e.Source != "telegram-account" || e.EventID == "" || e.Actor == "" || e.Connection == "" || e.Thread == "" || owner == "" || e.Mine || e.Facts["bot"] != "true" || e.Facts["forwarded"] == "true" || e.Stage != "" || e.Joined != "" || len(e.Batch) > 0 {
		return nil
	}
	when, err := time.Parse(time.RFC3339, e.At)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n")
	if len(lines) > 2 && strings.TrimSpace(lines[1]) == "" {
		switch normalizeEvidence(lines[0]) {
		case "срочно посмотри", "посмотри срочно", "urgent":
			urgent = true
			lines = lines[2:]
		}
	}
	if len(lines) < 5 || !(strings.HasPrefix(lines[0], "🔴 ") || strings.HasPrefix(lines[0], "🟡 ")) {
		return nil
	}
	clock := mirrorTime.FindStringSubmatch(strings.TrimSpace(lines[1]))
	if len(clock) != 3 {
		return nil
	}
	elapsed, err := time.ParseDuration(strings.ReplaceAll(clock[2], " ", ""))
	if err != nil || elapsed < 0 || elapsed > alertCopyWindow {
		return nil
	}
	details := strings.Join(lines[2:], "\n")
	if strings.Count(details, "https://") < 2 {
		return nil
	}
	date := when.Add(-elapsed).In(mskZone).Format("2006-01-02")
	scope, _ := json.Marshal([]string{"monitor-v1", owner, e.MachineID, e.Connection, e.Actor, date, lines[0], clock[1], details})
	state := "normal"
	if urgent {
		state = "urgent"
	}
	return &publication{id: hashToken(string(scope)), at: when.UnixMilli(), fingerprint: state, mirror: true}
}

func (s *Service) monitorPublication(ctx context.Context, r WorkerRun, rep *WorkerReport) *publication {
	if r.TriggerKind != TriggerDelta || r.WatchItemID != "" || r.RecoverAt > 0 || rep.Quiet || rep.Error != "" || rep.AutoStartTask || len(rep.WatchDone) > 0 || len(rep.WatchUpserts) > 0 || len(rep.Actions) > 0 || rep.Attachment != nil {
		return nil
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(r.PromptContext), &e) != nil || e.Facts["bot"] != "true" || e.Source != "telegram-account" {
		return nil
	}
	return monitoringCopy(e, r.UserID, s.runText(ctx, r), rep.Urgent)
}

func (p *publication) mirrorDecision(at int64, prior string) string {
	if p.at-at > alertCopyWindow.Milliseconds() {
		return "new"
	}
	if p.at < at {
		return "superseded"
	}
	if p.fingerprint == "urgent" && prior == "normal" {
		return "escalate"
	}
	return "same_state"
}

// A replay uses the same publication identity and transition, scoped to
// this replay only. Keep the escalation on the existing message.
func (s *Service) mergeReplayCopy(ctx context.Context, r *replayRow, index int, rep *WorkerReport) {
	current := &r.Events[index]
	if current.Message == nil || current.ThreadOf != "" || current.Event.Facts["bot"] != "true" {
		return
	}
	e := busDeltaOf(current.Event)
	raw, _ := json.Marshal(e)
	p := s.monitorPublication(ctx, WorkerRun{UserID: r.owner, TriggerKind: TriggerDelta, PromptContext: string(raw)}, rep)
	if p == nil {
		return
	}
	current.AlertGroup = p.id
	current.AlertPriority = p.fingerprint
	for i := index - 1; i >= 0; i-- {
		previous := &r.Events[i]
		if previous.Message == nil || previous.AlertGroup != p.id {
			continue
		}
		switch p.mirrorDecision(store.Ms(previous.Event.At), previous.AlertPriority) {
		case "new":
			return
		case "escalate":
			updated := *current.Message
			updated.ID = previous.Message.ID
			updated.Importance = max(updated.Importance, previous.Message.Importance)
			previous.Message = &updated
			previous.AlertPriority = p.fingerprint
			current.AlertUpdate = "escalated"
			current.Note = "Повышена срочность уже показанного алерта"
		default:
			current.AlertUpdate = "repeat"
			current.Note = "Та же тревога уже показана"
		}
		current.Message = nil
		return
	}
}
