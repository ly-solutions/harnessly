package dot

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// CaseReceipt is the postcondition observed by the agent stand. It contains
// the scenario's own references, never IDs allocated by the temporary store.
type CaseReceipt struct {
	Status string
	Cases  []map[string]any
	Marks  []map[string]any
}

const fixtureOwner = "eval-case-owner"

type fixtureCase struct {
	ref   string
	ids   map[string]string
	start Case
	card  Message
}

// EvaluateCaseReport runs one submitted report through the normal receiver.
// The evaluator cannot take a service or an existing DB. It starts no worker,
// connectors or notification transport, and cannot finish a queued follow-up
// on behalf of the agent.
func EvaluateCaseReport(ctx context.Context, rawFixture, event string, rawReport json.RawMessage, implicit bool) (*CaseReceipt, error) {
	var fixture CaseFixture
	if err := json.Unmarshal([]byte(fixtureTimes(rawFixture)), &fixture); err != nil {
		return nil, err
	}
	if len(fixture.Cases) == 0 {
		return nil, fmt.Errorf("case fixture without a case")
	}
	var e BusDeltaContext
	if err := json.Unmarshal([]byte(event), &e); err != nil {
		return nil, err
	}
	at, err := time.Parse(time.RFC3339, e.At)
	if err != nil {
		return nil, err
	}
	var wire machineReport
	if err = json.Unmarshal(rawReport, &wire); err != nil {
		return nil, err
	}
	if implicit {
		wire.Outcome = OutcomeQuiet
	}
	dir, err := os.MkdirTemp("", "eval-case-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(dir, "stand.db"), store.Options{Log: log})
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err = db.S().CreateUser(ctx, &store.User{ID: fixtureOwner, Email: "eval-case@example.org"}); err != nil {
		return nil, err
	}
	now := at.Add(time.Minute)
	s := New(Deps{DB: db, Now: func() time.Time { return now }, Log: log, PersonName: fixture.Person})
	scope := map[string]fixtureCase{}
	var seeded []fixtureCase
	cardCount := 0
	for _, sample := range fixture.Cases {
		if sample.ID == "" || scope[sample.ID].ref != "" {
			return nil, fmt.Errorf("missing or duplicate fixture case id %q", sample.ID)
		}
		c, err := s.seedFixtureCase(ctx, sample, fixture.Cards[sample.ID])
		if err != nil {
			return nil, err
		}
		if c.card.ID != "" {
			cardCount++
		}
		seeded = append(seeded, c)
		scope[sample.ID] = c
	}
	// Translate only typed references. Quoted words and message content are
	// part of the evidence and must remain byte-for-byte unchanged.
	for _, artifact := range wire.Artifacts {
		if artifact["kind"] == "layers" {
			replaceFixtureRefs(artifact["layers"], scope, seeded[0].ref)
		} else if artifact["kind"] == "watch_done" {
			for _, key := range []string{"id", "externalRef"} {
				id, _ := artifact[key].(string)
				if c, ok := scope[id]; ok {
					artifact[key] = c.start.ID
				}
			}
		}
	}
	runID, err := s.receiveFixtureReport(ctx, seeded, fixture, e, event, wire)
	if err != nil {
		return nil, err
	}
	var result CaseReceipt
	var cards, cases int
	err = db.QueryRow(ctx, `SELECT status, (SELECT COUNT(*) FROM dot_messages WHERE user_id=?),
		(SELECT COUNT(*) FROM dot_watch_items WHERE user_id=? AND kind=?) FROM dot_worker_runs WHERE id=?`,
		fixtureOwner, fixtureOwner, KindCase, runID).Scan(&result.Status, &cards, &cases)
	if err != nil {
		return nil, err
	}
	if result.Status != RunDone {
		return &result, nil
	}
	for _, c := range seeded {
		after, err := s.GetCase(ctx, fixtureOwner, c.start.ID)
		if err != nil {
			return nil, err
		}
		row := result.record(c, after)
		row["extraCases"], row["extraCards"] = cases-len(seeded), cards-cardCount
		if c.card.ID != "" {
			msg, err := s.getMessage(ctx, fixtureOwner, c.card.ID)
			if err != nil {
				return nil, err
			}
			row["draft"], row["edited"] = msg.PreparedAction != nil, msg.Body != c.card.Body
		}
	}
	return &result, nil
}

func replaceFixtureRefs(value any, scope map[string]fixtureCase, ref string) {
	switch x := value.(type) {
	case map[string]any:
		if target, ok := x["case"].(string); ok && target != "" {
			ref = target
		}
		for k, v := range x {
			id, ok := v.(string)
			if !ok {
				replaceFixtureRefs(v, scope, ref)
				continue
			}
			switch k {
			case "id", "case":
				if c, ok := scope[id]; ok {
					x[k] = c.start.ID
				}
			case "supersedes", "anchor":
				if target := scope[ref].ids[id]; target != "" {
					x[k] = target
				}
			}
		}
	case []any:
		for _, v := range x {
			replaceFixtureRefs(v, scope, ref)
		}
	}
}

func (s *Service) seedFixtureCase(ctx context.Context, sample Case, body string) (fixtureCase, error) {
	result := fixtureCase{ref: sample.ID, ids: map[string]string{}}
	c, err := s.CreateWatchItem(ctx, fixtureOwner, WatchItem{Kind: KindCase, Title: sample.Title, Notes: sample.Notes})
	if err != nil {
		return result, err
	}
	if err := s.ensureCaseState(ctx, s.d.DB, c); err != nil {
		return result, err
	}
	if _, err = s.AddCaseKeys(ctx, fixtureOwner, c.ID, sample.Keys); err != nil {
		return result, err
	}
	for _, member := range sample.Members {
		member.ID = ""
		if err = s.UpsertCaseMember(ctx, fixtureOwner, c.ID, member); err != nil {
			return result, err
		}
	}
	for _, fact := range sample.Facts {
		ref := fact.ID
		fact.ID = ""
		id, err := s.AddCaseFact(ctx, fixtureOwner, c.ID, fact, "")
		if err != nil {
			return result, err
		}
		if ref != "" {
			result.ids[ref] = id
		}
	}
	for _, m := range sample.Marks {
		ref := m.ID
		m.ID, m.CaseID = "", ""
		saved, _, err := s.UpsertMark(ctx, fixtureOwner, c.ID, m, "stand", "")
		if err != nil {
			return result, err
		}
		if ref != "" {
			result.ids[ref] = saved.ID
		}
	}
	if body != "" {
		result.card, err = s.AppendMessage(ctx, Message{UserID: fixtureOwner, WatchItemID: c.ID, Role: RoleDot, Body: body})
		if err != nil {
			return result, err
		}
	}
	st := sample.State
	if st.Phase == "" {
		st.Phase = PhaseOpen
	}
	if st.Attention == "" {
		st.Attention = AttnFYI
	}
	if st.Attention == AttnWaitsMe && st.AttentionUntil == 0 {
		st.AttentionUntil = s.d.Now().Add(6 * time.Hour).UnixMilli()
	}
	_, err = s.patchCaseState(ctx, s.d.DB, c.ID, 0, casePatch{Phase: &st.Phase, Attention: &st.Attention,
		AttentionTill: &st.AttentionUntil, AttentionWhy: &st.AttentionWhy, WaitingOn: &st.WaitingOn,
		Importance: &st.Importance, CardMessageID: &result.card.ID})
	if err != nil {
		return result, err
	}
	result.start, err = s.GetCase(ctx, fixtureOwner, c.ID)
	return result, err
}

func (s *Service) receiveFixtureReport(ctx context.Context, cases []fixtureCase, fixture CaseFixture, e BusDeltaContext, prompt string, wire machineReport) (string, error) {
	head := cases[0].start.WatchItem
	target := head.ID
	if fixture.Unassigned {
		if fixture.Wake {
			return "", fmt.Errorf("an alarm needs a target")
		}
		target = ""
	}
	now := s.d.Now()
	source, trigger := SourceExternal, TriggerDelta
	if e.Mine {
		source = SourceOwn
	}
	if fixture.Wake {
		trigger = TriggerWake
		head.WakeAt = now.UnixMilli()
		raw, _ := json.Marshal(head)
		prompt = string(raw)
	}
	run, err := s.QueueRun(ctx, fixtureOwner, trigger, source, "stand:"+e.EventID, target, prompt)
	if err != nil {
		return "", err
	}
	if !fixture.Wake {
		ev, _ := caseEventOf(run)
		if !fixture.Unassigned {
			for _, c := range cases[1:] {
				s.linkCaseEvent(ctx, run, c.start.ID, ev, "in stand prompt", 1)
			}
		}
		if !s.saveFilterVerdict(ctx, run.ID, FilterVerdict{Passed: true, Rule: "case", P: 1}) {
			return "", fmt.Errorf("could not admit case fixture")
		}
	}
	policy, ok := s.AssessmentPolicy(ctx, run, now)
	if !ok || policy == nil {
		return "", fmt.Errorf("missing assessment policy for case fixture")
	}
	encoded, err := json.Marshal(policy)
	if err != nil {
		return "", err
	}
	wire.RunID, wire.ResultToken = run.ID, rand.Text()
	if _, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?,result_token_hash=?,report_policy=?,started_at=? WHERE user_id=? AND id=?`,
		RunRunning, hashToken(wire.ResultToken), string(encoded), now.UnixMilli(), fixtureOwner, run.ID); err != nil {
		return "", err
	}
	rep := ReportOf(run.ID, wire.ResultToken, wire.Summary, wire.Outcome, wire.Body, wire.Error)
	rep.RoutineState, rep.RoutineArtifacts = wire.State, wire.Artifacts
	applyReportArtifacts(&rep, wire.Artifacts, now)
	if _, err = s.HandleReport(ctx, rep); err != nil {
		return "", err
	}
	return run.ID, nil
}

func (r *CaseReceipt) record(c fixtureCase, after Case) map[string]any {
	refs := map[string]string{}
	for ref, id := range c.ids {
		refs[id] = ref
	}
	changed := c.start.State.Phase != after.State.Phase ||
		!reflect.DeepEqual(c.start.Facts, after.Facts) || !reflect.DeepEqual(c.start.Marks, after.Marks)
	replaced := map[string]string{}
	var disputed []string
	active := map[string]string{}
	for _, f := range after.Facts {
		if f.ReplacedBy == "" && f.DisputedWith == "" {
			active[f.ID] = f.Text
		}
	}
	for _, f := range after.Facts {
		if ref := refs[f.ID]; ref != "" {
			if f.ReplacedBy != "" {
				replaced[ref] = active[f.ReplacedBy]
			}
			if f.DisputedWith != "" {
				disputed = append(disputed, ref)
			}
		}
	}
	// Tie a replacement to the actual supersession chain, not to an agent-
	// supplied key or a similarly named mark on the same day.
	previous := map[string]string{}
	for _, m := range after.Marks {
		if m.SupersededBy != "" {
			previous[m.SupersededBy] = m.ID
		}
	}
	waiting, deadlines := 0, 0
	for _, m := range after.Marks {
		if !m.live() {
			continue
		}
		origin := m.ID
		for range len(previous) {
			if previous[origin] == "" {
				break
			}
			origin = previous[origin]
		}
		if m.Kind == MarkAwaiting {
			waiting++
		}
		if m.Kind == MarkDeadline {
			deadlines++
		}
		mark := map[string]any{"case": c.ref, "kind": m.Kind, "prior": refs[origin], "moved": origin != m.ID, "hours": float64(m.DurationMs) / 3600000}
		if m.At != 0 {
			when := time.UnixMilli(m.At).In(markZone(m.TZ))
			mark["date"], mark["time"] = when.Format(time.DateOnly), when.Format("15:04")
		}
		r.Marks = append(r.Marks, mark)
	}
	row := map[string]any{"case": c.ref, "changed": changed, "waiting": waiting, "deadlines": deadlines,
		"waitsMe": after.State.Attention == AttnWaitsMe, "closed": after.Status == StatusDone || after.Status == StatusArchived,
		"replaced": replaced, "disputed": disputed}
	r.Cases = append(r.Cases, row)
	return row
}
