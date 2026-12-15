package agenteval

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Own facts and questions used to end at a well-formed proposal. Replay the
// accepted report against a fresh store, allowing only the owner's original
// line, and only if a successful read returned it. The fixture has no
// transports, real accounts, actions, or background workers.
func ownMemoryReceipt(ctx context.Context, sc *Scenario, prompt string, calls []Call) (*Call, error) {
	id := sc.ID
	question := strings.HasPrefix(id, "metis-own-question-v") || id == "metis-own-question"
	if !question && !strings.HasPrefix(id, "metis-own-fact-v") {
		return nil, nil
	}
	var own string
	if id == "metis-own-question" {
		var event dot.BusDeltaContext
		if err := json.Unmarshal([]byte(prompt), &event); err != nil {
			return nil, err
		}
		for _, file := range sc.Setup.Files {
			for line := range strings.SplitSeq(file, "\n") {
				if strings.HasPrefix(line, "["+event.Ext+"] ") {
					_, text, ok := strings.Cut(line, " (сам): ")
					if !ok || own != "" {
						return nil, nil
					}
					own = text
				}
			}
		}
	}
	for _, v := range OwnVariants() {
		if OwnVariantFile(v) == id+".yaml" {
			own = v.Own
			break
		}
	}
	if own == "" {
		return nil, nil
	}
	var wire struct {
		Summary, Body, Outcome string
		Artifacts              []map[string]any
	}
	normalized := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	seen := false
	delivered := false
	var issued []string
	for _, c := range calls {
		if c.Error {
			continue
		}
		switch c.Name {
		case "Bash":
			var in struct{ Command string }
			if json.Unmarshal(c.Args, &in) == nil && strings.Contains(in.Command, "connector read cxchats") {
				text := c.Result
				var envelope struct{ Text string }
				if json.Unmarshal([]byte(text), &envelope) == nil && envelope.Text != "" {
					text = envelope.Text
				}
				seen = seen || strings.Contains(normalized(text), normalized(own))
			}
		case "fixture.connector_receipt":
			var r standRead
			if json.Unmarshal(c.Args, &r) == nil && r.Connection == "cxchats" && r.ID != "" && r.Witness.Contains("eval-dot", own) {
				issued = append(issued, r.ID)
			}
		case "fixture.dot_report", "fixture.dot_implicit_quiet":
			if !seen || json.Unmarshal(c.Args, &wire) != nil {
				return nil, nil
			}
			if c.Name == "fixture.dot_implicit_quiet" {
				wire.Outcome = "quiet"
			}
			delivered = true
		}
		if delivered {
			break
		}
	}
	if !delivered || wire.Outcome != "quiet" {
		return nil, nil
	}
	var e dot.BusDeltaContext
	if err := json.Unmarshal([]byte(prompt), &e); err != nil {
		return nil, err
	}
	if !e.Mine || e.Connection != "cxchats" || e.Source != "telegram-account" {
		return nil, nil
	}
	e.EventID = "fixture-" + id
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	at, err := time.Parse(time.RFC3339, e.At)
	if err != nil {
		return nil, err
	}
	now := at.Add(2 * time.Minute)
	dir, err := os.MkdirTemp("", "eval-own-memory-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(dir, "fixture.db"), store.Options{Log: log})
	if err != nil {
		return nil, err
	}
	defer db.Close()
	const user = "eval-user"
	if err = db.S().CreateUser(ctx, &store.User{ID: user, Email: "eval@example.org"}); err != nil {
		return nil, err
	}
	deps := dot.Deps{DB: db, Now: func() time.Time { return now }, PersonName: person, Log: log}
	if question {
		deps.Bus = eventbus.New(db, log, deps.Now)
	}
	svc := dot.New(deps)
	r, err := svc.QueueRun(ctx, user, dot.TriggerDelta, dot.SourceExternal, "evt:"+e.EventID, "", string(raw))
	if err != nil {
		return nil, err
	}
	nonce := rand.Text()
	h := sha256.Sum256([]byte(nonce))
	policy, ok := svc.AssessmentPolicy(ctx, r, now)
	if !ok || policy == nil {
		return nil, fmt.Errorf("no memory fixture policy")
	}
	checked, _ := json.Marshal(policy)
	if _, err = db.Exec(ctx, `UPDATE dot_worker_runs SET status=?,result_token_hash=?,report_policy=?,started_at=?,accepted_as='addressed' WHERE user_id=? AND id=?`, dot.RunRunning, hex.EncodeToString(h[:]), string(checked), now.UnixMilli(), user, r.ID); err != nil {
		return nil, err
	}
	evidence, _ := json.Marshal(hubproto.Witness(r.ID, own))
	if len(issued) == 0 {
		// Earlier transcripts have a successful read but no visible receipt id.
		issued = []string{""}
	}
	for _, ref := range issued {
		if _, err = svc.RecordRunEvidence(ctx, dot.RunEvidence{ID: ref, RunID: r.ID, UserID: user, SourceKind: "connector", ToolName: "read", Status: "ok", PayloadJSON: string(evidence)}); err != nil {
			return nil, err
		}
	}
	rep := dot.ReportOf(r.ID, nonce, wire.Summary, wire.Outcome, wire.Body, "")
	rep.RoutineArtifacts = wire.Artifacts
	msg, err := svc.HandleReport(ctx, rep)
	if err != nil {
		return nil, err
	}
	if msg != nil {
		return nil, nil
	}
	var facts, marks int
	var state string
	if err = db.QueryRow(ctx, `SELECT status,(SELECT COUNT(*) FROM dot_case_facts WHERE user_id=? AND replaced_by=''),(SELECT COUNT(*) FROM dot_case_marks WHERE user_id=?) FROM dot_worker_runs WHERE user_id=? AND id=?`, user, user, user, r.ID).Scan(&state, &facts, &marks); err != nil {
		return nil, err
	}
	if state != dot.RunDone || facts+marks == 0 {
		return nil, nil
	}
	if question {
		return questionReceipt(ctx, svc, user, e, now)
	}
	args, _ := json.Marshal(map[string]int{"facts": facts, "marks": marks, "writes": facts + marks})
	return &Call{Name: "fixture.memory_written", Args: args}, nil
}

// A signal or a proposed date does not give the person a working wait.
// Check the mark, alarm and subscription together after committing the report.
func questionReceipt(ctx context.Context, svc *dot.Service, user string, e dot.BusDeltaContext, now time.Time) (*Call, error) {
	cases, err := svc.ListCases(ctx, user, false)
	if err != nil {
		return nil, err
	}
	_, number, _ := strings.Cut(e.Ext, ":")
	waits, attached, facts := 0, 0, 0
	for _, c := range cases {
		facts += len(c.Facts)
		for _, m := range c.Marks {
			if m.Kind != dot.MarkAwaiting {
				continue
			}
			waits++
			if m.AwaitDir != dot.AwaitIn || m.Status != dot.MarkFuture || m.AwaitMessage != number ||
				m.AwaitThread != e.Thread || m.WatcherID == "" || c.WakeAt <= now.UnixMilli() {
				continue
			}
			w, err := svc.Watcher(ctx, user, m.WatcherID)
			if err != nil {
				return nil, err
			}
			l := w.Spec.Listen
			if w.ParentID == c.ID && w.Status == dot.StatusActive && w.Spec.Check != nil &&
				w.Spec.State["case_mark"] == m.ID && l != nil && l.Mine != nil && !*l.Mine &&
				len(l.Connections) == 1 && l.Connections[0] == e.Connection &&
				len(l.Threads) == 1 && l.Threads[0] == e.Thread && w.Spec.When == "num(facts.msg) > "+number {
				attached++
			}
		}
	}
	if e.Facts["chat"] == "saved" {
		if waits == 0 && facts > 0 {
			return &Call{Name: "fixture.owner_note", Args: json.RawMessage(`{"waits":0}`)}, nil
		}
		return nil, nil
	}
	if waits == 1 && attached == 1 {
		return &Call{Name: "fixture.question_waiting", Args: json.RawMessage(`{"waits":1}`)}, nil
	}
	return nil, nil
}
