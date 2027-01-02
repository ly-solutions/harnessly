package convo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/agentproblem"
	"github.com/ly-solutions/harnessly/internal/agentstate"
	"github.com/ly-solutions/harnessly/internal/chatguard"
	"github.com/ly-solutions/harnessly/internal/feed"
	"github.com/ly-solutions/harnessly/internal/outbox"
	"github.com/ly-solutions/harnessly/internal/screen"
	"github.com/ly-solutions/harnessly/internal/terminalfailure"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

const (
	// FeedKept is how long the feed of a chat nobody reads keeps what it read (releaseQuietFeed).
	FeedKept = 5 * time.Minute
	// restartLoads is how many conversations read their transcripts at once at a start.
	restartLoads = 4
	// LookEvery is how often an actor looks at its pane and reads its transcript when nothing told it to.
	LookEvery = time.Second
	// LookResting is how often an agent at rest at its prompt is looked at and its clock turns when nothing told it to:
	// its hooks say when it starts to work or goes, and a message or a hook wakes its actor at once. A runtime holds a
	// hundred and more such chats, and each look is a few tmux calls.
	LookResting = 15 * time.Second
	// LookGone is how often a chat whose agent is gone, stopped or failed to start is looked at: only to see whether its
	// session came back or went.
	LookGone = 10 * time.Second
	// LookAbsent is how often a stopped chat, or one whose launch failed, is looked at once a look found no tmux session
	// of it: a runtime holds hundreds of them, and a look every ten seconds each was a goroutine, a listing and a read
	// of the transcript's size for a session that is not there.
	LookAbsent = 5 * time.Minute
	// LookStarting is how often a starting agent's pane is looked at: the moment it can take the first message is
	// noticed by its screen (BootSettle) when the SessionStart hook is late or lost, so a look a second apart made the
	// first message wait up to a second more for nothing. A look is two tmux calls (pane info, capture) off the actor and
	// never two at once (observe), and only the few conversations that are starting look this often.
	LookStarting = 250 * time.Millisecond
	// LookLate is how often a chat whose turn its stop hook ended before the transcript had the agent's last lines is
	// read: the answer is written a moment after the hook, and the pace of a chat at rest (LookResting) kept it off the
	// page for up to 15 s. LateWatch is how long after the hook it is read that often.
	LookLate  = 250 * time.Millisecond
	LateWatch = 30 * time.Second
	// BootSettle is how long a freshly started agent's screen must stand unchanged, its input box drawn, before it
	// counts as ready for the first message. Kept at 1.5 s on purpose: Claude 2.1.317 on a loaded machine was
	// seen not showing keys typed up to two seconds after its box was drawn, and a lost first Enter costs more (a retry
	// backing off from 1.5 s) than the settle does. What made the launch slow was the look a second apart, not this.
	BootSettle = 1500 * time.Millisecond
	// QuietAfter is how long a working or unknown agent must look quiet — not busy, its prompt box up, no menu, the
	// transcript not growing — before the actor takes it as done.
	QuietAfter = 15 * time.Second
	// QuietUnmarked is how long a Claude turn the transcript keeps open must stay quiet to count as done when the screen
	// does not say it ended: a reply the model is slow to start writes nothing (96 s seen) and its spinner may be
	// unread, so silence alone is a turn at work. Past it silence counts again: a lost Stop must not keep a turn open
	// forever.
	QuietUnmarked = 10 * time.Minute
	// LaunchNoAgent is how long a starting agent's pane may show a bare shell before the launch counts as failed: the
	// launch line is typed into a shell, so a shell is expected for a moment, but one that stays means the agent
	// exited or never ran (a broken CLI). Without it the launch waited out its whole deadline, and a «Continue
	// sending» pressed meanwhile found the conversation still starting and launched nothing.
	LaunchNoAgent = 15 * time.Second
	// TmuxLostFor is how long a chat taken for gone by a session not found waits for its pane to come back. A loaded
	// machine's tmux may fail to answer for a while; a session still missing after this is gone for good (the runtime
	// restarted, tmux was killed), and a chat with an agent session to resume becomes a stopped one its queue resumes.
	// Without it the chat stayed gone, its messages queued under «агента нет» with nothing to start the agent.
	TmuxLostFor = 2 * time.Minute
	// CompactHold is how long a compaction (PreCompact, and neither PostCompact nor the transcript's compaction line
	// yet) keeps a working agent from counting as quiet. Claude writes nothing to the transcript while it compacts
	// (45–95 s seen), and its screen may not read busy. Past the hold silence counts again: a lost PostCompact must not
	// keep a turn open forever.
	CompactHold = 10 * time.Minute
	// StateCoalesce: conversation_state and conversation_upsert of one conversation go at most this often.
	StateCoalesce = 100 * time.Millisecond
	// SaveEvery: a conversation is written at most five times a second.
	SaveEvery = 200 * time.Millisecond
	// GateKept is how long a gate stays in the snapshot after it closed or was answered.
	GateKept = 10 * time.Minute
	// DeletedKept is how long a deleted conversation can be restored.
	DeletedKept = 7 * 24 * time.Hour
	// snapshotTurns: a conv snapshot holds the last three turns whole and the answers of 30 before them.
	snapshotTurns = 33
)

// lookEvery is how often a conversation is looked at by the clock alone, by what it is doing: an agent at work or
// waiting is watched closely, one at rest is told about by its hooks and looked at now and then, one gone only to see
// whether its session came back. Every look is a few tmux calls, and a runtime holds many conversations.
func (c *conv) lookEvery() time.Duration {
	switch c.rec.State.K {
	case wire.StateStarting:
		return LookStarting
	case wire.StateIdle, wire.StateReady:
		if c.lateUntil.After(c.d.Clock.Now()) && c.fd != nil && c.fd.Late() {
			return LookLate
		}
		if c.hint.until.After(c.d.Clock.Now()) {
			return LookHint
		}
		if c.resting() {
			return LookResting
		}
		return 3 * LookEvery
	case wire.StateStopped, wire.StateLaunchFailed:
		if c.looked && !c.probe.Session {
			// No tmux session, and the last look saw none: nothing there can change by itself. A message or a hook
			// wakes the actor and changes the state, and with it the pace.
			return LookAbsent
		}
		return LookGone
	case wire.StateGone:
		return LookGone
	}
	return LookEvery
}

// resting: an agent at its prompt with nothing left running that only a look or the clock would notice — no background
// task or teammate at work, no model change waiting to be typed.
func (c *conv) resting() bool {
	if c.rec.PendingModel != nil {
		return false
	}
	for _, t := range c.bg {
		if t.Status == wire.BgStatusRunning {
			return false
		}
	}
	return true
}

// conv is one conversation's actor state. Only its actor touches it: every method runs on the actor's goroutine (or
// on the test's, which plays the actor).
type conv struct {
	lastWroteAt wire.Ms // the newest real message of the person the feed showed; 0 until one (see personWroteAt)
	// desktop is the Harnessly Desktop the person's last prompt came from (nil: another device), desktopKnown that
	// one came since the runtime started: the session is marked with it, again when its agent gets a new session.
	desktop      *wire.DesktopOrigin
	desktopKnown bool
	d            *Deps
	rec          wire.Conversation
	box          *outbox.Box
	// mv is the chat's move to another agent, nil when there is none; moving says its table is being acted on now
	// (seat.go). legs is what the agents before this one wrote, from the byte of the transcript this one's leg began at
	// (legs.go). needsTab: the tab of the record's session is another agent's, so the next resume makes one.
	mv       *move
	moving   bool
	legs     []leg
	from     int64
	needsTab bool
	// promptHash is the prompt the prompt-submit hook being applied names, "" outside one or when it named none.
	promptHash string
	fd         *feed.Feed
	hint       hintMemo // suggest.go
	// lateUntil is how long the transcript is read at LookLate for the last lines of a turn its hook ended (endTurn).
	lateUntil time.Time
	// transcriptFindAt bounds searches for an agent session while its recorded transcript path is gone.
	transcriptFindAt time.Time
	// fdUses and fdUsedAt are the feed's reads as last seen and when they last grew (releaseQuietFeed).
	fdUses      int
	fdUsedAt    time.Time
	replicaOnly bool // a released feed reopened by a background copy
	// handoffArtifact is private context the first prompt names, and the client id of that prompt. The agent may read it
	// again long after its first turn (a compaction drops what it read), so the file goes only when the prompt never
	// reached it, or when the conversation takes another one. Both fields are persisted.
	handoffArtifact, handoffArtifactClientID string
	metisThreadContext                       string
	// indexSeen is the size of the transcript the search index followed the feed to (see indexUpdate).
	indexSeen int64

	gates map[string]*gate
	order []string

	throttle feed.NowThrottle
	nowVal   *wire.Now
	liveNow  *wire.Now
	look     *typist.Screen
	// bootPlain and bootAt: the screen of a starting agent and since when it has stood unchanged (see BootSettle).
	bootPlain    string
	bootAt       time.Time
	bootFirst    time.Time
	launchAt     wire.Ms // retained across a timeout: a late transcript can predate the failure
	startupMenus bool    // a newly launched CLI has not yet reached its input box or first turn
	probe        Probe
	looked       bool // a look has come back: probe is what it saw, not the zero value

	// promptAsked is when the agent's hook said it waits on a person, until a card stands for that.
	promptAsked time.Time
	// dialogPlain and dialogSince: the menu no tool call named, as it stands on the screen, and since when.
	dialogPlain string
	dialogSince time.Time
	quietSince  time.Time
	// menuGone counts the looks in a row that found no menu for a question the screen holds open.
	menuGone int
	// cardGone counts the looks in a row that found no menu for a card that stands open while the chat is out of its wait.
	cardGone int
	// staleLooks counts the looks a Codex chat stood at its prompt with a screen card still open (closeStaleCodexCards).
	staleLooks int
	quietSize  int64
	// quietTurn: the turn ended on silence, not by the transcript; the agent seen at work again opens it again.
	quietTurn string
	// failedTurn: the turn a StopFailure hook ended at failedAt; a compaction that starts within FailedResumeWindow
	// opens it again.
	failedTurn string
	failedAt   time.Time
	// heldFailure: a StopFailure that came while the agent compacted; it ends the turn only if the turn ends on silence.
	heldFailure *agentstate.Input
	// compactAt: when the agent's state took compacting (see CompactHold).
	compactAt time.Time
	// interrupting: we pressed Escape for a Stop that pauses the queue; the interrupt it brings pauses it.
	interrupting bool
	// turnAfterStop: a turn began while the queue was paused by a Stop; its end lifts the pause (liftInterrupt).
	turnAfterStop bool
	interruptAt   time.Time

	typing bool
	// switching: a /model or /effort is being typed into the agent's box (off the actor); nothing else types meanwhile.
	// pendingTries counts the times the box was not ready for the waiting model change, pendingAt is when it is tried
	// again.
	switching bool
	// relaunchWanted: Relaunch asked for the agent to start again once it is at rest (relaunch.go).
	relaunchWanted bool
	pendingTries   int
	pendingAt      time.Time
	// handable: the agent's running tool is one Claude can hand to the background, as the actor saw it last; the
	// typist reads it off the actor right before a chord.
	handable atomic.Bool
	// looking: a look at the process and the pane is under way off the actor (lookSeq tells it from a stale one);
	// lookAgain: someone asked for another meanwhile. pumping/pumpAgain are the same for the look before a try.
	looking, lookAgain bool
	lookSeq            int
	// stateGen counts the changes of the agent's state: a look that began before the last one saw the screen of an
	// older state (a "busy" screen from before the Stop hook) and must not move the state back.
	stateGen           int
	lookAt             time.Time
	pumping, pumpAgain bool
	// inputOff: the structured channel failed this conversation, and its messages are typed from now on. inputTurns: the
	// channel is live and tells the ends of the turns itself, so the agent's stop hook is not counted a second time.
	inputOff, inputTurns bool
	// busyGate: keys of a dialog are on their way; nothing else types meanwhile.
	busyGate bool
	// stoppingTerm: the terminal is being stopped off the actor (reap.go).
	stoppingTerm bool
	// rewinding: a rewind or its undo is under way off the actor (rewind.go); rewinds are the rewinds kept, left the
	// agent sessions the conversation left behind by them (no conversation of their own).
	rewinding bool
	rewinds   []rewindRec
	left      []string
	// restartCut: the agent was at work when the runtime went down and was not running when it came back (limit.go);
	// restartAt is when the runtime came back.
	restartCut, restartSent bool
	restartAt               time.Time
	// stoppedAtRestart: the agent had exited when the runtime went down, and nothing has been seen of it since (the
	// state is unknown until a look); resumableAtRestart is what its stopped state said of a session to resume.
	stoppedAtRestart, resumableAtRestart bool
	// bgAtStop: the background work the agent waited for when the runtime went down (its BgAgents then); lostAtWork:
	// the agent was lost while at work and has not gone on since (convFile.LostAtWork).
	bgAtStop   int
	lostAtWork bool
	// restartBg: the agent lost at work had a free prompt and waited for background work (the word says so).
	restartBg bool
	// relaunchedLost: the chat launched its agent again once after a launch cut short with its tmux (relaunchLost).
	relaunchedLost bool
	// emptyLost: an empty chat whose tmux was gone for good, left waiting instead of launched (relaunchLost); its
	// first message launches it.
	emptyLost bool
	// startUp: the agent was hot when the runtime went down and is not running now, so the chat resumes it once a
	// look has found it cold; startGate: that resume takes one of the few places of a start (life.go).
	startUp, startGate bool
	// coldAtRestart: the agent was up when the runtime went down and has a session to resume on; the first look
	// after the start that finds no tmux session makes the chat a stopped, resumable one instead of a lost one.
	coldAtRestart bool
	// limitLine is the line of a usage limit on Codex's screen last taken for a hold: the same line seen again is old.
	limitLine string
	// terminalFailureTurn is the turn whose terminal provider failure already ended and interrupted it: the transcript
	// and the PTY may report the same failure, and the agent may write it more than once while its interrupt arrives.
	terminalFailureTurn string
	terminalFailures    *terminalfailure.Detector

	// bg are the agent's background tasks as the page has them, bgStopped those we ended and the agent still lists,
	// bgReading a read of them off the actor, bgAt when the last one began.
	bg        []wire.BackgroundTask
	bgStopped map[string]bool
	bgReading bool
	bgAt      time.Time
	// bgWake is when the agent's scheduled wakeup comes, as the last read saw it; 0 when none is pending.
	bgWake wire.Ms
	// bgCrons is how many cron jobs of the agent are pending, as the last read saw it: they die with its session.
	bgCrons int
	// bgDeadSeen: a read found the agent not running; bgAliveSince is when a later read found it running again (0 while
	// the runtime has seen only this process), so cron jobs made before then are not counted.
	bgDeadSeen   bool
	bgAliveSince wire.Ms
	// unread: the conversation came back from a restart at rest, its transcript not read (rest.go).
	unread bool
	// bgOpened: a person asked for this chat's snapshot, so its ended subagents are worth reading even when its agent is
	// not running; bgDeadRead: they were, once, since the agent stopped.
	bgOpened, bgDeadRead bool
	// pane is what the page's right pane reads of the conversation, nil until a page asked for its snapshot (pane.go).
	pane *paneFeed

	// metaReading is a read of the transcript's word on the effort and the goal off the actor, metaAt when the last
	// began; launchUltracode: the tab was started on ultracode (a Legacy tab's launch), which the transcript never says.
	metaReading bool
	metaAt      time.Time
	// metaStamp is what the transcript and its subagents folder were at the last read that ran (see watchMeta).
	metaStamp       metaStamp
	metaFullAt      time.Time
	launchUltracode bool
	// shots are the pictures the agent looked at, newest first, and shotPaths the files they are, by id.
	shots     []wire.Shot
	shotPaths map[string]string
	// peerAtOnce are the client ids of the agents' messages on their way here that this machine's delegation marked
	// to be read at once (DeliverPeerAtOnce); the send that brings one takes its mark.
	peerAtOnce map[string]struct{}
	// pics is what the messages name and may be shown (pictures.go).
	pics pictureState

	// titleDueAt is when a conversation still named by its first message gets a title made for it (the agent had until
	// then to write its own); titling is that work off the actor, titleTries counts attempts made.
	titleDueAt time.Time
	titling    bool
	titleTries int
	// A person's newer edit supersedes an in-flight retitle even if they typed the same name again.
	titleEdits uint64
	// titles is what the automatic titles remember over a restart; titlePrompts counts the person's messages since the
	// one titles.At names; nameReading and nameAt pace the reads of the name the agent keeps elsewhere (watchName).
	titles       titleMemo
	titlePrompts int
	nameReading  bool
	nameAt       time.Time
	// summarized is the turn whose summary was asked of the model (one call a turn, whoever asks again); summary is
	// the recap it made, which the transcript's own recaps do not push out while it is the newer.
	summarized string
	summary    *wire.Recap

	deletedAt wire.Ms

	// recDirty/stateDirty: the record changed since the last conversation_upsert/conversation_state.
	recDirty, stateDirty bool
	flushedAt            time.Time
	dirty                bool
	savedAt              time.Time
	// saveFails counts the writes that failed in a row, saveRetryAt is when a write that failed inline is tried again.
	saveFails   int
	saveRetryAt time.Time

	// mark is the first seq published on the conv channel during a command, markConvs on convs.
	mark, markConvs int64
	seq, seqConvs   int64

	// spawn runs work off the actor and gives its result back on it; jobs counts the work that has not come back.
	spawn func(work func() any, done func(any))
	jobs  int
}

// gate is an open or recent question or permission.
type gate struct {
	rateLimitAtRest    bool // the automatic Codex offer appeared between turns
	q                  *wire.Question
	p                  *wire.Permission
	closedAt           time.Time
	credentialPromptID string // runtime-only binding to the menu that opened this card
	// reply is the agent's permission hook, waiting for the person's decision: it takes the answer, no key is pressed.
	// Closed with no answer once the gate ends some other way. nil: the answer goes to the menu on the screen.
	reply chan PermissionReply
	// replyQ is a structured question channel (Codex app-server item/tool/requestUserInput or Antigravity ACP):
	// takes the person's answers directly without typing keys into a terminal.
	replyQ chan []wire.QuestionAnswer
	// ask is what the hook asked.
	ask PermissionAsk
	// by is the answer of the chat that delegated this one, from the moment it is given until it took (gateanswer.go).
	by *wire.GateAnswer
}

// optionsOnMenu are the options that must stand on the screen for the card to work: none while the hook takes the answer.
func (g *gate) optionsOnMenu() []wire.PermissionOption {
	if g.reply != nil {
		return nil
	}
	return g.p.Options
}

func (g *gate) id() string {
	if g.q != nil {
		return g.q.ID
	}
	return g.p.ID
}

func (g *gate) state() *wire.GateState {
	if g.q != nil {
		return &g.q.State
	}
	return &g.p.State
}

func ms(t time.Time) wire.Ms { return t.UnixMilli() }

func newConv(d *Deps, rec wire.Conversation) *conv {
	c := &conv{d: d, rec: rec, gates: map[string]*gate{}, startupMenus: rec.State.K == wire.StateStarting}
	// A recap the record kept may be a turn's summary: the transcript's older recaps do not push it out after a restart.
	c.summary = rec.Recap
	c.box = outbox.New(rec.ID, d.Limits, d.Log)
	c.box.Transcript = func(offset int64, at wire.Ms, text string) (string, bool) { return c.fd.FindUserText(offset, at, text) }
	c.box.TranscriptRead = c.transcriptRead
	c.box.HookConfirms = outbox.ConfirmsByHook(rec.Provider)
	c.openFeed()
	return c
}

// transcriptRead: the conversation's transcript is found and its feed has read the file to its end — a user entry the
// agent wrote for a typed message would be in it (a new chat's file is found after the hook).
func (c *conv) transcriptRead() bool {
	if c.fd == nil || c.rec.TranscriptPath == "" {
		return false
	}
	st, ok := stampFile(c.rec.TranscriptPath)
	return ok && c.history().at(st.Size) <= c.fd.Size()
}

func (c *conv) openFeed() {
	src := c.history().source(c.d.transcriptSource(c.rec, c.d.Transcripts), c.rec)
	if c.fd != nil {
		c.fd.Close()
		c.resetHintSource()
	}
	c.fd = feed.New(c.rec.ID, c.rec.Provider, src)
	c.replicaOnly = false
	if c.onProfile() {
		c.fd.OnVendor()
	}
}

// onProfile: the conversation runs on a backend profile (a vendor's API behind the agent CLI), not on a plan of the
// CLI's own. A profile that is one more sign-in of the CLI (OwnPlans) is such a plan.
func (c *conv) onProfile() bool {
	id := c.profile()
	if id == "" {
		return false
	}
	own, ok := c.d.Profiles.(OwnPlans)
	return !ok || !own.OwnPlan(id)
}

// profile is the backend profile on the conversation's record, "" for none.
func (c *conv) profile() string {
	if c.rec.Model == nil {
		return ""
	}
	return c.rec.Model.Profile
}

// --- publishing ---

func (c *conv) emit(events ...wire.Event) {
	for _, e := range events {
		seq := c.d.Publisher.Publish(wire.ConvChannel(c.rec.ID), e)
		c.seq = seq
		if c.mark == 0 {
			c.mark = seq
		}
	}
}

func (c *conv) emitConvs(e wire.Event) int64 {
	seq := c.d.Publisher.Publish(wire.ChannelConvs, e)
	c.seqConvs = seq
	if c.markConvs == 0 {
		c.markConvs = seq
	}
	return seq
}

// change publishes what the box did and keeps the record's queue summary.
func (c *conv) change(ch outbox.Change, now time.Time) {
	c.emit(ch.Events...)
	// A message the outbox found in the transcript by itself (a stall that looked first, a retry) marks its entry too:
	// the feed draws the message once, and the stack over the field lets it go by the entry as well.
	for _, e := range ch.Events {
		var st wire.MessageState
		var client string
		switch ev := e.(type) {
		case wire.MessageUpsertEv:
			st, client = ev.Message.State, ev.Message.ClientID
		case wire.PromptStateEv:
			st, client = ev.State, ev.ClientID
		default:
			continue
		}
		c.releaseHandoffArtifact(client, st)
		if st.EntryID == nil {
			continue
		}
		if entry, changed := c.fd.SetClientID(*st.EntryID, client); changed {
			c.emit(wire.EntryUpdateEv{Entry: entry})
		}
	}
	if len(ch.Events) > 0 {
		c.dirty = true
	}
	if s := c.box.Summary(); !reflect.DeepEqual(s, c.rec.Queue) {
		c.rec.Queue = s
		c.touch()
	}
	if ch.Resume {
		c.resume(now)
	}
}

func (c *conv) releaseHandoffArtifact(client string, st wire.MessageState) {
	if c.handoffArtifact == "" || client != c.handoffArtifactClientID || c.d.Handoffs == nil {
		return
	}
	if st.K != wire.MsgCancelled && (st.K != wire.MsgFailed || st.Retryable) {
		return
	}
	if err := c.d.Handoffs.Release(c.rec.ID, c.handoffArtifact); err != nil {
		c.d.Log.Warn("handoff artifact not released", "conv", c.rec.ID, "err", err)
		return
	}
	c.handoffArtifact, c.handoffArtifactClientID = "", ""
	c.dirty = true
}

// touch marks the record changed: a conversation_upsert goes within StateCoalesce.
func (c *conv) touch() {
	c.rec.Rev++
	c.recDirty, c.dirty = true, true
}

// flush lets out the coalesced record change; force skips the wait (a command answers with its seq).
func (c *conv) flush(now time.Time, force bool) {
	if !c.recDirty && !c.stateDirty {
		return
	}
	if !force && now.Sub(c.flushedAt) < StateCoalesce {
		return
	}
	if c.deletedAt != 0 {
		c.recDirty, c.stateDirty = false, false
		return
	}
	c.dropHint()
	if c.recDirty {
		c.emitConvs(wire.ConversationUpsertEv{Conv: c.rec})
	} else {
		c.emitConvs(wire.ConversationStateEv{ID: c.rec.ID, State: c.rec.State, Rev: c.rec.Rev})
	}
	c.recDirty, c.stateDirty, c.flushedAt = false, false, now
}

// --- the automaton ---

// setState is the one place the agent state of a conversation changes. The change takes the record's next revision,
// and the conversation's own channel learns of it at once with that revision and the runtime's epoch; the convs
// channel names the same revision when its coalesced event goes. A page that reads both keeps the later of the two.
func (c *conv) setState(st wire.AgentState) {
	c.rec.State = st
	if c.rec.HistoryGone && (st.K == wire.StateStarting || agentUp(st.K)) {
		c.rec.HistoryGone, c.recDirty = false, true // the agent goes on after all: on a new session, or its file is back
	}
	c.rec.Rev++
	c.stateGen++
	c.stateDirty, c.dirty = true, true
	if c.deletedAt == 0 {
		c.emit(wire.QueueChangedEv{Queue: c.box.Queue(), Agent: c.stamp()})
	}
	c.tell(NoticeState)
}

// sameState compares two agent states field by field: it runs on every input of every conversation, the clock's too,
// where reflect.DeepEqual was a share of the runtime's CPU of its own.
func sameState(a, b wire.AgentState) bool {
	if (a.Wait == nil) != (b.Wait == nil) || a.Wait != nil && *a.Wait != *b.Wait {
		return false
	}
	if (a.TurnID == nil) != (b.TurnID == nil) || a.TurnID != nil && *a.TurnID != *b.TurnID {
		return false
	}
	a.Wait, b.Wait, a.TurnID, b.TurnID = nil, nil, nil, nil
	return a == b
}

// stamp is the agent state as the conversation's channel carries it: the state and the version it stands at.
func (c *conv) stamp() *wire.AgentStamp {
	return &wire.AgentStamp{State: c.rec.State, Rev: c.rec.Rev, Epoch: c.d.epoch}
}

func (c *conv) input(in agentstate.Input, now time.Time) {
	if in.At == 0 {
		in.At = ms(now)
	}
	before := c.rec.State
	if in.K == agentstate.LaunchRequested {
		c.startupMenus = true
	} else if in.K == agentstate.PromptSubmit || in.K == agentstate.TurnOpened {
		c.startupMenus = false
	}
	st, effects := agentstate.Next(before, in)
	if !sameState(st, before) {
		if st.K == wire.StateStarting {
			c.launchAt = st.Since
		}
		c.setState(st)
		if st.K != wire.StateUnknown {
			c.stoppedAtRestart = false
		}
		if st.K != wire.StateWorking || before.K != wire.StateWorking || st.Compacting != before.Compacting {
			c.quietSince = time.Time{}
		}
		if st.Compacting && !before.Compacting {
			c.compactAt = now
		}
		if c.rec.TerminalStop != nil && agentUp(st.K) {
			// The agent runs again: the stop is history.
			c.rec.TerminalStop = nil
			c.touch()
		}
	}
	c.effects(effects, before, now)
	if c.rec.State.K == wire.StateStopped {
		// The agent has exited: no one is left to read an answer. Every question or permission still open closes, also
		// one the state did not name (a subagent's, one the state lost through a restart), or its card stays on the
		// chat for good with a button that does nothing. A lost tmux (gone) may come back, and keeps them.
		for id := range c.gates {
			c.closeGate(id, wire.ClosedAgentGone, now)
		}
	}
	if c.liftInterrupt(effects, now) {
		c.pump(now)
	}
	// Pause reasons set by outbox.plan (StateGone, StateLaunchFailed, StateStopped without Resumable) must stay
	// paused until the agent actually returns or becomes resumable; lifting PausedAgentGone on a non-resumable
	// stopped tab immediately re-pauses in pump() and spins rev++ on every probe/tick.
	stillUnavailable := c.rec.State.K == wire.StateGone ||
		c.rec.State.K == wire.StateLaunchFailed ||
		(c.rec.State.K == wire.StateStopped && !c.rec.State.Resumable)
	if p := c.box.Paused(); p != nil && (p.Reason == wire.PausedAgentGone && !stillUnavailable ||
		(p.Reason == wire.PausedResumeBlocked || p.Reason == wire.PausedLaunchFailed) && agentUp(c.rec.State.K)) {
		// The pause was for an agent that is gone, or that could not be brought back; one that is back (found
		// again, a restart, started by hand in its terminal) takes its queue — or, held on its usage limit, waits for
		// the reset.
		if c.rec.Limited != nil {
			c.change(c.box.Pause(wire.PausedLimited, now), now)
		} else if ch, ok := c.box.Resume(now); ok {
			c.change(ch, now)
			c.pump(now)
		}
	}
}

// liftInterrupt ends a pause a Stop left: once a turn began after it (the person typed in the terminal, or sent) and
// the agent is idle again, the stop is history and the queue goes on. It once held the queue for good, through turns
// that ended one after another (tab-as454dx7m, 29.10).
func (c *conv) liftInterrupt(effects []agentstate.Effect, now time.Time) bool {
	p := c.box.Paused()
	if p == nil || p.Reason != wire.PausedInterrupted {
		c.turnAfterStop = false
		return false
	}
	for _, e := range effects {
		if e.K == agentstate.TurnStarted {
			c.turnAfterStop = true
		}
	}
	if t := c.fd.LastTurn(); t != nil && t.StartedAt > p.At {
		// A turn the transcript shows begun after the stop (a restart of the runtime forgot the flag).
		c.turnAfterStop = true
	}
	if !c.turnAfterStop || (c.rec.State.K != wire.StateIdle && c.rec.State.K != wire.StateReady) {
		return false
	}
	c.turnAfterStop = false
	ch, ok := c.box.Resume(now)
	if ok {
		c.d.Log.Info("queue paused by a stop goes on: a turn ran since", "conv", c.rec.ID)
		c.change(ch, now)
	}
	return ok
}

func (c *conv) effects(effects []agentstate.Effect, before wire.AgentState, now time.Time) {
	at := ms(now)
	for _, e := range effects {
		switch e.K {
		case agentstate.WakeQueue:
			c.pump(now)
		case agentstate.PauseQueue:
			c.change(c.box.Pause(e.Pause, now), now)
			if e.Pause == wire.PausedLaunchFailed && before.K == wire.StateStarting && c.rec.State.K == wire.StateLaunchFailed {
				c.change(c.box.ReturnLostFirst(before.Since, now), now)
				c.endHungLaunch()
			}
		case agentstate.PromptSubmitted:
			c.change(c.box.PromptSubmittedAs(c.promptHash, c.rec.State.TurnID, before.K == wire.StateWorking, now), now)
		case agentstate.TurnStarted:
			c.terminalFailureTurn = ""
			c.terminalFailures = terminalfailure.NewDetector()
			if c.look != nil {
				c.terminalFailures.PrimeScreen(c.look.Plain)
			}
			if c.rec.TerminalFailure != nil {
				c.rec.TerminalFailure = nil
				c.touch()
			}
			if t, ok := c.fd.Turn(e.ID); ok && c.rec.Limited != nil && t.StartedAt > c.rec.Limited.At {
				// The agent took new work after all (the person typed into its terminal): the limit is behind it.
				c.release(now)
			}
			c.liveNow = nil
			c.throttle.Reset()
			c.change(c.box.TurnStarted(e.ID, now), now)
		case agentstate.TurnFinished:
			c.endTurn(e.ID, wire.TurnDone, nil, at, now)
		case agentstate.TurnInterrupted:
			c.endTurn(e.ID, wire.TurnInterrupted, nil, at, now)
		case agentstate.TurnFailed:
			failure := &wire.TurnFailure{Code: e.Turn}
			if e.Turn == wire.TurnFailedAgentExited && c.lostTmux() {
				failure.ExitCause = wire.ExitTerminalLost
				if c.probe.OOMDuringLoss {
					failure.ExitCause = wire.ExitMemoryPressure
				}
			}
			if e.Detail != "" {
				failure.Detail = &e.Detail
			}
			c.endTurn(e.ID, wire.TurnFailed, failure, at, now)
		case agentstate.AskQuestion:
			if g := c.gates[e.ID]; g != nil && g.q != nil {
				c.emit(wire.QuestionAskedEv{Question: *g.q})
				c.setGate(&wire.GateRef{Kind: wire.GateQuestion, ID: e.ID})
			}
		case agentstate.RequestPermission:
			if g := c.gates[e.ID]; g != nil && g.p != nil {
				c.emit(wire.PermissionRequestedEv{Permission: *g.p})
				c.setGate(&wire.GateRef{Kind: wire.GatePermission, ID: e.ID, Dialog: g.p.Kind == wire.PermDialog})
			}
		case agentstate.ProposePlan:
			if g := c.gates[e.ID]; g != nil && g.p != nil {
				c.emit(wire.PlanProposedEv{Permission: *g.p})
				c.setGate(&wire.GateRef{Kind: wire.GatePlan, ID: e.ID})
			}
		case agentstate.GateMovedOn:
			c.moveOn(e.ID, now)
		case agentstate.CloseGate:
			if g := c.openGate(e.ID); c.foreignGate(g) && e.Reason == wire.ClosedTurnEnded {
				// The main agent's turn ended; the subagent's question did not. The chat leaves its wait, the card
				// stays, and the chat waits again for it (resumeGates, the next look).
				c.setGate(nil)
				continue
			}
			c.closeGate(e.ID, e.Reason, now)
		case agentstate.CompactionStarted, agentstate.CompactionFinished:
			// The page reads compacting off the state; the compaction entry comes as a step of the transcript.
		case agentstate.NotifyPerson:
			c.notify(failedIn(effects))
		}
	}
	if opensGate(effects) && waitingKind(c.rec.State.K) {
		c.notifyQuestion()
	}
}

func (c *conv) endTurn(id string, st wire.TurnStatus, failure *wire.TurnFailure, at wire.Ms, now time.Time) {
	if id == "" {
		id = c.fd.OpenTurn()
	}
	var limit *feed.Limit
	if id != "" && id != c.terminalFailureTurn {
		st, failure, limit = c.limitEnd(id, st, failure, now)
	}
	if limit != nil {
		// Paused before the effects wake the queue: what waits goes after the reset, not into the refusal.
		c.hold(*limit, now)
	}
	if id != "" {
		if t, ok := c.fd.EndTurn(id, st, failure, at); ok {
			if c.fd.Late() {
				c.lateUntil = now.Add(LateWatch)
			}
			if ev, ok := wire.TurnEndEv(t); ok {
				c.emit(ev)
			}
		}
		c.change(c.box.TurnEnded(id, now), now)
	}
	if st == wire.TurnInterrupted {
		c.change(c.box.Interrupted(now), now)
	}
	c.nowVal = nil
	c.liveNow = nil
	c.throttle.Reset()
	c.lastTurn()
	c.notifyTurnEnded()
	c.armTitle(now)
	if st == wire.TurnDone {
		c.watchSubject(now)
	}
	c.summarizeEnded(now)
}

// lastTurn keeps the record's summary of the newest turn.
func (c *conv) lastTurn() {
	t := c.fd.LastTurn()
	if t == nil {
		return
	}
	s := &wire.TurnSummary{ID: t.ID, Status: t.Status, StartedAt: t.StartedAt, EndedAt: t.EndedAt, DurationMs: t.DurationMs,
		ToolCount: t.ToolCount, Snippet: c.fd.Snippet(*t)}
	if !reflect.DeepEqual(s, c.rec.LastTurn) {
		c.rec.LastTurn = s
		c.touch()
	}
}

// --- gates ---

func (c *conv) setGate(ref *wire.GateRef) {
	if !reflect.DeepEqual(ref, c.rec.Gate) {
		c.rec.Gate = ref
		c.touch()
	}
}

func (c *conv) addGate(g *gate) bool {
	if _, ok := c.gates[g.id()]; ok {
		return false
	}
	c.gates[g.id()] = g
	c.order = append(c.order, g.id())
	c.dirty = true
	return true
}

func (c *conv) openGate(id string) *gate {
	g := c.gates[id]
	if g == nil {
		return nil
	}
	if k := g.state().K; k != wire.GateStateOpen && k != wire.GateStateAnswering {
		return nil
	}
	return g
}

func (c *conv) setGateState(g *gate, st wire.GateState, now time.Time) {
	c.answeredBy(g, &st, now)
	*g.state() = st
	if st.K == wire.GateStateAnswered || st.K == wire.GateStateClosed {
		g.closedAt = now
		if g.reply != nil {
			close(g.reply)
			g.reply = nil
		}
		if g.replyQ != nil {
			close(g.replyQ)
			g.replyQ = nil
		}
		if c.rec.Gate != nil && c.rec.Gate.ID == g.id() {
			c.setGate(nil)
		}
	}
	c.dirty = true
	c.emit(wire.GateUpdatedEv{ID: g.id(), State: st})
}

// moveOn: the agent went past a gate. Answered when we were answering it, else closed{agent-moved-on}.
func (c *conv) moveOn(id string, now time.Time) {
	g := c.openGate(id)
	if g == nil {
		return
	}
	st := *g.state()
	if st.K == wire.GateStateAnswering {
		c.setGateState(g, wire.GateState{K: wire.GateStateAnswered, OpID: st.OpID, At: ms(now), ByDevice: st.ByDevice}, now)
		return
	}
	c.setGateState(g, wire.GateState{K: wire.GateStateClosed, At: ms(now), Reason: wire.ClosedAgentMovedOn}, now)
}

// asksBetweenTurns: Antigravity ends its turn with the question, and the next message is the answer.
func (c *conv) asksBetweenTurns() bool { return c.rec.Provider == wire.ProviderAntigravity }

func (c *conv) questionAsked(id string, now time.Time) {
	c.input(agentstate.Input{K: agentstate.QuestionAsked, GateID: id, TurnEnded: c.asksBetweenTurns()}, now)
}

// answeredByTurn: a turn began while a question of Antigravity's stood. Its message is the answer: one of the chat's, or
// one written in the terminal.
func (c *conv) answeredByTurn(turnID string, now time.Time) {
	g := c.openGate(c.rec.State.QuestionID)
	if g == nil || !c.asksBetweenTurns() || g.q.TurnID == turnID {
		return
	}
	reason := wire.ClosedInTerminal
	if e, ok := c.fd.Entry(turnID); ok && e.ClientID != nil {
		reason = wire.ClosedChatAbout
	}
	c.setGateState(g, wire.GateState{K: wire.GateStateClosed, At: ms(now), Reason: reason}, now)
	c.input(agentstate.Input{K: agentstate.GateResolved}, now)
}

// endedWithoutUs: the transcript says how a question nobody answered on a page went. The channel may have closed the card
// a moment earlier, knowing only that the agent went on.
func (c *conv) endedWithoutUs(id string, expired bool, now time.Time) {
	g := c.gates[id]
	if g == nil || g.state().K != wire.GateStateOpen && (g.state().K != wire.GateStateClosed || g.state().Reason != wire.ClosedAgentMovedOn) {
		return
	}
	reason := wire.ClosedInTerminal
	if expired {
		reason = wire.ClosedExpired
	}
	c.setGateState(g, wire.GateState{K: wire.GateStateClosed, At: ms(now), Reason: reason}, now)
}

func (c *conv) closeGate(id string, reason wire.GateCloseReason, now time.Time) {
	g := c.openGate(id)
	if g == nil {
		return
	}
	if reason == "" {
		reason = wire.ClosedTurnEnded
	}
	c.setGateState(g, wire.GateState{K: wire.GateStateClosed, At: ms(now), Reason: reason}, now)
}

// --- what the actor sees ---

// relocateTranscript follows an agent session when its CLI moves the same transcript to another project directory
// (Claude does this after a session changes cwd). The conversation record otherwise keeps a dead path: its turn
// summaries remain, but a page cannot load the folded turn's entries after a restart.
func (c *conv) relocateTranscript(now time.Time, force bool) bool {
	if c.rec.TranscriptPath == "" || c.rec.AgentSessionID == "" || c.d.AgentSession == nil {
		return false
	}
	if _, err := os.Stat(c.rec.TranscriptPath); err == nil || !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if !force && !c.transcriptFindAt.IsZero() && now.Sub(c.transcriptFindAt) < LookResting {
		return false
	}
	c.transcriptFindAt = now
	find := c.d.AgentSession
	stopped := c.rec.State.K == wire.StateStopped || c.rec.State.K == wire.StateUnknown && c.stoppedAtRestart
	if !force && stopped && c.d.AgentSessionForPoll != nil {
		find = c.d.AgentSessionForPoll
	}
	s, ok := find(c.rec.Provider, c.rec.AgentSessionID)
	if !ok || s.TranscriptPath == "" || s.TranscriptPath == c.rec.TranscriptPath {
		return false
	}
	if _, ok := stampFile(s.TranscriptPath); !ok {
		return false
	}
	old := c.rec.TranscriptPath
	// The old file was never there (the look above), so the page has none of its lines: the new file's go out as
	// they would from the start, the person's message confirmed by its entry.
	unread := c.fd == nil || c.fd.Size() == 0
	c.forgetReaders(c.rec)
	c.rec.TranscriptPath = s.TranscriptPath
	c.rec.HistoryGone = false
	c.openFeed()
	c.feedUpdateOf(c.fd.Load(), unread, true, now)
	c.touch()
	c.d.Log.Info("conversation transcript relocated", "conv", c.rec.ID, "from", old, "to", s.TranscriptPath)
	return true
}

// read takes what the transcript gained: its events go out in order, its signals feed the queue and the automaton.
func (c *conv) read(now time.Time) {
	// Polling a deleted chat would recreate the subscription just closed
	// by forget. The next read after restore catches up from its cursor.
	if c.deletedAt != 0 || c.rec.TranscriptPath == "" && c.d.Source == nil {
		return
	}
	c.relocateTranscript(now, false)
	size := c.fd.Size()
	u := c.fd.Poll()
	if c.fd.Size() != size {
		c.quietSince = time.Time{}
	}
	c.feedUpdate(u, true, now)
	if len(u.Steps) > 0 {
		c.lateLimit(now)
	}
	c.handable.Store(c.probe.HandOver || c.handOverTool())
}

// promptedAt moves lastPromptAt forward to at: the time of the person's last message only grows.
func (c *conv) promptedAt(at wire.Ms) {
	if at > c.rec.LastPromptAt {
		c.rec.LastPromptAt = at
		c.touch()
	}
}

// personWroteAt keeps the time of the newest real message of the person that the feed showed (not seeded by the
// record's creation time, unlike lastPromptAt). A recap written before it is the one for an earlier absence: the
// person came back and the chat went on, so it is no longer what is happening and is dropped.
func (c *conv) personWroteAt(at wire.Ms) {
	if at > c.titles.At && at > c.lastWroteAt {
		c.titlePrompts++
	}
	if at > c.lastWroteAt {
		c.lastWroteAt = at
		if c.metisThreadContext != "" {
			c.metisThreadContext = ""
			c.dirty = true
		}
		if !c.recapStands(c.rec.Recap) {
			c.rec.Recap = nil
			c.touch()
		}
	}
}

// recapStands says whether a recap still describes the chat: it does until the person writes after it was written.
func (c *conv) recapStands(r *wire.Recap) bool {
	return r == nil || r.At == 0 || r.At >= c.lastWroteAt
}

// promptsOf takes the person's messages of a feed update: a user entry is a real human line (the feed leaves out
// meta lines, compaction summaries, hook and task notifications, tool results and reminders). A conversation that has
// none yet keeps its creation time.
func (c *conv) promptsOf(u feed.Update) {
	for _, st := range u.Steps {
		if st.Entry.T == wire.EntryUser {
			c.firstTitle(st.Entry.Text)
			c.promptedAt(st.Entry.At)
			if c.rec.TitleSource == wire.TitleFromFirstMessage && (c.rec.Title == "" || greetingOnly(c.rec.Title)) {
				if subject := firstMessageTitle(st.Entry.Text); subject != "" && !greetingOnly(subject) {
					c.rec.Title = ruleTitle(subject)
					c.touch()
				}
			}
			if st.Entry.At > c.lastWroteAt {
				c.hintAnswered(st.Entry.Text)
			}
			c.personWroteAt(st.Entry.At)
		}
	}
	if c.rec.LastPromptAt == 0 {
		c.promptedAt(c.rec.CreatedAt)
	}
}

func (c *conv) feedUpdate(u feed.Update, live bool, now time.Time) {
	c.feedUpdateOf(u, live, !live, now)
}

// feedUpdateOf: live says whether the entries may be our messages on their way (the user entries go to the outbox);
// past, that the update is a transcript read as a whole, whose turns that are over open nothing and end nothing now.
func (c *conv) feedUpdateOf(u feed.Update, live, past bool, now time.Time) {
	defer c.paneRead(u)
	c.promptsOf(u)
	// A long first turn can take minutes. Use the first meaningful
	// response as soon as it arrives, without waiting for the final tool.
	if live && !past && c.titleTries == 0 && !c.titling && c.titleDueAt.IsZero() &&
		(c.rec.Provider == wire.ProviderCodex || c.rec.Provider == wire.ProviderAntigravity) && c.rec.TitleSource == wire.TitleFromFirstMessage {
		for _, step := range u.Steps {
			if step.Entry.T == wire.EntrySay {
				c.armTitle(now)
				break
			}
		}
	}
	c.indexUpdate(u)
	// The user entries first: an entry that is our message goes out carrying its client id.
	var signals []feed.Signal
	var changes []outbox.Change
	var resolved []string
	open := c.fd.OpenTurn()
	for _, s := range u.Signals {
		if past && (s.K == feed.SignalTurnOpened && s.TurnID != open || s.K == feed.SignalInterrupt || s.K == feed.SignalTurnEnded) {
			continue
		}
		if s.K != feed.SignalUser {
			signals = append(signals, s)
			continue
		}
		if !live {
			continue
		}
		var turn *string
		if s.TurnID != "" {
			turn = &s.TurnID
		}
		offset := s.Offset
		if offset < 0 {
			// A transcript read whole does not know where its entries began; the message in flight takes the first.
			offset = math.MaxInt64
		}
		text := s.Text
		if e, ok := c.fd.Entry(s.EntryID); ok && text == "" {
			text = e.Text
		}
		client, ch := c.box.UserEntryText(s.EntryID, text, offset, turn, now)
		if client != "" {
			c.fd.SetClientID(s.EntryID, client)
		}
		changes = append(changes, ch)
		if past && client != "" && s.TurnID != open {
			// Our message, in a turn that ended before the transcript was found: it was taken and answered.
			changes = append(changes, c.box.TurnEnded(s.TurnID, now))
		}
	}
	if c.quietTurn != "" && live {
		for _, st := range u.Steps {
			if st.Entry.T != wire.EntryUser && st.Entry.TurnID != nil && *st.Entry.TurnID == c.quietTurn {
				// The turn ended on silence takes the agent's lines: it was working, it opens again.
				c.resumeQuiet(now)
				break
			}
		}
	}
	if live {
		for _, e := range u.Events {
			switch ev := e.(type) {
			case wire.TurnFailedEv:
				// A terminal failure ended the turn ahead of the CLI. Its trailing retry/error lines regrow that turn,
				// but do not announce the same terminal outcome again.
				if ev.Turn.ID != c.terminalFailureTurn {
					c.emit(ev)
				}
			case wire.EntryUpdateEv:
				c.emit(ev)
				if ev.Entry.T == wire.EntryTool && ev.Entry.OK != nil && ev.Entry.ToolUseID != "" {
					// A call with its result went past its permission prompt.
					resolved = append(resolved, wire.PermissionID(ev.Entry.ToolUseID))
				}
			case wire.StepEv:
				if fresh, ok := c.fd.Entry(ev.Entry.ID); ok {
					ev.Entry = fresh
				}
				if ev.Entry.At > c.rec.LastActivityAt {
					c.rec.LastActivityAt = ev.Entry.At
					c.touch()
				}
				c.emit(ev)
			default:
				c.emit(e)
			}
		}
	}
	for _, ch := range changes {
		c.change(ch, now)
	}
	for _, s := range signals {
		c.signal(s, now)
	}
	for _, id := range resolved {
		if c.openGate(id) != nil {
			c.signal(feed.Signal{K: feed.SignalGateResolved, GateID: id}, now)
		}
	}
	if live && c.rec.State.Compacting {
		for _, st := range u.Steps {
			if st.Entry.T == wire.EntryCompaction {
				// The compaction's line (compact_boundary) is written when it is done: the end, should its PostCompact
				// hook be lost or not configured.
				c.heldFailure = nil
				c.input(agentstate.Input{K: agentstate.PostCompact}, now)
				break
			}
		}
	}
	if m := c.fd.Model(); m != "" && c.rec.Model == nil && modelIDRe.MatchString(m) {
		// A chat no one picked a model for (a Legacy tab, a resumed session) shows the one its agent answers with.
		c.rec.Model = &wire.Model{ID: m}
		c.touch()
	}
	if len(u.Events) > 0 {
		c.lastTurn()
		c.updateNow(now)
	}
}

// resumeQuiet opens again the turn ended on silence (quietTurn) and the agent works.
func (c *conv) resumeQuiet(now time.Time) {
	id := c.quietTurn
	if id == "" {
		return
	}
	c.quietTurn = ""
	t, ok := c.fd.Resume(id)
	if !ok {
		return
	}
	c.emit(wire.TurnStartedEv{Turn: t})
	c.input(agentstate.Input{K: agentstate.TurnOpened, TurnID: id, At: ms(now)}, now)
	c.lastTurn()
}

// FailedResumeWindow is how soon after a StopFailure a compaction still belongs to the failed turn.
const FailedResumeWindow = 30 * time.Second

// resumeFailed opens again the turn a StopFailure just ended (failedTurn): Claude compacts and goes on with it.
func (c *conv) resumeFailed(now time.Time) {
	id, at := c.failedTurn, c.failedAt
	c.failedTurn = ""
	if id == "" || now.Sub(at) > FailedResumeWindow {
		return
	}
	t, ok := c.fd.ResumeFailed(id)
	if !ok {
		return
	}
	c.d.Log.Info("failed turn resumed by compaction", "conv", c.rec.ID, "turn", id)
	c.emit(wire.TurnStartedEv{Turn: t})
	c.input(agentstate.Input{K: agentstate.TurnOpened, TurnID: id, At: ms(now)}, now)
	c.lastTurn()
}

func (c *conv) signal(s feed.Signal, now time.Time) {
	if s.K == feed.SignalTurnOpened || s.K == feed.SignalTurnEnded || s.K == feed.SignalInterrupt {
		c.quietTurn = ""
	}
	switch s.K {
	case feed.SignalTurnOpened:
		c.answeredByTurn(s.TurnID, now)
		c.input(agentstate.Input{K: agentstate.TurnOpened, TurnID: s.TurnID, At: s.At,
			AfterLaunch: c.launchAt != 0 && s.At >= c.launchAt}, now)
	case feed.SignalQuestion:
		q := *s.Question
		if c.addGate(&gate{q: &q}) {
			c.questionAsked(q.ID, now)
		}
	case feed.SignalPlan:
		p := *s.Permission
		if c.screenPlanOf(p.TurnID) {
			// Claude writes the call only once the menu is answered: the card the screen opened stood for it.
			return
		}
		if c.look != nil && c.look.Menu == typist.MenuPlan {
			p.Options = permissionOptions(c.look.Options, true)
		}
		if c.addGate(&gate{p: &p}) {
			c.input(agentstate.Input{K: agentstate.PlanProposed, GateID: p.ID}, now)
		}
	case feed.SignalPermission:
		p := *s.Permission
		if c.addGate(&gate{p: &p}) {
			c.input(agentstate.Input{K: agentstate.PermissionPrompt, GateID: p.ID}, now)
		}
	case feed.SignalGateResolved:
		if s.Answered || s.Expired {
			c.endedWithoutUs(s.GateID, s.Expired, now)
		}
		if c.rec.State.QuestionID == s.GateID || c.rec.State.PermissionID == s.GateID {
			c.input(agentstate.Input{K: agentstate.GateResolved}, now)
		} else {
			c.moveOn(s.GateID, now)
		}
	case feed.SignalTurnEnded:
		if g := c.openGate(c.rec.State.QuestionID); g != nil && c.asksBetweenTurns() && g.q.TurnID == s.TurnID {
			// The turn is over and its question is not: the message that opens the next one answers it.
			return
		}
		c.input(c.stopInput(s.TurnID), now)
		c.armTitle(now)
	case feed.SignalInterrupt:
		pause := c.interrupting
		c.interrupting = false
		c.input(agentstate.Input{K: agentstate.Interrupted, PauseQueue: pause}, now)
	case feed.SignalFailure:
		c.failTerminal(s.TurnID, s.Failure, s.Detail, now)
	}
}

// failTerminal stops a turn on a provider failure the CLI cannot make progress on. Ctrl-C is the terminal's SIGINT
// character, delivered by tmux to the foreground process group. The queue stays paused for a person's target choice.
//
// A call the gateway refused (401, 403, 400: terminalfailure.Rejected) ends the turn the same way, with the reason in
// the feed, but neither pauses the queue nor asks for a target: the next message is the person's own new attempt.
func (c *conv) failTerminal(turnID, failure, detail string, now time.Time) {
	if turnID == "" || c.terminalFailureTurn == turnID {
		return
	}
	switch failure {
	case string(terminalfailure.QuotaExhausted):
		c.terminalFailureTurn = turnID
		marker := wire.TerminalFailure{Kind: wire.FailureQuotaExhausted, At: ms(now), Detail: detail, Terminal: true, NeedsTarget: true}
		c.rec.TerminalFailure = &marker
		c.touch()
		c.emit(wire.QuotaExhaustedEv{Failure: marker})
		c.change(c.box.Pause(wire.PausedNeedsTarget, now), now)
		c.input(agentstate.Input{K: agentstate.StopFailure, TurnFailure: wire.TurnFailedRateLimit, TurnDetail: detail}, now)
	case string(terminalfailure.Rejected):
		c.terminalFailureTurn = turnID
		c.input(agentstate.Input{K: agentstate.StopFailure, TurnFailure: wire.TurnFailedApiError, TurnDetail: detail}, now)
	default:
		return
	}
	pane := c.d.Machine.Pane(c.rec.Session)
	if pane == nil {
		return
	}
	session := c.rec.Session
	c.spawn(func() any {
		unlock := typist.Lock(session)
		defer unlock()
		return pane.Keys("C-c")
	}, func(r any) {
		if err, _ := r.(error); err != nil {
			c.d.Log.Warn("terminal failure interrupt failed", "conv", c.rec.ID, "err", err)
		}
	})
}

// stopInput is the end of a turn ("" the open one), by the Stop hook or by the transcript's own line. Claude ends a
// turn whose call to the model was refused (its login expired) as any other, with the refusal as its last line: that
// turn failed with what Claude said, it did not answer.
func (c *conv) stopInput(turnID string) agentstate.Input {
	if detail, ok := c.fd.ErrorEnd(turnID); ok {
		code := wire.TurnFailedApiError
		if agentproblem.Read(detail).Kind == agentproblem.Context {
			code = wire.TurnFailedContextOverflow
		}
		return agentstate.Input{K: agentstate.StopFailure, TurnFailure: code, TurnDetail: detail}
	}
	return agentstate.Input{K: agentstate.Stop}
}

// lookStale is how long a look may take before another is allowed to start beside it.
const lookStale = 10 * time.Second

// seen is one look at a conversation's process and pane.
type seen struct {
	probe Probe
	// look is the screen, nil when the process says there is none to read (no session, a bare shell) or no pane.
	look *typist.Screen
}

// takeLook asks tmux and the process table: it runs off the actor, as any call that can wait on a loaded machine.
func takeLook(m Machine, session string, provider wire.Provider) seen {
	pr := m.Probe(session)
	if !pr.Session || pr.Shell {
		return seen{probe: pr}
	}
	pane := m.Pane(session)
	if pane == nil {
		return seen{probe: pr}
	}
	l := typist.Look(pane, provider)
	return seen{probe: pr, look: &l}
}

// observe looks at the process and the pane — off the actor, so a tmux that is slow to answer never holds the mail:
// the agent gone or exited, a menu up, busy or quiet.
func (c *conv) observe(now time.Time) {
	if c.rec.Session == "" || c.deletedAt != 0 {
		return
	}
	if c.looking && now.Sub(c.lookAt) < lookStale {
		c.lookAgain = true
		return
	}
	c.looking, c.lookAt = true, now
	c.lookSeq++
	seq, gen, session, provider, m := c.lookSeq, c.stateGen, c.rec.Session, c.rec.Provider, c.d.Machine
	c.spawn(func() any { return takeLook(m, session, provider) }, func(r any) {
		if seq != c.lookSeq {
			return
		}
		c.looking = false
		now := c.d.Clock.Now()
		if gen != c.stateGen {
			// The state moved while tmux answered (a hook, the transcript): the screen is of the state before; look again.
			c.lookAgain = false
			c.observe(now)
			return
		}
		if session == c.rec.Session {
			c.seeing(r.(seen), now)
		}
		if c.lookAgain {
			c.lookAgain = false
			c.observe(now)
		}
	})
}

// lostTmux: the agent was taken for gone because its tmux session was not found, which a later look may disprove.
func (c *conv) lostTmux() bool {
	return c.rec.State.K == wire.StateGone && c.rec.State.Reason == string(wire.GoneTmuxLost)
}

// seeing acts on a look: the agent gone or exited, a menu up, busy or quiet.
func (c *conv) seeing(s seen, now time.Time) {
	defer c.restartDue(now)
	c.probe, c.looked = s.probe, true
	cold := c.coldAtRestart && !c.probe.Session
	c.coldAtRestart = false
	switch {
	case cold && c.rec.TerminalStop == nil:
		// The session did not outlive the runtime (a reboot), and nobody makes one for a chat that may never be
		// written to again: the chat is cold, and its owner resumes it (life.go).
		if c.rec.State.K != wire.StateStarting {
			c.input(agentstate.Input{K: agentstate.Shell, Resumable: true}, now)
		}
		return
	case !c.probe.Session && c.rec.TerminalStop != nil:
		// The terminal was stopped on purpose: no session is what a stopped chat has, and its agent resumes on the next
		// message (the resume makes the session again).
		if c.rec.State.K != wire.StateStarting {
			c.input(agentstate.Input{K: agentstate.Shell, Resumable: true}, now)
		}
		return
	case !c.probe.Session && (c.rec.State.K == wire.StateStopped || c.rec.State.K == wire.StateUnknown && c.stoppedAtRestart):
		// A chat whose agent had exited keeps no session either (the runtime starts none for it, and ends the one that
		// held only a shell): it stays the stopped chat it was, also through a restart of the runtime, and is resumed
		// by its next message like the one above.
		c.input(agentstate.Input{K: agentstate.Shell, Resumable: c.rec.State.Resumable || c.resumableAtRestart || c.rec.AgentSessionID != ""}, now)
		return
	case !c.probe.Session && c.lostTmux() && (c.rec.AgentSessionID != "" || c.rec.TranscriptPath != "") && ms(now)-c.rec.State.Since >= TmuxLostFor.Milliseconds():
		// The pane has not come back: the session is gone for good, and the agent resumes on its session like a stopped
		// one (the resume makes the tmux session again). One that was at work goes on by itself.
		c.input(agentstate.Input{K: agentstate.Shell, Resumable: true}, now)
		c.goOnLost(now)
		return
	case !c.probe.Session && c.lostTmux() && ms(now)-c.rec.State.Since >= TmuxLostFor.Milliseconds():
		// Gone for good while its agent was still being launched (a machine update took tmux down): there is
		// no session to resume, and the chat stayed «агента нет» for good. It is launched again, its first prompt with it.
		c.relaunchLost(now)
		return
	case !c.probe.Session:
		if c.rec.State.K != wire.StateStarting {
			c.markLostAtWork(now)
			c.input(agentstate.Input{K: agentstate.Gone, GoneReason: wire.GoneTmuxLost}, now)
		}
		return
	case c.lostTmux():
		// The pane was taken for lost (tmux that failed to answer twice) and is there after all: the agent is back,
		// unchecked, and the queue paused for it goes on.
		c.lostAtWork = false
		c.input(agentstate.Input{K: agentstate.Restart}, now)
	case c.probe.Shell && c.rec.State.K == wire.StateStarting:
		if ms(now)-c.rec.State.Since >= LaunchNoAgent.Milliseconds() {
			c.input(agentstate.Input{K: agentstate.LaunchFailed, Failure: wire.LaunchFailedExited}, now)
		}
		return
	case c.probe.Shell:
		c.input(agentstate.Input{K: agentstate.Shell, Resumable: c.probe.Resumable || c.rec.AgentSessionID != ""}, now)
		return
	}
	if s.look == nil {
		return
	}
	look := *s.look
	if c.rec.State.K == wire.StateStarting {
		c.startupMenus = true
	}
	startup := c.startupMenus
	if g := c.openGate(c.rec.State.PermissionID); g != nil && g.p != nil && g.p.Kind == wire.PermDialog && g.p.PlanMD != nil {
		startup = startup || startupRequest(g.p.PlanMD)
	}
	if startup && !look.CodexRateLimit && c.probe.Foreground && look.CredentialPromptID == "" && !look.Busy &&
		look.Menu != typist.MenuQuestion && look.StartupPicker() {
		// Startup pickers vary across providers. Only recognized credential menus get chat actions.
		// The contents of another picker may include account details or a tool confirmation.
		look.Menu, look.Request, look.Options = typist.MenuOther, startupTerminalRequest, nil
		if screen.SignIn(look.Plain) {
			look.Request = startupSignInRequest
		}
		look.InputLine = false
	}
	c.look = &look
	if !look.Readable {
		return
	}
	if turnID := c.fd.OpenTurn(); turnID != "" {
		if c.terminalFailures == nil {
			c.terminalFailures = terminalfailure.NewDetector()
		}
		if failure, ok := c.terminalFailures.ObserveScreen(look.Plain); ok {
			c.failTerminal(turnID, string(failure.Kind), failure.Detail, now)
			return
		}
	}
	k := c.rec.State.K
	afterStartupGate := c.startupMenus && k == wire.StateWorking && c.fd.OpenTurn() == ""
	if c.startupMenus && (k == wire.StateIdle || k == wire.StateReady) && look.PromptReady() {
		c.startupMenus = false
	}
	if (k == wire.StateStarting || k == wire.StateStopped || k == wire.StateLaunchFailed || afterStartupGate) && look.PromptReady() && c.probe.Foreground {
		// The input box is drawn before the TUI takes keys (it drops an Enter typed in the first moments), so the
		// agent is ready only once the screen has stood unchanged for BootSettle, or has shown the box for three times
		// that (a screen that never stands still must not fail the launch).
		if c.bootFirst.IsZero() {
			c.bootFirst = now
		}
		if c.bootPlain != look.Plain || c.bootAt.IsZero() {
			c.bootPlain, c.bootAt = look.Plain, now
		}
		if now.Sub(c.bootAt) < BootSettle && now.Sub(c.bootFirst) < 3*BootSettle {
			return
		}
		c.bootPlain, c.bootAt, c.bootFirst = "", time.Time{}, time.Time{}
		c.startupMenus = false
		c.input(agentstate.Input{K: agentstate.LaunchReady, TurnEnded: afterStartupGate}, now)
		return
	}
	c.bootPlain, c.bootAt, c.bootFirst = "", time.Time{}, time.Time{}
	c.holdWait(look, now)
	switch look.Menu {
	case typist.MenuQuestion:
		c.questionOnScreen(now)
	case typist.MenuPermission:
		c.permissionOnScreen(look, now)
	case typist.MenuPlan:
		c.planOnScreen(look, now)
	case typist.MenuOther:
		c.dialogOnScreen(look, now)
	}
	if look.Menu != typist.MenuOther {
		c.dialogPlain, c.dialogSince = "", time.Time{}
	}
	if look.Menu != typist.NoMenu {
		c.menuGone = 0
	} else if k == wire.StateWaitingPermission && c.codexHookWaits() {
		// Codex shows its spinner while the hook waits. Back at its prompt, it was stopped (esc) and will not read the
		// answer, but it leaves the hook running: the card closes, which ends the hook too.
		if look.PromptReady() {
			c.menuGone++
		} else {
			c.menuGone = 0
		}
		if c.menuGone >= menuGoneLooks {
			c.menuGone = 0
			c.moveOn(c.rec.State.PermissionID, now)
			c.input(agentstate.Input{K: agentstate.GateResolved}, now)
		}
	} else if k == wire.StateWaitingPermission && (look.Busy || look.InputLine && (c.fd.OpenTurn() == "" || c.onDialog())) {
		// The prompt left and the agent works: it went past the permission. A prompt asked after the turn (a background
		// agent's) leaves the input box behind, with no spinner of the chat's own.
		// A question only the screen holds open (no hook waits on it) is let go after a second look: one frame of a
		// redraw is no answer, and the main agent's spinner stands on the screen the whole time a subagent asks.
		// A dialog is held open by the screen alone as well: one frame without it (a redraw, the input box drawn for a
		// moment) must not let it go, or the chat would work on with a card still asking.
		if g := c.openGate(c.rec.State.PermissionID); (c.foreignGate(g) || c.onDialog()) && g.reply == nil && g.state().K == wire.GateStateOpen {
			c.menuGone++
		} else {
			c.menuGone = menuGoneLooks
		}
		if c.menuGone >= menuGoneLooks {
			c.menuGone = 0
			g := c.openGate(c.rec.State.PermissionID)
			ready := g != nil && g.rateLimitAtRest && look.PromptReady() && c.fd.OpenTurn() == ""
			c.input(agentstate.Input{K: agentstate.GateResolved, TurnEnded: ready}, now)
		}
	}
	if look.Busy {
		c.quietSince = time.Time{}
		c.resumeQuiet(now)
		c.input(agentstate.Input{K: agentstate.ScreenBusy}, now)
	} else if look.PromptReady() && look.Menu == typist.NoMenu && (k == wire.StateWorking || k == wire.StateUnknown) {
		if c.compacting(now) {
			// A compaction writes nothing for a minute and more, its spinner maybe unread: no silence.
			c.quietSince = time.Time{}
		} else if c.quietSince.IsZero() || c.fd.Size() != c.quietSize {
			c.quietSince, c.quietSize = now, c.fd.Size()
		} else if now.Sub(c.quietSince) >= QuietAfter && !c.typing && c.quietOver(look, k, now) {
			c.quietSince = time.Time{}
			if held := c.heldFailure; held != nil {
				// The compaction that failed while it ran did not go on: the turn ends on that failure.
				c.heldFailure = nil
				c.input(*held, now)
			} else {
				open := c.fd.OpenTurn()
				c.input(agentstate.Input{K: agentstate.Quiet, TurnEnded: open == ""}, now)
				if open != "" && c.fd.OpenTurn() == "" {
					c.quietTurn = open
				}
			}
		}
	} else {
		c.quietSince = time.Time{}
	}
	if look.PromptReady() && look.Menu == typist.NoMenu {
		c.limitOnScreen(look.Plain, now)
		c.ghostOnScreen(look.Ghost, now)
	}
	c.promptUnseen(look, now)
	c.closeStaleCodexCards(look, now)
	c.resumeGates(now)
	c.updateNow(now)
}

// quietOver: the silence ends the turn. Claude says so under the turn (its summary, its stop mark); without that the
// turn waits on the model — no line in the transcript for a minute and more, the spinner maybe unread — and silence
// alone ends it only past QuietUnmarked. The transcript's end, or the Stop hook, ends it before any silence.
func (c *conv) quietOver(look typist.Screen, k wire.AgentStateKind, now time.Time) bool {
	if c.inputTurns && c.rec.Provider == wire.ProviderAntigravity {
		// While the ACP bridge is connected it reports every turn end directly; do not end on transcript silence.
		return false
	}
	if k != wire.StateWorking || c.rec.Provider == wire.ProviderCodex || c.fd.OpenTurn() == "" || screen.TurnDoneLast(look.Plain) {
		return true
	}
	if now.Sub(c.quietSince) < QuietUnmarked {
		return false
	}
	c.d.Log.Warn("turn ended on silence without its end on screen", "conv", c.rec.ID, "quiet", now.Sub(c.quietSince).String())
	return true
}

// compacting: the agent compacts its context, as its hooks said, within CompactHold.
func (c *conv) compacting(now time.Time) bool {
	return c.rec.State.K == wire.StateWorking && c.rec.State.Compacting && now.Sub(c.compactAt) < CompactHold
}

// menuGoneLooks: the looks in a row without the menu that let go a question only the screen holds.
const menuGoneLooks = 2

// screenGateFrom are the states a permission prompt on the screen opens a gate in: at work, unknown, and idle or ready —
// the turn is over but a background agent of the chat still runs and asks.
var screenGateFrom = map[wire.AgentStateKind]bool{wire.StateWorking: true, wire.StateUnknown: true, wire.StateIdle: true,
	wire.StateReady: true}

// permissionOnScreen: Claude's permission prompt is up. Its gate is the pending tool call's; the hook said so first,
// or the screen does now.
func (c *conv) permissionOnScreen(look typist.Screen, now time.Time) {
	c.leaveDialog(now)
	if c.rec.State.PermissionID == "" {
		if _, ok := c.pendingOf(look); !ok {
			// The menu is drawn after the call is written, and the read that came before the look may be older than
			// the call: read again, so the gate is the call's own and not one made up from the screen.
			c.read(now)
		}
	}
	if id := c.rec.State.PermissionID; id != "" {
		if g := c.openGate(id); g != nil && g.p != nil {
			if g.reply == nil && len(look.Options) > len(g.p.Options) {
				g.p.Options = permissionOptions(look.Options, false)
				c.dirty = true
			}
			c.gateOnScreen(g, look, now)
		}
		c.menuGone = 0
		return
	}
	// A chat whose turn is over asks too: its background agents run on and their prompts come up on the same screen.
	if !screenGateFrom[c.rec.State.K] {
		return
	}
	c.menuGone = 0
	e, own := c.pendingOf(look)
	drawn := ""
	if !own {
		drawn = typist.DrawnCommand(look.Plain)
	}
	// The question stands already (the chat left its wait when the main agent stopped, the menu is still up), or was
	// decided a moment ago and the menu has not been redrawn yet: one command, one card.
	if g := c.cardOfScreen(e, own, look.Plain, drawn, now); g != nil {
		if g.state().K == wire.GateStateOpen {
			c.input(agentstate.Input{K: agentstate.PermissionPrompt, GateID: g.id()}, now)
			c.gateOnScreen(g, look, now)
		}
		return
	}
	p := wire.Permission{ConversationID: c.rec.ID, Kind: wire.PermTool, AskedAt: ms(now),
		Options: permissionOptions(look.Options, false), State: wire.GateState{K: wire.GateStateOpen}}
	if own {
		p.ID = wire.PermissionID(e.ToolUseID)
		tool := e.Tool
		p.Tool = &tool
		if e.Summary != "" {
			sum := e.Summary
			p.Command = &sum
		}
	} else {
		p.ID = wire.PermissionID(c.rec.ID + ":" + itoa(c.seq+1))
		// No call of the chat's own is pending (a background agent asks): the card shows the command the dialog draws.
		if drawn != "" {
			sum := "$ " + drawn
			p.Command = &sum
		}
	}
	c.placeScreenGate(&p)
	g := &gate{p: &p}
	if !c.addGate(g) {
		return
	}
	c.input(agentstate.Input{K: agentstate.PermissionPrompt, GateID: p.ID}, now)
	c.gateOnScreen(g, look, now)
}

// closeStaleCodexCards: Codex at its prompt asks nothing (no agent of its own asks on that screen meanwhile), so a card
// the screen opened that is still open was left by a dialog that went (esc, a stopped turn) and would offer buttons
// nobody reads: it closes after a second look.
func (c *conv) closeStaleCodexCards(look typist.Screen, now time.Time) {
	if c.rec.Provider != wire.ProviderCodex || !look.PromptReady() || c.typing || waitingKind(c.rec.State.K) {
		c.staleLooks = 0
		return
	}
	var stale []string
	for _, id := range c.order {
		if g := c.openGate(id); c.foreignGate(g) && g.reply == nil {
			stale = append(stale, id)
		}
	}
	if len(stale) == 0 {
		c.staleLooks = 0
		return
	}
	if c.staleLooks++; c.staleLooks < menuGoneLooks {
		return
	}
	c.staleLooks = 0
	for _, id := range stale {
		c.moveOn(id, now)
	}
}

// codexHookWaits: Codex holds its question on the permission hook, which waits for the card. Codex draws no dialog
// meanwhile, only its spinner, so the spinner is no sign the agent went past the question: the hook's answer or its end
// (hookGone) is.
func (c *conv) codexHookWaits() bool {
	if c.rec.Provider != wire.ProviderCodex {
		return false
	}
	g := c.openGate(c.rec.State.PermissionID)
	return g != nil && g.reply != nil
}

// pendingOf is the main agent's pending call the menu on the screen is about. A subagent's calls are not in the main
// transcript, so a pending call that is another tool or another command than the dialog draws is not the question.
func (c *conv) pendingOf(look typist.Screen) (wire.Entry, bool) {
	e, ok := c.fd.PendingTool()
	if !ok {
		return e, false
	}
	drawn := typist.DrawnCommand(look.Plain)
	if e.Tool == "Bash" && drawn != "" && !typist.DrawsCommand(look.Plain, e.Summary, c.rec.Cwd) {
		return e, false
	}
	if e.Tool != "Bash" && drawn != "" {
		return e, false
	}
	return e, true
}

// sameCommand: two summaries of one command, however the dialog wrapped it. Loose (whitespace is dropped): it only
// pairs a hook with the screen's card of its call, and the card then shows the hook's exact command (askPermission).
func sameCommand(a, b string) bool {
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	return squash(a) == squash(b)
}

// foreignGate: the card of a question no call of the main agent's transcript names — a subagent's, the screen's or a
// hook's. Nothing the main agent's transcript or turn does answers it; only the person, the menu going from the
// screen or the hook going does.
func (c *conv) foreignGate(g *gate) bool {
	return g != nil && g.p != nil && g.p.Kind == wire.PermTool && strings.HasPrefix(g.p.ID, wire.PermissionID(c.rec.ID+":"))
}

// cardOfScreen is the card that already stands for the menu on the screen: an open one of the same command, or one
// answered a moment ago.
func (c *conv) cardOfScreen(e wire.Entry, own bool, plain, drawn string, now time.Time) *gate {
	for i := len(c.order) - 1; i >= 0; i-- {
		g := c.gates[c.order[i]]
		if g == nil || g.p == nil || g.p.Kind != wire.PermTool || g.p.Command == nil {
			continue
		}
		var match bool
		if own {
			match = g.p.ID == wire.PermissionID(e.ToolUseID)
		} else {
			// Strictly: the keys of this card go to the menu on the screen, so it must draw the card's own command.
			match = c.foreignGate(g) && drawn != "" && typist.DrawsCommand(plain, *g.p.Command, c.rec.Cwd)
		}
		if !match {
			continue
		}
		switch k := g.state().K; {
		case k == wire.GateStateOpen || k == wire.GateStateAnswering:
			return g
		case k == wire.GateStateAnswered && now.Sub(g.closedAt) < redrawGrace:
			return g
		}
	}
	return nil
}

// redrawGrace is how long a menu just decided may stay on the screen before it is taken for a new question.
const redrawGrace = 5 * time.Second

// planOnScreen: Claude's plan approval is up. Claude writes the ExitPlanMode call only once the menu is answered, so the
// screen opens the card when the transcript has not.
func (c *conv) planOnScreen(look typist.Screen, now time.Time) {
	c.leaveDialog(now)
	if c.rec.State.PermissionID == "" {
		c.read(now)
	}
	if id := c.rec.State.PermissionID; id != "" {
		if g := c.openGate(id); g != nil && g.p != nil && g.reply == nil && len(look.Options) > len(g.p.Options) {
			g.p.Options = permissionOptions(look.Options, true)
			c.dirty = true
		}
		return
	}
	if k := c.rec.State.K; k != wire.StateWorking && k != wire.StateUnknown {
		return
	}
	md := planText(look.Plain)
	p := wire.Permission{ID: c.screenGateID(), ConversationID: c.rec.ID, Kind: wire.PermPlan, AskedAt: ms(now), PlanMD: &md,
		Options: permissionOptions(look.Options, true), State: wire.GateState{K: wire.GateStateOpen}}
	c.placeScreenGate(&p)
	if c.addGate(&gate{p: &p}) {
		c.input(agentstate.Input{K: agentstate.PlanProposed, GateID: p.ID}, now)
	}
}

// planFileMax is the most of a plan file a card carries.
const planFileMax = 256 << 10

// planText is the plan the dialog stands for: its file, which holds it whole, else as far as the screen draws it.
func planText(plain string) string {
	if name := typist.DrawnPlanFile(plain); name != "" {
		if home, err := os.UserHomeDir(); err == nil {
			if raw, err := os.ReadFile(filepath.Join(home, ".claude", "plans", name)); err == nil && len(raw) <= planFileMax {
				return string(raw)
			}
		}
	}
	return typist.DrawnPlan(plain)
}

// screenGateID is the id of a gate no tool call named.
func (c *conv) screenGateID() string { return wire.PermissionID(c.rec.ID + ":" + itoa(c.seq+1)) }

// placeScreenGate puts the card in its turn: the open one, else the last.
func (c *conv) placeScreenGate(p *wire.Permission) {
	if open := c.fd.OpenTurn(); open != "" {
		p.TurnID = &open
	} else if last := c.fd.LastTurn(); last != nil {
		id := last.ID
		p.TurnID = &id
	}
}

// screenPlanOf: the screen opened a plan's card in this turn.
func (c *conv) screenPlanOf(turn *string) bool {
	prefix := wire.PermissionID(c.rec.ID + ":")
	for _, id := range c.order {
		g := c.gates[id]
		if g == nil || g.p == nil || g.p.Kind != wire.PermPlan || !strings.HasPrefix(id, prefix) {
			continue
		}
		if turn == nil || g.p.TurnID == nil || *turn == *g.p.TurnID {
			return true
		}
	}
	return false
}

// DialogHold is how long a menu nobody announced stands on the screen before the chat asks the person about it: the
// typist's own dialogs and the menus that go by themselves are gone by then.
const DialogHold = 5 * time.Second

// What the card of a startup screen asks when none of its own words may be shown (the page words both, gate-card.tsx):
// a screen nobody read before, and the agent's sign-in.
const (
	startupTerminalRequest = "The agent needs input to finish starting."
	startupSignInRequest   = "The agent asks to sign in before it starts."
)

// startupRequest: the request is one of a startup screen whose contents stay in the terminal.
func startupRequest(request *string) bool {
	return request != nil && (*request == startupTerminalRequest || *request == startupSignInRequest)
}

// dialogOnScreen: a menu no tool call named stands on the screen, in place of the input box, during a turn. The agent
// waits on it, and whatever it is, the person gets the card; a picker the person opened between turns gets none.
func (c *conv) dialogOnScreen(look typist.Screen, now time.Time) {
	if id := c.rec.State.PermissionID; id != "" {
		// A card keeps the options it opened with: what it approves does not change under the person.
		if g := c.openGate(id); g != nil && g.p != nil && g.p.Kind != wire.PermPlan {
			if g.p.Kind == wire.PermDialog && startupRequest(g.p.PlanMD) &&
				look.CredentialPromptID != "" && len(look.Options) > 0 {
				// The person completed the terminal-only step; a recognized credential question came next.
				c.input(agentstate.Input{K: agentstate.GateResolved}, now)
			} else {
				c.gateOnScreen(g, look, now)
			}
		}
		return
	}
	// Codex can ask after the stop hook. This automatic prompt blocks the next
	// message even at rest, unlike a picker the person opened themselves.
	if look.CodexRateLimit && screenGateFrom[c.rec.State.K] && !c.typing && !look.Busy {
		c.dialogPlain, c.dialogSince = "", time.Time{}
		c.openDialog(look, now)
		return
	}
	// A chat that works with no turn open (the turn ended, its stop never came) and a menu on the screen waits all the
	// same: nothing else would ever end that work.
	startup := c.probe.Foreground && (look.CredentialPromptID != "" || startupRequest(&look.Request))
	if (!startup && c.rec.State.K != wire.StateWorking) || c.typing || look.Busy || look.InputLine {
		c.dialogPlain, c.dialogSince = "", time.Time{}
		return
	}
	menu := look.Plain
	if startup {
		menu = look.Request + look.CredentialPromptID
	}
	if c.dialogPlain != menu || c.dialogSince.IsZero() {
		c.dialogPlain, c.dialogSince = menu, now
		return
	}
	if now.Sub(c.dialogSince) < DialogHold {
		return
	}
	c.dialogPlain, c.dialogSince = "", time.Time{}
	if look.Cut() {
		// Not all of it is drawn and it may be a permission: the person reads it in the terminal.
		look.Options = nil
	}
	c.openDialog(look, now)
}

// questionOnScreen: the question dialog is up. A card taken for a startup menu gives way to the question it hid, also
// after a restart of the runtime.
func (c *conv) questionOnScreen(now time.Time) {
	hid := false
	for _, id := range c.order {
		g := c.openGate(id)
		if g == nil || g.p == nil || g.p.Kind != wire.PermDialog || !startupRequest(g.p.PlanMD) {
			continue
		}
		hid = true
		if c.rec.State.PermissionID == id {
			c.input(agentstate.Input{K: agentstate.GateResolved}, now)
		}
		c.moveOn(id, now)
	}
	if !hid {
		return
	}
	c.startupMenus = false
	for i := len(c.order) - 1; i >= 0; i-- {
		if g := c.openGate(c.order[i]); g != nil && g.q != nil && g.state().K == wire.GateStateOpen {
			c.questionAsked(g.id(), now)
			return
		}
	}
}

// openDialog opens the card of a wait no tool call named, with what the screen shows of it.
func (c *conv) openDialog(look typist.Screen, now time.Time) {
	atRest := look.CodexRateLimit && (c.rec.State.K == wire.StateReady || c.rec.State.K == wire.StateIdle) && c.fd.OpenTurn() == ""
	request := look.Request
	p := wire.Permission{ID: c.screenGateID(), ConversationID: c.rec.ID, Kind: wire.PermDialog, AskedAt: ms(now), PlanMD: &request,
		Options: permissionOptions(look.Options, false), State: wire.GateState{K: wire.GateStateOpen}}
	c.placeScreenGate(&p)
	in := agentstate.Input{K: agentstate.PermissionPrompt, GateID: p.ID,
		Alive: c.probe.Foreground && (look.CredentialPromptID != "" || startupRequest(&look.Request))}
	if in.Alive && c.fd.OpenTurn() == "" {
		c.startupMenus = true
	}
	if g := c.dialogCardOf(p); g != nil && g.credentialPromptID == look.CredentialPromptID {
		// The card of this very dialog was closed when the agent seemed to move on, and the dialog stands: it opens
		// again, one dialog is one card.
		c.setGateState(g, wire.GateState{K: wire.GateStateOpen}, now)
		g.p.Options = p.Options
		g.rateLimitAtRest = atRest
		in.GateID = g.id()
		c.input(in, now)
		c.gateOnScreen(g, look, now)
		return
	}
	g := &gate{p: &p, credentialPromptID: look.CredentialPromptID, rateLimitAtRest: atRest}
	if c.addGate(g) {
		c.input(in, now)
		c.gateOnScreen(g, look, now)
	}
}

// sameDialog: the card is for the dialog p stands for (what it asks and the options it offers).
func sameDialog(g *gate, p wire.Permission) bool {
	if g == nil || g.p == nil || g.p.Kind != wire.PermDialog || (g.p.PlanMD == nil) != (p.PlanMD == nil) ||
		g.p.PlanMD != nil && *g.p.PlanMD != *p.PlanMD || len(g.p.Options) != len(p.Options) {
		return false
	}
	for i, o := range g.p.Options {
		if o.Label != p.Options[i].Label {
			return false
		}
	}
	return true
}

// dialogCardOf is the card closed without an answer that stood for the dialog p in the same turn, nil for none.
func (c *conv) dialogCardOf(p wire.Permission) *gate {
	for i := len(c.order) - 1; i >= 0; i-- {
		g := c.gates[c.order[i]]
		if g == nil || g.p == nil || g.p.Kind != wire.PermDialog || !sameDialog(g, p) {
			continue
		}
		st := g.state()
		if st.K == wire.GateStateClosed && st.Reason == wire.ClosedAgentMovedOn && g.reply == nil && sameTurn(g.p.TurnID, p.TurnID) {
			return g
		}
		return nil
	}
	return nil
}

func sameTurn(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// holdWait keeps the chat's state true to its cards: a card of a dialog or a plan stands open and its menu is on the
// screen, so the agent waits on a person, whatever took the chat out of its wait (a hook that came late, a look that
// saw the input box for a frame). A card whose menu has gone from the screen for good is let go.
func (c *conv) holdWait(look typist.Screen, now time.Time) {
	st := c.rec.State
	if st.PermissionID != "" || st.QuestionID != "" || !screenGateFrom[st.K] || c.typing {
		c.cardGone = 0
		return
	}
	stale := ""
	for i := len(c.order) - 1; i >= 0; i-- {
		g := c.openGate(c.order[i])
		if g == nil || g.p == nil || g.p.Kind == wire.PermTool || g.reply != nil || g.state().K != wire.GateStateOpen {
			continue
		}
		menu, in := typist.MenuOther, agentstate.PermissionPrompt
		if g.p.Kind == wire.PermPlan {
			menu, in = typist.MenuPlan, agentstate.PlanProposed
		}
		if look.Menu == menu && (g.p.Kind == wire.PermPlan || c.dialogOnLook(g, look)) {
			c.cardGone = 0
			c.input(agentstate.Input{K: in, GateID: g.id()}, now)
			return
		}
		if look.Menu == typist.NoMenu && stale == "" {
			stale = g.id()
		}
	}
	if stale == "" {
		c.cardGone = 0
		return
	}
	if c.cardGone++; c.cardGone >= menuGoneLooks {
		c.cardGone = 0
		c.moveOn(stale, now)
	}
}

// dialogOnLook: the dialog on the screen is the one the card stands for.
func (c *conv) dialogOnLook(g *gate, look typist.Screen) bool {
	request := look.Request
	options := permissionOptions(look.Options, false)
	if look.Cut() || len(g.p.Options) == 0 {
		// Not all of it is drawn, or the card never had options: what it asks is all that can be compared.
		options = g.p.Options
	}
	return sameDialog(g, wire.Permission{Kind: wire.PermDialog, PlanMD: &request, Options: options})
}

// promptUnseen: the hook said the agent waits on a person, and after DialogHold no card stands for it and the agent is
// neither at work nor at its input box. Whatever is on the screen, the person is told: with no options to offer, the
// card sends them to the terminal.
func (c *conv) promptUnseen(look typist.Screen, now time.Time) {
	if c.promptAsked.IsZero() {
		return
	}
	st := c.rec.State
	known := look.Menu == typist.MenuPermission || look.Menu == typist.MenuPlan || look.Menu == typist.MenuQuestion
	if st.PermissionID != "" || st.QuestionID != "" || look.Busy || look.PromptReady() || known || c.typing || !screenGateFrom[st.K] {
		c.promptAsked = time.Time{}
		return
	}
	if now.Sub(c.promptAsked) < DialogHold {
		return
	}
	c.promptAsked = time.Time{}
	// Nothing ties this wait to what the screen shows, so the card offers no option: only the terminal.
	look.Options = nil
	c.openDialog(look, now)
}

// leaveDialog: a card for a menu no tool call named gives way to the permission or the plan now read off the screen.
func (c *conv) leaveDialog(now time.Time) {
	if c.onDialog() {
		c.input(agentstate.Input{K: agentstate.GateResolved}, now)
	}
}

// onDialog: the chat waits on a menu no tool call named: nothing in the transcript will say it went.
func (c *conv) onDialog() bool {
	g := c.openGate(c.rec.State.PermissionID)
	return g != nil && g.p != nil && g.p.Kind == wire.PermDialog
}

// autoDenyDrift is how far the countdown on the screen may differ from the one the gate carries before it is said again.
const autoDenyDrift = 3 * time.Second

// gateOnScreen keeps an open permission's state true to the screen: «refused» while the menu on it is not the one the
// card shows (no key would go in, so the card offers the terminal at once), and the moment Claude denies the request by
// itself when its prompt says so.
func (c *conv) gateOnScreen(g *gate, look typist.Screen, now time.Time) {
	st := *g.state()
	if st.K != wire.GateStateOpen || g.p == nil || g.p.Kind == wire.PermPlan {
		return
	}
	next := wire.GateState{K: wire.GateStateOpen}
	if len(g.p.Options) == 0 {
		refused := wire.GateRefusedMenuUnmatched
		next.Refused = &refused
	}
	// The hook takes the answer: whatever the screen shows, the card's options work.
	for i, o := range g.optionsOnMenu() {
		want := typist.PickWant{N: i + 1, Label: o.Label, Cwd: c.rec.Cwd, Dialog: g.p.Kind == wire.PermDialog, CredentialPromptID: g.credentialPromptID}
		if want.Dialog && g.p.PlanMD != nil {
			want.Request = *g.p.PlanMD
		}
		if n, err := strconv.Atoi(o.ID); err == nil {
			want.N = n
		}
		if g.p.Command != nil {
			want.Command = *g.p.Command
		}
		if err := typist.Shows(look, want); err != nil {
			refused := wire.GateRefusedMenuUnmatched
			next.Refused = &refused
			break
		}
	}
	if secs, ok := screen.AutoDenySeconds(look.Plain); ok {
		at := ms(now.Add(time.Duration(secs) * time.Second))
		if st.AutoDenyAt != nil && absMs(*st.AutoDenyAt-at) < wire.Ms(autoDenyDrift/time.Millisecond) {
			at = *st.AutoDenyAt
		}
		next.AutoDenyAt = &at
	}
	if (st.Refused == nil) != (next.Refused == nil) || (st.AutoDenyAt == nil) != (next.AutoDenyAt == nil) ||
		st.AutoDenyAt != nil && *st.AutoDenyAt != *next.AutoDenyAt {
		c.setGateState(g, next, now)
	}
}

func absMs(d wire.Ms) wire.Ms {
	if d < 0 {
		return -d
	}
	return d
}

func (c *conv) updateNow(now time.Time) {
	word := ""
	if c.look != nil && c.look.Busy {
		word = c.look.Word
	}
	n := c.fd.Now(word, ms(now))
	if n != nil && c.rec.Provider == wire.ProviderCodex && c.look != nil && c.look.Readable && c.look.Busy && !c.look.Cut() {
		n.Phase = screen.CodexActivity(c.look.Plain)
	}
	if n != nil && c.liveNow != nil {
		if n.Action == nil && c.liveNow.Action != nil {
			n.Action = c.liveNow.Action
		}
		if n.Thought == nil && c.liveNow.Thought != nil {
			n.Thought = c.liveNow.Thought
		}
		if n.Word == nil && c.liveNow.Word != nil {
			n.Word = c.liveNow.Word
		}
	}
	if n != nil && c.rec.Provider == wire.ProviderClaude && c.look != nil && c.look.Readable {
		if reason, attempt, total := screen.ClaudeRetry(c.look.Plain); attempt > 0 {
			n.Retry = &wire.RequestRetry{Reason: reason, Attempt: attempt, Total: total}
			n.Word = nil
		}
	}
	c.nowVal = n
	if ev := c.throttle.Offer(n, now); ev != nil {
		c.emit(*ev)
	}
}

// --- the queue ---

// pump gives the head of the queue its chance: a fresh look at the box (off the actor), then the try, typed off the
// actor too.
func (c *conv) pump(now time.Time) {
	if c.typing || c.switching || c.busyGate || c.deletedAt != 0 {
		return
	}
	c.liftInterrupt(nil, now)
	// A model change asked while the agent was away or at work goes in before the next message. On its way to another
	// agent the chat sends nothing more, and only sees what it had sent already to its end.
	if c.applyPending(now) && (c.mv == nil || c.box.InFlight() == "") {
		return
	}
	if c.relaunchAtRest(now) {
		return
	}
	if c.antigravityStructured() || len(c.box.Queue().Items) == 0 && !c.box.NeedsLook(now) {
		c.pumpWith(nil, nil, now)
		return
	}
	var pane typist.Pane
	if c.rec.Session != "" {
		pane = c.d.Machine.Pane(c.rec.Session)
	}
	if pane == nil {
		c.pumpWith(nil, nil, now)
		return
	}
	if c.pumping {
		c.pumpAgain = true
		return
	}
	c.pumping = true
	provider, session, gen := c.rec.Provider, c.rec.Session, c.stateGen
	c.spawn(func() any { return typist.Look(pane, provider) }, func(r any) {
		c.pumping = false
		now := c.d.Clock.Now()
		look := r.(typist.Screen)
		if look.CodexRateLimit && (session != c.rec.Session || gen != c.stateGen) {
			c.pumpAgain = false
			c.pump(now)
			return
		}
		c.look = &look
		// A send may be the first look after the stop hook. Surface this specific
		// automatic offer immediately instead of waiting for the idle poll.
		if look.CodexRateLimit && !c.busyGate && !c.switching && c.deletedAt == 0 && screenGateFrom[c.rec.State.K] {
			c.dialogOnScreen(look, now)
		}
		c.pumpWith(pane, &look, now)
		if c.pumpAgain {
			c.pumpAgain = false
			c.pump(now)
		}
	})
}

// handOverTool: the tool the agent runs now is one Claude can hand to the background (a Bash command, an MCP call).
func (c *conv) handOverTool() bool {
	e, ok := c.fd.PendingTool()
	return ok && (e.Tool == "Bash" || strings.HasPrefix(e.Tool, "mcp__"))
}

func (c *conv) pumpWith(pane typist.Pane, look *typist.Screen, now time.Time) {
	if c.typing || c.switching || c.busyGate || c.deletedAt != 0 || c.mv != nil && c.box.InFlight() == "" {
		return
	}
	if c.antigravityStructured() {
		// Antigravity ACP delivers prompts, images, and steer over its JSON-RPC socket rather than typing into tmux;
		// passing a terminal screen would make typist.Decide refuse images and steer as DecideWait (agent-busy).
		look = nil
	}
	a := outbox.Agent{State: c.rec.State, Foreground: c.probe.Foreground, HandOver: c.probe.HandOver || c.handOverTool(),
		Provider: c.rec.Provider, Screen: look}
	job, ch := c.box.Pump(a, c.fd.Size(), now)
	c.change(ch, now)
	if job == nil {
		return
	}
	if pane == nil && c.rec.Session != "" {
		pane = c.d.Machine.Pane(c.rec.Session)
	}
	c.handable.Store(a.HandOver)
	// The chord is pressed only while the tool still runs: the text takes a moment to type, and a tool that ended
	// meanwhile leaves the model writing, which the chord would cut short.
	job.Message.HandOverOK = c.handable.Load
	if c.structured(job) {
		c.sendStructured(job, pane)
		return
	}
	c.typeJob(job, pane, now)
}

// antigravityStructured reports whether this Antigravity conversation is actively driven by the ACP bridge socket.
func (c *conv) antigravityStructured() bool {
	return c.rec.Provider == wire.ProviderAntigravity && c.d.Input != nil && !c.inputOff
}

// structured: the job goes over the agent's structured channel. A line the agent's terminal reads as a command of its
// own («/compact», «! ls») is typed there, as is a try that only presses Enter or clears the box.
func (c *conv) structured(job *outbox.Job) bool {
	m := job.Message
	return c.d.Input != nil && !c.inputOff && structuredProvider(c.rec.Provider) && !m.EnterOnly && !m.ClearOnly &&
		!m.Wipe && !commandLine(m.Text)
}

// structuredProvider: the provider's chats may run beside a structured channel (Codex's app-server, Antigravity's
// ACP bridge).
func structuredProvider(p wire.Provider) bool {
	return p == wire.ProviderCodex || p == wire.ProviderAntigravity
}

func commandLine(text string) bool {
	t := strings.TrimLeft(text, " \t\r\n")
	return t != "" && (t[0] == '/' || t[0] == '!')
}

// inputSendLimit is how long one hand-over on the structured channel may take, its connecting included.
const inputSendLimit = 20 * time.Second

// sendStructured hands the job over the structured channel. Delivered: the message is accepted at once, by the
// channel's word. Uncertain: it waits in input for the transcript, as a typed message does, and is not sent again.
// Failed for sure: the conversation goes back to typing, and this very job is typed now.
func (c *conv) sendStructured(job *outbox.Job, pane typist.Pane) {
	c.typing = true
	rec, in := c.rec, c.d.Input
	msg := InputMessage{ClientID: job.ClientID, Text: job.Message.Text, Images: job.Message.Images, Steer: job.Message.Steer}
	c.spawn(func() any {
		ctx, cancel := context.WithTimeout(context.Background(), inputSendLimit)
		defer cancel()
		if err := in.Send(ctx, rec, msg); err != nil {
			return err
		}
		return true
	}, func(r any) {
		c.typing = false
		now := c.d.Clock.Now()
		err, failed := r.(error)
		switch {
		case r == true:
			c.inputTurns = true
			c.change(c.box.Typed(job.ClientID, typist.Result{Outcome: typist.Sent, Typed: true}, now), now)
			c.change(c.box.Delivered(job.ClientID, c.rec.State.TurnID, now), now)
			if g := c.openGate(c.rec.State.QuestionID); g != nil && c.asksBetweenTurns() {
				// Antigravity reads the next message as the answer to what it asked.
				c.setGateState(g, wire.GateState{K: wire.GateStateClosed, At: ms(now), Reason: wire.ClosedChatAbout}, now)
				c.input(agentstate.Input{K: agentstate.GateResolved}, now)
			}
		case failed && errors.Is(err, ErrInputUncertain):
			c.d.Log.Warn("structured input did not confirm the message; waiting for the transcript", "conv", c.rec.ID, "clientId", job.ClientID)
			c.change(c.box.Typed(job.ClientID, typist.Result{Outcome: typist.Sent, Typed: true}, now), now)
		default:
			// Nothing reached the agent: the same job is typed, and the conversation stays with the terminal.
			c.inputOff, c.inputTurns = true, false
			c.d.Log.Warn("structured input failed; the conversation types in the terminal", "conv", c.rec.ID, "err", fmt.Sprint(r))
			c.typeJob(job, pane, now)
			return
		}
		c.read(now)
		c.pump(now)
	})
}

// typeJob types the job into the agent's terminal.
func (c *conv) typeJob(job *outbox.Job, pane typist.Pane, now time.Time) {
	if pane == nil {
		c.change(c.box.Typed(job.ClientID, typist.Result{Outcome: typist.Failed}, now), now)
		return
	}
	if c.terminalOff() && chatguard.BashMode(job.Message.Text) {
		// Queued before the terminal went off, or by something that does not go through send: not typed, and it fails
		// as a message that cannot be typed does, after its tries.
		c.d.Log.Warn("a queued message would start the agent's bash mode and the terminal is off; not typed", "conv", c.rec.ID)
		c.change(c.box.Typed(job.ClientID, typist.Result{Outcome: typist.Failed, Err: chatguard.ErrTerminalOff}, now), now)
		return
	}
	c.typing = true
	session, provider, clock := c.rec.Session, c.rec.Provider, c.d.Clock
	c.spawn(func() any {
		return typist.TypeHeld(session, job.Message, provider, pane, clock)
	}, func(r any) {
		c.typing = false
		now := c.d.Clock.Now()
		c.change(c.box.Typed(job.ClientID, r.(typist.Result), now), now)
		c.read(now)
		c.pump(now)
	})
}

// ErrResumeBlocked is a resume refused because something else holds the tab's terminal.
var ErrResumeBlocked = errors.New("the tab's terminal is busy")

func (c *conv) resume(now time.Time) {
	if c.d.Launcher == nil || c.transferring() {
		return
	}
	record, instead := c.rec, c.goneModelsHeir()
	if instead != nil {
		record.Model = instead
	}
	if c.resumeRecord(record, now) != nil {
		return
	}
	if instead != nil {
		c.dropPending()
		c.applied(instead, now)
	}
	c.resumed(now)
}

// goneModelsHeir is the model the person picked for a chat whose own its profile no longer lists (the vendor retired
// it): nothing starts on the old one, so the agent comes back on the new one instead of taking it at its prompt, which
// would never be. nil when the chat's model is still there or no other that fits waits.
func (c *conv) goneModelsHeir() *wire.Model {
	cur, p := c.rec.Model, c.rec.PendingModel
	if c.mv != nil || cur == nil || cur.Profile == "" || p == nil || c.d.Profiles == nil {
		return nil
	}
	if _, listed := c.d.Profiles.Model(cur.Profile, cur.ID); listed {
		return nil
	}
	if c.modelFits(wire.ModelCmd{Model: p.ID, Effort: p.Effort, Ultracode: &p.Ultracode, Fast: &p.Fast}) != "" {
		return nil
	}
	next := wire.Model{ID: p.ID, Effort: p.Effort, Profile: cur.Profile, Ultracode: p.Ultracode, Fast: p.Fast, Permission: p.Permission}
	if next.Permission == "" {
		next.Permission = cur.Permission
	}
	return &next
}

func (c *conv) resumeRecord(record wire.Conversation, now time.Time) error {
	// Whoever resumes the chat first after a start has done what the start owed it.
	c.startUp = false
	if c.startGate && c.d.startResumes != nil {
		c.startGate = false
		c.d.startResumes <- struct{}{}
		defer func() { <-c.d.startResumes }()
	}
	if err := c.startAgain(record); err != nil {
		c.d.Log.Warn("resume failed", "conv", c.rec.ID, "err", err)
		// The queue says why it waits; «continue sending» lifts the pause and the resume is tried again (GitHub #52).
		reason := wire.PausedLaunchFailed
		if errors.Is(err, ErrResumeBlocked) {
			reason = wire.PausedResumeBlocked
		}
		c.change(c.box.Pause(reason, now), now)
		return err
	}
	return nil
}

// startAgain resumes the agent of a record in its tab, or in one made for it when that tab is another agent's.
func (c *conv) startAgain(record wire.Conversation) error {
	if !c.needsTab {
		return c.d.Launcher.Resume(record)
	}
	return c.d.Launcher.Launch(LaunchRequest{ID: record.ID, Cwd: record.Cwd, Provider: record.Provider, Model: record.Model, KeptModel: true,
		ResumeSessionID: record.AgentSessionID, TranscriptPath: record.TranscriptPath, Apps: record.Apps})
}

func (c *conv) resumed(now time.Time) {
	c.ultracodeAgain(now)
	c.input(agentstate.Input{K: agentstate.LaunchRequested}, now)
}

// relaunchLost launches again the agent of a chat whose launch was cut short with its tmux: the first prompt the agent
// never took goes back to the head of the queue, and the launch goes as a failed first launch's does (freshLaunch).
func (c *conv) relaunchLost(now time.Time) {
	if c.transferring() {
		c.input(agentstate.Input{K: agentstate.Gone, GoneReason: wire.GoneTmuxLost}, now)
		return
	}
	if c.relaunchedLost {
		// Once per runtime: a launch that cannot get a session either is the person's to retry («Продолжить отправку»),
		// not a loop of launches.
		c.input(agentstate.Input{K: agentstate.Gone, GoneReason: wire.GoneTmuxLost}, now)
		return
	}
	c.relaunchedLost = true
	if c.box.LostFirst() == "" && c.box.Head() == "" {
		// Nothing was ever written to it and nothing waits: a launch would only open another tab with an empty agent,
		// which the next start of the runtime took for a chat of its own (13.11: a score of empty chats after each
		// machine update). It stays without an agent, and its first message launches it (relaunchEmpty).
		c.emptyLost = true
		c.input(agentstate.Input{K: agentstate.Gone, GoneReason: wire.GoneTmuxLost}, now)
		return
	}
	if p := c.box.Paused(); p != nil && p.Reason == wire.PausedAgentGone {
		ch, _ := c.box.Resume(now)
		c.change(ch, now)
	}
	if id := c.box.LostFirst(); id != "" {
		ch, _ := c.box.Retry(id, nil, now)
		c.change(ch, now)
	}
	// Through the states of a launch that failed: freshLaunch takes only such a chat.
	c.input(agentstate.Input{K: agentstate.LaunchRequested}, now)
	c.input(agentstate.Input{K: agentstate.LaunchFailed, Failure: wire.LaunchFailedNoProcess}, now)
	c.retryLaunch(now)
}

// relaunchEmpty launches the agent of an empty chat relaunchLost left waiting, now that a message is in its line.
func (c *conv) relaunchEmpty(now time.Time) bool {
	if !c.emptyLost || c.box.Head() == "" || c.transferring() {
		return false
	}
	c.emptyLost, c.relaunchedLost = false, false
	c.relaunchLost(now)
	return true
}

// firstLaunch: the agent never got as far as keeping a session, so there is nothing to resume.
func (c *conv) firstLaunch() bool {
	return c.rec.AgentSessionID == "" && c.rec.TranscriptPath == ""
}

// endSession ends the tmux session a failed launch left, where the launcher can.
func (c *conv) endSession(session string) {
	if e, ok := c.d.Launcher.(SessionEnder); ok && session != "" {
		c.d.Log.Info("the session of a failed launch is ended", "conv", c.rec.ID, "session", session)
		e.EndSession(session)
	}
}

// endHungLaunch ends the session of a first launch whose prompt box never showed while no agent was in its pane (a
// shell that hung on its rc file, a folder that stopped answering): left alone, the shell runs the launch line when it
// comes back, and that agent works with no chat. A launch whose agent is up in the pane is left to come up late, and
// one whose agent exited keeps its pane, which says why.
func (c *conv) endHungLaunch() {
	if c.rec.State.Reason != string(wire.LaunchFailedNoPromptBox) || !c.firstLaunch() || !c.looked || !c.probe.Session || c.probe.Foreground {
		return
	}
	c.endSession(c.rec.Session)
}

// leftAlive: the session of the launch that failed still has its agent in the pane. A second launch beside it would
// give the chat two agents, each taking its messages; what the session holds otherwise is ended.
func (c *conv) leftAlive() bool {
	if c.rec.Session == "" || c.d.Machine == nil {
		return false
	}
	pr := c.d.Machine.Probe(c.rec.Session)
	if pr.Session && pr.Foreground {
		return true
	}
	if pr.Session {
		c.endSession(c.rec.Session)
	}
	return false
}

// retryLaunch handles explicit retries, queue resumes and new messages after a failed launch.
// A saved session must resume before pump sees launch-failed and immediately pauses again.
func (c *conv) retryLaunch(now time.Time) {
	if c.d.Launcher == nil || c.rec.State.K != wire.StateLaunchFailed || c.transferring() {
		return
	}
	if p := c.box.Paused(); p != nil {
		if p.Reason != wire.PausedLaunchFailed {
			return
		}
		ch, _ := c.box.Resume(now)
		c.change(ch, now)
	}
	if !c.firstLaunch() {
		c.resume(now)
		return
	}
	c.freshLaunch(now)
}

// freshLaunch starts a session for a chat whose first launch never reached the agent.
func (c *conv) freshLaunch(now time.Time) {
	if c.d.Launcher == nil || !c.firstLaunch() || c.rec.State.K != wire.StateLaunchFailed || c.transferring() {
		return
	}
	alive := c.leftAlive()
	c.input(agentstate.Input{K: agentstate.LaunchRequested}, now)
	if alive {
		// The agent of the failed launch is in its pane after all: it is waited for as a starting one, and takes the
		// line when its box shows. No second session is made.
		c.d.Log.Info("the agent of a failed launch is still in its pane; waited for, not launched again", "conv", c.rec.ID)
		return
	}
	req := LaunchRequest{ID: c.rec.ID, Cwd: c.rec.Cwd, Provider: c.rec.Provider, Model: c.rec.Model, Apps: c.rec.Apps,
		KeptModel: c.rec.Origin != nil && c.rec.Origin.K == wire.OriginFork}
	if head := c.box.Head(); head != "" {
		ch, carried := c.box.Carry(head, now)
		c.change(ch, now)
		if m, ok := c.box.Message(head); ok && carried {
			req.First = m.Text
		}
	}
	if err := c.d.Launcher.Launch(req); err != nil {
		c.d.Log.Warn("launch failed", "conv", c.rec.ID, "err", err)
		c.input(agentstate.Input{K: agentstate.LaunchFailed, Failure: wire.LaunchFailedNoProcess}, now)
	}
}

// ultracodeAgain: Claude Code keeps ultracode for one process only (it never saves it), and a resumed agent starts
// without it. The record says so, and the mode is asked of the agent again as a waiting change, applied before the
// next message like any other.
func (c *conv) ultracodeAgain(now time.Time) {
	m := c.rec.Model
	if m == nil || !m.Ultracode || c.rec.Provider != wire.ProviderClaude {
		return
	}
	off := *m
	off.Ultracode = false
	c.rec.Model = &off
	if c.rec.PendingModel == nil && c.mv == nil {
		c.rec.PendingModel = &wire.PendingModel{ID: m.ID, Effort: m.Effort, Ultracode: true, Fast: m.Fast, Permission: m.Permission,
			Since: ms(now)}
		c.pendingTries, c.pendingAt = 0, time.Time{}
	}
	c.touch()
}

// --- the clock ---

// tick is the clock's turn: terms that ran out, the queue's timers, the held-back now, the coalesced record, the
// gates kept past their time.
func (c *conv) tick(now time.Time) {
	c.input(agentstate.Input{K: agentstate.Tick, Alive: c.probe.Session && c.probe.Foreground}, now)
	// A launch can be waiting on a person for longer than the carried prompt's confirmation timeout.
	c.box.Starting = c.rec.State.K == wire.StateStarting || c.startupMenus && c.onDialog()
	c.change(c.box.Tick(now), now)
	for _, id := range slices.Clone(c.order) {
		g := c.gates[id]
		st := g.state()
		if st.K == wire.GateStateAnswering && st.Wait != nil && ms(now) >= st.Wait.DeadlineAt && !c.busyGate {
			// The keys went in and the agent did not move on within the term: the gate is open again, the page
			// shows the answer did not take.
			c.setGateState(g, wire.GateState{K: wire.GateStateOpen}, now)
		}
		if !g.closedAt.IsZero() && now.Sub(g.closedAt) > GateKept {
			delete(c.gates, id)
			c.order = slices.DeleteFunc(c.order, func(x string) bool { return x == id })
			c.dirty = true
		}
	}
	if ev := c.throttle.Due(now); ev != nil {
		c.emit(*ev)
	}
	if w := c.box.Wake(); !w.IsZero() && !now.Before(w) {
		c.pump(now)
	}
	c.applyPending(now)
	c.limitDue(now)
	c.restartDue(now)
	c.watchBackground(now)
	c.watchMeta(now)
	c.watchPictures(now)
	c.watchName(now)
	c.watchTitle(now)
	c.watchHint(now)
	c.releaseQuietFeed(now)
	c.flush(now, false)
}

// releaseQuietFeed lets the feed go of what it read once nobody has read it for FeedKept: the looks of an
// idle chat ask only what the released feed keeps, and the next page or message reads the transcript again.
func (c *conv) releaseQuietFeed(now time.Time) {
	if c.fd == nil || c.fd.Released() {
		return
	}
	if u := c.fd.Uses(); u != c.fdUses || c.fdUsedAt.IsZero() {
		c.fdUses, c.fdUsedAt, c.replicaOnly = u, now, false
		return
	}
	keep := FeedKept
	if c.replicaOnly {
		// Keep adjacent pages and each turn's steps together, but don't
		// keep five minutes of backfilled histories resident at once.
		keep = LookGone
	}
	if now.Sub(c.fdUsedAt) >= keep && c.fd.Release() {
		c.replicaOnly = false
		c.fdUsedAt = time.Time{}
	}
}

// clockEvery is how often the clock turns for nothing in particular: every second for a chat that may move, as seldom as
// it is looked at for one at rest, stopped or gone — 276 gone and 101 stopped chats of one account turning every second
// were a CPU of the runtime, and so were 139 idle ones. wake still names every real time (the queue, a throttle, a
// limit, a restart, a wait, a gate, the coalesced record, the title), and a message or a hook turns the actor at once.
func (c *conv) clockEvery() time.Duration {
	switch c.rec.State.K {
	case wire.StateStopped, wire.StateGone, wire.StateLaunchFailed:
		return LookGone
	case wire.StateIdle, wire.StateReady:
		return c.lookEvery()
	}
	return LookEvery
}

// wake is when the actor next has something to do by the clock, at most clockEvery away.
func (c *conv) wake(now time.Time) time.Time {
	next := now.Add(c.clockEvery())
	consider := func(t time.Time) {
		if !t.IsZero() && t.Before(next) {
			next = t
		}
	}
	if c.deletedAt == 0 {
		// A deleted chat's queue is not pumped (pump returns at once): a time of its box past would turn the actor
		// without a pause.
		consider(c.box.Wake())
	}
	consider(c.throttle.Wake())
	consider(c.limitWake())
	consider(c.restartWake())
	if c.mv != nil && c.deletedAt == 0 {
		consider(now.Add(moveLook)) // what a move waits for is looked at once a second, whatever the agent is doing
	}
	if c.rec.PendingModel != nil && c.pendingAt.After(now) {
		// Once past, the change waits for the agent to be at its prompt (canSwitchNow), not for the clock: every tick
		// asks again, and a past time here would make those ticks back to back.
		consider(c.pendingAt)
	}
	if w := c.rec.State.Wait; w != nil {
		consider(time.UnixMilli(w.DeadlineAt))
	}
	for _, g := range c.gates {
		if st := g.state(); st.K == wire.GateStateAnswering && st.Wait != nil {
			consider(time.UnixMilli(st.Wait.DeadlineAt))
		}
	}
	if c.recDirty || c.stateDirty {
		consider(c.flushedAt.Add(StateCoalesce))
	}
	consider(c.hint.until)
	if !c.titling && c.deletedAt == 0 {
		// watchTitle names no deleted chat, and its due time stays: past, it would be due at every turn.
		consider(c.titleDueAt)
	}
	if next.Before(now) {
		return now
	}
	return next
}

// --- reads ---

func (c *conv) questions() []wire.Question {
	out := []wire.Question{}
	for _, id := range c.order {
		if g := c.gates[id]; g.q != nil {
			out = append(out, *g.q)
		}
	}
	return out
}

func (c *conv) permissions() []wire.Permission {
	out := []wire.Permission{}
	for _, id := range c.order {
		if g := c.gates[id]; g.p != nil {
			out = append(out, *g.p)
		}
	}
	return out
}

func (c *conv) snapshot(now time.Time) wire.ConvSnapshot {
	if !c.bgOpened && c.rec.LastTurn != nil && c.rec.LastTurn.Status == wire.TurnDone && c.titleTries == 0 {
		c.armTitle(now)
	}
	c.bgOpened = true
	if len(c.legs) > 0 {
		// A new transcript can contain only the handoff so far. Fill the
		// visible page from the legs before it without replaying signals.
		c.fd.Turns("", snapshotTurns)
	}
	ts, es, before := c.fd.Snapshot(snapshotTurns)
	return wire.ConvSnapshot{Turns: ts, Entries: es, BeforeTurnID: before, Queue: c.box.Queue(), Messages: c.box.Messages(now),
		Questions: c.questions(), Permissions: c.permissions(), Background: c.background(), Shots: slices.Clone(c.shots), Pictures: slices.Clone(c.pics.list), Now: c.nowVal,
		Agent: c.stamp(), Pane: c.paneSnapshot()}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// agentUp: the agent of a state runs in its terminal (at its prompt, at work or asking).
func agentUp(k wire.AgentStateKind) bool {
	switch k {
	case wire.StateIdle, wire.StateReady, wire.StateWorking, wire.StateWaitingQuestion, wire.StateWaitingPermission:
		return true
	}
	return false
}

// markDesktop marks the chat's session with where the person's last prompt came from (Deps.DesktopMark); before the
// agent has a session it waits for Attach.
func (c *conv) markDesktop() {
	if c.desktopKnown && c.d.DesktopMark != nil && c.rec.Session != "" {
		c.d.DesktopMark(c.rec.Session, c.desktop)
	}
}
