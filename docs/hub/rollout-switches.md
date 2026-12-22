# Rollout switches

A rollout switch turns a feature on or off for a **person on a machine** without a release (the wave that moves
the gateway's switches into the hub). It is finer than an organization's flag (`internal/hub/features`): the same feature
can be on for one person on one machine, for a person everywhere, for a machine, or for everyone.

## Table

`rollout_switches` (migration `0042`, additive only):

| column | meaning |
|---|---|
| `feature` | the name of the path or feature |
| `person_email` | a lower-case email, or `*` for anyone |
| `machine_id` | a machine id, or `*` for any |
| `enabled` | on or off |
| `note`, `updated_by`, `updated_at` | who and why (Unix ms) |

Primary key `(feature, person_email, machine_id)`.

## Which row decides

For a feature, a person and a machine, the rows that match are the exact pair and the `*` ones. The most specific wins:
the pair, then the person (`email, *`), then the machine (`*, id`), then `(*, *)`. **No row means off**, so a new feature
ships dark and is turned on pair by pair, then with one `(*, *)` row. The one exception is `switches.DefaultOn`: a feature
that needs nothing but the hub (today `automation-triggers`, `hub-design-home`, `connections-shared`, `providers-shared` and `mcp-shared`: each gives way to the old path whenever the hub has no answer) is on when no row speaks, and a row with `enabled = false`
turns it off for its scope. A row with `enabled = false` turns it off again for
its scope, whatever the wider rows say.

The [installation document](installation.md) may name the answer for when no row speaks, on or off, under `switches`. It
replaces the built-in answer of `DefaultOn` and loses to any row that matches.

## In code

`internal/hub/switches`: `Gate.On(ctx, feature, person, machine)`; `Store.ByPrefix(ctx, prefix, person, machine)` is the
sorted names after `prefix` of the features that are on (several variants of one thing, `<prefix><name>`); `Set`,
`Remove` and `List` change and read the rows. Answers are cached for 5 seconds (`switches.CacheTTL`): a change made by
this process is seen at once, one made by another replica within that time. A table that cannot be read means off.
`switches.Static` is a fixed gate for tests of other packages.

The instance's own domains and keys never belong in the rows or the code: they come from the configuration.

## Known switches

- `preview-slot-host`: preview slots on an origin of their own ([preview-slots.md](preview-slots.md)).
- `automation-triggers`: the schedule and the waiting of the automations and the routines ([automations.md](automations.md), [routines.md](routines.md)), per person (the owner's email). **On when no row speaks** (`switches.DefaultOn`); a `(*, *)` row with `enabled = false` turns it off for everyone.
- `prompt-launch`: a conversation started from outside with `HUB_LAUNCH_TOKEN`, per person and machine ([automations.md](automations.md)).
- `hub-board-events`: the hub takes the comment events of the boards this person's machines drew and hands the comments to the conversation ([docs.md](docs.md)); off by default, the events then go on to `HUB_BOARD_EVENTS_FORWARD_URL`.
- `hub-eval`: the hub's scheduler of the evaluation queues and starts the runs of this person's schedules ([eval.md](eval.md)); off by default.
- `hub-design-home`: Sinopia's home in one answer, `GET <platform>/design/home` from the machine, per person and machine. **On when no row speaks** (`switches.DefaultOn`); a row with `enabled = false` turns it off. Off: the hub answers 404 `home_off` and the page asks part by part, and the library only on a 30 s timer, so a project shared by another machine appears late; a runtime with no hub always serves it. On: the hub asks the machine and its store at once and gives the machine's answer when it comes within 800 ms, otherwise the store's copy of the library (`parts.storeLibrary`, `from: "store"`) so the page draws at once and puts the machine's library over it later; header `X-Harnessly-Home-From: machine|store|none`, 503 `home_unavailable` when neither has it. The same switch opens `GET <platform>/design/store-library/changes?since=<rev>`: a long poll (up to 25 s) that answers `{"rev"}` once the space's library in the store moves past `since`; the page reads the library again on it instead of every 5 s while an agent draws.
- `hub-search`: ⌘K from the hub's database, `GET <platform>/search?q=` ([search.md](search.md)), per person and machine. Off (default): the hub answers 404 `search_off` and the page asks the library of the machine, as before; a runtime with no hub always serves it.
- `hub-apps-catalog`: the apps' document types and their documents from the hub's database, `GET <platform>/apps/kinds` and `/apps/kinds/docs` ([search.md](search.md)), per person and machine. The types are read from the packages of the space's team in the store, the documents are the projects the person has a role in (machines closed to them, HRN-1411, leave theirs out) whose kind is an app's type. Off (default): the hub passes both to the machine, as before. The team's catalog (`/apps/team`, with the machine's checks and the person's mutes) stays the machine's. A runtime with no hub serves both itself.
- `hub-notices`: the person's notices, what they read or took away and their notification switches live in the hub's database, one set for all their machines and devices, with a stream that tells every device of a read ([notices.md](notices.md)), per person and machine. Off (default): the machine's own store answers, as it does without a hub.
- `hub-efficiency`: the «Эффективность» overview from the hub, `GET /api/orgs/{org}/efficiency/summary` and the routes next to it ([api.md](api.md)), per person. Off: those routes answer 404 and the screen asks the gateway.
- `fleet-stale`: while a machine does not answer, the hub shows what it last said of the lists the page reads (chats, agents, providers, apps), marked stale, instead of making the page wait. Per person and machine; no row means off. The hub never swaps the machine for another.
- `inbox-triage`: triage of Inbox items on the machine's model through the hub, `POST /api/platform/inbox/triage`, bearer `HUB_INBOX_TRIAGE_TOKEN` ([deploy.md](deploy.md)). Per person and machine; off: 503 `inbox_triage_off`.
- `hub-access`: hands the access of a pair's designs from the gateway to the hub ([design-access.md](design-access.md)).
- `hub-devices` lets agents reach the person's paired Mac with the desktop window closed ([devices.md](devices.md)).
  It is off by default. A signed-in person can enable their own row with
  `POST /api/me/switches/hub-devices` and `{"enabled":true}`. The hub records the change in the account's
  audit trail. While the switch is off, the device list and tool link are unavailable. A Mac tool can ask the
  person to enable devices from the requesting chat.
- `hub-stats`: the statistics screen reads the hub's `GET /api/me/stats` for everything, per person (the web asks `GET /api/me/switches`). Off (default): the screen reads the machine's own `/stats`; a runtime with no hub always counts for itself. The hub fills hours of the day, projects, task keys, interrupts, refusals and compactions from the session metrics and session facts (`session_facts`) the machines send.
- `hub-projects`: the sidebar «Проекты» reads the hub's registry `GET /api/me/projects`, per person (the web asks `GET /api/me/switches`; off: the endpoint answers 404 `projects_off`). The machines send the registry (`projects` event: a full list on connect, then create, rename, path change, delete) into `machine_projects`. The list holds the projects of the machines the person may open by the proxy's rule (`machaccess` with the owner's own-work rule): a machine closed to the person gives nothing; a machine that is not on keeps its projects, each with `asleep: true` and the label «машина спит». Off (default): the sidebar reads the runtime; a runtime with no hub always does.
- `connections-shared`: the person's machine keeps the list of their connections (Settings → Connections, no credentials) in the hub's safe as `sys/connections` of their folder, and takes from it the connections made or removed on their other machines (docs/connections.md). The person has a switch of their own for a machine, `sync.connections`. Per person and machine (the owner's email, the machine id). **On when no row speaks** (`switches.DefaultOn`); a row with `enabled = false` turns it off: the hub refuses that record (403 `safe_denied`) and each machine keeps its own list. For a runtime or an agent too old to say whose list it wants both records are off until a row turns this switch on: such a machine cannot tell what a previous owner left on it.
- `providers-shared`: the same for the person's API accounts (Settings → Providers), the record `sys/providers` of their folder: names, addresses, models and the names of the keys, no key ([store.md](store.md#api-accounts)). Per person and machine. **On when no row speaks** (`switches.DefaultOn`); a row with `enabled = false` turns it off: the hub refuses the record, Settings → Providers of that machine says so and its accounts stay as they are.
- `mcp-shared`: the same for the person's MCP services (Settings → Connections), the record `sys/mcp` of their folder: names, addresses and settings; the credentials are secrets of their own, but a key typed as a part of an address is in the record with it ([mcp-connections.md](../mcp-connections.md#on-every-machine-of-the-person)). The person's own switch for a machine is `sync.mcp`. Per person and machine. **On when no row speaks** (`switches.DefaultOn`), and only where `connections-shared` is on; a row with `enabled = false` turns it off: the hub refuses the record and each machine keeps its own list. The leases of sign-ins that are already shared go on.
- `connections-local-tools`: the person's machine publishes its own MCP servers and its trackers and wikis to the hub, keys left on it, so the agents of their other machines call them through the hub (docs/hub/sources.md «Подключения машины для других машин»). Per person and machine (the owner's email, the publishing machine id). Off (default): the hub refuses the publishing (403 `local_tools_off`), and nothing changes.
- `client-api`: the person connects their own apps (a launcher, a menu-bar counter) with a personal token and the apps read and write their chats through `/api/client/v1` ([client-api.md](client-api.md)); per person, machine `*`. Off: the consent page refuses and the tokens already given stop working.
- `tbot-join`: a machine of this person asks the hub for the join token of its Teleport identity, and the person approves it on the screen «Машины» ([tbot-join.md](tbot-join.md)); per person (the bot's owner) and machine. Off (default): the hub refuses the request with `off` and keeps nothing. Needs `HUB_TBOT_JOIN=on` too.

## API

Only an administrator of the installation (a switch belongs to the installation, not to an organization):

- `GET /api/admin/switches[?prefix=…]` → `{"switches": [{feature, person, machine, enabled, note, updatedBy, updatedAt}]}`
- `PUT /api/admin/switches` with `{feature, person?, machine?, enabled, note?}` → 204 (empty person or machine is `*`)
- `DELETE /api/admin/switches?feature=…&person=…&machine=…` → 204
