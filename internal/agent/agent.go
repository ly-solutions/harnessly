package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/proc"
)

const (
	maxRead       = 64 * 1024 * 1024
	machineEvery  = 15 * time.Second
	stateEvery    = time.Second
	runtimeCallTO = 15 * time.Second
	// runtimeStartTO is how long a conversation start may take: the runtime writes the tab's state through the cluster
	// before it answers, and each write that the cluster does not take costs stateResultTO. The hub waits 60 seconds.
	runtimeStartTO = 50 * time.Second
	machineCallTO  = 8 * time.Second
)

var evalRunID = regexp.MustCompile(`^[0-9a-f-]{36}$`)

// Agent is the machine end of the cluster link for one Unix account.
type Agent struct {
	cfg    Config
	secret []byte
	// secretMu guards secret for a hub-mode agent, which starts before the runtime has written it.
	secretMu   sync.Mutex
	roots      *rootSet
	hello      Hello
	appsGuests *appsGuests
	client     *http.Client

	tunnels     *tunnels
	state       *stateFiles
	transcripts *transcriptWatch
	// hub is set when the agent dials a hub (machine.json); nil is the closed cluster's mode.
	hub *hub

	mu      sync.Mutex
	clients map[*link]struct{}
	// automationTokens: runId → its one result token, consumed on first use (valid or not) and lost on restart.
	automationTokens map[string]string
	dotFeedReports   map[string]dotFeedAttempt
	runChats         map[string]runChat
	runTelemetry     map[string]runTelemetryData
	// pendingStates: a runtime's state commit or patch waiting for the cluster's state.result.
	pendingStates map[string]chan StateResult
	// pendingDocs: a doc.publish or doc.acl waiting for the cluster's doc.result, a notify.call for its
	// notify.result.
	pendingDocs map[string]chan DocResult

	statusMu sync.Mutex
	status   *websocket.Conn

	// the chats of the runtime, forwarded to the cluster.
	replica     *replica
	replicaSock replicaSock
	// hubReplica is the chats an observe link hands its hub (AGENT_HUB_HISTORY=on): a replica and a socket of
	// their own, apart from the cluster's above.
	hubReplica *replica
	hubSock    replicaSock

	localToken string
}

// New prepares the agent; Run starts it.
func New(cfg Config) (*Agent, error) {
	secret, err := cfg.LoadSecret()
	if err != nil && cfg.Machine == nil {
		return nil, err
	}
	// A hub-mode agent starts without the runtime's secret: the runtime may not have written it yet, and what needs it
	// (runtime.session, the agent's own calls) says so until it is there.
	if err != nil {
		secret = nil
	}
	username := ""
	if u, err := user.Current(); err == nil {
		username = u.Username
	}
	hostname, _ := os.Hostname()
	features := []string{"transcripts", "state", "machine", "automations", "docs"}
	if cfg.RuntimePort != 0 {
		features = append(features, "status", "sync", "tunnel", "v2events")
	}
	a := &Agent{
		cfg:              cfg,
		secret:           secret,
		hello:            Hello{Protocol: Protocol, AgentVersion: cfg.Version, User: username, Home: cfg.Home, Hostname: hostname, Features: features},
		client:           &http.Client{},
		tunnels:          newTunnels(cfg.RuntimePort, cfg.FilesPort),
		clients:          map[*link]struct{}{},
		automationTokens: map[string]string{},
		pendingStates:    map[string]chan StateResult{},
		pendingDocs:      map[string]chan DocResult{},
	}
	if cfg.RuntimeSocket != "" {
		a.client.Transport = runtimeSocketTransport(cfg.RuntimeSocket)
	}
	a.roots = newRootSet(cfg.Home, func() ([]string, []string) { return cliDirs(cfg.Home, a.cliEnv, proc.System()) })
	a.state = newStateFiles(cfg.DataDir, cfg.ExtraStateFiles, a.broadcast, a.notifyRuntimeOfState)
	a.transcripts = newTranscriptWatch(a.roots, a.broadcast)
	switch {
	case cfg.Machine != nil:
		a.hub = newHub(a, cfg.Machine, cfg.DataDir, false)
	case cfg.ObserveMachine != nil:
		a.hub = newHub(a, cfg.ObserveMachine, filepath.Dir(cfg.ObserveMachineFile), true)
	}
	a.replica = newReplica(a)
	if a.hub != nil && a.hub.observe {
		a.hubReplica = newHubReplica(a.hub)
	}
	return a, nil
}

// sessionSecret is the pair's secret. A hub-mode agent looks for it again until it is found; nil while it is not there.
func (a *Agent) sessionSecret() []byte {
	a.secretMu.Lock()
	defer a.secretMu.Unlock()
	if a.secret == nil && a.cfg.Machine != nil {
		if s, err := a.cfg.LoadSecret(); err == nil {
			a.secret = s
		}
	}
	return a.secret
}

// cliEnv is a variable as a CLI started by the agent would see it.
func (a *Agent) cliEnv(provider, name string) string {
	if a.hub != nil {
		return a.hub.cliEnv(provider, name)
	}
	return os.Getenv(name)
}

func (a *Agent) broadcast(ev any) {
	frame, err := marshal(ev)
	if err != nil {
		Log("error", "event not encoded", F{"error", err.Error()})
		return
	}
	a.mu.Lock()
	links := make([]*link, 0, len(a.clients))
	for l := range a.clients {
		links = append(links, l)
	}
	a.mu.Unlock()
	for _, l := range links {
		// A hub link is told protocol 2's events, by emitHub, and none of the closed cluster's.
		if !l.hub {
			l.sendText(frame)
		}
	}
}

func (a *Agent) connected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.clients) > 0
}

// clusterLinked says whether a link of the closed cluster is up. A hub link does not count: broadcast tells it none of
// the cluster's events, so a request relayed with broadcast and waited for would only wait out its timeout.
func (a *Agent) clusterLinked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for l := range a.clients {
		if !l.hub {
			return true
		}
	}
	return false
}

// serve runs one cluster session, whichever side dialled: the cluster asks, the agent answers and sends its events.
// It returns the error that ended the session; every frame read is signalled on heard, if given.
func (a *Agent) serve(conn *websocket.Conn, heard chan<- struct{}) error {
	return a.serveLink(conn, heard, false)
}

// serveLink is serve for either kind of link: hub says the other end is a hub (protocol 2).
func (a *Agent) serveLink(conn *websocket.Conn, heard chan<- struct{}, hub bool) error {
	conn.SetReadLimit(MaxPayload)
	l := newLink(conn)
	l.hub = hub
	a.mu.Lock()
	a.clients[l] = struct{}{}
	a.mu.Unlock()
	if hub {
		// The cluster that told the runtime to write its layouts through it is gone; a mode it left would make every tab
		// write wait out stateResultTO, and a chat's start makes several.
		a.state.DropOwned()
		a.hub.linkUp(l)
	} else {
		a.replayAppsGuests(l)
	}
	defer func() {
		a.mu.Lock()
		delete(a.clients, l)
		a.mu.Unlock()
		if hub {
			a.hub.linkDown(l)
		}
		if n := a.tunnels.DropLink(l); n > 0 {
			Log("info", "tunnels closed with the link", F{"tunnels", n})
		}
		l.close(websocket.StatusNormalClosure, "")
	}()
	for {
		typ, data, err := conn.Read(context.Background())
		if err != nil {
			return err
		}
		if heard != nil {
			select {
			case heard <- struct{}{}:
			default:
			}
		}
		if typ == websocket.MessageBinary {
			a.tunnels.Frame(data)
			continue
		}
		var req map[string]json.RawMessage
		if json.Unmarshal(data, &req) != nil {
			continue
		}
		go a.answer(l, req)
	}
}

type okResponse struct {
	ID     json.RawMessage `json:"id"`
	OK     bool            `json:"ok"`
	Result any             `json:"result"`
}

type errResponse struct {
	ID    json.RawMessage `json:"id"`
	OK    bool            `json:"ok"`
	Error string          `json:"error"`
}

func (a *Agent) answer(l *link, req map[string]json.RawMessage) {
	id := req["id"]
	if id == nil {
		id = json.RawMessage("null")
	}
	var result any
	var after func()
	var err error
	if l.hub {
		result, after, err = a.hub.handle(l, req)
		if err != nil {
			var he *hubproto.Error
			if !errors.As(err, &he) {
				err = hubproto.Errf(hubproto.CodeFailed, "%s", err.Error())
			}
		}
	} else {
		result, after, err = a.handle(l, req)
	}
	var frame []byte
	if encode, ok := result.(frameEncoder); ok && err == nil {
		l.sendText(encode(id))
		return
	}
	if err != nil {
		frame, _ = marshal(errResponse{ID: id, OK: false, Error: err.Error()})
	} else if frame, err = marshal(okResponse{ID: id, OK: true, Result: result}); err != nil {
		frame, _ = marshal(errResponse{ID: id, OK: false, Error: err.Error()})
		after = nil
	}
	l.sendText(frame)
	if after != nil {
		after()
	}
}

// frameEncoder is a result that writes its own response frame, for the one answer big enough to matter.
type frameEncoder func(id json.RawMessage) []byte

func field[T any](req map[string]json.RawMessage, name string) (T, bool) {
	var v T
	raw, ok := req[name]
	if !ok {
		return v, false
	}
	if json.Unmarshal(raw, &v) != nil {
		return v, false
	}
	return v, true
}

// body is the request without its op and id: what a relayed operation hands the runtime.
// startConversation is conversations.start: the runtime starts a conversation; a run of an automation (runId,
// resultToken) gets the port to report to and its token is kept for that one report.
func (a *Agent) startConversation(req map[string]json.RawMessage) (json.RawMessage, error) {
	runID, _ := field[string](req, "runId")
	resultToken, _ := field[string](req, "resultToken")
	ordinaryThread, _ := field[bool](req, "ordinaryThread")
	policy, checked := field[dotreport.Policy](req, dotreport.PolicyParam)
	checked = checked && runID != "" && resultToken != "" && !ordinaryThread
	b := body(req, "runId", "resultToken", dotreport.PolicyParam)
	if runID != "" && !ordinaryThread {
		// The conversation reports back to this process over loopback, so the port is the agent's own.
		env, _ := field[map[string]json.RawMessage](req, "env")
		if env == nil {
			env = map[string]json.RawMessage{}
		}
		port, _ := json.Marshal(strconv.Itoa(a.cfg.Port))
		env[a.cfg.ReportPortEnv] = port
		raw, _ := json.Marshal(env)
		b["env"] = raw
	}
	if checked {
		a.mu.Lock()
		if a.dotFeedReports == nil {
			a.dotFeedReports = make(map[string]dotFeedAttempt)
		}
		now := time.Now()
		for id, attempt := range a.dotFeedReports {
			if !now.Before(attempt.expiresAt) {
				delete(a.dotFeedReports, id)
			}
		}
		timeout, _ := field[int](req, "timeoutSec")
		if timeout <= 0 {
			timeout = int(time.Hour.Seconds())
		}
		a.automationTokens[runID] = resultToken
		a.dotFeedReports[runID] = dotFeedAttempt{policy: policy, expiresAt: now.Add(time.Duration(timeout) * time.Second)}
		a.mu.Unlock()
	}
	path := a.cfg.RuntimeAPI + "/automations/start"
	if _, ok := req["backgroundRoute"]; ok {
		path = a.cfg.RuntimePlatformAPI + "/automations/start-v1"
	}
	started, err := a.callRuntimeWithin(path, b, runtimeStartTO)
	if err != nil {
		if checked {
			a.mu.Lock()
			delete(a.automationTokens, runID)
			delete(a.dotFeedReports, runID)
			a.mu.Unlock()
		}
		return nil, err
	}
	// Kept in memory only, never written or logged: the one thing that authorizes this run's report.
	if !checked && runID != "" && resultToken != "" && !ordinaryThread {
		a.mu.Lock()
		a.automationTokens[runID] = resultToken
		a.mu.Unlock()
	}
	// Every run of Metis tells its cost and session with its report, replays and feed runs alike.
	if strings.HasPrefix(runID, "dr_") && resultToken != "" {
		a.mu.Lock()
		a.rememberRunChat(runID, started)
		a.mu.Unlock()
	}
	return started, nil
}

// sendConversation is conversations.send: a routine's run into the chat it continues. Like a started run,
// it reports back to this process, so the port joins the run's environment, and its token is kept for the report. The
// runtime answers chat-gone when the chat is no more: the hub then pauses the routine.
func (a *Agent) sendConversation(req map[string]json.RawMessage) (json.RawMessage, error) {
	runID, _ := field[string](req, "runId")
	resultToken, _ := field[string](req, "resultToken")
	conv, _ := field[string](req, "conversationId")
	if runID == "" || resultToken == "" || conv == "" {
		return nil, invalid("%s needs conversationId, runId and resultToken", hubproto.OpConversationsSend)
	}
	b := body(req, "resultToken")
	env, _ := field[map[string]json.RawMessage](req, "env")
	if env == nil {
		env = map[string]json.RawMessage{}
	}
	port, _ := json.Marshal(strconv.Itoa(a.cfg.Port))
	env[a.cfg.ReportPortEnv] = port
	raw, _ := json.Marshal(env)
	b["env"] = raw
	// The token is kept before the send: the run may report before the runtime has answered.
	a.mu.Lock()
	a.automationTokens[runID] = resultToken
	a.mu.Unlock()
	sent, err := a.callRuntimeWithin(a.cfg.RuntimeAPI+"/automations/send", b, runtimeStartTO)
	if err != nil {
		a.mu.Lock()
		delete(a.automationTokens, runID)
		a.mu.Unlock()
		if msg := err.Error(); msg == hubproto.SendChatGone || msg == hubproto.SendAgentGone {
			return nil, hubproto.Errf(hubproto.CodeNotFound, "%s", msg)
		}
		return nil, err
	}
	return sent, nil
}

func body(req map[string]json.RawMessage, drop ...string) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(req))
	for k, v := range req {
		out[k] = v
	}
	for _, k := range append([]string{"op", "id"}, drop...) {
		delete(out, k)
	}
	return out
}

func clamp(v float64, lo, hi float64) float64 { return math.Min(math.Max(v, lo), hi) }

func (a *Agent) handle(l *link, req map[string]json.RawMessage) (any, func(), error) {
	op, _ := field[string](req, "op")
	route := func(name string) string { return a.cfg.RuntimeAPI + "/" + name }
	switch op {
	case "tunnel.open":
		spec, _ := field[TunnelOpen](req, "spec")
		start, err := a.tunnels.Open(l, spec)
		if err != nil {
			return nil, nil, err
		}
		return tunnelOpened(spec), start, nil
	case "hello":
		return a.hello, nil, nil
	case "transcripts.list":
		files, err := ListTranscripts(a.roots.Refresh())
		return files, nil, err
	case "state.list":
		return a.state.List(), nil, nil
	case "state.put":
		name, _ := field[string](req, "name")
		content, _ := field[string](req, "content")
		var version *float64
		if v, ok := field[float64](req, "version"); ok {
			version = &v
		}
		replacesDirty, _ := field[string](req, "replacesDirty")
		renumber, _ := field[bool](req, "renumber")
		res, err := a.state.Put(name, content, version, replacesDirty, renumber)
		return res, nil, err
	case "state.mode":
		owned, _ := field[bool](req, "owned")
		headless, _ := field[bool](req, "headless")
		goSlices, _ := field[[]string](req, "goSlices")
		res, err := a.state.WriteMode(owned, headless, goSlices)
		return res, nil, err
	case "state.result":
		requestID, _ := field[string](req, "requestId")
		var res StateResult
		res.OK, _ = field[bool](req, "ok")
		if v, ok := field[float64](req, "version"); ok {
			res.Version = &v
		}
		if raw, ok := req["content"]; ok {
			res.Content = raw
		}
		if e, ok := field[string](req, "error"); ok {
			res.Error = &e
		}
		a.settleState(requestID, res)
		return map[string]bool{"settled": true}, nil, nil
	case "doc.result", "notify.result":
		requestID, _ := field[string](req, "requestId")
		status, _ := field[float64](req, "status")
		a.settleDoc(requestID, DocResult{Status: int(status), Body: req["body"]})
		return map[string]bool{"settled": true}, nil, nil
	case "transcripts.read":
		path, _ := field[string](req, "path")
		// A folder a CLI started using since the last look is looked for once more before the read is refused.
		if !a.roots.Get().IsTranscriptPath(path) && !a.roots.Refresh().IsTranscriptPath(path) {
			return nil, nil, errors.New("path is not a transcript of this account")
		}
		maxBytes, _ := field[float64](req, "maxBytes")
		offset, _ := field[float64](req, "offset")
		chunk, data, release, err := readLines(path, int64(math.Max(math.Trunc(offset), 0)), int64(clamp(math.Trunc(maxBytes), 1, maxRead)))
		if err != nil {
			return nil, nil, err
		}
		frame := encodeReadAnswer
		return frameEncoder(func(id json.RawMessage) []byte {
			defer release()
			return frame(id, chunk, data)
		}), nil, nil
	case "conversations.start":
		started, err := a.startConversation(req)
		return started, nil, err
	case "docs.deliver":
		res, err := a.callRuntime(route("docs/deliver"), body(req))
		return res, nil, err
	case "docs.notify":
		res, err := a.callRuntime(route("docs/notify"), body(req))
		return res, nil, err
	case "design.access":
		res, err := a.callRuntime(route("design/access"), body(req))
		return res, nil, err
	case "design.notify":
		res, err := a.callRuntime(route("design/notify"), body(req))
		return res, nil, err
	case "apps.team":
		// The platform's snapshot of the team (role, catalog, installs): the member's registry merges it in.
		res, err := a.callRuntime(route("apps/team/sync"), body(req))
		return res, nil, err
	case "apps.team.snapshot":
		res, err := a.callRuntime(route("apps/team/snapshot"), body(req))
		return res, nil, err
	case "apps.public":
		// The platform's reviewed list of the public catalog, with the archives.
		res, err := a.callRuntime(route("apps/public/sync"), body(req))
		return res, nil, err
	case "apps.public.snapshot":
		res, err := a.callRuntime(route("apps/public/snapshot"), body(req))
		return res, nil, err
	case "eval.start":
		res, err := a.callRuntime(route("eval/start"), body(req))
		return res, nil, err
	case "eval.poll":
		// Read straight from the runner's files: read-only for the agent.
		ids, _ := field[[]string](req, "runIds")
		states := map[string]json.RawMessage{}
		taken := 0
		for _, id := range ids {
			if !evalRunID.MatchString(id) {
				continue
			}
			if taken++; taken > 50 {
				break
			}
			raw, err := os.ReadFile(filepath.Join(a.cfg.DataDir, "eval", "runs", id, "state.json"))
			if err != nil || !json.Valid(raw) {
				continue // caught between the runner's two writes; the next poll reads it whole
			}
			states[id] = bytes.TrimSpace(raw)
		}
		return states, nil, nil
	case "status.send":
		res, err := a.sendStatus(req["message"])
		return res, nil, err
	case "v2.start":
		enabled, _ := field[bool](req, "enabled")
		cursors, _ := field[map[string]cursor](req, "cursors")
		known, _ := field[map[string]int64](req, "known")
		// a cluster that keeps where each chat's backfill stopped names the chats it does not hold whole; an
		// older one sends no `pending`, and its chats are backfilled as before.
		pending, ok := field[map[string]string](req, "pending")
		if ok && pending == nil {
			pending = map[string]string{}
		}
		// the chats held whole whose steps are not all in the cluster, by their steps cursor; none from an older one.
		steps, _ := field[map[string]string](req, "steps")
		a.replica.startWith(enabled, cursors, known, pending, steps)
		return map[string]bool{"ok": true}, nil, nil
	case "v2.ack":
		ch, _ := field[string](req, "ch")
		epoch, _ := field[string](req, "epoch")
		ackSeq, _ := field[int64](req, "ackSeq")
		gap, _ := field[bool](req, "gap")
		a.replica.ack(ch, epoch, ackSeq, gap)
		return map[string]bool{"ok": true}, nil, nil
	case "eval.stop":
		runID, _ := field[string](req, "runId")
		if !evalRunID.MatchString(runID) {
			return nil, nil, errors.New("bad run id")
		}
		res, err := a.callRuntime(route("eval/start")+"?stop="+runID, map[string]any{})
		return res, nil, err
	default:
		return nil, nil, fmt.Errorf("unknown operation %s", op)
	}
}

func (a *Agent) runtimeURL(path string) string {
	return "http://127.0.0.1:" + strconv.Itoa(a.cfg.RuntimePort) + path
}

func (a *Agent) runtimeCookie() string {
	return a.cfg.RuntimeCookie + "=" + SignHS256(a.sessionSecret(), "machine-agent", "", 2*time.Minute)
}

// callRuntime posts to the runtime next door over loopback, signed with the pair's secret as a page session would be.
func (a *Agent) callRuntime(route string, payload any) (json.RawMessage, error) {
	return a.callRuntimeWithin(route, payload, runtimeCallTO)
}

// callRuntimeWithin is callRuntime with the time the call may take.
func (a *Agent) callRuntimeWithin(route string, payload any, within time.Duration) (json.RawMessage, error) {
	if a.cfg.RuntimePort == 0 {
		return nil, errors.New("this runtime has no local API port configured")
	}
	if a.sessionSecret() == nil {
		return nil, errors.New("the runtime has not written its secret yet")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.runtimeURL(route), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("cookie", a.runtimeCookie())
	req.Header.Set("content-type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if !json.Valid(out) {
		out = []byte("{}")
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		var e struct {
			Error *string `json:"error"`
		}
		if json.Unmarshal(out, &e) == nil && e.Error != nil {
			return nil, errors.New(*e.Error)
		}
		return nil, fmt.Errorf("runtime answered %d", res.StatusCode)
	}
	return out, nil
}

// machineSnapshot asks the runtime to describe its machine (limits, forecasts, release): one implementation of that.
func (a *Agent) machineSnapshot() {
	ev := evMachine{Event: "machine", Snapshot: json.RawMessage("null")}
	fail := func(msg string) { ev.RuntimeError = &msg }
	ctx, cancel := context.WithTimeout(context.Background(), machineCallTO)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.runtimeURL(a.cfg.RuntimeAPI+"/machines"), nil)
	req.Header.Set("cookie", a.runtimeCookie())
	res, err := a.client.Do(req)
	switch {
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		fail("runtime did not answer in 8 s")
	case err != nil:
		fail(err.Error())
	default:
		raw, rerr := io.ReadAll(res.Body)
		res.Body.Close()
		switch {
		case res.StatusCode < 200 || res.StatusCode > 299:
			fail(fmt.Sprintf("runtime answered %d", res.StatusCode))
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			fail("runtime did not answer in 8 s")
		case rerr != nil || !json.Valid(raw):
			fail("runtime answered with no JSON")
		default:
			ev.Snapshot = bytes.TrimSpace(raw)
		}
	}
	a.broadcast(ev)
}

// notifyRuntimeOfState keeps the runtime's pages and tab bookkeeping in step with a layout the cluster changed.
func (a *Agent) notifyRuntimeOfState(name string) {
	if a.cfg.RuntimePort == 0 {
		return
	}
	token, err := os.ReadFile(filepath.Join(a.cfg.DataDir, "cli-token"))
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return
	}
	raw, _ := json.Marshal(map[string]string{"name": name})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.runtimeURL(a.cfg.StateChangedPath), bytes.NewReader(raw))
	req.Header.Set("content-type", "application/json")
	for _, h := range a.cfg.CLITokenHeaders {
		req.Header.Set(h, string(bytes.TrimSpace(token)))
	}
	if res, err := a.client.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
}

func (a *Agent) settleState(requestID string, res StateResult) {
	a.mu.Lock()
	ch := a.pendingStates[requestID]
	a.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

// Run starts the loops, the loopback server and, when configured, the call to the cluster. It returns when ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	// Claim the port before publishing agent.json or dialling the hub. A
	// second process must never replace a running agent's local credentials.
	ln, err := net.Listen("tcp", net.JoinHostPort(a.cfg.Host, strconv.Itoa(a.cfg.Port)))
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.writeLocal()
	if a.hub != nil && !a.hub.observe {
		return a.runHub(ctx, ln)
	}
	a.transcripts.WatchRoots()
	go every(ctx, a.cfg.ScanInterval, true, func() {
		a.roots.Refresh()
		a.transcripts.WatchRoots()
		if err := a.transcripts.Scan(); err != nil {
			Log("warn", "transcript scan failed", F{"error", err.Error()})
		}
	})
	go every(ctx, stateEvery, true, a.state.Sweep)
	if a.cfg.RuntimePort != 0 {
		go every(ctx, machineEvery, false, a.machineSnapshot)
		a.startRelays(ctx)
		a.startReplica(ctx)
	}
	if a.cfg.ClusterURL != "" && a.cfg.RuntimeID != "" {
		go a.dialCluster(ctx)
	} else if a.cfg.ClusterURL != "" {
		Log("warn", "AGENT_CLUSTER_URL without AGENT_RUNTIME_ID, not dialling")
	}
	if a.hub != nil {
		// The observe link runs next to the cluster's: a hub that cannot be reached or refuses the machine leaves the
		// cluster's link as it is.
		if err := a.hub.start(ctx); err != nil {
			Log("warn", "the observe link to the hub did not start", F{"error", err.Error()})
		} else {
			defer a.hub.stop()
			if a.cfg.RuntimePort != 0 && historyOptedIn() {
				// the hub gets the chats beside the cluster, on a replica and a socket of its own; nothing is
				// sent before the hub's history.start.
				a.startHubReplica(ctx)
			}
			dialed := make(chan struct{})
			go func() {
				defer close(dialed)
				a.hub.dialHub(ctx)
			}()
			defer func() {
				cancel()
				<-dialed
			}()
		}
	}
	return a.serveLocal(ctx, ln)
}

func every(ctx context.Context, d time.Duration, now bool, f func()) {
	if now {
		f()
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f()
		}
	}
}

// runHub is Run for a machine registered with a hub: no transcripts are sent and no state is kept in step, only the
// hub's operations are served, over the signed link the hub-side loop keeps. The one thing read from the transcripts is
// the numbers of the usage outbox (docs/hub/usage.md), when the binary brings a feed for it.
func (a *Agent) runHub(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := a.hub.start(ctx); err != nil {
		return err
	}
	defer a.hub.stop()
	if a.hub.historyServed() {
		// the chats go to the hub; nothing is sent before the hub's history.start says it keeps them.
		a.startReplica(ctx)
	}
	// Run does not return before the dial loop has: a late write of agent-link.json or the audit log after stop would
	// leave files behind (and a temp folder of a test that cannot be removed).
	dialed := make(chan struct{})
	go func() {
		defer close(dialed)
		a.hub.dialHub(ctx)
	}()
	defer func() {
		cancel()
		<-dialed
	}()
	return a.serveLocal(ctx, ln)
}

// ReloadPolicy reads the policy file again (SIGHUP).
func (a *Agent) ReloadPolicy() {
	if a.hub != nil {
		a.hub.policy.Reload(true)
	}
}
