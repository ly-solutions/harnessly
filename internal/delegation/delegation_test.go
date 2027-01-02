package delegation

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// fakeConvs is the machine's conversations with scripted agents: a created chat starts working on its first message,
// and the test finishes its turns.
type fakeConvs struct {
	mu       sync.Mutex
	recs     map[string]wire.Conversation
	order    []string
	feeds    map[string][]wire.Entry
	turns    map[string][]wire.Turn
	sent     map[string][]string // the texts DeliverPeer queued, by conversation
	told     map[string][]string // the texts the platform sent a chat with Do (reminders), by conversation
	queued   bool                // DeliverPeer answers queued: the agent is starting
	refuse   bool                // DeliverPeer refuses every message
	stopped  []string            // the chats whose running turn was interrupted (Escape)
	steers   map[string][]bool   // whether each of them was steered into the running turn, by conversation
	atOnce   map[string][]bool   // whether each of them was marked urgent (DeliverPeerAtOnce), by conversation
	outcome  convo.PeerOutcome   // what PeerOutcome answers
	projects []wire.Project
	n        int
	now      func() time.Time
	// gates are the gates the chats stand on, replies the answers other chats gave; reasonTold: the agent's channel
	// takes the reason of a refusal (gates_test.go).
	gates      map[string]convo.GateAsk
	replies    []convo.GateReply
	reasonTold bool
}

func newFake(now func() time.Time) *fakeConvs {
	return &fakeConvs{recs: map[string]wire.Conversation{}, feeds: map[string][]wire.Entry{}, turns: map[string][]wire.Turn{},
		sent: map[string][]string{}, now: now}
}

func (f *fakeConvs) add(rec wire.Conversation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rec.State.K == "" {
		rec.State.K = wire.StateIdle
	}
	f.recs[rec.ID] = rec
	f.order = append(f.order, rec.ID)
}

func (f *fakeConvs) Record(id string) (wire.Conversation, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.recs[id]
	return r, ok
}

func (f *fakeConvs) Conversations(context.Context) (wire.ConvsSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := wire.ConvsSnapshot{Projects: f.projects}
	for _, id := range f.order {
		if r, ok := f.recs[id]; ok {
			out.Conversations = append(out.Conversations, r)
		}
	}
	return out, nil
}

func (f *fakeConvs) Conversation(_ context.Context, id string) (wire.ConvSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return wire.ConvSnapshot{Entries: f.feeds[id], Turns: f.turns[id]}, nil
}

func (f *fakeConvs) EntriesBefore(_ context.Context, id, before string, limit int) ([]wire.Entry, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	end := len(f.feeds[id])
	if before != "" {
		if end = slices.IndexFunc(f.feeds[id], func(e wire.Entry) bool { return e.ID == before }); end < 0 {
			return nil, false, convo.ErrNotFound
		}
	}
	from := max(0, end-limit)
	return slices.Clone(f.feeds[id][from:end]), from > 0, nil
}

func (f *fakeConvs) entry(id string, e wire.Entry) {
	f.n++
	e.ID = "e" + strconv.Itoa(f.n)
	f.feeds[id] = append(f.feeds[id], e)
}

func (f *fakeConvs) Do(_ context.Context, _ string, cmd wire.Command) wire.CmdResult {
	if m, ok := cmd.(wire.InterruptCmd); ok {
		f.mu.Lock()
		defer f.mu.Unlock()
		if m.Pauses() {
			return wire.Refused(wire.RefuseBadRequest) // a stop of the delegation never pauses the queue
		}
		f.stopped = append(f.stopped, m.ConversationID)
		return wire.CmdResult{R: wire.ResultAccepted}
	}
	if m, ok := cmd.(wire.SendCmd); ok {
		f.mu.Lock()
		defer f.mu.Unlock()
		rec, ok := f.recs[m.ConversationID]
		if !ok {
			return wire.Refused(wire.RefuseNotFound)
		}
		if f.told == nil {
			f.told = map[string][]string{}
		}
		f.told[m.ConversationID] = append(f.told[m.ConversationID], m.Text)
		rec.State.K = wire.StateWorking
		f.recs[m.ConversationID] = rec
		return wire.CmdResult{R: wire.ResultAccepted}
	}
	c, ok := cmd.(wire.ConversationCreateCmd)
	if !ok {
		return wire.Refused(wire.RefuseUnsupported)
	}
	if err := c.Validate(); err != nil {
		return wire.Refused(wire.RefuseBadRequest)
	}
	f.mu.Lock()
	f.n++
	id := "tab-c" + strconv.Itoa(f.n)
	parent := c.ParentID
	title := c.Title
	if title == "" {
		title = c.First.Text
	}
	if c.Model != nil && c.Profile != "" {
		m := *c.Model
		m.Profile = c.Profile
		c.Model = &m
	}
	rec := wire.Conversation{ID: id, Cwd: c.Cwd, Provider: c.Provider, Model: c.Model, Title: title, ParentID: &parent,
		CreatedAt: wire.Ms(f.now().UnixMilli()), State: wire.AgentState{K: wire.StateWorking}}
	f.entry(id, wire.Entry{T: wire.EntryUser, Text: c.First.Text})
	f.mu.Unlock()
	f.add(rec)
	return wire.CmdResult{R: wire.ResultAccepted, ID: &id}
}

func (f *fakeConvs) PeerOutcome(context.Context, string, string, time.Duration) convo.PeerOutcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.outcome
}

func (f *fakeConvs) DeliverPeerAtOnce(ctx context.Context, conv, clientID, text string) wire.CmdResult {
	return f.deliver(conv, clientID, text, true, true)
}

func (f *fakeConvs) DeliverPeer(_ context.Context, conv, clientID, text string, steer bool) wire.CmdResult {
	return f.deliver(conv, clientID, text, steer, false)
}

func (f *fakeConvs) deliver(conv, clientID, text string, steer, atOnce bool) wire.CmdResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.recs[conv]
	if !ok || !strings.HasPrefix(clientID, "peer-") || f.refuse {
		return wire.Refused(wire.RefuseNotFound)
	}
	if f.steers == nil {
		f.steers, f.atOnce = map[string][]bool{}, map[string][]bool{}
	}
	f.steers[conv], f.atOnce[conv] = append(f.steers[conv], steer), append(f.atOnce[conv], atOnce)
	f.sent[conv] = append(f.sent[conv], text)
	f.entry(conv, wire.Entry{T: wire.EntryUser, Text: text})
	rec.State.K = wire.StateWorking
	f.recs[conv] = rec
	if f.queued {
		return wire.CmdResult{R: wire.ResultQueued}
	}
	return wire.CmdResult{R: wire.ResultAccepted}
}

// finish ends the chat's turn with an answer, as its agent would.
func (f *fakeConvs) finish(id, answer string) wire.Conversation {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entry(id, wire.Entry{T: wire.EntryTool, Tool: "Bash", Summary: "go test ./...", OK: new(bool),
		Output: &wire.ToolOutput{Text: "FAIL parse_test.go:12"}})
	f.entry(id, wire.Entry{T: wire.EntrySay, MD: answer})
	es := f.feeds[id]
	answerID := es[len(es)-1].ID
	f.n++
	turnID := "t" + strconv.Itoa(f.n)
	f.turns[id] = append(f.turns[id], wire.Turn{ID: turnID, AnswerEntryID: &answerID})
	end := wire.Ms(f.now().UnixMilli())
	rec := f.recs[id]
	rec.State.K = wire.StateIdle
	rec.LastTurn = &wire.TurnSummary{ID: turnID, Status: wire.TurnDone, EndedAt: &end, Snippet: answer}
	f.recs[id] = rec
	return rec
}

type rig struct {
	t     *testing.T
	convs *fakeConvs
	svc   *Service
	clock time.Time
	mu    sync.Mutex
	rpcID int
}

func newTestRig(t *testing.T) *rig {
	r := &rig{t: t, clock: time.UnixMilli(1_700_000_000_000)}
	now := func() time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.clock = r.clock.Add(time.Millisecond)
		return r.clock
	}
	r.convs = newFake(now)
	r.convs.add(wire.Conversation{ID: "tab-root", Title: "Plan the release", Cwd: "/w", Provider: wire.ProviderClaude})
	r.svc = &Service{Convs: r.convs, Book: &Book{Path: filepath.Join(t.TempDir(), "delegations.json")}, Now: now,
		Self: peers.Sender{Machine: "dev-box", PersonName: "Ann"}, Poll: time.Millisecond,
		Models: func(p wire.Provider) []wire.AgentModel {
			if p == wire.ProviderCodex {
				return []wire.AgentModel{{ID: "gpt-5.5", Efforts: []wire.Effort{wire.EffortLow, wire.EffortHigh}}}
			}
			return []wire.AgentModel{{ID: "opus"}, {ID: "sonnet"}}
		}}
	return r
}

// call is one tools/call through the MCP server as the agent of caller makes it: the text of its answer and isError.
func (r *rig) call(caller, tool string, args map[string]any) (string, bool) {
	r.t.Helper()
	r.rpcID++
	a := jsvalue.NewObject()
	for k, v := range args {
		a.Set(k, v)
	}
	msg := jsvalue.NewObject("jsonrpc", "2.0", "id", float64(r.rpcID), "method", "tools/call",
		"params", jsvalue.NewObject("name", tool, "arguments", a))
	srv := &mcpserver.Server{Name: "harnessly", Sets: []mcpserver.Toolset{Tools{S: r.svc, Caller: caller, Provider: wire.ProviderClaude}}}
	status, body := srv.Handle(context.Background(), msg)
	if status != 200 {
		r.t.Fatalf("%s: status %d", tool, status)
	}
	v, err := jsvalue.Parse(body)
	if err != nil {
		r.t.Fatal(err)
	}
	res, ok := v.(*jsvalue.Object).Get("result")
	if !ok {
		r.t.Fatalf("%s: %s", tool, body)
	}
	o := res.(*jsvalue.Object)
	content := o.Array("content")
	text := content[0].(*jsvalue.Object).String("text")
	isErr, _ := o.Get("isError")
	return text, isErr == true
}

func idOf(t *testing.T, text string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if id, ok := strings.CutPrefix(line, "conversationId: "); ok {
			return id
		}
	}
	t.Fatalf("no conversation id in %q", text)
	return ""
}

// The whole round: an agent delegates to Codex, lists, waits for the answer, reads the chat, gives more work and is
// woken with the result.
func TestDelegateWaitReadSendWake(t *testing.T) {
	r := newTestRig(t)
	initialized, body := (&mcpserver.Server{Name: "harnessly", Sets: []mcpserver.Toolset{Tools{S: r.svc}}}).Handle(context.Background(),
		jsvalue.NewObject("jsonrpc", "2.0", "id", 1.0, "method", "tools/list"))
	if initialized != 200 || !strings.Contains(string(body), `"delegate_task"`) || !strings.Contains(string(body), `"list_children"`) {
		t.Fatalf("tools/list: %s", body)
	}

	text, isErr := r.call("tab-root", "delegate_task", map[string]any{"provider": "codex", "agent_model": "gpt-5.5", "effort": "high",
		"prompt": "Find why parse_test fails", "title": "Parser tests", "notify": true})
	if isErr {
		t.Fatal(text)
	}
	child := idOf(t, text)
	rec, _ := r.convs.Record(child)
	if rec.ParentID == nil || *rec.ParentID != "tab-root" || rec.Provider != wire.ProviderCodex || rec.Model.ID != "gpt-5.5" ||
		*rec.Model.Effort != wire.EffortHigh || rec.Title != "Parser tests" || rec.Cwd != "/w" {
		t.Fatalf("child: %+v", rec)
	}

	if text, _ := r.call("tab-root", "list_children", nil); !strings.Contains(text, child) || !strings.Contains(text, "working") {
		t.Fatalf("list: %s", text)
	}

	// Still working: the wait times out.
	if text, _ := r.call("tab-root", "wait_conversation", map[string]any{"id": child, "timeout_s": 1.0}); !strings.Contains(text, "outcome: timeout") {
		t.Fatalf("wait while working: %s", text)
	}

	go func() {
		time.Sleep(20 * time.Millisecond)
		r.convs.finish(child, "The test compares maps in order; fixed with sorted keys.\n\n"+MarkDone)
	}()
	text, _ = r.call("tab-root", "wait_conversation", map[string]any{"id": child, "timeout_s": 5.0})
	if !strings.Contains(text, "outcome: done") || !strings.Contains(text, "sorted keys") {
		t.Fatalf("wait: %s", text)
	}

	text, _ = r.call("tab-root", "read_conversation", map[string]any{"id": child})
	for _, want := range []string{"[person] Find why parse_test fails", "[tool Bash] go test ./... (failed)", "FAIL parse_test.go:12", "[agent] The test compares", "next: "} {
		if !strings.Contains(text, want) {
			t.Fatalf("read lacks %q:\n%s", want, text)
		}
	}

	// The finished turn wakes the parent once, with the answer, as a message of the child's agent.
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.svc.Observe(mustRecord(t, r.convs, child))
	woken := r.convs.sent["tab-root"]
	if len(woken) != 1 {
		t.Fatalf("wake-ups: %d", len(woken))
	}
	env, ok := peers.Parse(woken[0])
	if !ok || env.Ref != "dev-box/"+child || env.Chat != "Parser tests" || !strings.Contains(env.Text, "sorted keys") {
		t.Fatalf("wake-up: %+v", env)
	}

	// More work: queued as the parent's agent's message, and the next wait waits for the turn after it.
	if text, isErr := r.call("tab-root", "send_to_conversation", map[string]any{"id": child, "text": "Now run the whole suite"}); isErr {
		t.Fatal(text)
	}
	env, ok = peers.Parse(r.convs.sent[child][0])
	if !ok || env.Ref != "dev-box/tab-root" || env.Text != "Now run the whole suite" || env.Chat != "Plan the release" {
		t.Fatalf("sent: %+v", env)
	}
	if text, _ := r.call("tab-root", "wait_conversation", map[string]any{"id": child, "timeout_s": 1.0}); !strings.Contains(text, "outcome: timeout") {
		t.Fatalf("the old turn answered the new message: %s", text)
	}
}

func mustRecord(t *testing.T, f *fakeConvs, id string) wire.Conversation {
	t.Helper()
	rec, ok := f.Record(id)
	if !ok {
		t.Fatalf("no %s", id)
	}
	return rec
}

// Limits: depth, the number of chats, whose chats an agent may touch, an unknown model, an unknown caller.
func TestDelegationLimits(t *testing.T) {
	r := newTestRig(t)
	delegate := func(caller string) (string, bool) {
		return r.call(caller, "delegate_task", map[string]any{"provider": "claude", "prompt": "do it"})
	}
	text, _ := delegate("tab-root")
	child := idOf(t, text)
	text, _ = delegate(child)
	grandchild := idOf(t, text)
	if text, isErr := delegate(grandchild); !isErr || !strings.Contains(text, "too-deep") {
		t.Fatalf("third level: %s", text)
	}
	// The root reads its grandchild; the grandchild cannot write to the root, nor to a stranger's chat.
	if text, isErr := r.call("tab-root", "read_conversation", map[string]any{"id": grandchild}); isErr {
		t.Fatalf("grandchild: %s", text)
	}
	// GitHub #86: the link a person drops into the chat reads the same chat.
	if text, isErr := r.call("tab-root", "read_conversation", map[string]any{"id": "https://hub.example.com/agents/c/" + grandchild}); isErr {
		t.Fatalf("grandchild by link: %s", text)
	}
	if text, isErr := r.call("tab-root", "read_conversation", map[string]any{"id": "https://hub.example.com/boards/" + grandchild}); !isErr || !strings.Contains(text, "bad-request") {
		t.Fatalf("not a chat link: %s", text)
	}
	r.convs.add(wire.Conversation{ID: "tab-other", Title: "The person's own", Provider: wire.ProviderClaude})
	// reading needs no delegation — any chat of the machine reads, under the person's rights, by id, by its
	// link, as "parent", and from a terminal that is no chat's; the agent's own chat too, for one that took it over.
	if text, isErr := r.call(child, "read_conversation", map[string]any{"id": "tab-other"}); isErr || !strings.HasPrefix(text, "tab-other «") {
		t.Fatalf("a delegated chat reads a stranger: %s", text)
	}
	if text, isErr := r.call(grandchild, "read_conversation", map[string]any{"id": "https://ai.example.com/c/tab-root"}); isErr || !strings.HasPrefix(text, "tab-root «") {
		t.Fatalf("grandchild reads the root by its link: %s", text)
	}
	if text, err := r.svc.ReadPage(context.Background(), "", "tab-other", "", "", 0); err != nil || !strings.HasPrefix(text, "tab-other «") {
		t.Fatalf("a plain terminal reads: %v %s", err, text)
	}
	if text, isErr := r.call(grandchild, "read_conversation", map[string]any{"id": "parent"}); isErr {
		t.Fatalf("grandchild reads its parent: %s", text)
	}
	if text, isErr := r.call("tab-root", "read_conversation", map[string]any{"id": "parent"}); !isErr || !strings.Contains(text, "no parent") {
		t.Fatalf("parent of a chat the person started: %s", text)
	}
	if text, isErr := r.call(child, "read_conversation", map[string]any{"id": child}); isErr || !strings.HasPrefix(text, child+" «") {
		t.Fatalf("reads itself: %s", text)
	}
	if text, isErr := r.call(child, "send_to_conversation", map[string]any{"id": child, "text": "hi"}); !isErr || !strings.Contains(text, "own chat") {
		t.Fatalf("writes to itself: %s", text)
	}
	if text, isErr := r.call(child, "read_conversation", map[string]any{"id": "tab-nowhere"}); !isErr || !strings.Contains(text, "not-found") {
		t.Fatalf("a chat that is nowhere: %s", text)
	}
	if text, isErr := r.call(grandchild, "send_to_conversation", map[string]any{"id": "tab-root", "text": "hi"}); !isErr || !strings.Contains(text, "not-allowed") {
		t.Fatalf("grandchild to root: %s", text)
	}
	if text, isErr := r.call(child, "send_to_conversation", map[string]any{"id": "tab-other", "text": "hi"}); !isErr || !strings.Contains(text, "not-allowed") {
		t.Fatalf("send to a stranger: %s", text)
	}
	r.svc.Settings = func() wire.DelegationSettings { return wire.DelegationSettings{MaxChildren: 2, AnyChat: true} }
	if text, isErr := r.call(child, "send_to_conversation", map[string]any{"id": "tab-other", "text": "hi"}); isErr {
		t.Fatalf("the person let agents write anywhere: %s", text)
	}
	if text, isErr := r.call(child, "send_to_conversation", map[string]any{"id": child, "text": "hi"}); !isErr || !strings.Contains(text, "own chat") {
		t.Fatalf("to itself: %s", text)
	}
	delegate("tab-root")
	if text, isErr := delegate("tab-root"); !isErr || !strings.Contains(text, "too-many") {
		t.Fatalf("third child of two allowed: %s", text)
	}
	r.svc.Settings = nil
	if text, isErr := r.call("tab-root", "delegate_task", map[string]any{"provider": "codex", "agent_model": "gpt-9", "prompt": "x"}); !isErr || !strings.Contains(text, "gpt-5.5") {
		t.Fatalf("unknown model: %s", text)
	}
	if text, isErr := r.call("tab-root", "delegate_task", map[string]any{"provider": "codex", "agent_model": "gpt-5.5", "effort": "max", "prompt": "x"}); !isErr || !strings.Contains(text, "low, high") {
		t.Fatalf("unknown effort: %s", text)
	}
	if text, isErr := r.call("", "list_children", nil); !isErr || !strings.Contains(text, "unknown-caller") {
		t.Fatalf("no caller: %s", text)
	}
}

// A chat wakes its parent at most MaxWakes times, and a chat whose parent did not ask never.
func TestDelegatedFolderIsChecked(t *testing.T) {
	r := newTestRig(t)
	base := t.TempDir()
	mk := func(name string) string {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	own, project, outside := mk("own"), mk("project"), mk("outside")
	sub := mk("own/sub")
	if err := os.Symlink(outside, filepath.Join(own, "escape")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(own, "notes.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r.convs.add(wire.Conversation{ID: "tab-here", Title: "Here", Cwd: own, Provider: wire.ProviderClaude})
	r.convs.projects = []wire.Project{{ID: "p1", Path: project}}
	delegate := func(cwd string) (string, bool) {
		return r.call("tab-here", "delegate_task", map[string]any{"provider": "claude", "prompt": "do it", "cwd": cwd})
	}
	for _, cwd := range []string{sub, own + "/sub/../sub", project, filepath.Join(project)} {
		if text, isErr := delegate(cwd); isErr {
			t.Fatalf("%s: %s", cwd, text)
		}
	}
	for cwd, want := range map[string]string{
		"sub":                               "absolute",
		outside:                             "outside",
		filepath.Join(own, "escape"):        "outside", // a link out of the folder is where it leads
		filepath.Join(own, "missing"):       "does not exist",
		file:                                "not a folder",
		filepath.Join(own, "..", "outside"): "outside",
	} {
		if text, isErr := delegate(cwd); !isErr || !strings.Contains(text, "bad-cwd") || !strings.Contains(text, want) {
			t.Fatalf("%s: %s", cwd, text)
		}
	}
	r.svc.Settings = func() wire.DelegationSettings { return wire.DelegationSettings{MaxChildren: 10, AnyChat: true} }
	if text, isErr := delegate(outside); isErr {
		t.Fatalf("the person let agents anywhere: %s", text)
	}
	if text, isErr := delegate("relative"); !isErr || !strings.Contains(text, "absolute") {
		t.Fatalf("relative even so: %s", text)
	}
}

func TestWakeUpsAreBounded(t *testing.T) {
	r := newTestRig(t)
	text, _ := r.call("tab-root", "delegate_task", map[string]any{"provider": "claude", "prompt": "a", "notify": true})
	loud := idOf(t, text)
	text, _ = r.call("tab-root", "delegate_task", map[string]any{"provider": "claude", "prompt": "b"})
	quiet := idOf(t, text)
	r.svc.Observe(r.convs.finish(quiet, "done quietly"))
	for i := range MaxWakes + 3 {
		r.svc.Observe(r.convs.finish(loud, "answer "+strconv.Itoa(i)))
	}
	woken := r.convs.sent["tab-root"]
	if len(woken) != MaxWakes {
		t.Fatalf("wake-ups: %d", len(woken))
	}
	if last := woken[len(woken)-1]; !strings.Contains(last, "will not wake you again") {
		t.Fatalf("the last wake-up says it is the last: %s", last)
	}
	// The book survives a restart.
	again := &Book{Path: r.svc.Book.Path}
	if p, ok := again.Get(loud); !ok || p.Wakes != MaxWakes || !p.Notify {
		t.Fatalf("book: %+v", p)
	}
}

// A message queued for an agent that is starting is delivered: a refusal here made the sender send it again.
func TestSendQueuedIsDelivered(t *testing.T) {
	r := newTestRig(t)
	text, isErr := r.call("tab-root", "delegate_task", map[string]any{"provider": "claude", "prompt": "first"})
	if isErr {
		t.Fatal(text)
	}
	child := idOf(t, text)
	r.convs.queued = true
	if text, isErr := r.call("tab-root", "send_to_conversation", map[string]any{"id": child, "text": "second"}); isErr {
		t.Fatalf("a queued message answered as refused: %s", text)
	}
}

// Claude Code swaps an argument named `model` for its own subagent model, so agent_model is what carries the
// model, and wins when both come.
func TestDelegateTakesTheModelFromAgentModel(t *testing.T) {
	r := newTestRig(t)
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"agent_model": "opus"}, "opus"},
		{map[string]any{"agent_model": "opus", "model": "sonnet"}, "opus"},
		// The family's full id, as the picker of the lead's own model names it, is that model.
		{map[string]any{"agent_model": "claude-sonnet-5-5"}, "sonnet"},
	} {
		args := map[string]any{"provider": "claude", "prompt": "x"}
		for k, v := range c.args {
			args[k] = v
		}
		text, isErr := r.call("tab-root", "delegate_task", args)
		if isErr {
			t.Fatalf("%v: %s", c.args, text)
		}
		if rec, _ := r.convs.Record(idOf(t, text)); rec.Model == nil || rec.Model.ID != c.want {
			t.Fatalf("%v: got %+v, want %s", c.args, rec.Model, c.want)
		}
	}
	// What arrives as `model` from Claude Code may be its own subagent model, not what the agent wrote.
	if text, isErr := r.call("tab-root", "delegate_task", map[string]any{"provider": "claude", "prompt": "x", "model": "sonnet"}); !isErr || !strings.Contains(text, "agent_model") {
		t.Fatalf("a rewritten model was taken: %s", text)
	}
}

// finishes ends a turn of the chat with text, as finish does, but with no tool in it.
func (r *rig) delegated(args map[string]any) string {
	r.t.Helper()
	a := map[string]any{"provider": "claude", "prompt": "Do the work", "title": "Work"}
	for k, v := range args {
		a[k] = v
	}
	text, isErr := r.call("tab-root", "delegate_task", a)
	if isErr {
		r.t.Fatal(text)
	}
	return idOf(r.t, text)
}

// at moves the rig's clock on.
func (r *rig) at(d time.Duration) {
	r.mu.Lock()
	r.clock = r.clock.Add(d)
	r.mu.Unlock()
}

// The task of a delegated chat carries the rules: work to the end, no status as a last word, a marker on the answer.
func TestDelegatedTaskCarriesTheRules(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(nil)
	first := r.convs.feeds[child][0].Text
	if !strings.HasPrefix(first, "Do the work") || !strings.Contains(first, MarkDone) || !strings.Contains(first, MarkQuestion) || !strings.Contains(first, "foreground") {
		t.Fatalf("task: %q", first)
	}
}

// A turn that ends on a pause (no marker) tells the chat to go on and wakes nobody; the answer with its marker wakes the
// parent once, without the marker.
func TestPauseIsAnsweredWithAReminderNotAWake(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.convs.finish(child, "Looking at the parser; next I will run the suite once the build is done.")
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.sent["tab-root"]) != 0 {
		t.Fatalf("a status woke the parent: %v", r.convs.sent["tab-root"])
	}
	if told := r.convs.told[child]; len(told) != 1 || !strings.Contains(told[0], "automatic reminder 1 of 3") {
		t.Fatalf("reminders: %v", told)
	}
	r.convs.finish(child, "Fixed: sorted keys.\n\n"+MarkDone)
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.svc.Observe(mustRecord(t, r.convs, child))
	woken := r.convs.sent["tab-root"]
	if len(woken) != 1 {
		t.Fatalf("wake-ups: %v", woken)
	}
	env, _ := peers.Parse(woken[0])
	if !strings.Contains(env.Text, "Fixed: sorted keys.") || strings.Contains(env.Text, MarkDone) || !strings.Contains(env.Text, "finished its turn.") {
		t.Fatalf("wake-up: %s", env.Text)
	}
	if len(r.convs.told[child]) != 1 {
		t.Fatalf("a finished chat was reminded: %v", r.convs.told[child])
	}
}

// A chat held on its usage limit is not reminded: each reminder would be one more refusal. It goes on by
// itself at the reset, and the turn it ends then is judged as any.
func TestAChatHeldOnItsLimitIsNotReminded(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.convs.finish(child, "You've hit your 5-hour limit · resets 2:20am (UTC)")
	rec := mustRecord(t, r.convs, child)
	reset := wire.Ms(1_800_000_000_000)
	rec.Limited = &wire.LimitHold{Provider: wire.ProviderClaude, ResetsAt: &reset}
	r.svc.Observe(rec)
	r.svc.Observe(rec)
	if told := r.convs.told[child]; len(told) != 0 {
		t.Fatalf("a held chat was reminded: %v", told)
	}
	// The parent hears of the hold once, not in silence for days.
	if woken := r.convs.sent["tab-root"]; len(woken) != 1 || !strings.Contains(woken[0], "usage limit") {
		t.Fatalf("the parent of a held chat: %v", woken)
	}
	r.convs.finish(child, "Done after the reset.\n\n"+MarkDone)
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.sent["tab-root"]) != 2 {
		t.Fatalf("wake-ups after the reset: %v", r.convs.sent["tab-root"])
	}
}

// A chat that stands waiting for an answer (a question, a permission) wakes its parent once.
func TestAChatWaitingForAnAnswerWakesTheParent(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	rec := r.convs.finish(child, "Which database?")
	rec.State.K = wire.StateWaitingQuestion
	rec.Gate = &wire.GateRef{Kind: wire.GateQuestion, ID: "g1"}
	r.convs.add(rec)
	r.svc.Observe(rec)
	r.svc.Observe(rec)
	if woken := r.convs.sent["tab-root"]; len(woken) != 1 || !strings.Contains(woken[0], "waiting for an answer") {
		t.Fatalf("wake-ups: %v", woken)
	}
}

// An agent that stopped by itself (its terminal fell off) is news; one stopped on purpose is not.
func TestAnAgentThatStoppedByItselfWakesTheParent(t *testing.T) {
	for _, onPurpose := range []bool{false, true} {
		r := newTestRig(t)
		child := r.delegated(map[string]any{"notify": true})
		rec := mustRecord(t, r.convs, child)
		rec.State.K = wire.StateStopped
		if onPurpose {
			rec.TerminalStop = &wire.TerminalStop{By: wire.TerminalStopBy("idle")}
		}
		r.convs.add(rec)
		r.svc.Observe(rec)
		if got, want := len(r.convs.sent["tab-root"]), map[bool]int{false: 1, true: 0}[onPurpose]; got != want {
			t.Fatalf("on purpose %v: %d wake-ups, want %d: %v", onPurpose, got, want, r.convs.sent["tab-root"])
		}
	}
}

// A wake-up the parent did not take is tried again at the next look, not lost.
func TestARefusedWakeUpIsTriedAgain(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.convs.finish(child, "All done.\n\n"+MarkDone)
	r.convs.mu.Lock()
	r.convs.refuse = true
	r.convs.mu.Unlock()
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.sent["tab-root"]) != 0 {
		t.Fatal("a refused message was counted as sent")
	}
	r.convs.mu.Lock()
	r.convs.refuse = false
	r.convs.mu.Unlock()
	r.svc.Observe(mustRecord(t, r.convs, child))
	if woken := r.convs.sent["tab-root"]; len(woken) != 1 || !strings.Contains(woken[0], "finished its turn") {
		t.Fatalf("after the refusal: %v", woken)
	}
}

// A chat that keeps pausing is reminded MaxNudges times, then the parent hears it stopped without an answer.
func TestRemindersRunOutAndTheParentIsToldSo(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	for i := 0; i < MaxNudges; i++ {
		r.convs.finish(child, "Still looking…")
		r.svc.Observe(mustRecord(t, r.convs, child))
		r.svc.Observe(mustRecord(t, r.convs, child))
	}
	if len(r.convs.told[child]) != MaxNudges || len(r.convs.sent["tab-root"]) != 0 {
		t.Fatalf("told %d, woken %d", len(r.convs.told[child]), len(r.convs.sent["tab-root"]))
	}
	r.convs.finish(child, "Still looking…")
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.told[child]) != MaxNudges {
		t.Fatalf("one reminder too many: %d", len(r.convs.told[child]))
	}
	woken := r.convs.sent["tab-root"]
	if len(woken) != 1 || !strings.Contains(woken[0], "stopped without a final answer") {
		t.Fatalf("wake-ups: %v", woken)
	}
}

// A question to the parent is an answer: it wakes the parent as one.
func TestQuestionWakesTheParent(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.convs.finish(child, "Which branch should I rebase on?\n"+MarkQuestion)
	r.svc.Observe(mustRecord(t, r.convs, child))
	woken := r.convs.sent["tab-root"]
	if len(woken) != 1 || !strings.Contains(woken[0], "with a question for you") || strings.Contains(woken[0], MarkQuestion) || len(r.convs.told[child]) != 0 {
		t.Fatalf("wake-ups: %v, told %v", woken, r.convs.told[child])
	}
}

// A turn that ends with background work running is no answer: nobody is woken or reminded until the work ends, or HoldMax.
func TestBackgroundWorkHoldsTheWake(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.convs.finish(child, "Build started in the background.")
	r.convs.setBg(child, 1)
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.at(HoldMax - time.Minute)
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.sent["tab-root"]) != 0 || len(r.convs.told[child]) != 0 {
		t.Fatalf("woken %v, told %v", r.convs.sent["tab-root"], r.convs.told[child])
	}
	r.at(2 * time.Minute)
	r.svc.Observe(mustRecord(t, r.convs, child))
	woken := r.convs.sent["tab-root"]
	if len(woken) != 1 || !strings.Contains(woken[0], "background work of its own is still running") {
		t.Fatalf("after the hold: %v", woken)
	}
}

// A chat gone in the middle of a turn (its session ended) is told to go on, once, after the grace; the parent hears nothing.
func TestChatCutShortIsToldToGoOn(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.convs.cut(child)
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.at(EndedGrace / 2)
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.told[child]) != 0 {
		t.Fatalf("told before the grace: %v", r.convs.told[child])
	}
	r.at(EndedGrace)
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.svc.Observe(mustRecord(t, r.convs, child))
	if told := r.convs.told[child]; len(told) != 1 || told[0] != RestartText {
		t.Fatalf("told: %v", told)
	}
	if len(r.convs.sent["tab-root"]) != 0 {
		t.Fatalf("the parent was woken: %v", r.convs.sent["tab-root"])
	}
}

// A chat delegated before the rules existed is taken as it ends, and the person's Esc is no pause.
func TestChatsWithoutTheContractAreTakenAsTheyEnd(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.svc.Book.Update(child, func(p *Page) { p.Contract = false })
	r.convs.finish(child, "Looking at it.")
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.sent["tab-root"]) != 1 || len(r.convs.told[child]) != 0 {
		t.Fatalf("woken %d, told %v", len(r.convs.sent["tab-root"]), r.convs.told[child])
	}
	esc := r.delegated(map[string]any{"notify": true})
	r.convs.finish(esc, "Stopped.")
	r.convs.setStatus(esc, wire.TurnInterrupted)
	r.svc.Observe(mustRecord(t, r.convs, esc))
	if len(r.convs.told[esc]) != 0 || len(r.convs.sent["tab-root"]) != 2 {
		t.Fatalf("told %v, woken %d", r.convs.told[esc], len(r.convs.sent["tab-root"]))
	}
}

func (f *fakeConvs) setBg(id string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := f.recs[id]
	rec.BgAgents = n
	f.recs[id] = rec
}

func (f *fakeConvs) setStatus(id string, st wire.TurnStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := f.recs[id]
	t := *rec.LastTurn
	t.Status = st
	rec.LastTurn = &t
	f.recs[id] = rec
}

// cut puts the chat in the state of one whose session ended in the middle of a turn.
func (f *fakeConvs) cut(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := f.recs[id]
	rec.State.K = wire.StateGone
	rec.LastTurn = &wire.TurnSummary{ID: "t-cut", Status: wire.TurnLive}
	f.recs[id] = rec
}

// A wait does not take a pause for the answer: it goes on while the chat is told to go on, and returns the answer after.
func TestWaitDoesNotTakeAPauseForTheAnswer(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(nil)
	r.convs.finish(child, "Looking at the parser…")
	if text, _ := r.call("tab-root", "wait_conversation", map[string]any{"id": child, "timeout_s": 1.0}); !strings.Contains(text, "outcome: timeout") {
		t.Fatalf("a pause ended the wait: %s", text)
	}
	if len(r.convs.told[child]) != 1 {
		t.Fatalf("reminders: %v", r.convs.told[child])
	}
	r.convs.finish(child, "All fixed.\n"+MarkDone)
	text, _ := r.call("tab-root", "wait_conversation", map[string]any{"id": child, "timeout_s": 1.0})
	if !strings.Contains(text, "outcome: done") || !strings.Contains(text, "All fixed.") || strings.Contains(text, MarkDone) {
		t.Fatalf("wait: %s", text)
	}
}

// A message to a delegated chat goes into its running turn unless the sender, or the person's setting, says
// to wait for the turn's end; "now" also marks it as urgent. The answer says where it went.
func TestSendChoosesWhenTheMessageIsDelivered(t *testing.T) {
	r := newTestRig(t)
	text, isErr := r.call("tab-root", "delegate_task", map[string]any{"provider": "claude", "prompt": "Fix the parser"})
	if isErr {
		t.Fatal(text)
	}
	child := r.convs.order[len(r.convs.order)-1]
	send := func(args map[string]any) string {
		t.Helper()
		args["id"], args["text"] = child, "rebase first"
		out, isErr := r.call("tab-root", "send_to_conversation", args)
		if isErr {
			t.Fatal(out)
		}
		return out
	}
	last := func() (steer, atOnce bool) {
		n := len(r.convs.steers[child])
		return r.convs.steers[child][n-1], r.convs.atOnce[child][n-1]
	}

	r.convs.outcome = convo.PeerOutcome{Where: convo.PeerInTurn}
	out := send(map[string]any{})
	if steer, atOnce := last(); !steer || atOnce || !strings.Contains(out, "delivered into the running turn") {
		t.Fatalf("the default: steer %v at once %v: %s", steer, atOnce, out)
	}
	out = send(map[string]any{"deliver": "now"})
	if steer, atOnce := last(); !steer || !atOnce || !strings.Contains(out, "delivered into the running turn") || !strings.Contains(out, "handed to the background") {
		t.Fatalf("now: steer %v at once %v: %s", steer, atOnce, out)
	}
	out = send(map[string]any{"deliver": "queue"})
	if steer, _ := last(); steer || !strings.HasPrefix(out, "queued in ") || !strings.Contains(out, "do not send it again") {
		t.Fatalf("queue: steer %v: %s", steer, out)
	}

	// The agent could not take it now: the sender learns why, and that the message is kept.
	r.convs.outcome = convo.PeerOutcome{Where: convo.PeerQueued, Reason: wire.QueuedBlockedMenu}
	if out = send(map[string]any{"deliver": "now"}); !strings.HasPrefix(out, "queued in ") || !strings.Contains(out, "permission") {
		t.Fatalf("held by a menu: %s", out)
	}
	r.convs.outcome = convo.PeerOutcome{Where: convo.PeerStarted}
	if out = send(map[string]any{}); !strings.Contains(out, "was free") {
		t.Fatalf("a free agent: %s", out)
	}

	// The person chose «after the turn»: a message without a choice waits, one marked "now" still goes in.
	r.svc.Settings = func() wire.DelegationSettings {
		return wire.DelegationSettings{MaxChildren: 5, Delivery: wire.DelegationTurn}
	}
	send(map[string]any{})
	if steer, _ := last(); steer {
		t.Fatal("the setting «after the turn» was not kept")
	}
	send(map[string]any{"deliver": "now"})
	if steer, _ := last(); !steer {
		t.Fatal("an explicit now lost to the setting")
	}
	if out, isErr := r.call("tab-root", "send_to_conversation", map[string]any{"id": child, "text": "x", "deliver": "soon"}); !isErr {
		t.Fatalf("an unknown deliver was taken: %s", out)
	}
}

// The news that a delegated chat finished goes into its parent's running turn, as another agent's message
// naming the chat; with «after the turn» set it waits for that turn to end.
func TestTheWakeUpGoesIntoTheParentsRunningTurn(t *testing.T) {
	for _, tc := range []struct {
		delivery wire.DelegationDelivery
		answer   string
		steer    bool
	}{
		{"", "Fixed.\n\n[[done]]", true},
		{wire.DelegationStep, "Fixed.\n\n[[done]]", true},
		{wire.DelegationTurn, "Fixed.\n\n[[done]]", false},
		// A question does not wait for the end of the parent's turn, whatever the person chose for the rest.
		{wire.DelegationTurn, "Which parser, the old one or the new?\n\n[[question]]", true},
	} {
		r := newTestRig(t)
		r.svc.Settings = func() wire.DelegationSettings {
			return wire.DelegationSettings{MaxChildren: 5, Delivery: tc.delivery}
		}
		text, isErr := r.call("tab-root", "delegate_task", map[string]any{"provider": "claude", "prompt": "Fix the parser",
			"title": "Parser tests", "notify": true})
		if isErr {
			t.Fatal(text)
		}
		child := r.convs.order[len(r.convs.order)-1]
		r.svc.Observe(r.convs.finish(child, tc.answer))
		woken, steers := r.convs.sent["tab-root"], r.convs.steers["tab-root"]
		if len(woken) != 1 || len(steers) != 1 || steers[0] != tc.steer {
			t.Fatalf("delivery %q, answer %q: woken %d, steered %v", tc.delivery, tc.answer, len(woken), steers)
		}
		if env, ok := peers.Parse(woken[0]); !ok || env.Chat != "Parser tests" || env.Via != "agent" || env.Ref != "dev-box/"+child {
			t.Fatalf("the wake-up is not the chat's envelope: %q", woken[0])
		}
	}
}

func TestConversationRef(t *testing.T) {
	for ref, want := range map[string]string{
		"tab-abc":    "tab-abc",
		" tab-abc\n": "tab-abc",
		"https://hub.example.com/agents/c/tab-abc":                  "tab-abc",
		"https://hub.example.com/agents/c/tab-abc/":                 "tab-abc",
		"https://ai.example.com/c/tab-abc":                          "tab-abc",
		"https://hub.example.com/m/mach-1/c/tab-abc":                "tab-abc",
		"https://hub.example.com/designly/d1?chat=tab-abc":          "tab-abc",
		"https://hub.example.com/apps/inbox?chat=tab-abc&o=item-12": "tab-abc",
	} {
		if got, err := ConversationRef(ref); err != nil || got != want {
			t.Errorf("%q: %q, %v", ref, got, err)
		}
	}
	for _, ref := range []string{"", "abc", "https://hub.example.com/agents/tab-abc", "https://hub.example.com/agents/c/x", "tab-a b",
		"https://hub.example.com/designly/d1", "https://hub.example.com/apps/x?chat=../etc", "https://hub.example.com/c/tab-a%2Fb"} {
		if got, err := ConversationRef(ref); err == nil {
			t.Errorf("%q accepted as %q", ref, got)
		}
	}
}

// A chat two levels down that waits for the person reaches the root as well as its parent, once: the person sits in
// the root, and the chat in between may be one that cannot answer.
func TestAGrandchildWaitingForThePersonReachesTheRoot(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true, "title": "Middle"})
	text, isErr := r.call(child, "delegate_task", map[string]any{"provider": "claude", "prompt": "Draw the board", "title": "Board", "notify": true})
	if isErr {
		t.Fatal(text)
	}
	grandchild := idOf(t, text)
	rec := r.convs.finish(grandchild, "May I write to /etc?")
	rec.State.K = wire.StateWaitingPermission
	rec.Gate = &wire.GateRef{Kind: wire.GatePermission, ID: "g1"}
	r.convs.add(rec)
	r.svc.Observe(rec)
	r.svc.Observe(rec)
	if woken := r.convs.sent[child]; len(woken) != 1 || !strings.Contains(woken[0], "waiting for an answer") {
		t.Fatalf("the parent: %v", woken)
	}
	told := r.convs.sent["tab-root"]
	if len(told) != 1 || !strings.Contains(told[0], grandchild) || !strings.Contains(told[0], "«Middle»") ||
		!strings.Contains(told[0], "say in your answer that this chat waits for them") || strings.Contains(told[0], "answer it with send_to_conversation") {
		t.Fatalf("the root: %v", told)
	}
	// Its usage limit reaches the root once too.
	reset := wire.Ms(1_800_000_000_000)
	rec.State.K, rec.Gate = wire.StateReady, nil
	rec.Limited = &wire.LimitHold{Provider: wire.ProviderClaude, At: 5, ResetsAt: &reset}
	r.convs.add(rec)
	r.svc.Observe(rec)
	r.svc.Observe(rec)
	if told := r.convs.sent["tab-root"]; len(told) != 2 || !strings.Contains(told[1], "usage limit") {
		t.Fatalf("the root after the limit: %v", told)
	}
}

// A direct child of the root wakes only its parent, which is the root: no second message.
func TestAChildOfTheRootTellsItOnce(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	rec := r.convs.finish(child, "Which database?")
	rec.State.K = wire.StateWaitingQuestion
	rec.Gate = &wire.GateRef{Kind: wire.GateQuestion, ID: "g1"}
	r.convs.add(rec)
	r.svc.Observe(rec)
	if woken := r.convs.sent["tab-root"]; len(woken) != 1 || strings.Contains(woken[0], "further down") {
		t.Fatalf("the root: %v", woken)
	}
}
