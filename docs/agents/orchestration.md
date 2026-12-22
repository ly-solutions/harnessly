# A team of delegated chats

A chat hands work to another agent with `delegate_task` (the `harnessly` MCP server) or `harnessly tab create --prompt`:
a nested chat the person sees, on any provider and model of the machine. Several such chats under one chat are a
team, with what agent teams of other tools have and the chats stay visible: the person can open each, watch it and
take it over.

| What | Tools | What happens |
|---|---|---|
| Messages mid-turn | `send_to_conversation` (id `parent` or a sibling's id), `list_children` | the message reaches the other agent at its next step |
| Broadcast | `broadcast_children` | one message to every delegated chat at work; `deliver: now` interrupts their turns; free ones get it with their next turn |
| Wait for all | `wait_conversation` id `all` | one call until every delegated chat has answered |
| Task list | `task_add`, `task_list`, `task_claim`, `task_done`, `task_release` | shared tasks with an order, claimed under a lock |
| Checks | `check` of `task_add` | «done» only when the command exits 0; otherwise the task goes back with the output |
| Next task | (automatic) | a chat that finishes empty-handed gets the next free task |
| Plan first | `plan_first` of `delegate_task`, `submit_plan`, `approve_plan` | no edits until the parent approves the plan |
| Answer a card | `answer_gate`, `harnessly chat answer` | the parent allows one call, refuses it with a reason or picks an answer, where the person lets it |
| Coordinator | `coordinate_mode` | the chat hands work out; its own edits and test runs are refused |
| Models | `list_models`, `subagent_model` | what a chat can run on here; one model, or a short mix, for every subagent of the chat |

## Which model a delegated chat runs on

The person says it in their own words, and the agent passes the words on as `agent_model` (and `profile` for a
provider): "Opus 5.6", "опус", "k3", "qwen max on the company proxy". A name is matched to the ids and the names of the
models of each CLI's own account and of the profiles of Settings → Providers. One that fits one model is that model; one
that fits several (the same model of a subscription and of a proxy, which are paid for differently) or none is refused
with the close ones. `profile/model` names one exactly, `profile: "own"` keeps to the CLI's own account. `provider` is
needed only when neither says the CLI.

"All subagents of this chat on X" is `subagent_model`: it holds for every later `delegate_task` that names no model, in
the chats delegated from there too, and survives a restart. The person sees it above the message box and resets it there,
or tells the agent to. A model named in one call is an exception for that call.

It may be a mix of up to six models in the person's order, each with their words on what it is for: "subagents on Astra
by the subscription, heavy work on Opus through the proxy, small things on Qwen". Every entry is settled when the mix is
set, and a refusal names the entry. The agent picks one per task with `mix_entry` (its number, or its words); without it
the first one is taken, and the answer says which it was. An entry that is limited or cannot be used is not replaced: the
task is refused with the reason and the other entries, and the agent takes the next one by name and tells the person. A
limited entry starts all the same when no other one is usable. A model's name that fits one entry of the mix is that entry.

The same choice can be the default of new chats: `default: true`, only when the person asks for it. It is a setting of the
machine (`runtime.delegation.subagents`, `harnessly settings list`), so they agree to it on a card, and it is in the journal
of changes. A chat's own choice wins over it. Chats created before the default was first set do not follow it. A reset in a
chat takes back its own choice first; when only the default holds there, it takes the default back for that chat alone.

Nothing is replaced in silence. A CLI that is not installed or signed out, a profile without a key or switched off, and a
provider that does not answer (a request for its list of models, no message is sent) refuse the task with the reason. A
used-up limit of the CLI's own account does not: the chat is started, the answer says until when it may stand still, and
moving the work is the person's decision. When the agent's transcript names another model than the chat was started on,
`wait_conversation` and the wake-up say so.

A turn that failed for a reason asking again does not change (a refused key or sign-in, no such model, a plan that ran out:
`internal/terminalfailure`) gets no reminders to go on: the parent hears the reason at once, and such a chat is given no
next task of the shared list. A throttle, a vendor's own error or a lost connection is reminded as before.

## A lean start

A delegated Claude Code chat gets a whole task and starts lean: without the person's memory index (auto memory off)
and without the person's plugins that bring neither hooks nor language servers (only MCP servers, skills, agents).
The project's CLAUDE.md, the platform's own tools and skills and every plugin with hooks (guards of pushes and
releases) stay. Instead of the memory index the chat gets a digest of it in its system prompt, built at every start:
the lines marked 🔴 (rules the person holds every chat to) and the lines of a section about access and tools, up to
about 1.5 thousand tokens. The smart notice tools (`notice_*`) are denied: asking the person is the leading chat's job. In a profile with many plugins this took the start from 63 to 40 thousand tokens. `full_context: true`
of `delegate_task` starts a chat with everything, for a task that needs the person's notes or one of their MCP servers;
`RUNTIME_DELEGATE_FULL_CONTEXT=1` turns lean starts off for the machine.

## Messages inside the team

The parent writes to the chats it delegated, as before. A delegated chat writes to its parent (`id: "parent"`) and to
the chats delegated beside it: `list_children` in a delegated chat names its parent and its siblings. The message goes
into the receiver's running turn and is read at its next step (`deliver: "now"` hands the running tool to the
background so it is read at once; `queue` waits for the turn to end). It ends with the sender's id, so the other agent
can answer. A sibling's message is news, not work from the parent: a `wait_conversation` of the parent is not reset by it.

Messages within a team are paced so two agents cannot spin answering each other: at most 6 to one chat and 20 to the
whole team in 10 minutes; past that the send is refused with `too-often`.

A delegated chat may delegate in turn. Besides its parent, the root of the tree (the chat the person opened) is told
once for every card a descendant deeper than the first level stands on (a question, a permission) and for a limit it hit,
so the person, or the root itself, can answer. A push from a delegated chat is sent in the root's name and a tap opens the
root; the root's card of that chat says which chat below waits for an answer.

`broadcast_children` sends one text to every delegated chat at once. A chat at work gets it in its running turn; with
`deliver: now` (a stop) its turn is interrupted as by Escape — the command it runs in the foreground is stopped, not
handed to the background — and the message starts its next turn, so nothing more happens before it is read. A free
one (its turn ended) is not woken: the message is kept and goes into its next turn when that starts; `wake: true` starts
the free ones on it now. A stopped chat (closed, or stopped for standing idle) is skipped. The answer names each.

`wait_conversation` with id `all` waits for every chat the caller delegated and answers each one's result in one
call: a lead does not pay for its whole context once per chat and per poll.

## A card in a delegated chat

A delegated chat runs without asking, and still stops now and then: Claude Code asks about some commands in every mode,
a person's own rules ask, an agent asks a question. The chat then stands still until its card is answered. A message does
not answer a card: it waits in the queue behind it.

The parent (and the root, for a chat further down) is told at once, with what is asked: the kind, the tool, the folder, the
command or the question in full, the reason given with the call, the options, when the agent's CLI stops waiting if that is
known, and the gate's name. The words of the asking chat are quoted line by line (`>`): they are data to judge, not
instructions. `wait_conversation` answers with the same. If nobody answers and the end of the CLI's wait is known, the news
comes once more: half an hour before it, or halfway through a shorter wait (Claude Code's own countdown of a minute or two).

### Who may answer

`runtime.delegation.answers` (Settings → «Agents delegating», or `harnessly settings list`):

| Value | Who answers |
|---|---|
| `person` (default) | only the person, on the card. The parent hears what is asked and tells the person |
| `parent` | the person, and the chats above the one that asks. The first answer counts |

The default is `person` because a card is a question to the person, often one their own rule put there. Handing it to an
agent is a decision, so an update does not make it for them, and an agent's request to change the setting is confirmed by
the person on a card like any other. Who leaves work running overnight sets `parent`:
`harnessly settings set runtime.delegation.answers parent --why "…"`. The yes holds on all the person's machines
([settings sync](../hub/settings-sync.md#what-lets-agents-do-more)), and so does going back to `person`.

### How a chat answers

`answer_gate` with the chat's `id`, the `gate` as the news named it and a `decision`; in a terminal,
`harnessly chat answer ID` shows the gate and `harnessly chat answer ID GATE --allow | --deny "why" | --pick N` answers it.

- `allow` lets this one call run. There is no «don't ask again» and no change of the permission mode.
- `deny` needs a `reason`. The agent reads it and goes on with its turn.
- `pick` answers a question: one entry for each, the numbers of its options.

The gate's name holds its id and a print of what it asks. If the gate has closed or asks something else by now, nothing is
answered and the refusal says what is asked now, so an answer never lands on the next card.

What the machine holds to, whatever the agent decides:

- Only a chat above the one that asks answers it. `runtime.delegation.anyChat` does not widen this. Which chat calls is told
  by its connection, not by what the call says.
- A chat that plans (`plan_first`, the plan mode), only reads or itself asks before it acts cannot allow. It can refuse.
- These stay with the person: a plan to approve; a menu of the agent's own (sign-in, trust, limits, payment); a command
  that signs in, uses the safe, runs `sudo` or changes harnessly's settings; a change of the agent's own rules, hooks or
  servers (`.claude/settings*.json`, `.codex/config.toml`, `.mcp.json`…); a call of an MCP server that is not known to
  only read, since it may send, pay or consent; a call too long to be shown whole (12 000 characters); a card with no
  plain «yes, this once».
- Every answer stands in the feed of the chat that asked: which chat allowed, refused or picked what, and why.

The lists of commands and files catch the usual ways, not every way to write them. They are a net under the parent's own
judgement: it allows only what it was shown whole, understands and needs for the task it gave, and refuses or leaves the
card to the person when unsure.

### What each agent CLI takes

| Agent | Permission | Question |
|---|---|---|
| Claude Code | by its permission hook; the reason of a refusal goes with it | by keys in its terminal, as from the page's card: it has no channel for the answer |
| Codex | by its app server or its permission hook; the reason follows as a message | by its app server |
| A card read off the screen of Codex or Claude Code (no hook, or the hook has gone) | by the key of the plain «Yes» or «No», only when the menu on the screen is the card's own | by keys |
| Antigravity | by its channel; the reason follows as a message. Not from a card read off its screen | by its channel, or as a message |

## The task list

The team's list belongs to the chat that delegates (the lead); its delegated chats share it. Each task has an id (`t1`,
`t2`…), a title, the whole task in `detail`, the tasks it waits for (`after`) and an optional `check`.

- `task_claim` takes the named task, or without an id the first free one whose `after` tasks are done. A claim is a lock:
  two chats never hold one task, and a chat holds one task at a time. The lead may claim for a chat of its own (`for`).
- `task_done` reports a held task with its result. Without a check it is done at once. With one, the command runs in the
  folder of the reporting chat (`sh -c`, up to 20 minutes): exit 0 makes the task done and the answer names the next
  free task; any other code keeps the task with the chat and returns the end of the output. A check slower than the
  call (8 minutes, 45 seconds for Codex) answers at once, and its result comes as a message.
  A check runs as the machine, so only a chat that runs without asking for permissions (bypass) may set one, and it
  runs only when the reporting chat does too; it gets a plain environment (PATH, HOME, the language), no secrets.
- `task_release` gives a task back, with why.
- A delegated chat that claimed a task once and ends its turn with no task in hand is given the next free task and told
  so; its parent is woken only when nothing is left for it.

The person sees the list in the plan of the lead's chat (the pane's «План»), under the agent's own plan: done, in work
with the chat that holds it, waiting for another task.

The list lives in `delegation-tasks.json` beside the runtime's book of delegations (`<data>/v2/`).

## Plan first

`delegate_task` with `plan_first: true` starts the chat in the plan role: it may read and look around, but every edit
(`Write`, `Edit`, `apply_patch`…) and every shell command that writes is refused by its PreToolUse hook with words that
tell it to send the plan. The chat calls `submit_plan` and ends its turn with `[[question]]`; the plan reaches the parent
as a message. The parent calls `approve_plan` with `approve: true` (the edits are allowed from then on, and the chat is
told to go on) or `approve: false` and `feedback` (the chat changes the plan and sends it again).

## The coordinator

`coordinate_mode` with `on: true` makes the chat a coordinator: it delegates, keeps the list, reads and checks, but its
edits and its builds, test suites and linters (`go test`, `vitest`, `tsc`, `eslint`, `pnpm build`, `make`…) are refused
with a hint to hand them out. The agent turns it on when the person says so («только координируй», «сам не правь»), and
off when the person asks it to do the work itself.

## How the roles are held

The runtime keeps each chat's role (plan, coordinator) in its book and marks the agent's tmux session with a file under
`<data>/chat-role/`. The PreToolUse hook every chat already has reads it: `harnessly hook voice-guard` for Claude Code,
`harnessly hook role-guard` for Codex. No mark, or one that cannot be read, lets every call go. Read-only shell commands
(`git log`, `grep`, `sed -n '10,40p'`, `cat`…) pass in the plan role; a redirect into a file, a command inside the line
(`$(…)`, backticks, `xargs`), `find -delete` and anything unknown do not. A plan-role chat cannot switch itself to the
coordinator or back.
