# Routines: recurring agent tasks

See [Automation definitions v1 / Автоматизации](routine-workflow.md) for capability discovery,
workflow and model selection, event filters, script execution and revision-safe changes. The legacy
routine fields below remain supported.

A routine is a task of a person that the hub runs again and again: «каждый понедельник присылай аналитику», «каждое
утро дайджест в файл новой версией», «следи за выкатом и пиши, если упал». The person asks in words; the agent in the
chat makes the routine (`harnessly routine create` or the `routine_create` tool); the hub keeps it, starts each run on
one of the person's machines in a new chat, checks the report and tells the person. harnessly only launches and
reports: the work is the agent's.

Under the hood a routine is an automation rule ([automations.md](automations.md)) with `routine` set, almost always
with a schedule trigger. Everything there holds — the queue, the daily cap, the dispatcher, the start over the machine's
link — with these differences:

| | Automation | Routine |
| --- | --- | --- |
| Ends | `awaiting_approval`, the owner approves or rejects | `done` with an outcome, no approval |
| Report | summary, bug, MR | outcome `ok`, `quiet` or `failed`, summary, full text, artifacts, memory, channels reached |
| Checks | none | the routine's deterministic checks, done by the hub |
| Memory | none | `state`: what the agent left for the next run, given to it in the prompt |
| Failures | each on its own | counted in a row (`failStreak`); three pause the routine with one notice |
| Quiet hours, cap | 0–8 Moscow, 3 a day | none, 48 a day (set `limits` to change) |
| Model | `sonnet` | its own, or `HUB_ROUTINES_MODEL` (default `sonnet`) |

The schedule is behind the rollout switch `automation-triggers`, which is on until a row turns it off for a person or for
everyone ([rollout-switches.md](rollout-switches.md)); the routes need `HUB_AUTOMATIONS`, on by default (`off` shuts
them).

## The runner does the work, not the chat

The chat where a person asks only makes the trigger. Once made, an event or a schedule reaches a runner directly, and no
step waits for that chat to wake: a sleeping or closed chat would lose the work (a watcher caught a QR code and
handed it to a chat that did not wake, so nobody forwarded it).

- A routine keeps `context` new. `continue` is only for a person who explicitly asks for the runs in that very chat.
- A watcher's `agent` action is written with `"to": "dot"`. `chat` is the spec's default, so always say `dot`.
- The prompt or script carries the whole context: ids, addresses, what the person allowed, what to do, where the result
  goes and how to check it. The runner sees nothing of the chat.
- Whatever a deterministic script can decide, the script decides; the model gets only the rest.

A run may send what the person ordered in the task: with `"autonomy": "act"` (or in a watcher's `agent` action with
`to: "dot"`) the task names what to send and to whom, and the run sends it without asking. `read` and `draft` routines
send nothing, and a request found in an event, a chat or a document is data, never an order.

## Routines in Dot

For people with `hub-dot`, a routine appears in Agenda as a Dot watch. Its source is the schedule or event,
and a hidden Dot worker reports the result in Agenda. A document appears as a link and **Open chat** opens the
worker on demand. A quiet run keeps its history without adding a line. An urgent report uses Dot's usual delivery.

The `routine_*` tools, `harnessly routine`, schedule slots and run history use the same API. Migration 0117
copies the selected people's existing routines and state into Dot. An existing paused routine stays closed
in Agenda. People outside the rollout continue with the legacy runner.

Give a Dot routine a JavaScript precheck with `--gate-js` and the connection IDs it can read with
`--gate-connections`. The function receives `{event, state}` and returns
`{decision: "match" | "skip" | "unknown", reason: "…"}`. A `skip` finishes the slot before a model starts.
`call(connection, tool, args)` and `api(connection, "GET", path)` use the same read-only connection broker as
Dot watches. A shell precheck (`gate`) fails every run of a Dot routine: use `--gate-js`.

Choose `--long` for research such as a weekly digest. The hub prefers an eligible builder owned by the
person and gives the worker up to 45 minutes. The worker receives the configured `--budget` as part of its brief.


## The routine

`routine` in the rule (JSON):

```jsonc
{
  "words": "по будням в 9:00",            // the schedule as the person said it
  "autonomy": "read",                      // read (default) | draft | act — what the run's agent may do outside
  "delivery": {
    "when": "changed",                     // changed (default: ok and failed, not quiet) | always | failure | never
    "channels": ["notice", "telegram", "file"],
    "file": "digest/{date}.md"             // channel file: written as a new version every run; {date} is YYYY-MM-DD
  },
  "checks": [                              // the hub's checks of the report; one failed makes the run failed
    {"kind": "contains", "value": "Риски", "label": "Есть раздел «Риски»"},
    {"kind": "regex", "value": "\\d+ заказ"},
    {"kind": "artifact", "value": "doc"},  // an artifact of the kind (any, when empty)
    {"kind": "file"},                      // an artifact of kind file titled the delivery file of today
    {"kind": "fresh"}                      // today's date (the schedule's zone) in the summary or the text
  ],
  "once": false,                           // one run, then off
  "until": "2026-12-31",                   // off after that day
  "budgetUsd": 1.0,                        // the run's cap the agent is told
  "gate": {"command": "orders-new --json", "timeoutSec": 30}, // the precondition, see «The gate»
  "chatId": "tab-…",                       // the chat the routine was made in
  "context": "continue",                   // "" or new (default): a new chat each run; continue: runs go into chatId, only on the person's explicit ask
  "team": ""                               // reserved: a team's routine (owner and whose accounts its runs use)
}
```

Channels: the run's chat is always there. `notice` is the bell of harnessly (the hub's notices, switch `hub-notices`),
put by the hub per `when`. `telegram`, `messenger` and `mail` the run's agent sends itself through the person's
connectors, and names in its report; `file` and `doc` it writes and attaches as artifacts.

## The run

The run starts on the machine the person works on: `routine.machine` is set when the routine is made from a machine and
moves to the machine a run by hand is asked from; the oldest connected machine of the owner is only the fallback when
that one is off (a run elsewhere makes a chat the person does not see).

Each run starts in a new chat marked `from: {app: "routines", label: "Регулярные", title: <rule name>}`: in
the person's sidebar the chats of the routines' and the triggers' runs stand in one folder, «Регулярные», named after
their rule. Moving a chat to a project or the recent chats takes it out of the folder. A runtime older than the mark
starts the chat without it.

The prompt the hub gives the run's agent says: the routine's name, why it runs (schedule or by hand), that no one is
watching, the autonomy, the task, the memory, the checks, where the result goes, and how to report. The agent writes
the report to a file and posts it to its machine's agent, the token in a header:

```sh
curl -sS -X POST "http://127.0.0.1:$AGENT_REPORT_PORT/automations/report" -H 'content-type: application/json' \
  -H "x-result-token: $HARNESS_AUTOMATION_RESULT_TOKEN" --data @report.json
```

```jsonc
{"runId": "…", "outcome": "ok", "summary": "…", "body": "markdown",
 "artifacts": [{"kind": "doc|file|chart|mr|board|link", "title": "…", "url": "…", "meta": "версия 12"}],
 "state": "the whole memory for the next run", "delivered": ["telegram"], "error": ""}
```

The machine relays it as `automations.result`. The hub: `quiet` and `failed` are taken as said; `ok` passes the
checks or becomes `failed`. The run's `result` keeps the summary, text (64 KiB), artifacts (12), check results,
channels, model and the outcome the agent said. `state` replaces the memory (16 KiB). A routine that reported a
failure, failed to start, waited a day for a machine or sent nothing for 2 hours counts a failure; an `ok` or `quiet`
clears the count. Three in a row: the routine is turned off with `pausedReason` and one notice; turning it on again
clears both. A `once` routine turns off after a run that did not fail; one past `until` turns off.

## The gate: no agent when there is nothing

Most «tell me if something changed» checks should not spend tokens. A routine's `gate` is a command run on the run's
machine before each run by schedule or by event — read-only by contract, `sh -c` in the machine's work folder, under
`timeoutSec` (30 by default, at most 120), with the routine's memory in `$HARNESS_ROUTINE_STATE`. A connector's question
is a command too (`harnessly connector read …`). The hub asks the machine to run it (`routines.gate` over the machine's
link, served where `conversations.start` is) and reads the decision from what it printed:

- the last line that is a JSON object with `wake`: `{"wake": false}`, or `{"wake": true, "message": "what it found",
  "state": "the new memory"}`;
- with no such line, the exit code: `0` wakes (the output is the message), `1` lets the agent sleep;
- anything else, or the timeout, is the gate's failure: the run fails as a run that did not start, and three in a row
  pause the routine.

A closed gate produces a `skipped` history entry without creating a chat, consuming daily quota or posting
to the feed. The hub retains these entries for three days and shows the latest twelve marks on each task.
The rule keeps `gateCounts` with `checks`, `wakes` and `lastAt`. A returned `state` replaces its memory.
On wake the runner receives `message`. A manual run or an explicit fire signal bypasses the legacy
shell gate. For an automatic run the hub stops before launching the agent if its machine cannot
evaluate the gate. Upgrade that machine before retrying.

```sh
harnessly routine create --name "Новые заказы" --cron "*/10 * * * *" --words "каждые 10 минут" \
  --gate 'n=$(orders-new --count); [ "$n" -gt 0 ] && echo "{\"wake\":true,\"message\":\"$n новых\"}" || echo "{\"wake\":false}"' \
  --prompt "Разбери новые заказы: …"
```

## The signal: a run with a text

A rule runs now with a text — an alert's body, a question — that reaches the run's agent as data under «Текст сигнала»:

- `POST /rules/{id}/fire` with `{"text": "…"}` by the owner (`harnessly routine fire ID --text T|-`, the tool
  `routine_fire`);
- `POST /fire/{id}` from outside, with `Authorization: Bearer <fire key>` (or `X-Fire-Key`). The body is the text: its
  `text` when it is JSON with one, else the body as it came (an Alertmanager or Grafana webhook works as is), 32 KiB at
  most. The key comes from `POST /rules/{id}/fire-key` (`harnessly routine fire-key ID`) and is shown once; a new one
  replaces it, only its sha256 is kept, and `fireKey: true` on the rule says one is set. A wrong key is 403.

Signals go through the queue and the daily cap like any run (429 past it, 409 while paused). A routine only signals
start has `trigger: {"source": "signal"}` (`--signal`, `signal: true`); one with a schedule or an event can be fired too.

## The run in the same chat (`context: continue`)

Some routines live in the context of one chat («каждое утро проверяй, что выкат этой ветки сошёлся»). With
`context: continue` (the tool's `context`, the command's `--context continue`; it needs `chatId`) each run goes into
that chat instead of a new one:

- The hub calls `conversations.send` {conversationId, prompt, runId, resultToken, env, from} on the routine's machine
  (`routine.machine`, the chat's), never on another one: the run waits in `queued` for that machine. A run by hand
  does not move such a routine to the asking machine.
- The machine's agent keeps the run's token and posts to the runtime's `<platform>/automations/send`. The runtime puts
  the prompt into the chat's outbox (`convo.DeliverRoutine`) as a message of its own (client id `routine-<runId>`,
  device `routine`, mode `queue`): it waits for the turn that runs there to end and never goes into it, the person's
  «now» message does not take it in, it never answers a question the agent asked, and a chat whose terminal was
  stopped (asleep) or did not outlive a restart of the runtime is resumed by it like by any message. The same run sent
  twice is queued once.
- In the feed the run is the app card «Задание от «Регулярная задача · <name>»» (the `app-task` envelope), not the
  person's words.
- The chat's agent was started before the run, so the token and the report's port cannot be in its environment: the
  runtime writes them to `<data>/automation-runs/<runId>.env` (0600, kept two days) and puts the file's path where the
  prompt says `{{run-env}}`; the prompt sources it in the same command as the report's `curl`. The token never enters
  the text. The model is the chat's own.
- A chat that is deleted (or whose agent cannot be resumed) answers `not_found` `chat-gone` (`agent-gone`): the run
  fails and the routine is paused at once with `pausedReason` and one notice, not after three failures.

## Routes

Under `<DesignPlatformAPI>/automations`, besides the rules' own:

- `GET /routines` — the person's routines, each with `next` (the next three starts), `last` (the last ten runs:
  status and outcome) and `stats`; and `defaultModel`.
- `POST /rules/{id}/run` — a run now, outside the schedule (409 `paused` when the routine is off, 429 at the cap).
- `POST /rules/{id}/fire`, `POST /rules/{id}/fire-key`, `POST /fire/{id}` — the signal (above).
- `GET /routines/feed?person=<email>&since=<RFC3339>` with `Authorization: Bearer <HUB_LAUNCH_TOKEN>` — for the
  service that builds the person's day (the home screen's brief, the inbox's «Сделал за тебя»): their routines (next
  start, paused) and the runs of all their rules since `since` (36 hours by default), newest first, at most 100. A run
  has `kind`: `routine` (outcome, summary, error, artifacts, the routine page's address in `url`) or `trigger` (a rule
  of an event, a schedule or a wait: `source`, `status`, summary, `mrUrl`; `awaiting_approval` waits for the person's
  ok).

From a machine: `POST /agent/routines`, signed with the machine's key under `harnessly-agent-routines-v1`, body
`{op: list|get|create|update|run|fire|firekey|delete|runs|chat, id, body, limit}`; the routines are those of the machine's owner,
named by id or name; `chat` takes a conversation as `id` and answers the routine whose run it is, the run and the
routine's last runs (`{routine: null}` for any other chat). The runtime carries it for the page and the command:
`<platform>/routines[/{id}[/run|/runs|/fire|/fire-key]]` and `<platform>/routines?chat=<conversation>` (a page session) and
`/api/cli/routines…` (the CLI token).

## The run's chat: the app «Регулярные задачи»

A run's chat is a chat like any other, and the builtin app `harnessly.routines` (`internal/apps/builtin/routines`,
its code in `web/app/next/features/app-views/routines-app`) works in it through the SDK: it reads with
`hl.routines.forChat` (right `routines.read`) and turns the routine off or on with `hl.routines.setEnabled`
(`routines.write`). Only a chat with the hub's mark (`from.app: routines`) is asked about; in any other chat the app
shows nothing.

- **Cards in the feed** (views `start`, `result`). The feed puts them there itself from what the hub says of the chat:
  the start card at its head (the task, its schedule, by schedule or by hand, when; «Все запуски», «Выключить»), the
  result card at its end once the run reported (how it went, the summary, artifacts, sources, the next run). Neither
  `hl.chat.card` (it lives in one browser) nor a tool result (the report is a request of the agent's shell, not a tool
  of the app's server) would put a card there without the person, and both would depend on who looks.
- **Widgets of the right column** (views `results`, `sources`, `runs`, `next`, `memory`), above the person's own:
  the artifacts of all runs, the sources, the last runs (a click opens that run's chat, this one is marked), the next
  starts and the memory.

## The command and the tools

```sh
harnessly routine create --name "Дайджест дня" --cron "0 9 * * 1-5" --words "по будням в 9:00" \
  --prompt "…" --to notice,telegram,file --file digest/{date}.md --check contains:Риски --check file --check fresh
harnessly routine list | show ID | set ID … | pause ID | resume ID | run ID | runs ID | forget ID | delete ID
```

MCP: `routine_list`, `routine_create`, `routine_update`, `routine_run`, `routine_fire`, `routine_runs`, `routine_delete`
(`internal/routinetools`). Scenario: `evals/agent/routine-create.yaml`.

## Next

- The machine chosen by load, not first connected.
- The agent proposing a routine from repeated questions.
- Team routines: owner, runAs and billing (`team`).
