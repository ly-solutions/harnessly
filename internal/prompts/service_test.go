package prompts

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/tmux"
)

func TestScheduleNothingForAnEmptyQueue(t *testing.T) {
	r := newRig(t, "", Tab{})
	r.svc.Schedule("tab-1", 0)
	if len(r.clock.pending()) != 0 {
		t.Fatal("a delivery was scheduled for an empty queue")
	}
}

func TestBusyAgentWaitsForItsTurnToEnd(t *testing.T) {
	r := newRig(t, tui(t, "claude-busy-spinner.ansi.txt"), Tab{CliState: StateBusy})
	_, _ = r.svc.Queue().Add("tab-1", "потом", nil)
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	if len(r.panes.sent()) != 0 || len(r.clock.pending()) != 0 {
		t.Fatal("a working agent was typed into, or retried without a transition")
	}
	// The keeper's watchdog looks again; the turn ended meanwhile.
	r.tabs.set("tab-1", func(tab *Tab) { tab.CliState = StateIdle })
	r.panes.setScreen(tui(t, "claude-idle-placeholder.ansi.txt"))
	if r.svc.PendingDelivery("tab-1") {
		t.Fatal("a delivery is pending, the watchdog would skip the tab")
	}
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	if got := r.panes.sent(); !reflect.DeepEqual(got, []string{"line:потом"}) {
		t.Fatalf("sent %v", got)
	}
}

func TestRetriesWhileTheScreenRefuses(t *testing.T) {
	draft := strings.Replace(tui(t, "claude-input-draft.ansi.txt"), "", "", 1)
	r := newRig(t, draft, Tab{})
	_, _ = r.svc.Queue().Add("tab-1", "моё", nil)
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	p := r.clock.pending()
	if len(p) != 1 || p[0].at.Sub(r.clock.Now()) != blockedRetry {
		t.Fatalf("a blocked delivery is retried in %v", p)
	}
	// Retries never stop while the message waits (no attempt limit): forty-odd blocked looks later it still retries.
	for i := 0; i < 45; i++ {
		r.clock.Advance(blockedRetry)
	}
	if len(r.clock.pending()) != 1 || len(r.panes.sent()) != 0 {
		t.Fatal("the retries stopped")
	}
	r.panes.setScreen(tui(t, "claude-idle-placeholder.ansi.txt"))
	r.clock.Advance(blockedRetry)
	if got := r.panes.sent(); !reflect.DeepEqual(got, []string{"line:моё"}) {
		t.Fatalf("sent %v", got)
	}
	// An unreadable screen is a short retry.
	_, _ = r.svc.Queue().Add("tab-1", "ещё", nil)
	r.panes.mu.Lock()
	r.panes.styled = func() (string, bool) { return "", false }
	r.panes.mu.Unlock()
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	if p := r.clock.pending(); len(p) != 1 || p[0].at.Sub(r.clock.Now()) != retryDelay {
		t.Fatalf("wait retry %v", p)
	}
}

func TestResumeOutcomes(t *testing.T) {
	r := newRig(t, "agent@host:~$ ", Tab{HasAgentSession: true})
	r.agents.running = false
	_, _ = r.svc.Queue().Add("tab-1", "x", nil)

	r.agents.resume = "busy-shell"
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	if p := r.clock.pending(); len(p) != 1 || p[0].at.Sub(r.clock.Now()) != blockedRetry {
		t.Fatalf("a shell still starting is not retried in 5 s: %v", p)
	}
	r.agents.resume = ResumeNoSession
	r.clock.Advance(blockedRetry)
	if !reflect.DeepEqual(r.agents.gaveUp, []string{"tab-1"}) || len(queueTexts(r, "tab-1")) != 1 {
		t.Fatalf("gave up %v", r.agents.gaveUp)
	}
	// No session at all: the launch is given up at once, the message stays queued.
	r2 := newRig(t, "agent@host:~$ ", Tab{})
	r2.agents.running = false
	_, _ = r2.svc.Queue().Add("tab-1", "x", nil)
	r2.svc.Schedule("tab-1", 0)
	r2.clock.Advance(0)
	if !reflect.DeepEqual(r2.agents.gaveUp, []string{"tab-1"}) || r2.agents.recovered != 1 || r2.agents.resumed != 0 {
		t.Fatalf("unrecoverable: %+v", r2.agents)
	}
	// A launch that gave up is left alone.
	r2.tabs.set("tab-1", func(tab *Tab) { tab.LaunchFailed = true })
	r2.svc.Schedule("tab-1", 0)
	r2.clock.Advance(0)
	if len(r2.agents.gaveUp) != 1 {
		t.Fatal("given up twice")
	}
}

func TestStartDeliversWhatWaitedThroughARestart(t *testing.T) {
	dir := t.TempDir()
	clock := newFakeClock()
	q := NewQueue(dir+"/queue.json", clock)
	_, _ = q.Add("tab-1", "до перезапуска", nil)
	q.Flush()

	r := newRig(t, tui(t, "claude-idle-placeholder.ansi.txt"), Tab{})
	r.svc = New(Config{Panes: r.panes, Tabs: r.tabs, Agents: r.agents, Events: r.events, Broadcast: r.bc, Clock: r.clock, QueueFile: dir + "/queue.json",
		Procs: Procs{Children: func(int) []int { return nil }, Args: func(int) (string, bool) { return "", false }, Environ: func(int) ([]string, bool) { return nil, false }}})
	if sync := r.svc.QueueSync(); sync.Type != "prompt-queue:sync" || len(sync.Queues["tab-1"]) != 1 {
		t.Fatalf("sync %+v", sync)
	}
	// The keeper schedules every tab once it has scanned them.
	r.svc.Schedule("tab-1", settleDelay)
	r.clock.Advance(settleDelay)
	if got := r.panes.sent(); !reflect.DeepEqual(got, []string{"line:до перезапуска"}) {
		t.Fatalf("sent %v", got)
	}
	r.svc.Stop()
}

func TestMarkNeedsInputFromScreen(t *testing.T) {
	menu := tui(t, "claude-switch-model-confirm.txt")
	r := newRig(t, menu, Tab{CliState: StateBusy})
	r.events.menuMoves = true
	if !r.svc.MarkNeedsInputFromScreen("tab-1") {
		t.Fatal("not moved")
	}
	r.panes.detail = tmux.PaneDetail{Width: 59, Height: 40}
	if r.svc.MarkNeedsInputFromScreen("tab-1") {
		t.Error("a narrow pane was read")
	}
	r.panes.detail = tmux.PaneDetail{Width: 120, Height: 40}
	r.tabs.set("tab-1", func(tab *Tab) { tab.CliState = StateNeedsInput })
	if r.svc.MarkNeedsInputFromScreen("tab-1") {
		t.Error("a tab already waiting moved")
	}
	r.tabs.set("tab-1", func(tab *Tab) { tab.CliState = StateIdle })
	r.panes.setScreen(tui(t, "claude-idle-placeholder.ansi.txt"))
	if r.svc.MarkNeedsInputFromScreen("tab-1") {
		t.Error("moved without a menu")
	}
	if n := len(r.events.events()); n != 1 {
		t.Errorf("%d transitions asked", n)
	}
}

func TestStepsKeepTheirOrder(t *testing.T) {
	c := newFakeClock()
	s := NewSteps(c)
	c.Advance(5 * time.Millisecond)
	s.Mark("taken")
	c.Advance(10 * time.Millisecond)
	s.Mark("enter")
	s.Mark("taken")
	raw, _ := s.MarshalJSON()
	if string(raw) != `{"taken":15,"enter":15}` {
		t.Errorf("got %s", raw)
	}
}

// a gone-looking agent whose pane processes cannot be read (a hung NFS folder) is not resumed: the queue
// waits and looks again, and delivers to the same agent once it reads as running.
func TestUnreadableAgentIsNotResumed(t *testing.T) {
	r := newRig(t, "agent@host:~$ ", Tab{HasAgentSession: true})
	r.agents.running = false
	r.agents.unreadable = true
	_, _ = r.svc.Queue().Add("tab-1", "после зависания", nil)
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	for range 10 {
		r.clock.Advance(blockedRetry)
	}
	if r.agents.resumed != 0 || len(r.panes.sent()) != 0 {
		t.Fatalf("resumed %d, sent %v while the agent could not be read", r.agents.resumed, r.panes.sent())
	}
	if p := r.clock.pending(); len(p) != 1 {
		t.Fatalf("the queue stopped looking: %v", p)
	}
	r.agents.unreadable = false
	r.agents.running = true
	r.panes.setScreen(tui(t, "claude-idle-placeholder.ansi.txt"))
	r.clock.Advance(blockedRetry)
	if r.agents.resumed != 0 || !reflect.DeepEqual(r.panes.sent(), []string{"line:после зависания"}) {
		t.Fatalf("resumed %d, sent %v", r.agents.resumed, r.panes.sent())
	}
}

// ten queues waiting on gone agents at once resume resumeBurst of them, the rest in later windows.
func TestResumesArePacedAcrossTabs(t *testing.T) {
	r := newRig(t, "agent@host:~$ ", Tab{HasAgentSession: true})
	r.agents.running = false
	r.agents.resume = "busy-shell" // keeps each tab retrying without launching anything
	ids := []string{"tab-1", "tab-2", "tab-3", "tab-4", "tab-5", "tab-6", "tab-7", "tab-8", "tab-9", "tab-10"}
	for _, id := range ids[1:] {
		r.tabs.mu.Lock()
		r.tabs.tabs[id] = Tab{ID: id, Session: "hs-" + id, Provider: ProviderClaude, CliState: StateIdle, HasAgentSession: true}
		r.tabs.mu.Unlock()
	}
	for _, id := range ids {
		_, _ = r.svc.Queue().Add(id, "первое", nil)
		r.svc.Schedule(id, 0)
	}
	r.clock.Advance(0)
	if r.agents.resumed != resumeBurst {
		t.Fatalf("%d resumes at once, want %d", r.agents.resumed, resumeBurst)
	}
	r.clock.Advance(resumeWindow)
	if r.agents.resumed > 2*resumeBurst {
		t.Fatalf("%d resumes after one window, want at most %d", r.agents.resumed, 2*resumeBurst)
	}
}

func TestScheduleDeliversAfterTheSettle(t *testing.T) {
	r := newRig(t, tui(t, "claude-idle-placeholder.ansi.txt"), Tab{})
	_, _ = r.svc.Queue().Add("tab-1", "после хода", nil)
	r.svc.Schedule("tab-1", settleDelay)
	r.clock.Advance(settleDelay - time.Millisecond)
	if len(r.panes.sent()) != 0 {
		t.Fatal("typed before the prompt box came back")
	}
	r.clock.Advance(time.Millisecond)
	if got := r.panes.sent(); !reflect.DeepEqual(got, []string{"line:после хода"}) || len(queueTexts(r, "tab-1")) != 0 {
		t.Fatalf("sent %v", got)
	}
	if _, ok := r.svc.EnterClock().Take(testSession); !ok {
		t.Error("the typed line's Enter is not on the clock")
	}
}

func TestGoneAgentIsResumedFirst(t *testing.T) {
	r := newRig(t, "agent@host:~$ ", Tab{HasAgentSession: true})
	r.agents.running = false
	_, _ = r.svc.Queue().Add("tab-1", "проснись", nil)
	r.svc.Schedule("tab-1", 0)
	r.clock.Advance(0)
	if r.agents.resumed != 1 || len(r.panes.sent()) != 0 {
		t.Fatalf("resumed %d, sent %v", r.agents.resumed, r.panes.sent())
	}
	// Resumed: looked at again 1.5 s later; the launch is under way, so nothing happens until it ends.
	r.tabs.set("tab-1", func(tab *Tab) { tab.Launching = true })
	r.clock.Advance(retryDelay)
	if r.agents.resumed != 1 || len(r.panes.sent()) != 0 {
		t.Fatal("typed or resumed again during the launch")
	}
	r.tabs.set("tab-1", func(tab *Tab) { tab.Launching = false })
	r.agents.running = true
	r.panes.setScreen(tui(t, "claude-idle-placeholder.ansi.txt"))
	r.svc.Schedule("tab-1", settleDelay)
	r.clock.Advance(settleDelay)
	if got := r.panes.sent(); !reflect.DeepEqual(got, []string{"line:проснись"}) {
		t.Fatalf("sent %v", got)
	}
}

func TestTabRemovedDropsItsQueue(t *testing.T) {
	r := newRig(t, tui(t, "claude-busy-spinner.ansi.txt"), Tab{CliState: StateBusy})
	_, _ = r.svc.Queue().Add("tab-1", "x", nil)
	r.svc.Schedule("tab-1", settleDelay)
	r.svc.TabRemoved("tab-1")
	if len(r.clock.pending()) != 0 || len(r.svc.Queue().All()) != 0 {
		t.Fatal("the closed tab keeps its queue or its delivery")
	}
	last := r.bc.msgs[len(r.bc.msgs)-1].(QueueUpdate)
	if last.Type != "prompt-queue:update" || last.TabID != "tab-1" || len(last.Items) != 0 {
		t.Errorf("pages told %+v", last)
	}
}
