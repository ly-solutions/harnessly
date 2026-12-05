# Metis: two steps of a run

Every event Metis takes goes through two steps. The first is the sorting process: it reads and
decides. The second does the work on what the first created.

## Step 1: sorting (read everything, write nothing but a task)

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
- **Two writes are allowed:** a task in the tracker (`harnessly issue create`) and the run's report
  (`harnessly dot report`), with the feed text, importance (1–5 with why) and area (work or life).
- The sorting logic itself (what is noise, what is a case, what needs the person) is Roman's process, unchanged here.
- Own outgoing messages are a cause like any other: a question or a promise of the person's is linked to what Metis
  finds elsewhere (the reference is the РАМТ case: the answer was in two other chats).
- Telegram groups come without a filter: one look per thread per 30 minutes on haiku. Only service messages and bots
  are cut in code.

A machine without the `harnessly` command for the hook starts the step in the older restricted mode:
reading tools and the read-only hub only.

## Step 2: work (full environment, outward actions through a card)

A task the first step created (or the person's «Взять в работу») starts a visible full chat on the person's machine.
It may create and change files, run code and tools. Anything that reaches people outside (a message, a mail, a
comment, a meeting) goes through the confirmation card (`harnessly connector act`, a draft the person sends).

## Step 2: own request → routine or trigger

<!-- Section for the rule of watch requests (tab of the «Можно следить» card); kept by its owner. -->
