# Metis: two steps of a run

Every event Metis takes goes through sorting first and work second. The agents read the same
rules in the skill `metis` (agent-skills, `plugins/harnessly/skills/metis`), loaded by the runs of the feed.

- **Sorting** (`internal/hub/dot/stages.go`, haiku): a quick check of the fact; does it matter, who waits, can Metis
  help; importance 1–5 with a line of why; no deep search.
- **Work step** (sonnet): only for an event the sorting rated `WorkStepFloor` (4) or more. The same event again, with
  the whole environment, looking for context and links in other chats, the lakehouse, the CRM, the tracker and memory
  (the reference: an own question answered from two other chats). Its report rewrites the sorting's message: one event,
  one item; the sorting's text stays if the work step fails. A repeated problem folds into its message and gets no work
  step again.

Both run in the read step's environment below. A task either of them creates goes to the full chat further down.

## When the owner is already investigating

A high score can justify further work even when the owner should not be interrupted. For a recent incoming chat message,
the hub checks an explicit quiet verdict against a later message by the owner in the same source, connection, machine
and conversation. It ignores messages from agents, forwards and replies to other questions. A matching message can
justify a single quiet investigation. It cannot resolve the case. The hub processes memory updates first. A new
notification needs verified evidence beyond the original report or the owner's acknowledgement.

The owner's acknowledgement can arrive as a second event. If the owner-side worker explicitly chose quiet,
an importance of four or five alone must not echo the person's message back. Check the original conversation,
sender and timing in both directions. Keep memory from both reports, and let only the incoming event own the
investigation. An urgent report or an actual prepared action is still eligible for delivery.

On the work step and in these investigations, a distinctive project label, issue key or error signature can bring in
a recent lead from the owner's history. The search uses the same machine permissions as `dot chat-search --scope mine`.
The lookup narrows the indexed history to the previous six hours and matches visible assistant messages before ranking
conversations. This lets a reply remain discoverable when the owner repeats the error in a later question. The hub
removes its own worker conversations before it picks a lead. This lead cannot establish a fix or prove a deployment. Check the
relevant primary source and the actual outcome. Do not promise a follow-up that has not been persisted.

For a question the owner actually sent, keep the verified question in its own words. An answer check asks whether
the reply addresses all parts. A negative answer can close the question. A promise to check later leaves it open.

If work ends quietly after the owner has joined in, consume only the still-pending notification. Preserve the existing
case and any newer update. Urgent notices, failed investigations of a pending alert and messages the owner has not
answered keep their fallback delivery.

## Did a run check a source?

`harnessly --json dot filter-report --days 7` includes `readCoverage` for the current profile.
It groups recorded event outcomes by run, including quiet outcomes. Each row partitions `runs`
into `noReceipt`, `errorsOnly` and `ok` (at least one successful receipt). `anyError` includes
runs that later succeeded. The groups `connector`, `history`, `journal` and `search` count runs
with a successful connector read, chat history hit, event journal result or search of a known
place. They can overlap. `multiTool` requires two distinct successful tool names. `multiConnector`
requires two distinct successful connection IDs, possibly two accounts of one service.

The window uses outcome time. Receipts after the first recorded outcome in the window are excluded.
One query can yield many hits. A search with no hits, a read outside the registry or an existing
answer in the event can leave no receipt. Successful execution alone cannot establish that the agent
found the correct answer. An empty array means no outcomes were recorded. A missing field means the
diagnostic was unavailable. The report never returns source identifiers or text.

`readPaths` partitions the same outcomes by the recorded provider. `codex` is the standalone
read-only execution and `gpt` is the chat route. `unknown` includes runs without a provider
record. `toolActivity` is a positive tool-call count in the run's telemetry. Even a shell
command can produce one. `activityWithoutReceipt` counts that signal among runs with no
registered read. `messageErrors` and `searchErrors` show how often at least one such operation
failed, including runs where another read succeeded.

When an event has a read reference, belongs to a case or needs a work step, the dispatcher
prefers the tool-capable read-only GPT chat over isolated execution if both paths are in
the configured chain. Plain sorting without a reference or case keeps its old order. The
stand-alone process can still classify an event when no chat is available, but a probe
that requires a signed read cannot succeed there. Quota, holds, login and safety checks
continue to apply to every eligible machine.

## The read environment of both (read everything, write nothing but a task)

A run on someone else's words (a message, a mail, an alert, an event of a connection) starts as
`conversations.start.readonly` on the person's machine (`SafetyReadOnlyDraft`, `internal/hub/dot/worker.go`).

- **Reads with the whole environment.** The chat keeps the person's settings, plugins, skills, MCP servers, memory and
  web search (`claude.LaunchConfig.ReadGuardHook`). It finds the numbers itself: sales in the lakehouse, a task in the
  CRM, an error in PostHog, a deploy in Radar.
- **Writes nothing.** The PreToolUse hook `harnessly hook read-guard` (`internal/chatrole`, role `read`) allows a call
  that reads: reading tools, a shell line of looking commands, an MCP call whose tool reads (`mcpconn.ReadOnlyNamedCall`:
  `find_…`/`get_…`/`list_…`, a gateway's call of a read, SQL that is one `SELECT`). It refuses the rest, whatever the
  person's own allow rules say. Edit, Write and WebFetch are denied in the settings too, and `dontAsk` refuses what
  nothing allows. A hook that fails refuses the call.
  The line is read as a shell reads it (`shellline.go`: quotes, escapes, redirections, variables), so a quoted `|` or `;`
  is text and a hidden flag is seen. Help, `harnessly dot case list|get|focus|questions|missed` and git's reads
  (`git --no-pager log`, `git -C <folder> show`) go; a line that cannot be read, a variable that names a program
  (`PATH`, `GIT_EXTERNAL_DIFF`) and a flag that writes or runs (`git log --output`, `git grep -O`, `find -fls`,
  `rg --pre`, a second file of `uniq`) are refused (`look.go`). The same rules hold a chat whose plan is not approved.
- **Two writes are allowed:** a task in the tracker (`harnessly issue create`) and the run's report
  (`harnessly dot report`), with the feed text, importance (1–5 with why) and area (work or life).
- The sorting logic itself (what is noise, what is a case, what needs the person) is Roman's process, unchanged here.
- Own outgoing messages are a cause like any other: a question or a promise of the person's is linked to what Metis
  finds elsewhere (the reference is the РАМТ case: the answer was in two other chats).
- Telegram groups come without a filter: one look per thread per 30 minutes on haiku. Only service messages and bots
  are cut in code.

A machine without the `harnessly` command for the hook starts the step in the older restricted mode:
reading tools and the read-only hub only.

## A refused report

`harnessly dot report` answers with everything that is wrong at once (`internal/dotreport`): the field, what it must be
and a short example, one line each. What the command cannot read of its own flags goes to the machine's agent with the
report (`formProblems`) and comes back in the same list. A run has two corrections; the third submission is taken without
the parts that do not pass, so a finding is not lost for its form. An isolated execution (Codex) has one correction turn,
then its last report is submitted again for that. The line of the feed is one point of up to 280 characters with no
guesses («возможно», «похоже»), except in quoted words.

## What a run is told about the person's cases and the machine it is on

- The run of an event gets at most 8 active cases and alarms: those of the event, alarms within 48 hours, and what moved
  in the last three days. An answer to the person and other runs get up to 25, the most relevant first. The last line
  says how many were left out and names `harnessly dot case list` (`internal/hub/dot/watch_list.go`).
- An event from a connection that lives on another machine says so and names the kind of the connection, so the run looks
  for its own one instead of calling an id that is not there (`foreignConnection`, `own_event.go`).

## When the person's message gets no answer

A run of the person's message that failed for good, or ended without words, puts a line under that message: why, and to
write again (`internal/hub/dot/reply_failure.go`). While no machine is ready or its login is gone the hub tries again by
itself, up to three times within a day, and the line says that Metis will answer. The raw error stays in the run's record.

## The feed on the page

- The header counts the connections Metis hears from: enabled polls and live triggers that sent an event in the last 30
  days, each connection once (`watched` in `GET /api/dot/state`). After two lost requests it says that there is no
  connection and the feed shown is the last one.
- The action of a report becomes a button (`next_step`): it opens the source by its https link, or a thread of the card.
  The text keeps the action too, for Telegram; the page shows it once. A draft has its own «Отправить».
- A card shows «Работа» or «Жизнь» and its source by name with the time.
- «Сегодня тихо» stands only when today has no message, alert or calendar item and the whole feed is loaded.
- «Сейчас важно» (`harnessly dot case focus`, and the alerts beside the feed) leaves out a case whose deadline passed
  more than a week ago with no change since, and shows a thing once; `more` says how many wait beyond the 7 lines.

## A created task: full chat, outward actions through a card

A task the first step created (or the person's «Взять в работу») starts a visible full chat on the person's machine.
It may create and change files, run code and tools. Anything that reaches people outside (a message, a mail, a
comment, a meeting) goes through the confirmation card (`harnessly connector act`, a draft the person sends).

## Step 2: own request → routine or trigger

A wish the person writes as their own item of the «Можно следить» card (block «Своё»), or as a message to Metis, is a
request to Metis, never the recipe of one connection. The card sends it as the person's message under the card
(`internal/hub/dot/watch_selection.go`, `customWatchRules`), a `user_reply` run answers it, and Metis decides:

- **A schedule, a digest, a report, a reminder** → a routine (`routine_create`), times in Moscow. Two times one cron
  cannot say (Monday 19:00 and Friday 09:00) are two routines with one brief. The brief is for an agent that does not
  see the chat and names every system the answer needs (the lakehouse, PostHog, Grafana, the CRM, the tracker, the
  logs); Metis does not check the connections first, the routine's agent opens them.
- **An event to wait for** → `trigger_add` (a preset or a draft) or `watch_add`. The lakehouse holds data, not events:
  only a routine reads it, never a trigger.
- **Unclear which, or the main thing is missing** (when, what) → one short question in the thread, nothing made.
- **Already watched** (the run's context lists the polls, triggers and routines) → «уже слежу», nothing second.

The answer is one or two lines: what was made, when it fires in words, where the result goes. When the run made
routines, the hub adds a button «Изменить расписание» for each, opening `/routines/<id>`. The card's offers are
de-duplicated by service (one service through several connections is checked once) and leave out what already watches
it, whoever made it. Scenarios: `evals/agent/metis-own-item-*.yaml` (digest, event, vague, multisystem, personal,
already).
