package convo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

type switchLauncher struct {
	*fakeLauncher
	prepareErr, commitErr        error
	prepared, committed, aborted int
	model                        wire.Model
	provider                     wire.Provider
	resume                       bool
	onPrepare                    func()
}

func (s *switchLauncher) PrepareReplacement(_ context.Context, _ wire.Conversation, p wire.Provider, m wire.Model, resume bool) (Replacement, error) {
	s.prepared++
	s.provider, s.model, s.resume = p, m, resume
	if s.onPrepare != nil {
		s.onPrepare()
	}
	if s.prepareErr != nil {
		return nil, s.prepareErr
	}
	return s, nil
}
func (s *switchLauncher) Commit() error {
	if s.commitErr != nil {
		return s.commitErr
	}
	s.committed++
	return nil
}
func (s *switchLauncher) Abort() { s.aborted++ }

func switchRig(t *testing.T) (*rig, *switchLauncher) {
	r, _ := handoffRig(t)
	launch := &switchLauncher{fakeLauncher: r.launcher}
	r.rt.d.Launcher = launch
	r.rt.d.Profiles = fakeProfiles{via: wire.ProviderClaude, configured: true}
	r.rt.d.Models = func(p wire.Provider) []wire.AgentModel {
		if p == wire.ProviderCodex {
			return []wire.AgentModel{{ID: "gpt-test", Efforts: []wire.Effort{wire.EffortHigh}}}
		}
		return []wire.AgentModel{{ID: "sonnet", Efforts: []wire.Effort{wire.EffortLow}}}
	}
	return r, launch
}

func TestAgentSwitchWaitsForCaller(t *testing.T) {
	r, l := switchRig(t)
	r.user("first")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.agentPlays(switchAnswers)
	low := wire.EffortLow
	cmd := wire.ModelCmd{OpID: "change", ID: r.id, Model: "sonnet", Effort: &low}
	for range 2 {
		if got := r.rt.SwitchModel(context.Background(), cmd, wire.ProviderClaude, ""); got.R != wire.ResultAccepted {
			t.Fatal(got)
		}
	}
	if got := r.rt.SwitchModel(context.Background(), cmd, wire.ProviderClaude, "glm"); got.Code != wire.RefuseConflict {
		t.Fatal(got)
	}
	r.send("later", "next please", wire.ModeQueue)
	r.tick(3 * time.Second)
	if p := r.record().PendingModel; p == nil || p.Applying || p.Provider != wire.ProviderClaude || len(r.pane.calls) != 0 || l.prepared != 0 {
		t.Fatalf("while busy: %+v %v", p, r.pane.calls)
	}
	r.say("done")
	r.turnEnd()
	r.idle()
	r.hook("stop")
	if !reflect.DeepEqual(r.pane.calls, []string{"line:/model sonnet", "line:/effort low", "line:next please"}) {
		t.Fatal(r.pane.calls)
	}
	if rec := r.record(); rec.PendingModel != nil || len(rec.ModelLog) != 1 || rec.ModelLog[0].ToProvider != wire.ProviderClaude {
		t.Fatalf("log %+v", rec.ModelLog)
	}
}

func TestAgentSwitchRefusedBeforeReplacement(t *testing.T) {
	r, l := switchRig(t)
	r.open()
	r.settle(wire.StateReady)
	for _, cmd := range []struct {
		wire.ModelCmd
		Provider wire.Provider
		Profile  string
	}{
		{wire.ModelCmd{OpID: "m1", ID: r.id, Model: "glm-5"}, wire.ProviderCodex, "glm"},
		{wire.ModelCmd{OpID: "m2", ID: r.id, Model: "glm-5"}, wire.ProviderClaude, ""},
		{wire.ModelCmd{OpID: "m3", ID: r.id, Model: "gpt-test"}, wire.ProviderCodex, "missing"},
	} {
		if got := r.rt.SwitchModel(context.Background(), cmd.ModelCmd, cmd.Provider, cmd.Profile); got.R != wire.ResultRefused {
			t.Fatal(got)
		}
	}
	l.prepareErr = errors.New("unavailable")
	cmd := wire.ModelCmd{OpID: "change", ID: r.id, Model: "grok-build"}
	if got := r.rt.SwitchModel(context.Background(), cmd, wire.ProviderCodex, "xai"); got.R != wire.ResultAccepted {
		t.Fatal(got)
	}
	r.send("after", "do not send on old model", wire.ModeQueue)
	r.tick(3 * time.Second)
	rec := r.record()
	if l.prepared != 1 || l.committed != 0 || len(l.ended) != 0 || rec.Provider != wire.ProviderClaude || rec.PendingModel != nil ||
		rec.Queue.Paused == nil || rec.Queue.Paused.Reason != wire.PausedNeedsTarget || len(r.pane.calls) != 0 || rec.Queue.Count != 1 {
		t.Fatalf("bad failure: %+v %+v", rec.Queue, l)
	}
	if len(rec.ModelLog) != 1 || rec.ModelLog[0].Refused == nil || rec.ModelLog[0].To.Profile != "xai" {
		t.Fatal(rec.ModelLog)
	}
}

func TestAgentSwitchRejectsLateAccountRemoval(t *testing.T) {
	r, l := switchRig(t)
	r.open()
	r.settle(wire.StateReady)
	l.onPrepare = func() { r.rt.d.Profiles = fakeProfiles{via: wire.ProviderClaude, configured: false} }
	got := r.rt.SwitchModel(context.Background(), wire.ModelCmd{OpID: "late", ID: r.id, Model: "glm-5"}, wire.ProviderClaude, "glm")
	if got.R != wire.ResultAccepted {
		t.Fatal(got)
	}
	r.tick(3 * time.Second)
	if l.committed != 0 || l.aborted != 1 || r.record().PendingModel != nil || len(r.pane.calls) != 0 {
		t.Fatalf("%+v", l)
	}
}

func TestAgentSwitchPreservesHistoryAndDraft(t *testing.T) {
	r, l := switchRig(t)
	first, _ := r.twoTurns()
	high := wire.EffortHigh
	cmd := wire.ModelCmd{OpID: "change", ID: r.id, Model: "grok-build", Effort: &high}
	if got := r.rt.SwitchModel(context.Background(), cmd, wire.ProviderCodex, "xai"); got.R != wire.ResultAccepted {
		t.Fatal(got)
	}
	r.pane.screen = withInput(t, "unfinished")
	l.commitErr = typist.ErrInputOccupied
	r.tick(3 * time.Second)
	if l.prepared != 0 || l.committed != 0 || len(r.pane.calls) > 0 || r.record().PendingModel == nil {
		t.Fatalf("draft %+v", l)
	}
	r.idle()
	r.tick(3 * time.Second)
	if l.aborted != 1 || l.committed != 0 || len(r.pane.calls) > 0 {
		t.Fatalf("draft at cutover %+v", l)
	}
	l.commitErr = nil
	r.tick(3 * time.Second)
	rec := r.recordOf(r.id)
	if l.committed != 1 || l.resume || len(l.launched) != 0 || rec.Session != "s1" || rec.Provider != wire.ProviderCodex || rec.Model == nil || rec.Model.Profile != "xai" || !sameEffort(rec.Model.Effort, &high) || rec.PendingModel != nil {
		t.Fatalf("switch %+v %+v", l, rec.ModelLog)
	}
	c := r.rt.actor(r.id).c
	data, err := os.ReadFile(c.handoffArtifact)
	if err != nil || strings.Count(string(data), "first question") != 1 || !strings.Contains(string(data), "second answer") {
		t.Fatalf("history: %v %s", err, data)
	}
	if _, ok := c.fd.Entry(wire.ClaudeEntryID(first, 0)); !ok {
		t.Fatal("old entry disappeared")
	}
	for _, call := range r.pane.calls {
		if strings.Contains(call, "first question") {
			t.Fatal("replayed the old prompt")
		}
	}
	if got := r.rt.SwitchModel(context.Background(), cmd, wire.ProviderCodex, "xai"); got.R != wire.ResultAccepted || l.committed != 1 {
		t.Fatal(got)
	}
}

func TestAgentSwitchPersistsProfileAndEffort(t *testing.T) {
	r, l := switchRig(t)
	r.open()
	r.settle(wire.StateReady)
	high := wire.EffortHigh
	cmd := wire.ModelCmd{OpID: "account", ID: r.id, Model: "grok-build", Effort: &high}
	if got := r.rt.SwitchModel(context.Background(), cmd, wire.ProviderCodex, "xai"); got.R != wire.ResultAccepted {
		t.Fatal(got)
	}
	r.rt.Stop()
	original := r.deps
	r.deps = func(d *Deps) {
		original(d)
		d.Launcher = l
		d.Profiles = fakeProfiles{via: wire.ProviderClaude, configured: true}
	}
	r.restart()
	if p := r.record().PendingModel; p == nil || p.Profile != "xai" || p.Provider != wire.ProviderCodex || !sameEffort(p.Effort, &high) {
		t.Fatalf("restored %+v", p)
	}
	for i := 0; i < 60 && l.committed == 0; i++ {
		r.tick(time.Second)
	}
	if rec := r.record(); l.committed != 1 || rec.Model == nil || rec.Model.Profile != "xai" || rec.Provider != wire.ProviderCodex || rec.PendingModel != nil || len(r.pane.calls) != 0 {
		t.Fatalf("after restart %+v %+v", rec.Model, l)
	}
}

func TestAgentSwitchHistoryCursor(t *testing.T) {
	r := newRig(t)
	id := r.user("source")
	r.say("prior reply")
	r.turnEnd()
	stamp, ok := stampFile(r.path)
	if !ok {
		t.Fatal("no transcript")
	}
	original := r.path
	r.path = r.dir + "/active.jsonl"
	if err := writeFile(r.path, ""); err != nil {
		t.Fatal(err)
	}
	r.user("new request")
	r.say("current reply")
	r.turnEnd()
	r.open()
	c := r.rt.actor(r.id).c
	c.previous = []previousTranscript{{Path: original, Provider: wire.ProviderClaude, Size: stamp.Size}}
	c.fd.Close()
	c.openFeed()
	c.fd.Load()
	turns, ok := c.fd.Turns("", 10)
	if !ok || len(turns.Turns) != 2 || turns.Turns[0].ID != wire.ClaudeEntryID(id, 0) {
		t.Fatalf("history %+v", turns)
	}
	if u := c.fd.Poll(); len(u.Steps) != 0 {
		t.Fatal("paging re-emitted a prompt")
	}
}

func TestModelSwitchPickerAndToolsShareOneOperation(t *testing.T) {
	r, l := switchRig(t)
	r.open()
	r.settle(wire.StateReady)
	const body = `{"opId":"picker","id":"%s","provider":"codex","profile":"xai","model":"grok-build","effort":"high"}`
	command, err := wire.DecodeCommand(wire.OpModel, []byte(fmt.Sprintf(body, r.id)))
	if err != nil {
		t.Fatal(err)
	}
	req := command.(wire.ModelCmd)
	if got := r.do(req); got.R != wire.ResultAccepted {
		t.Fatal(got)
	}
	p := r.record().PendingModel
	if p == nil || p.Provider != wire.ProviderCodex || p.Profile != "xai" || r.record().Provider != wire.ProviderClaude {
		t.Fatalf("pending %+v", p)
	}
	retry := req
	retry.Profile = ""
	if got := r.do(retry); got.Code != wire.RefuseConflict {
		t.Fatal("opId reused for another account", got)
	}
	retry.OpID = "racing"
	retry.Model = "gpt-test"
	if got := r.do(retry); got.Code != wire.RefuseConflict {
		t.Fatal("pending request overwritten", got)
	}
	req.Provider, req.Profile = "", ""
	if got := r.rt.SwitchModel(context.Background(), req, wire.ProviderCodex, "xai"); got.R != wire.ResultAccepted {
		t.Fatal(got)
	}
	r.tick(3 * time.Second)
	cv := r.record()
	if l.committed != 1 || l.prepared != 1 || cv.PendingModel != nil || cv.Provider != wire.ProviderCodex || cv.Model.Profile != "xai" || cv.ID != r.id || len(cv.ModelLog) != 1 {
		t.Fatalf("not applied exactly once %+v, %+v", cv.ModelLog, l)
	}
}

func TestModelSwitchHonorsLivePermissions(t *testing.T) {
	r, l := switchRig(t)
	r.open()
	r.settle(wire.StateReady)
	c := r.rt.actor(r.id).c
	c.rec.RunsIn = wire.PermissionPlan
	saved := wire.Model{ID: "sonnet"}
	saved.Permission = wire.PermissionBypass
	c.rec.Model = &saved
	req := wire.ModelCmd{OpID: "safe", ID: r.id, Provider: wire.ProviderCodex, Model: "gpt-test"}
	if got := r.do(req); got.R != wire.ResultAccepted {
		t.Fatal(got)
	}
	if c.rec.PendingModel == nil || c.rec.PendingModel.Permission != wire.PermissionPlan {
		t.Fatal(c.rec.PendingModel)
	}
	l.onPrepare = func() { c.rec.RunsIn = wire.PermissionAsk }
	r.tick(3 * time.Second)
	if l.prepared != 1 || l.model.Permission != wire.PermissionPlan || l.committed != 0 || l.aborted != 1 || c.rec.PendingModel != nil {
		t.Fatalf("stale launch: %+v", l)
	}
}
