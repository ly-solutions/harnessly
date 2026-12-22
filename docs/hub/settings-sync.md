# The settings of harnessly on all your machines

A setting of harnessly that you change on one machine changes on your other machines too. A new machine has your
settings as soon as the hub knows it is yours. It works by itself on a machine of a hub: the settings are no secrets, so
the hub needs no safe for them, and it has no switch of its own.

Each setting goes by itself with the time you chose it, and of two changes of one setting the later wins. What you never
chose is not sent, so it replaces nothing. A change made while the hub is away waits on the machine and goes later, with
the time it was made.

## Which settings

| Setting | Where it is kept on a machine | Follows you |
| --- | --- | --- |
| `runtime.idleStop`, `runtime.limitContinue`, `runtime.restartContinue`, `runtime.autoTitles`, `runtime.nextPrompt` | `<data>/v2/runtime-settings.json` | yes |
| `runtime.delegation.maxChildren`, `.anyChat`, `.delivery`, `.answers` | the same file | yes; see «What lets agents do more» |
| `runtime.confirmConnectorActions` (`confirmConnectorActions` of `/api/v2/runtime-settings`; in no list yet) | the same file | yes; the same |
| `runtime.delegation.subagents` | `<data>/v2/subagent-default.json` | yes |
| `background.*`: the model of each background task, with its effort | `<data>/v2/background-tasks.json`, and `runtime-settings.json` for the summaries | yes |
| `telemetry` | `<data>/telemetry.json` | yes; the environment's «off» has the last word |
| `sync.profile`, `sync.providers`, `sync.connections`, `sync.mcp`, `sync.memory`, `sync.settings` | files of `<data>/v2` | no: each says whether this very machine takes part |
| `safe.place` | `<data>/v2/safe-place` | no: it says [where this very machine keeps its safe](../safe.md#moving-a-machine-to-the-hubs-safe) |
| `providers` | `<data>/v2/ext-providers` | by [its own sync](store.md#api-accounts), with the keys in the safe |
| `environment.providers` | the hub | it is the team's |
| language, look, keys, voice, notifications and the rest of `/api/v2/me/settings` | the hub, per person | they were always yours on every machine |

These are not in the list of settings and stay on their machine: which speech model runs there (it depends on the hardware)
and a speech server of your own with its key; `policy.toml`; the `RUNTIME_*` and `AGENT_*` variables, paths and ports;
the machine's keys and tokens. The sign-ins of Claude never go to another machine, by this path or any other, and a value
with the token of a Claude subscription in it is not sent.

## Only on this machine

Settings says under a setting for which machines it holds, and `harnessly settings list` and `get` say it in the line
«holds for». Under a setting you can:

- **Keep on this machine only**: the value stays here, whatever you choose elsewhere, and goes nowhere;
- **Use on all my machines**: the value of this machine becomes your choice for all;
- **Take the value of my other machines**: the exception ends.

An agent has no way to do any of the three.

A value also stays on its machine without your word, and the line says why, when:

- somebody else than the machine's owner changed it on the page there;
- an agent of the Settings chat changed it. Whoever can write in that chat may have asked for it, a guest too, so no such
  change goes further by itself;
- it needs your own word and did not come with it («What lets agents do more» below).

This lasts until your next choice. When you change the setting on any machine of yours, the new value comes here too, and so
does a choice of yours that this machine had not heard of yet. Your own change on this machine's page goes to all machines
as usual. Only what you kept «on this machine only» stays whatever you choose. A guest cannot keep a value that way.

Settings → Machines, «Settings of harnessly», shows the last sync, what is only here, and the switch for the whole machine
(`sync.settings`). An operator sets the switch with `RUNTIME_SETTINGS_SYNC=on` or `off`, and then it cannot be changed on the
page. A machine with the switch off keeps the settings it has.

## What another machine cannot take

A choice may name what another machine does not have: an account that is not there, an agent that is not installed, a
value only a later version knows. That machine then runs on the default and says so, your choice stays as it is for the
others, and it comes into force as soon as the machine can take it. A model that stops working on a machine that runs on
it already is not switched behind your back.

When an account is removed on a machine, its tasks go over to the default account of the same provider there, and to the
default model when there is none. That is this machine's replacement, not your choice: the line under the setting says so,
nothing is sent, and the machines that still have the account go on with it. If you want the replacement everywhere, press
«Use on all my machines». When the account comes back, so does your choice.

The machine's own word is stronger than your choice. For `telemetry` it is `HARNESSLY_TELEMETRY`, `RUNTIME_TELEMETRY` and
`DO_NOT_TRACK`; the line then names the variable. The other settings above have no variable, and the
[installation document](installation.md) locks none of them.

## What lets agents do more

Three values let agents do more, or ask you less, than the default: `runtime.delegation.anyChat` = `on`,
`runtime.delegation.answers` = `parent`, and `confirmConnectorActions` = `off`. They follow you too. Keeping them apart
would leave the opposite danger: you tighten a setting on one machine, believe it holds, and the others stay loose. So
tightening reaches all your machines like any change, also a machine where something else than your word loosened it, and
loosening goes to all only on your own clear word:

- it was changed on a page signed in as the machine's owner, or that owner said yes to an agent's card, which says that it
  changes on all machines. A page session that names nobody, a guest of the machine, and an agent of the Settings chat,
  which changes settings at once, loosen that machine alone, and only until your next choice;
- a loose value from before the upgrade, or one set while the machine's switch was off, stays where it is until you press
  «Use on all my machines» or choose the setting anew;
- the hub takes a change only from a machine whose keys its owner accepted, signed with those keys, and only for that
  owner. Each kept change is a line `settings.write` in the space's journal, with the setting and the machine, without the
  value. On the machine a change that came is in «What changed», with the machine it was made on.

`telemetry` = `on` is held to the same rule: once you switched the reports off, only your own word switches them on again
on all machines.

What this does not protect from: a program that runs on your machine under your account can do what you can, a page session
included. A machine you do not trust that far should have `RUNTIME_SETTINGS_SYNC=off` or be another person's in the hub.

## A machine that changed hands

The hub alone says whose a machine is. When it has another owner, the machine drops everything the one before chose, also
what was kept «only on this machine» and what had not been sent, and takes the new owner's settings; what the new owner
does not have goes back to the default. What the new owner changed on their own signed-in page before the machine heard of
the hand-over is their choice, with the time they made it. A loosening from before the machine was theirs stays on that
machine alone. A request says whose settings it means, and the hub refuses one meant for the
owner before (409 `person_changed`), so nothing goes from one to the other in either direction. Until the new owner accepts the
machine in the hub, neither reads nor writes anything, and the machine works with the settings it has.

A machine that changed hands before this version came to it: only what was changed after that moment counts as the new
owner's. The rest stays on the machine and is not sent, and a loose value among it goes back to the default.

## Another hub

A machine that goes to another hub, or whose hub was made anew, keeps its settings when you sign in there with the same
address: the machine tells the new hub your choices with the time you made them, and what is «only on this machine» stays
so. Another address is another person for it, as after a hand-over.

A hub that came back from an earlier copy is told the later choices again by the machines that know them.

## Versions and links

| Hub | Machine | What happens |
| --- | --- | --- |
| before this version | this version | each machine keeps its settings, as before; the page says that the hub is older. Changes wait and go once the hub is upgraded |
| this version | before this version | as before. What is changed there meanwhile is sent when the machine is upgraded, with its time in the journal |
| any | in no hub | each machine keeps its settings |
| this version | has no owner in the hub, or the owner left its space | the machine keeps its settings, the page says so, and it asks again every ten minutes |

A machine linked by its own cluster (`AGENT_HUB_OBSERVE_FILE`) takes no part unless its operator sets `AGENT_HUB_SETTINGS=on`
for the agent. The agent's kill switch stops this with everything else of the hub.

## How it works

The machine's agent sends `POST /agent/settings`, signed with the machine's key over the body under
`harnessly-agent-settings-v1`. The body holds the changes the hub has not confirmed, and the answer holds everything the
person has. The runtime asks at its start, after a change, when somebody opens Settings and every two minutes; a hub that is
away is asked again from five seconds on. The hub keeps a row per setting (`person_machine_settings`), at most 300 a
person and 16 KiB each, takes a setting it does not know (a later machine may), and never takes a time later than its own
clock. The machine's part is `<data>/v2/settings-sync.json`.
