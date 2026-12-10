// Package routinetools is the agents' MCP tools of the person's routines — recurring agent tasks the hub runs on a
// schedule (docs/hub/routines.md): the same acts as `harnessly routine`, over the same call.
package routinetools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
)

const (
	ToolWatch        = "watch_add"
	ToolReplay       = "dot_replay"
	ToolReplayResult = "dot_replay_result"
	ToolCost         = "dot_cost"
	ToolCase         = "dot_case"
	ToolSources      = "dot_sources"
	ToolGraph        = "dot_graph"
	ToolFeedback     = "dot_feedback"
	ToolList         = "routine_list"
	ToolCreate       = "routine_create"
	ToolUpdate       = "routine_update"
	ToolRun          = "routine_run"
	ToolRuns         = "routine_runs"
	ToolDelete       = "routine_delete"
	ToolFire         = "routine_fire"
)

// Instruction is what an agent is told of routines.
const Instruction = "When asked to wait for an event and then do something («скажи, когда ответят», «как наберётся 4 голоса — " +
	"забронируй», «если перенесут встречу»), make a watcher: watcher_recipes for a ready one, watcher_test on real events, " +
	"then watcher_create — the hub keeps it, and its broken script comes back to this chat to fix with watcher_update. " +
	"A deterministic condition first; a cheap model check (jev) only for meaning. Sends to people only as drafts. " +
	"«Когда X — сделай Y»: Y happens only when X does — never send, propose (connector act) or book now. A message to " +
	"other people is the watcher's draft action, one press of the person, even when they say «не спрашивая меня»: say so. " +
	"The chat ids, people and threads are in your memory and in bus_events: look there before asking. " +
	"A Telegram account is a connector of the machine (`harnessly connectors`), not a harnessly-hub connection: its chats, " +
	"edits, polls and reads come on the hub's bus by themselves — look at bus_events for the thread, not at the hub's " +
	"connections list, before you say it is not connected. " +
	"The work of a watcher or a routine runs on a runner, never through a chat: an agent action always has to \"dot\" (the " +
	"default, chat, only reaches the chat that made it and is lost when it does not wake), and its text carries the whole context " +
	"— ids, addresses, what the person allowed, what to do and how to check it — for the runner sees nothing of this chat. " +
	"A vague ask you cannot put as keys and a condition: pass the person’s original phrase to watch_add. " +
	"Routines (регулярные задачи): when the person asks for something to happen again and again — «каждый " +
	"понедельник присылай аналитику», «каждое утро дайджест в файл», «следи за выкатом и пиши, если упал», «раз в неделю " +
	"проверяй лимиты» — or once at a later time («25-го в 12:00 убери флаг»), make a routine with routine_create (or " +
	"`harnessly routine create`), never a cron job, /loop or CronCreate of your own: those die with this session. The hub runs " +
	"a routine on one of the person's machines in a new chat with no one watching; its agent reports ok, quiet (nothing new) " +
	"or failed with a summary and artifacts, the hub checks the report and tells the person. Write the prompt as a full " +
	"brief for that agent (it does not see this chat): what to gather, from where, what the result looks like, what is " +
	"«nothing new». Carry the context over in the prompt instead of tying the routine to this chat. Only when the person explicitly " +
	"asks for the runs in this very chat («здесь, в этом чате»), set context continue. Put the schedule as cron in the person's zone and as their own words in `words`. Add deterministic " +
	"checks the result must pass (contains a section, a file written, today's date). Pick the channels the person named " +
	"(telegram, file with a path, doc, notice); none named: notice. Say back in one line what was made: name, schedule in " +
	"words, next start, where the result goes. Change one with routine_update (enabled false pauses it; state \"\" clears " +
	"its memory), run it now with routine_run, read its history with routine_runs. When the check «is there anything new» is " +
	"mechanical (a file, a count, a connector's answer), for Dot (people with hub-dot; a shell gate fails its every run there) use gate_js with the allowed gate_connections so skip never starts a model. " +
	"For a legacy routine, use gate: a read-only shell command run on the " +
	"machine before each run that prints {\"wake\": false} when there is nothing, so no agent and no tokens are spent " +
	"(or {\"wake\": true, \"message\": \"what it found\", \"state\": \"…\"}; without JSON exit 0 wakes, 1 sleeps). For " +
	"«разбери алерт, когда придёт», make it with signal true and fire it with routine_fire (or a fire key from " +
	"`harnessly routine fire-key ID` for an outside webhook): the text reaches the run's agent."

// Tools are the routines' MCP tools; Hub carries a call to the hub (the runtime's agent relay).
type Tools struct {
	Hub func(ctx context.Context, call hubproto.RoutinesCall) (int, []byte, error)
	// Chat is the calling agent's chat: a routine made here remembers it.
	Chat string
}

var _ mcpserver.Toolset = Tools{}

func (Tools) Instructions() string { return Instruction }

func str(desc string) *jsvalue.Object {
	return jsvalue.NewObject("type", "string", "description", desc)
}

func routineProps() *jsvalue.Object {
	return jsvalue.NewObject(
		"name", str("A short name in the person's language, unique among their routines («Дайджест дня»)."),
		"prompt", str("The full brief for the run's agent, which does not see this chat: what to do, from where, what the result looks like, what counts as nothing new."),
		"cron", str("The schedule: five cron fields in the person's zone, minute hour day month weekday («0 9 * * 1-5»). For one time, the exact minute, with once true."),
		"tz", str("The zone of the schedule (default Europe/Moscow)."),
		"words", str("The schedule as the person said it («по будням в 9:00»)."),
		"model", str("sonnet (default), haiku, opus, or default (the hub's setting)."),
		"when", jsvalue.NewObject("type", "string", "enum", []any{"changed", "always", "failure", "never"},
			"description", "When the person hears of a run: changed (default: ok or failed, not quiet), always, failure only, never (just a check)."),
		"channels", jsvalue.NewObject("type", "array", "items", jsvalue.NewObject("type", "string", "enum", []any{"notice", "telegram", "messenger", "mail", "file", "doc"}),
			"description", "Where the result goes besides the run's chat."),
		"file", str("For channel file: the path written as a new version every run ({date} is YYYY-MM-DD), e.g. digest/{date}.md."),
		"checks", jsvalue.NewObject("type", "array", "items", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
			"kind", jsvalue.NewObject("type", "string", "enum", []any{"contains", "regex", "artifact", "file", "fresh"}),
			"value", str("contains: the text; regex: the pattern; artifact: its kind (doc, file, chart, mr…) or empty."),
			"label", str("How the check reads to the person («Есть раздел «Риски»»).")), "required", []any{"kind"}),
			"description", "Deterministic checks of the result, done by the hub; a run that fails one is a failed run."),
		"autonomy", jsvalue.NewObject("type", "string", "enum", []any{"read", "draft", "act"},
			"description", "read (default: only gathers), draft (prepares MRs, documents, drafts; sends nothing), act (does what the task orders, without asking; it may send a message only when the task itself names what to send and to whom because the person ordered it; never pays, merges or deploys)."),
		"once", jsvalue.NewObject("type", "boolean", "description", "Run one time, then turn off."),
		"until", str("Stop after this day, YYYY-MM-DD."),
		"budget_usd", jsvalue.NewObject("type", "number", "description", "The run's spending cap the agent is told to keep."),
		"gate_js", str("For Dot: a JS function ({event,state}) => ({decision: 'match' | 'skip' | 'unknown', reason: '…'}). It may read connections in gate_connections via call() or api(..., 'GET', ...)."),
		"gate_connections", jsvalue.NewObject("type", "array", "items", str("Exact connection ID to allow the Dot precheck to read.")),
		"long", jsvalue.NewObject("type", "boolean", "description", "For Dot: select the long worker class for research and large tasks."),
		"gate", str("For legacy routines: a precondition: a read-only shell command run on the machine before each run by schedule or event. It prints {\"wake\": false} to let the agent sleep (no chat, no tokens) or {\"wake\": true, \"message\": \"…\", \"state\": \"…\"}; without JSON, exit 0 wakes and 1 sleeps. $HARNESS_ROUTINE_STATE is the memory. \"\" removes it."),
		"gate_timeout_sec", jsvalue.NewObject("type", "integer", "description", "The gate's timeout, 1 to 120 seconds (default 30)."),
		"event", str("Instead of cron: run on events of this source from the person's machine connectors (mail, calendar, feed, chat, files, webhook)."),
		"signal", jsvalue.NewObject("type", "boolean", "description", "Instead of cron: run only when fired (routine_fire, or POST with the fire key)."),
		"context", jsvalue.NewObject("type", "string", "enum", []any{"new", "continue"},
			"description", "new (default): each run in a new chat that sees only the prompt. continue: each run goes into THIS chat, "+
				"after its current turn — only when the person explicitly asks for the runs in this very chat («здесь, в этом "+
				"чате»). Never for work that must happen: a chat that does not wake loses it."),
	)
}

func (Tools) Tools() []any {
	id := str("The routine's id or its name.")
	upd := routineProps()
	upd.Set("id", id)
	upd.Set("enabled", jsvalue.NewObject("type", "boolean", "description", "false pauses the routine, true resumes it."))
	upd.Set("state", str("Replaces the routine's memory; \"\" clears it."))
	return append([]any{
		jsvalue.NewObject("name", ToolReplay,
			"description", "Run Metis on the person's historical event window in a separate replay, using read-only workers.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
				"from", str("Inclusive timestamp (RFC3339)."), "to", str("Exclusive timestamp (RFC3339)."),
				"ref", str("The running hub version."), "set", str("Optional dataset: synthetic:day-v1 or synthetic:real-v1."),
				"model", str("Optional: haiku or sonnet for the sorting, to compare models on the same window."),
				"sources", jsvalue.NewObject("type", "array", "items", str("Journal source name."))),
				"required", []any{"from", "to"})),
		jsvalue.NewObject("name", ToolReplayResult,
			"description", "Read replay status, counts and optionally compare its output with the live feed or another replay.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
				"id", str("Replay ID."), "against", str("Optional: live or another replay ID.")), "required", []any{"id"})),
		jsvalue.NewObject("name", ToolCost,
			"description", "What Metis spent by day and stage (filter, attach, sort, work, watch, case, reply, upkeep): calls, tokens, USD at API prices, the funnel of events (how many reached each stage) and the filter's A/B arms in money.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
				"days", jsvalue.NewObject("type", "integer", "description", "The last N days up to today (1–90); default 1."),
				"from", str("First day, YYYY-MM-DD."), "to", str("Last day, YYYY-MM-DD."),
				"zone", str("Time zone the days are cut in; default Europe/Moscow.")))),
		jsvalue.NewObject("name", ToolCase,
			"description", "Read or change a case of Metis (дело): people, keys, knowledge with its source, time marks of seven kinds "+
				"(deadline, event, recurring, window, conditional, awaiting, duration), history. action list|get|focus|questions|missed "+
				"reads; mark, mark-status, fact, keys, member, phase, attention (answered|irrelevant in text), merge (into), undo (entry), "+
				"unlink (event), answer (keep or text) change. A mark's time goes in mark.when as said («завтра 20:00», next_week, "+
				"2027-01-09): the hub computes it. Nothing is deleted: removing and closing are statuses, every change can be undone.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
				"action", str("list, get, focus, questions, missed, mark, mark-status, fact, keys, member, phase, attention, merge, undo, unlink, answer."),
				"id", str("The case (dw_…)."),
				"mark", jsvalue.NewObject("type", "object", "description", "kind, label, when, endWhen, rrule, wait, duration, anchorMark, offset, awaitFrom, awaitThread, awaitDir, key, tz, why."),
				"markId", str("mark-status: the mark."), "status", str("mark-status: done or cancelled."),
				"fact", jsvalue.NewObject("type", "object", "description", "text, subject, status (supersede, removed), why, quote."),
				"keys", jsvalue.NewObject("type", "array", "items", jsvalue.NewObject("type", "object", "description", "kind (thread, issue, url, entity, person, order, email) and value.")),
				"member", jsvalue.NewObject("type", "object", "description", "personRef, name, role."),
				"phase", str("open, in_progress, waiting, resolved, cancelled."), "text", str("phase: the resolution; attention: answered or irrelevant; answer: the right answer."),
				"why", str("Why, in one line."), "ifMatch", jsvalue.NewObject("type", "integer", "description", "The case's version the change was made against."),
				"into", str("merge: the case it is the same as."), "entry", str("undo: the history line."), "event", str("unlink: the event."),
				"keep", str("answer: the fact that is right."), "all", jsvalue.NewObject("type", "boolean", "description", "list: closed cases too.")),
				"required", []any{"action"})),
		jsvalue.NewObject("name", ToolSources,
			"description", "Read or register verified knowledge sources in the hub context graph (channels, chats, calendars, mail, docs, URLs, tracker projects) shared across all machines. action: list (optional forFilter=true) or add (kind, locator, title, whatLivesHere, origin).",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
				"action", jsvalue.NewObject("type", "string", "enum", []any{"list", "add"}, "description", "list or add."),
				"forFilter", jsvalue.NewObject("type", "boolean", "description", "list: return non-sensitive filter projection."),
				"kind", str("add: channel, chat, calendar, mail, doc, url, tracker, dashboard."),
				"locator", str("add: stable ref, e.g. tg:-1002224060310, https://lms.hse.ru, mcp-ma31128f211fa."),
				"title", str("add: human-readable title."),
				"whatLivesHere", str("add: what information is usually found here."),
				"origin", jsvalue.NewObject("type", "string", "enum", []any{"user", "learned"}, "description", "add: user (confirmed by person) or learned.")),
				"required", []any{"action"})),
		jsvalue.NewObject("name", ToolGraph,
			"description", "Query or update the hub context graph: recall (instant search across hub cases/facts/marks/sources), context (inspect a node, linked sources, collisions & margin_min), search (federated search with need/satisfied/expected_new/stop), note (save fact/mark/link with evidenceRef & get deterministic time collisions), link (add or close an edge).",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
				"action", jsvalue.NewObject("type", "string", "enum", []any{"recall", "context", "search", "note", "link"}, "description", "Graph operation."),
				"query", str("recall/search: search query."),
				"sphere", str("recall: optional sphere filter."),
				"kind", str("context/note: node kind (case, sphere, source, person) or note kind (fact, mark, link)."),
				"id", str("context: node ID."),
				"about", str("search/note: target case/sphere/source."),
				"scope", str("search: auto, known, wide."),
				"need", jsvalue.NewObject("type", "array", "items", str("Fact key needed."), "description", "search: required fact keys."),
				"evidenceRef", str("note/link: verified evidence ref (bus event, run evidence, fact:, mark:, case:)."),
				"text", str("note: fact text or label."),
				"startAt", jsvalue.NewObject("type", "integer", "description", "note(mark): start timestamp in Unix ms."),
				"endAt", jsvalue.NewObject("type", "integer", "description", "note(mark): end timestamp in Unix ms."),
				"fromKind", str("link: source node kind."), "fromId", str("link: source node id."),
				"rel", str("link: about_source, involves_person, part_of_sphere, blocks_or_depends, conflicts_with, supersedes, same_as, key_of_case."),
				"toKind", str("link: target node kind."), "toId", str("link: target node id."),
				"close", str("link: edge ID to close immediately."), "why", str("link: reason for closing.")),
				"required", []any{"action"})),
		jsvalue.NewObject("name", ToolFeedback,
			"description", "The person's marks on Metis's cards: counts by reason, the cheap filter's calibration by arm (labelled, lost and cut at the threshold, a suggested threshold), the misses (needed but shown quietly or late) and the rules that demote a source.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject(
				"days", jsvalue.NewObject("type", "integer", "description", "The last N days (1–90); default 30.")))),
		jsvalue.NewObject("name", ToolWatch,
			"description", "Ask Dot to wait for an event, then act. Pass the person’s original phrase. Dot verifies the filter before activating the watch and reports in Agenda.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject("text", str("The person’s original phrase.")), "required", []any{"text"})),
		jsvalue.NewObject("name", ToolList,
			"description", "The person's routines: id, on or paused, schedule, next start, last runs.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject())),
		jsvalue.NewObject("name", ToolCreate,
			"description", "Make a routine: a task the hub runs on the person's machine on a schedule, in a new chat, and reports to them.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", routineProps(), "required", []any{"name", "prompt"})),
		jsvalue.NewObject("name", ToolUpdate,
			"description", "Change a routine: only the fields given change. enabled false pauses it, state \"\" clears its memory.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", upd, "required", []any{"id"})),
		jsvalue.NewObject("name", ToolRun,
			"description", "Run a routine now, outside its schedule.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject("id", id), "required", []any{"id"})),
		jsvalue.NewObject("name", ToolFire,
			"description", "Run a routine now with a text (an alert's body, a question): the text reaches the run's agent. Not gated.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject("id", id, "text", str("The text the run gets.")), "required", []any{"id", "text"})),
		jsvalue.NewObject("name", ToolRuns,
			"description", "A routine's last runs: when, outcome (ok, quiet, failed), summary or error.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject("id", id), "required", []any{"id"})),
		jsvalue.NewObject("name", ToolDelete,
			"description", "Delete a routine and its history. Only when the person asked to delete it; to stop it, pause it.",
			"inputSchema", jsvalue.NewObject("type", "object", "properties", jsvalue.NewObject("id", id), "required", []any{"id"})),
	}, watcherSchemas()...)
}

func (Tools) Has(name string) bool {
	switch name {
	case ToolReplay, ToolReplayResult, ToolCost, ToolCase, ToolSources, ToolGraph, ToolFeedback, ToolWatch, ToolList, ToolCreate, ToolUpdate, ToolRun, ToolRuns, ToolDelete, ToolFire:
		return true
	}
	_, ok := watcherTool(name)
	return ok
}

type args struct {
	ID              string           `json:"id"`
	Name            *string          `json:"name"`
	Prompt          *string          `json:"prompt"`
	Cron            string           `json:"cron"`
	TZ              string           `json:"tz"`
	Words           *string          `json:"words"`
	Model           *string          `json:"model"`
	When            string           `json:"when"`
	Channels        []string         `json:"channels"`
	File            string           `json:"file"`
	Checks          []map[string]any `json:"checks"`
	Autonomy        string           `json:"autonomy"`
	Once            *bool            `json:"once"`
	Until           string           `json:"until"`
	BudgetUSD       *float64         `json:"budget_usd"`
	Context         string           `json:"context"`
	Enabled         *bool            `json:"enabled"`
	State           *string          `json:"state"`
	Gate            *string          `json:"gate"`
	GateJS          *string          `json:"gate_js"`
	GateConnections []string         `json:"gate_connections"`
	Long            *bool            `json:"long"`
	GateSec         int              `json:"gate_timeout_sec"`
	Event           string           `json:"event"`
	Signal          bool             `json:"signal"`
	Text            string           `json:"text"`
}

// Body is the rule the hub takes, from the tool's arguments. A routine's fields replace the routine whole on update,
// so prev (the routine as it is) fills what the call does not name.
func Body(a args, prev map[string]any, chat string) map[string]any {
	body := map[string]any{}
	if a.Name != nil {
		body["name"] = *a.Name
	}
	if a.Prompt != nil {
		body["promptTemplate"] = *a.Prompt
	}
	if a.Model != nil {
		body["model"] = *a.Model
	}
	if a.Enabled != nil {
		body["enabled"] = *a.Enabled
	}
	if a.State != nil {
		body["state"] = *a.State
	}
	if a.Cron != "" {
		sched := map[string]any{"cron": a.Cron}
		if a.TZ != "" {
			sched["tz"] = a.TZ
		}
		body["trigger"] = map[string]any{"schedule": sched}
	} else if a.Event != "" {
		body["trigger"] = map[string]any{"source": a.Event}
	} else if a.Signal {
		body["trigger"] = map[string]any{"source": "signal"}
	}
	rt := map[string]any{}
	for k, v := range prev {
		rt[k] = v
	}
	changed := prev == nil
	set := func(k string, v any) { rt[k] = v; changed = true }
	if a.GateJS != nil {
		set("gateJs", *a.GateJS)
	}
	if a.GateConnections != nil {
		set("gateConnections", a.GateConnections)
	}
	if a.Long != nil {
		set("long", *a.Long)
	}
	if a.Words != nil {
		set("words", *a.Words)
	}
	if a.Autonomy != "" {
		set("autonomy", a.Autonomy)
	}
	if a.Once != nil {
		set("once", *a.Once)
	}
	if a.Until != "" {
		set("until", a.Until)
	}
	if a.BudgetUSD != nil {
		set("budgetUsd", *a.BudgetUSD)
	}
	if a.Checks != nil {
		set("checks", a.Checks)
	}
	if a.Gate != nil {
		if *a.Gate == "" {
			delete(rt, "gate")
			changed = true
		} else {
			g := map[string]any{"command": *a.Gate}
			if a.GateSec > 0 {
				g["timeoutSec"] = a.GateSec
			}
			set("gate", g)
		}
	}
	if a.When != "" || a.Channels != nil || a.File != "" {
		d, _ := rt["delivery"].(map[string]any)
		nd := map[string]any{}
		for k, v := range d {
			nd[k] = v
		}
		if a.When != "" {
			nd["when"] = a.When
		}
		if a.Channels != nil {
			nd["channels"] = a.Channels
		}
		if a.File != "" {
			nd["file"] = a.File
		}
		set("delivery", nd)
	}
	if a.Context != "" {
		set("context", a.Context)
		// A routine made elsewhere and moved into this chat continues this one.
		if a.Context == "continue" && chat != "" && (prev == nil || rt["chatId"] == nil || rt["chatId"] == "") {
			rt["chatId"] = chat
		}
	}
	if prev == nil && chat != "" {
		rt["chatId"] = chat
	}
	if prev == nil {
		if _, ok := rt["delivery"]; !ok {
			rt["delivery"] = map[string]any{"channels": []string{"notice"}}
		}
	}
	if changed {
		body["routine"] = rt
	}
	return body
}

func (t Tools) call(ctx context.Context, c hubproto.RoutinesCall) (map[string]any, error) {
	if t.Hub == nil {
		return nil, fmt.Errorf("routines are not served on this machine")
	}
	status, raw, err := t.Hub(ctx, c)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if status != 200 && status != 202 {
		msg, _ := out["error"].(string)
		if m, ok := out["message"].(string); ok && m != "" {
			msg = m
		}
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return out, nil
}

func (t Tools) Call(ctx context.Context, name string, in *jsvalue.Object) *jsvalue.Object {
	if w, ok := watcherTool(name); ok {
		return t.callWatcher(ctx, w, in)
	}
	var a args
	if err := json.Unmarshal(jsvalue.Stringify(in, ""), &a); err != nil {
		return mcpserver.TextResult("refused: "+err.Error(), true)
	}
	fail := func(err error) *jsvalue.Object { return mcpserver.TextResult("refused: "+err.Error(), true) }
	pretty := func(v any) *jsvalue.Object {
		b, _ := json.MarshalIndent(v, "", "  ")
		return mcpserver.TextResult(string(b), false)
	}
	switch name {
	case ToolReplay, ToolReplayResult, ToolCost, ToolFeedback, ToolSources, ToolGraph:
		out, err := t.call(ctx, hubproto.RoutinesCall{Op: name, Body: jsvalue.Stringify(in, "")})
		if err != nil {
			return fail(err)
		}
		return pretty(out)
	case ToolCase:
		out, err := t.call(ctx, hubproto.RoutinesCall{Op: "dot_case", Body: jsvalue.Stringify(in, "")})
		if err != nil {
			return fail(err)
		}
		return pretty(out)
	case ToolWatch:
		if strings.TrimSpace(a.Text) == "" {
			return fail(fmt.Errorf("укажите фразу ожидания"))
		}
		raw, _ := json.Marshal(map[string]string{"text": a.Text})
		out, err := t.call(ctx, hubproto.RoutinesCall{Op: "watch_add", Body: raw})
		if err != nil {
			return fail(err)
		}
		return mcpserver.TextResult(fmt.Sprintf("Дот проверяет ожидание (%v). Итог появится в Повестке.", out["runId"]), false)
	case ToolList:
		out, err := t.call(ctx, hubproto.RoutinesCall{Op: "list"})
		if err != nil {
			return fail(err)
		}
		return pretty(out["routines"])
	case ToolCreate:
		raw, _ := json.Marshal(Body(a, nil, t.Chat))
		out, err := t.call(ctx, hubproto.RoutinesCall{Op: "create", Body: raw})
		if err != nil {
			return fail(err)
		}
		return mcpserver.TextResult(saved("made", out), false)
	case ToolUpdate:
		cur, err := t.call(ctx, hubproto.RoutinesCall{Op: "get", ID: a.ID})
		if err != nil {
			return fail(err)
		}
		r, _ := cur["routine"].(map[string]any)
		prev, _ := r["routine"].(map[string]any)
		if prev == nil {
			prev = map[string]any{}
		}
		raw, _ := json.Marshal(Body(a, prev, t.Chat))
		out, err := t.call(ctx, hubproto.RoutinesCall{Op: "update", ID: a.ID, Body: raw})
		if err != nil {
			return fail(err)
		}
		return mcpserver.TextResult(saved("saved", out), false)
	case ToolRun:
		if _, err := t.call(ctx, hubproto.RoutinesCall{Op: "run", ID: a.ID}); err != nil {
			return fail(err)
		}
		return mcpserver.TextResult("queued: the hub starts it on one of the person's machines within a minute", false)
	case ToolFire:
		body, _ := json.Marshal(map[string]string{"text": a.Text})
		if _, err := t.call(ctx, hubproto.RoutinesCall{Op: "fire", ID: a.ID, Body: body}); err != nil {
			return fail(err)
		}
		return mcpserver.TextResult("fired: the hub starts it with the text on one of the person's machines within a minute", false)
	case ToolRuns:
		out, err := t.call(ctx, hubproto.RoutinesCall{Op: "runs", ID: a.ID, Limit: 20})
		if err != nil {
			return fail(err)
		}
		return pretty(out["runs"])
	case ToolDelete:
		if _, err := t.call(ctx, hubproto.RoutinesCall{Op: "delete", ID: a.ID}); err != nil {
			return fail(err)
		}
		return mcpserver.TextResult("deleted", false)
	}
	return mcpserver.TextResult("unknown tool "+name, true)
}

func saved(what string, out map[string]any) string {
	r, _ := out["routine"].(map[string]any)
	line := fmt.Sprintf("%s: %v (id %v)", what, r["name"], r["id"])
	if next, ok := out["next"].([]any); ok && len(next) > 0 {
		line += fmt.Sprintf(", next start %v", next[0])
	}
	if !truthy(r["enabled"]) {
		line += ", paused"
	}
	if u, ok := out["url"].(string); ok && u != "" {
		line += "\npage: " + u
	}
	return line
}

func truthy(v any) bool { b, _ := v.(bool); return b }
