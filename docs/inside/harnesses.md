# What each agent CLI can do

harnessly runs three agent CLIs: Claude Code, Codex and Antigravity. They speak to the chat in different ways, so
the same button may take a different road, and a few things one CLI can do another cannot. This page says which.

## How the chat hears an agent

| | Claude Code | Codex | Codex with its app-server | Antigravity |
| --- | --- | --- | --- | --- |
| Turned on by | always | always | `RUNTIME_CODEX_APPSERVER=1`, Codex 0.147 or newer | `RUNTIME_ANTIGRAVITY_NATIVE=on` |
| Messages go in | typed in its terminal | typed in its terminal | JSON-RPC to the server | the Agent Client Protocol, through a bridge |
| The end of a turn | hooks and the transcript | hooks and the transcript | the server | the bridge |

## Questions with options

| | Claude Code | Codex | Codex with its app-server | Antigravity |
| --- | --- | --- | --- | --- |
| The card appears in the chat | yes | yes | yes | yes |
| One option | yes | yes | yes | yes |
| Several options | yes | no: its question tool has no such kind | no, the same | yes |
| Own words | yes, except beside previews | yes | yes | yes |
| A question with no options | no: its dialog has none | yes | yes | yes |

Codex's dialog is not Claude's: a digit picks an option and at once goes to the next question or sends the answers, and
own words are a note to its row «None of the above». The runtime therefore reads that dialog before every key
(`internal/screen/codex_question.go`, `internal/typist/codex_question.go`). When the question on the screen is not the
one on the card, or somebody is writing in its field, no key goes in: the card opens again and says to answer in the
terminal. «Chat about it» is Codex's Esc, which stops the turn, because Codex has no other way to leave a question.

Antigravity has no dialog: it ends its turn with the question, and the next message is the answer. The card therefore
sends its answer as a message, several questions as one line each, and a message written past the card answers it too.
The Agent Client Protocol also has forms for questions (`elicitation/create`); the bridge does not offer them, so
Antigravity always asks this way.

### How a question ends

A question is one card for all pages and devices: the runtime keeps it, takes the first answer and refuses a second
with «already answered». The other pages then close the card and say how it ended.

| What happened | What the person sees |
| --- | --- |
| Answered on another device | the card leaves with «You answered on another device» |
| Answered in the terminal | the card leaves with «The question was answered in the terminal»; the answer is in the feed |
| Nobody answered in time | the card leaves and says that the agent went on without an answer. Claude Code does this only with `askUserQuestionTimeout` on, Codex only for a question that does not block it |
| It came while no page was open | the card is there when the page opens: the runtime holds it, and the notifications tell of it |
| The runtime restarted while it stood | the card is read again from the transcript |
| The connection to Codex's app-server dropped | the card stays: Codex still asks in its terminal, and the answer is typed there |
| The agent did not take the answer | the choices and the words stay, with «Retry», or with «Open the terminal» when the terminal shows something else |

## Whether the chat agrees with the agent

The runtime keeps one state per chat (at work, waits for an answer, done, stopped) and corrects it by what the CLI
does, not by what the page last saw. A page that comes back asks for all of it again.

| | Claude Code | Codex | Codex with its app-server | Antigravity |
| --- | --- | --- | --- | --- |
| Where the state comes from | hooks, the transcript, the screen | hooks, the transcript, the screen | the server, then the same as Codex | the bridge and the transcript |
| The runtime restarted while the agent worked | read again from the transcript and the screen | the same | the same, until your next message connects the server again | read again when the bridge connects |
| The runtime restarted while a question stood | the chat waits for its answer | the same | the same, answered in Codex's dialog | the same, answered by the next message |
| The connection to the agent dropped | there is none to drop: the terminal is read | the same | messages are typed in the terminal, an open question stays | messages are typed in the bridge's terminal until it connects again |
| A message written over an open question | waits in the queue: nothing is typed into the dialog | the same | the same | is the answer, and closes the card |
| Answered or stopped in the terminal | seen in the transcript | the same | the same | the same |

After a restart Codex's server is not joined again at once: a second client would get the same questions the terminal
shows, and the terminal answers them already.

## A chat that changes its agent

Any of the three can take a chat over from any other, and give it back. The move is an automaton with a table of its own
(`internal/transfer`, every pair of phase and event is walked by its test); the chat's actor feeds it
(`internal/convo/seat.go`) and writes the phase down before it acts, so a restart goes on from the same row.

| Phase | What happens | What ends it |
| --- | --- | --- |
| waiting | the agent finishes: its turn, a question, a permission, background work, text in its terminal's field | it is at rest, «Now», or the ask is taken back |
| closing | it is stopped, and its part of the history is sealed as a leg: provider, session, the bytes from and to | it stopped; or it was at work after all, and the move waits again |
| starting | the record names the new agent, which starts with a first message that says where the conversation is | it came up; or it did not, and the record takes the old one back with the reason |

| How the new agent learns the conversation | What it gets | When |
| --- | --- | --- |
| Full context | a private JSONL file with every message, call and result of all the agents before it | by default |
| Link | the chat's id; it reads the chat with `read_conversation`, page by page (`older` → `before`), to its first message | chosen by the person, and by default when the agent's limit is used up |

Neither asks anything of the agent that is left, so a chat without tokens can always move. An agent the chat had before
is resumed on the session it left here and gets only what came after its last turn. The feed, the search and
`read_conversation` read the legs and the live transcript as one history, each turn with its own author. A new chat from
this one (a handoff or a fork) takes the same history; there a note by the agent or an excerpt can go instead.

## What went wrong, and the next step

The page names a problem only when the machine knows it; a cause it cannot tell is «the agent did not start», not a guess.

### An agent that does not start

| | Claude Code | Codex | Antigravity | What the chat offers |
| --- | --- | --- | --- | --- |
| Its program is not installed | yes | yes | yes | «Install», then the messages go on by themselves |
| It is not signed in | its sign-in screen in the terminal | its sign-in screen in the terminal | the machine's check before the start | the sign-in: in the terminal, by its command, or in Settings → Providers |
| It closed right after the start | yes | yes | yes | its terminal, which keeps the reason |
| It shows a screen harnessly does not know | yes | yes | no: the bridge draws its own terminal | «Open the terminal»; the screen's words stay there, they may hold account details |
| The machine is overloaded | yes | yes | yes | wait, then «Continue sending» |

### A turn that fails

Each CLI words the same trouble its own way. One reading turns the words into a kind, for every agent: the runtime's
`internal/agentproblem` and the page's `error-text.ts` go through the same table of texts
(`internal/agentproblem/testdata/errors.json`). A text nobody knows stays as it is, with no advice.

| | Claude Code | Codex | Antigravity | What the chat offers |
| --- | --- | --- | --- | --- |
| The sign-in expired | yes | yes | yes | a card that signs in right there; for Antigravity the command, because it signs in only by its own |
| The plan's limit | yes, with the reset time | yes, with the reset time | by its words; the reset only when they name it, its documentation has no such error | the chat waits and goes on after the reset, or by your press |
| The balance or the plan does not cover it | yes | yes | no: its words are not documented | what to top up; the chat is not held, no reset brings it back |
| No network | yes | yes | yes | check the network and the proxy, «Retry turn» |
| The proxy refuses (407, no tunnel) | yes | yes | yes | check the proxy's address and login, «Retry turn» |
| A shield or a corporate filter answers instead of the model | yes | yes | yes | check the VPN or ask the administrator, «Retry turn» |
| The model is overloaded or answers 5xx | yes | yes | yes | wait a minute, «Retry turn» |
| The conversation does not fit | yes | yes | yes | `/compact` or a new chat |
| The model is not there for the account | yes | yes | yes | choose another one |

### An agent that works, but not all of it

| | Claude Code | Codex | Antigravity | What the chat says |
| --- | --- | --- | --- | --- |
| A hook of yours failed | yes, once per hook in a turn | no: Codex does not write it down | no: it has no hooks | which hook, what it printed, and that the agent went on without it. harnessly's own hooks are left out: they catch up by themselves |
| A call to an MCP server failed | yes | yes | yes | the call's card, with the reason |
| An MCP server did not start | no: the terminal shows only a number, for a moment | no: neither the transcript nor, in new versions, the screen has it | no: it is not told | nothing; `/mcp` in the chat's terminal lists them. Asking the CLI from outside would start every server again |
| Its process is gone | yes | yes | yes | the turn ends with «the agent exited», and the next message starts it again |
| It hangs | no | no | no | nothing: a silent agent may be thinking or waiting for a long command, and from outside the two look the same. The time of the turn is on the screen, and «Stop» works |

### What the machine checks

Settings → General → «Machine check» names what keeps the agents from working, before a chat runs into it.

| | Claude Code | Codex | Antigravity | The next step |
| --- | --- | --- | --- | --- |
| No agent is installed | yes | yes | yes, when it is turned on | «Install» |
| No agent is signed in | yes | yes | yes, when it is turned on | the command, or Settings → Providers. One signed-out agent beside a signed-in one is no fault, and neither is a machine with a connection of your own |
| Older than the tested versions | yes | no: its screens are not kept by version | no: no screen is read | «Fix» puts the newest version in place |
| Newer than the tested versions | a quiet note, never an alarm | no, the same | no, the same | nothing, or update harnessly |
| Its update did not go in | yes | yes | no: harnessly does not update it | «Fix» |
| Its model does not answer from here | yes | yes | no: its address is not documented | network, proxy or filter, each with its own words |

The last row is looked at the way the agent goes: with the environment of the login shell, its env files and its
settings. It is skipped for an agent that goes to an address of your own, and for one that has answered in the last 15
minutes: an agent that works is never called cut off. `RUNTIME_AGENT_NETWORK_CHECK=off` turns it off.
