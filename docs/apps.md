# Apps

An app is a package you write once and turn on where you work: in a chat, a pane tab, a full screen of its own or a
Sinopia document. A plugin is an app without views. This page is the reference; to learn it step by step, with diagrams and
examples, read [the guide](build-apps/README.md) (`harnessly app docs` on a machine). The format is a Claude Code plugin plus one
manifest of ours:

```text
acme-cashback/
  harnessly/app.json          # the manifest: required
  harnessly/loading.svg       # optional loading artwork, up to 16 KiB
  harnessly/icon.png          # optional app icon (PNG, up to 128 × 128 pixels and 16 KiB)
  .claude-plugin/plugin.json  # written by the install from app.json
  instructions.md             # always in the agent's context while the app is on: keep it short
  skills/<name>/SKILL.md      # read by the agent on demand
  commands/*.md               # slash commands
  .mcp.json                   # MCP servers: remote (url); a trusted app may run local ones (command)
  ui/                         # views: static files
```

## Commands

```sh
harnessly app docs                                      # the guide, built into the binary
harnessly app new acme.cashback --template pane-chat   # templates: chat, pane-chat
harnessly app validate ./cashback --strict              # every problem names its field; --strict fails on warnings
harnessly app dev ./cashback                            # install the folder itself while you write it
harnessly app install ./cashback                        # install a copy: later edits do not reach it
harnessly app list
harnessly app enable acme.cashback                      # in the chat this tab runs; disable turns it off
harnessly app remove acme.cashback
harnessly app publish ./cashback --channel beta         # versions, channels, the team, links, evals: see "Sharing"
harnessly app eval ./cashback
```

Installed apps live in `<data>/apps`: the list in `installed.json`, the copies in `packages/<id>/<version>`. A dev
install points at your folder and is never deleted by `remove`.

## Manifest

| Field | Required | Meaning |
| --- | --- | --- |
| `id` | yes | `<publisher>.<name>`, lower case latin letters, digits and `-`; never changes |
| `name`, `description` | yes | What people see |
| `version` | yes | `1.2.0`; a published version never changes |
| `harnessly` | yes | Host versions it works with (apps came in 0.16.36): `>=0.16.36`, `>=0.17`, `^0.17`, `>=0.17 <1`, `0.16 \|\| >=0.18` |
| `trust` | yes | `declarative` (no outbound `network` for views), `sandboxed` (adds `network` and a framed `https://` view), `trusted` (adds local processes; installed by hand). A view's scripts run on every tier |
| `targets` | yes | `chat`, `pane`, `app`, `sinopia.<kind>`, `sinopia.*` |
| `activation` | no | `on`: `document` turns the app on in the documents of its kinds; `always` turns it on in every new Claude chat of the machine (an app the person installed, not a team's); `command:/x` turns it on in a Claude chat when a message starts with `/x` (one app per command, the agent's own commands such as `/clear` are refused). `manual` is checked and turns nothing on; `view` and `template` are refused: not supported yet. `openView`: the view `harnessly open app:<id>` shows |
| `permissions` | yes | `chat.prompt`, `chat.read`, `chat.card`, `agents.read`, `pane.open`, `storage`, `storage.space.write`, `files.read:<mask>`, `files.write:<mask>`, `secrets:<name>`, `sinopia.read\|write\|comment\|kind`, `notify`, `tools.page`, `context.publish`, `connections.read`, `connections.act`. `ai`, `users.read` and `sinopia.export` are refused: not supported yet. Every right and the methods it opens: [reference](apps/reference.md) |
| `network` | no | `connect`, `resources`, `frames`: host names; `*` needs `reason` |
| `secrets` | no | `{name, description, optional}`; each needs the permission `secrets:<name>`. The person puts the value into the machine's safe from «О приложении», off the chat, under `app/<id>/<name>`. It reaches nobody but the app's MCP servers: the runtime's MCP proxy writes it in place of `${secret:<name>}` in a remote server's `headers` on each call (no file holds it), and a launch writes it in `env` of a local server of a `trusted` app (a folder only that chat's wall opens, removed when the agent is gone). A view, the agent, the host tools and the safe's list never get it. A new value is read at the next launch: no reinstall. An app with a required secret that has no value is «ждёт секрет» (shown in «О приложении»); its chat starts, without the servers that need it |
| `connections` | no | The person's connections (Settings → Connections) the views read with `hl.connections`: `[{id \| category, access, reason}]`, up to 16. `id` is a catalog entry (`yandex-tracker`), `category` a group of the catalog (`mail`, `tasks`, `calendar`, `docs`, `code`, …) and stands for each connection of the person's in it. `access` is `read` (the default: tools the server marks read-only, GET requests) or `all` (also changes, each after the person's yes; needs `connections.act`). `reason` is one line of up to 200 characters for the person's card. Needs `connections.read`. See [The person's connections](#the-persons-connections-hlconnections) |
| `settings` | no | JSON Schema of an object (`properties` of `string`, `number`, `integer`, `boolean`, with `title`, `description`, `enum`, `default`, `minimum`, `maximum`, `required`). The host draws a form from it in «О приложении» and checks the values against it. They are kept in the `install` storage under `_settings` (a view cannot write that key); a view reads them with `hl.settings.get()`, the agent with the host tool `settings_get` |
| `kind` | no | `ui`, `runtime` or `tool`: what the package is (see Extensions). Worked out from the contents when absent; when written it must agree with them |
| `data` | no | `{version, migrations}`: the version of the app's own data and a JSON Patch file for each earlier version (`"1": "migrations/1-to-2.json"`) |
| `agent` | no | `instructions` and `tools` (`allow`, `deny`, `confirm`) act. `mcp` is what a Sinopia `tool` must name. `skills` is checked against the files (all of `skills/` loads anyway). `context` items with `mode: on-activation` are called on `SessionStart` and `UserPromptSubmit` and reach the agent when the answer changes (`on-demand` is checked, not used); `validators` (`id`, `on` PostToolUse|Stop, `match`, `run`, `maxRetries`) run a package script after a tool call or at Stop and block with its remark on exit code 2, up to `maxRetries`; `exclusive` is checked, not used yet; `flow` is refused: not supported yet |
| `views` | no | `{id, title, entry, targets}` (`height` is refused: a card sizes itself with `hl.resize`): `entry` is a file of the package or an `https://` address listed in `network.frames`; a remote entry may declare `{object}`, filled from `app:<id>/<view>/<object>` |
| `icon`, `when`, `storage`, `backend` | no | Refused with «not supported yet»: the host reads them and does nothing. A server is `.mcp.json`; a view keeps its data with `hl.storage` |
| `chat` | no | `commands` (`/name`, a file `commands/name.md`), `cards` (views with the chat target) |

A target with nothing of the app in it is an error, and so is a contribution to a target the app does not list.

## In a chat

`harnessly app enable <id>` (or the chat's app list) turns an app on in a Claude Code or a Codex chat.

An app turned on while the chat's agent runs reaches it live when it needs nothing a launch alone gives:
every Claude Code chat has the `harnessly-app` server from its start, quiet (no tools, no words) while no app is on;
when one turns on, the server tells the client over its GET stream (`notifications/tools/list_changed`) and the agent's
next turn has the app's tools, and its instructions and skill files from the live hook (`harnessly hook app-context
--live` on UserPromptSubmit). Its slash commands come with the next start. An app that needs a launch (rules for the
agent's tools, agent hooks, validators, context on activation, its own MCP servers, plugin parts such as `hooks/`), or
any app where the deployment requires the wall (`RUNTIME_APPS_REQUIRE_WALL`) and the agent started without it, and
turning off an app the agent started with: an agent at rest is stopped at once and the next message brings it back
with the apps; an agent at work keeps what it had until its terminal stops, and the app's tools refuse with the reason
meanwhile. A Codex chat always takes apps at its next start. A launch with apps gets:

- the package as a Claude Code plugin (`--plugin-dir`): its skills, commands and `.mcp.json` servers;
- the instructions files of all its apps in the system prompt, under `# Apps on in this chat` (at most 16 KB each; the chat's budget for all of them is 48 KB, about 12k tokens: an app that goes past it is still turned on, with a warning);
- a snapshot of the apps' tool rules (`<data>/apps/launch/policy-*.json`) and the chat's own settings plus the
  `harnessly hook app-guard --policy <snapshot>` PreToolUse hook, which decides each tool call by it, locally.

**Turning apps on and off.** In the page: «+» of the field → «Приложение» lists the installed apps that work in a chat and
are not on yet, and a pick turns the app on; the apps that are on stand as a quiet row of names over the field (a name
opens the app as the main thing, the small cross turns it off). The page sends the whole list with the
`conversation.apps` command and shows the change only when the machine has taken it. From a tab, `harnessly app enable`
keeps working, but `harnessly app disable` in a chat that has apps is refused (`409 use-page`): taking an app away from
a chat is the person's, with the page's switch. «Приложения» of the sidebar lists the apps that are on in the person's
chats (each opens in the chat it was last on in) and the way to all the installed ones (`/apps`).

An app gets a chat only where it is on. The runtime refuses to issue a view session for a chat whose `apps` lack the
app (`403 not-on`), so the view has no chat area, and the page does not pass the chat to an app that is off there
(`chat.read`, `chat.card` and `chat.prompt` answer `permission_denied`). On the app's own page in such a chat the
«…» menu offers «Включить в этом чате».

**Safe mode.** The switch in the header of `/apps` (or `POST /apps/safe-mode {"on": true}` from the page) writes
`<data>/apps/safe-mode`: from then on a chat starts without its apps, except the organization's pinned ones, and the
list shows those apps as `disabled` with the reason `safe`. Chats already running keep what they had until their agent
restarts. An app that is on in a chat but no longer installed is dropped from the launch the same way, so such a chat
starts instead of failing.

## Views

A view is a page of the package (`views[].entry`, a file under `ui/` or its own folder) that the person sees in a pane
tab or as a card in the chat. The runtime shows it in a sandboxed frame on an origin of its own (a preview slot), never
the page's. The preview tools see the view's own file loads (`preview_network`) and its console (`preview_console`), not its bridge calls. Only the entry, its folder and `ui/`
are served; nothing else of the package is.

- **Open one** with `harnessly open app:<id>` or `harnessly open app:<id>/<view>` (the app's first pane view when none
  is named). The tab is the `app` kind of the pane; an installed app adds no kind of its own.
- **Security policy.** The frame is sandboxed without `allow-same-origin` (and without `allow-top-navigation`), and the
  view's CSP carries `sandbox allow-scripts allow-forms`, so a view's origin is opaque: it cannot read another app's
  view or any storage of the page, and `localStorage` and cookies are not there. Keep state with `hl.storage`. Its files
  load only under the token of a session the runtime issued for that mount (`/<token>/<app>/…`), on a Host that is
  the loopback server's own. Its CSP comes from `network`: scripts are files of the
  package (no inline scripts, no eval), `connect-src` is `'none'` unless `network.connect` lists addresses, images,
  fonts and media take `network.resources`, nested frames `network.frames`.
- **Theme.** The host passes `--t-*` tokens and the language at the handshake and when they change; the SDK applies
  them to `:root` with `<html data-theme>`, `color-scheme` and `lang`, and has no stylesheet of its own: give defaults. The
  tokens are `--t-bg`, `--t-surface`, `--t-surface-hover`, `--t-text`, `--t-text-secondary`, `--t-text-muted`, `--t-border`,
  `--t-border-strong`, `--t-accent`, `--t-danger`, `--t-success`. A view works in the light and the dark theme and from 360 px wide.

### `@harnessly/app-sdk`

One dependency-free file the runtime serves to every view at `/__hl/app-sdk.js` as a classic script (the same code as an ES module is at `/__hl/app-sdk.mjs` and in the package `@harnessly/app-sdk`, for a bundler: it is not on npm, its source is `internal/apps/sdk` of [the repository](https://github.com/ly-solutions/harnessly); `scripts/app-sdk-package.sh` builds it into `dist/app-sdk-npm`, install it from that folder). Types: `/__hl/app-sdk.d.ts`:

```html
<script src="/__hl/app-sdk.js"></script>           <!-- a classic script: window.harnessly -->
<script>
  harnessly.connect({ protocol: 2 }).then(async (hl) => {  // rejects with host_unavailable outside Harnessly; protocol 2: a refused call answers a Refusal
  hl.context                                        // app, target, view, theme, locale, chat, user, readOnly, data (a card)
  await hl.chat.send('Make a draft')
  await hl.storage.install.set('last', { id: 7 })
  })
</script>
```

| Call | Permission | What it does |
| --- | --- | --- |
| `hl.on(event, fn)` | none | `context`, `theme`, `selection`, `data` (a chat widget's), `storage` (`{scope, key}`, no value: a key of the app's storage was written or deleted by the agent, another view or this one, told within a second from the runtime's stream `GET <platform>/apps/events`; only to views of that app that hold `storage`, and an area of a chat or document only to the views of that chat or document) and `visibility` (`{visible}`: the view was hidden or shown) and `connections` (the person's connections changed: an agreement given or taken back, a sign-in, a turn on or off; only to views that hold `connections.read`). `tool-result`, `tool-input` are not sent by the page yet |
| `hl.chat.send(text)` | `chat.prompt` | A message to the agent of this chat; the chat always shows the app's real name before it, on one line |
| `hl.chat.read({last})` | `chat.read` | The latest messages of the chat |
| `hl.chat.card(view, data)` | `chat.card` | A card of the app in the feed |
| `hl.pane.open(target)` | `pane.open` | Opens `app:<id>[/<view>[/<object>]]`, or `chat:<id>` of a conversation the page holds — this machine's or another machine's of the person (also needs `agents.read`); where the app is the main thing also `object:<slug>` and `share:<slug>` (the share dialog of a board or a document); anything else is `invalid_params` |
| `hl.agents.list()` | `agents.read` | Conversations of the person on this machine: `{id, title, status: working\|waiting\|free, provider, machine}`, no text; the page answers from the list it already holds, and tells the `agents` event when it changes |
| `hl.tools.call('server.tool', args)` | none | A tool of the app's own remote MCP server (`.mcp.json`), called by the machine: `https://` on a public address, or an internal host the deployment lists (`RUNTIME_APPS_INTERNAL_HOSTS`, `RUNTIME_APPS_CA_FILE`), 30 s, 4 MB. A `command` server is `policy_blocked`, a header with `${` is not sent. Answers the raw MCP result, `isError` included |
| `hl.connections.list()` | `connections.read` | What the manifest's `connections` names, each as the person has it: `{id, slug, name, kind: mcp\|local\|api, category, status, declared, access, reason}`; `status` is `ready`, `needs_consent`, `not_connected`, `needs_signin`, `off` or `unavailable`. Never a key, an address or a header |
| `hl.connections.tools(conn)` | `connections.read` | The tools of an MCP connection: `{name, description, inputSchema, readOnly}` |
| `hl.connections.call(conn, tool, args)` | `connections.read` | Calls a tool with the person's own sign-in; the raw MCP result. A read-only tool runs at once; any other asks the person first |
| `hl.connections.api(conn, {method, path, query, body})` | `connections.read` | A request to an API connection with the person's keys: `{status, ok, contentType, body}`, a JSON answer parsed. GET reads; the rest asks the person first |
| `hl.connections.request(conn, {access})` | `connections.read` | Asks the person to agree to a connection for this app (the host's card): `{granted, access}` |
| `hl.routines.forChat(chatId)` | `routines.read` | The routine whose run a chat is (the view's own chat when `chatId` is left out): `{routine, run, runs}` — the routine with its schedule (`routine.words`, `trigger.schedule.cron`), next starts and memory (`state`), this run, and its last runs newest first, each with `result: {summary, artifacts, sources}`. `{routine: null}` for a chat that is no run of the person's routine |
| `hl.routines.get(id)`, `hl.routines.runs(id, {limit})` | `routines.read` | One routine of the person; its runs newest first (20 by default, 100 at most) |
| `hl.routines.setEnabled(id, on)` | `routines.write` | Turns a routine on or off; nothing else of it changes. `hl.has('routines.read')` and `hl.has('routines.write')` say what the app may do here |
| `hl.storage.<scope>.get/getVersioned/set/delete/keys` | `storage` | Scopes `install`, `user`, `chat`, `space`, `doc`; writing `space` needs `storage.space.write`. Every key has a version (a counter that goes up with each write or delete; 0 for a key never written or kept before versions). `getVersioned` answers `{value, version}`; `set(key, value, {ifVersion})` writes only if the key is at that version, else rejects with `conflict` (`error.version` is the current one) and writes nothing; a write past the area's limit is `quota_exceeded` |
| `hl.flow.*`, `hl.data.*` | none | Removed (they were never connected): a call rejects with `invalid_params` |
| `hl.ui.toast/confirm`, `hl.notify(text)` | `notify` for the last | A notice, a question, a message to the person |
| `hl.resize(height)` | none | The height of a card (sent by itself for cards) |

**Addresses are relative.** A view's frame has an opaque origin and is served with its session in the path, so module scripts, `fetch`
of its own files and fonts load (host 0.16.198 and later) as long as every address is relative to the page; one from the root
(`/assets/app.js`) leaves the session out and comes back 401 (`validate` warns). Load the SDK with `<script src="/__hl/app-sdk.js">` or,
for a bundler, import `@harnessly/app-sdk` (the same code and its types).

A refusal is a `HarnesslyError` with a `code`: `permission_denied`, `not_in_target`, `policy_blocked`, `network_denied`,
`rate_limited` (60 calls a second), `host_unavailable`, `invalid_params`.

The wire is MCP Apps: JSON-RPC 2.0 over `postMessage` (`ui/initialize`, `tools/call`, `ui/message`,
`ui/notifications/*`) with the host's own methods under `harnessly/`. The host hears only the frame's window on the
frame's origin, and checks each call against `permissions` and `targets`; the runtime checks storage and tool calls once
more.

The bridge belongs to the document the view server served. The server writes the session's nonce into each page
(`<meta name="hl-nonce">`) and, right after it, `<script src="/__hl/bridge-shim.js">`, before any script of the view. The
shim sends `ui/initialize` with the nonce; only a document that presents it is answered, and the answer carries one end
of a `MessageChannel`. From then on the host accepts calls only on its end and ignores the frame's window altogether, so
a document that replaced the view cannot slip a call in before the host hears its `load`; the host also drops the bridge,
closing the port, on every `load` of the frame after the first. The shim replaces `window.parent` with a stand-in whose
`postMessage` sends on the port and re-dispatches the port's messages as `message` events on `window` (the host's origin,
the stand-in as `source`), and answers the view's own `ui/initialize` from the host's reply. So a standard MCP Apps view
(`App` from `@modelcontextprotocol/ext-apps`, or hand-written `window.parent.postMessage`) works unchanged, and so does
the SDK, which knows nothing of nonce or port. The host context is MCP Apps' (`theme` is `light` or `dark`,
`styles.variables` the tokens, `locale`, `displayMode`); the whole of ours is under `hostContext.harnessly`, which is
what `hl.context` is. A view session lives an hour unused (twelve at the most); a mounted view renews it every ten minutes through
`POST <platform>/apps/session/renew`, which changes nothing but the end. A view at the app's own address (`views[].entry` an `https://` address listed in `network.frames`)
is not served by the host, so it has no nonce; only the navigation rule holds for it. Views may post their forms to
themselves (`form-action 'self'`) and nowhere else.

### Storage

On a machine of its own, per app, under `<data>/apps/storage/<id>/<scope>/`. Under a hub only `install` stays there:
`user`, `space`, `chat` and `doc` (a guest link's area too) are in the space's `apps` collection of the hub's store, at
`storage/<id>/<scope>/<name>.json` (`internal/appstore`; a chat's area is `<person>.<chat>`, a document's goes as its design project), the same on every machine of the space and there with the
machines off. The user and chat areas are named by the person (the hub's store session names them), and only that person's
machines see it. When the runtime first links to the hub it moves its local areas there: every key the store's area
has never had goes in, a key both have keeps the store's value, nothing on the disk is deleted, and
`<data>/apps/storage/.moved-to-hub.json` records per area what happened (`moved`, `same`, `skipped` for a user area
when the hub names nobody, `failed` with the error, tried again at the next start). Another machine's write reaches the
views as a change of the key, as a write on this machine does. An area of scope `chat` is the chat the view is mounted in (the
runtime reads it from the view's session, a call cannot name another); `doc` is refused until a view is bound to a
document. Limits: `install` 5 MB, `user` 1 MB, `chat` 256 KB per chat and 20 MB over all chats, `space` 10 MB, `doc` 100
KB per document and 20 MB in all (under a hub, all of the space's chats and documents). A write past a limit is refused whole, with the code `quota_exceeded`.

Each key has a version, kept beside its value in the area's file under the reserved key `__hl_versions` (a key cannot have that name): a counter that goes up with every
write or delete and never repeats, 0 for a key never written or kept before versions. `get` answers the value and its version; a `set` with `ifVersion` is made only if the key is
at that version, else it is refused with `conflict` and the current version, and nothing changes. A `set` without it works as it did. The agent's `data_get`/`data_set` and the
view's `hl.storage` are the same contract. The error codes of the bridge are written out in `internal/apps/bridge.go`, `web/app/next/features/app-views/bridge.ts` and
`internal/apps/sdk/app-sdk.d.ts`; `TestBridgeCodesAreTheSameInGoPageAndSDK` keeps them equal.

### Cards in the chat

A tool of the app's own MCP server names a view of the app and the data to draw it with:

```json
{"_meta":{"ui":{"resourceUri":"ui://acme.cashback/card"}},"data":{"percent":5}}
```

The feed draws the app's view `card` (a view with the `chat` target) under that tool step, through the same bridge; the data is `hl.context.data`. The whole answer may
run up to 64 KB. A card the agent shows or changes on its own is a widget (`harnessly widget`, tools `widget_show` and `widget_render`). "Open in the pane" opens the app's pane view. Only a tool of the app's own server may name the app's view.

### The app as the main thing

`/apps/<id>?chat=<conv>` shows the app's `app`-target view on the whole page and the chat it works in beside it (the
address is the machine page's: on a hub it is `/m/<machine>/apps/<id>`, and the hub's own `/apps/<id>` leads to the
person's machine). An app that waits for the person's consent shows there what it waits for, and where the person
agrees, instead of its view. The
chat stands in one of three places, chosen with the switch in the page's head and kept for the viewer: a column at the
left, a window over the app (moved by its head, grown by its corner), or only its field at the foot with the agent's last
line over it. The pane's «во всю ширину» on an app tab opens this page; its back arrow returns to the chat. Without
`?chat=` the app stands alone. A view for this target is declared with `targets: ["app"]` (alongside `pane`, if the
same page serves both). The page's «…» has «О приложении» (the rights, targets and version), «Отладка» for a dev install
and «Отключить в этом чате».

### A view on the app's own server (remote)

A view's `entry` can be an `https://` address of the app's own server instead of a file of the package; its host must be
in `network.frames`. The page frames it directly, on that server's own origin (so its own sign-in, cookies and storage
work), never on the page's. It gets the same bridge as a package view: the host issues a session the page holds (the view
never sees it), hands the view a nonce in the address's fragment (`#hl-nonce=…`, which never reaches the server), and
answers only that origin and that frame. The view serves the SDK itself: `harnessly app sdk ./public/hl` writes
`bridge-shim.js` (load it first in the page: it reads and removes the nonce and makes the handshake) and `app-sdk.js`.
The frame is shown at once, as a site: the page does not wait for the machine's session (a bridge call that needs it
waits for it instead), and the view counts as up when its page has loaded, with or without a handshake. So a remote view
should read its own data from its own server and move between its own screens by itself (the History API keeps the
bridge), and use the bridge for what only the host has: the theme, the chat, a tool call that signs the person in.
A pane view can declare `objectLinks`, for example `["https://boards.example.org/b/{object}"]`.
A matching chat link offers a native **Open in pane** action for the installed, available app, without
activating its agent integration or running the view until opened. The original link remains available in
the browser; the app receives only the object ID, not the link's query or fragment. Only the last path
segment may vary, and two different apps claiming the same address do not choose a winner automatically.

An entry may declare `{object}`. Opening `app:<id>/<view>/<object>` replaces it with the validated object (letters, digits,
`.`/`_`/`-`, at most 128 characters); a missing or unsafe object refuses the frame. This keeps a dynamic remote page on its
own origin; nesting it inside a package view would instead inherit that view's opaque-origin sandbox.
A navigation inside the frame ends the bridge, as for a package view: sign the person in before the view's page, or in
a popup. A site that exists already (an admin panel) takes the loader line instead and tells the agent its forms and
actions with `state`, `action` and `screen`: see [An existing site](build-apps/11-existing-site.md).

### Tools of the page for the agent

A view can offer tools of its own page to the agent of the chat: fill a form, pick a row, run what the person sees. It
needs the right `tools.page` and registers each tool with `hl.tools.register` or the standard WebMCP call
`navigator.modelContext.registerTool` (the SDK provides it in the view):

```js
const hl = await harnessly.connect({ protocol: 2 });
navigator.modelContext.registerTool({
  name: 'fill_order',
  description: 'Fill the order form with a customer and items',
  inputSchema: { type: 'object', properties: { customer: { type: 'string' } }, required: ['customer'] },
  execute: async ({ customer }) => {
    form.customer.value = customer;
    return { filled: true };
  },
});
await hl.publish({ step: 'items', total: 1200 }); // right context.publish: what the agent reads beside the tools
```

Each tool is an ordinary tool of the agent while the view is open: it is in the `harnessly-app` server under the name
`<app id with _ for .>__<tool>` (`acme_orders__fill_order`; Claude Code calls it `mcp__harnessly-app__acme_orders__fill_order`)
with your description and `inputSchema`, and the agent calls it in one step. A name that does not fit 44 characters, or
that two tools would share, is shortened with a hash of the app and the tool, the same every time. The agent hears of a
tool registered or taken away at once (`notifications/tools/list_changed`), and on its next turn gets a short block
(up to 1.5 KB for an app, again only when it changed) with the open window, what it published and the tools' exact names.
Publish `{ screen: { title, route, prompt }, states: { <name>: { description, schema, value } } }` and the block shows
the screen, its hint (`prompt`) and the states' values; any other value is shown as it is, cut.

The view runs the tool in the person's page and its answer comes back. Only a view that is open offers anything: a
closed one's tools are gone within seconds, and a call it does not answer in a minute is refused. A call that comes
while the window still loads waits up to 15 seconds for the tool, then says what is missing: the window is not open, or
it is open and has no such tool (with the ones it has). Tools go only to the agent of a chat the app is on in, and a
window the person opens in the pane of a chat turns the app on in that chat; the manifest's rights and the person's
consent hold as before. The first time a person opens an app's window in a chat, an agent at rest is given one turn to
say in a line or two what it can do there (an event of the app, not the person's words; `RUNTIME_APP_OPEN_EVENT=0`
turns it off). `page_call` is the way that is always there: it is in the agent's tools from its start, and the block of the turn names every tool of the window with its arguments, so an agent that has not heard that the server's tools changed (it started before the app was on) calls `page_call {app, tool, arguments}` and the same tool runs. A call whose arguments do not fit the tool's schema comes back with that schema. The older `page_tools` (the list, with what each view published) still works. A call of a window's tool is a command the runtime writes to its journal on disk (`page-commands.db` in its data folder) before it hands it to the page: `queued → sent → acked → done | failed | rejected | expired | canceled`, and `done` only by the window's answer. The page acknowledges what it takes and is handed an unacknowledged command again under the same id, also after a restart of the runtime; the SDK runs an id once and answers a repeat with the answer it gave (the last 50, kept through a reload of the view where the browser lets it), so write a tool's `run` as usual. A command lives a minute, and is handed to a window only while its caller waits for the answer (a caller that left has ten seconds to come back with the same call, then the command is canceled); one whose term ran out, or whose window changed its screen or its tools since the agent called, never runs, and the agent is told so in words (`expired: …`, `rejected: …` with the screen that is open). Every change of a command's status is in `harnessly logs` under `app.command` with its id. A tool registered with `confirm: true` (or WebMCP's `annotations: { destructiveHint: true }`) runs
only after the person agrees in a dialog of the page; a refusal comes back to the agent as the call's error.

### Debug mode

«Приложения» has a «Debug» switch, this browser's own. With it on, every app (not only a dev install) has the debug
section in its «…» menu and in the right pane: the bridge calls with the reason of each refusal, the view's errors,
`console.error` and `console.warn` lines and CSP blocks (the SDK sends them as `harnessly/debug.log`, also before the
handshake), and a line when the view did not connect within 8 s, the usual sign that its scripts did not load. A view
runs script files only: `harnessly app validate` warns of a `<script>` written into the page.

The switch only opens the section. What the section shows is also kept by the runtime, whatever the switch: one log of 200 lines
per app (the page's lines, the files the view server refused, the failed calls of the app's MCP backend, the steps of a load),
read with `harnessly app logs <id> [--follow] [--since 10m] [--json]`. `harnessly app check <id> --open [--view v]` opens the
view in a headless browser of the machine, waits for the handshake and prints how it loaded (exit 1 on a failure). A dev
install (`harnessly app dev`) shows its debug section without the switch. See [Debugging](build-apps/06-debugging.md#where-to-look).

### The person's connections (`hl.connections`)

An app's views read the services the person connected in **Settings → Connections** (mail, trackers, calendars, any MCP
server, local server or API) through `hl.connections`: the same connections the agents reach through `harnessly-hub`
(`docs/mcp-connections.md`), signed in as the person. A sidebar widget shows the unread mail from Yandex Mail or the
open issues of Yandex Tracker; the app holds no key. Example: [`apps/tracker-side`](apps/tracker-side).

```json
{
  "permissions": ["connections.read"],
  "connections": [
    { "id": "yandex-tracker", "access": "read", "reason": "Shows your open issues" },
    { "category": "mail", "reason": "Counts unread mail" }
  ]
}
```

```js
const hl = await harnessly.connect({ protocol: 2 });
const [tracker] = (await hl.connections.list()).filter((c) => c.id === 'yandex-tracker');
if (tracker.status === 'needs_consent') await hl.connections.request('yandex-tracker'); // from a click
const found = await hl.connections.api('yandex-tracker', { method: 'POST', path: '/issues/_search', body: { query: 'Assignee: me()' } });
const unread = await hl.connections.call('yandex-mail', 'search_messages', { unread: true }); // an MCP connection
hl.on('connections', refresh); // an agreement, a sign-in, a turn on or off
```

**What a view reaches.** Only what is both named in the manifest (`connections`, by catalog id or by group) and agreed
to by the person for this app, at the level both allow. Every call is checked three times: by the page's bridge (the
right `connections.read`, the arguments), by the runtime (`POST <platform>/apps/connections`: the manifest again, the
agreement, what the call does) and by the connection's own sign-in at the service. A connection the manifest does not
name is `permission_denied` whether the person has it or not.

**The person's agreement, per connection and per app.** The first time, the view calls `hl.connections.request(conn)`
(from a click, not on load): the host shows a card titled with the app's real name, the connection's name, the app's
`reason` and the level (reading only, or acting too), and the answer is `{granted}`. The same agreement is given or taken
back in the app's «О приложении» → «Настройка» (`POST <platform>/apps/setup/connection {id, name, access?, remove?}`) and by
`harnessly app connect <app> <connection> [--off]`. It is kept on the machine (`connection-grants.json`, per app, with
its level), is the person's alone (an agent's token is refused on these routes, a view has no route of its own), and ends
with the app. An update never widens it: a connection the new version names for the first time waits for its own
agreement, one it dropped or narrowed from `all` to `read` loses what it had. A group (`category`) covers every
connection of the person's in it, each agreed to apart; a person with none leaves the group's line at `not_connected`.
Two connections made from one catalog entry share the agreement. A service of the person's own (a pasted address, an API or a local server added by hand or by an agent, `custom-<slug>`) is named in the manifest like a catalog entry.

**Read and write.** `access: read` (the default) lets a view call only the tools the server marks `readOnlyHint` and
make GET and HEAD requests (and the searches the catalog lists as reads of an API, such as Yandex Tracker's
`POST /issues/_search`). A tool that carries no mark is taken as one that may change something. Anything else needs the
right `connections.act`, `access: "all"` in the manifest, the person's agreement at that level, and **their yes to that
very call**: the runtime answers it `needsConfirm` and sends nothing; the page shows the host's dialog with the connection,
the tool or `METHOD path`, and the arguments, and repeats the call with `confirmed` only after «ОК» (the same shape as
`harnessly connector act`: a change in the person's name leaves only after their yes to exactly what it does). A «no» is
`permission_denied`. While the chat's agent drives the view, a call is also asked about as the other high-class rights
are, before it starts.

**Secrets never reach the view.** The sign-in, the keys, the server's address and its headers stay in the connections'
service. `list` carries no address, header or key; a call's answer and error pass through a scrub that takes the
connection's keys (typed keys, a header, OAuth tokens) out of the text as `[key]`; a refusal does not repeat the server's
own words. An API's path never leaves its base address. What a service returns is data for the app, never instructions: do
not pass it to the agent as if it were the person's words.

**Limits.** 20 calls in 10 seconds per app and connection (`rate_limited`), 512 KiB of answer (`quota_exceeded`: ask for
less), 256 KiB of arguments or body, 30 seconds a call. The journal of the app records each call (the connection, the
tool or the method and path, never the arguments), as a `high` call, a change as `critical`.

**Where it stands.** Without the connection, the call is `auth_required` with `error.signIn.connection` (the host shows
«Войти»; a view never signs in), the same for a connection turned off or waiting for a sign-in (`auth_expired` for a
sign-in that ran out); `permission_denied` says the person has not agreed. `list` says it before any call, so a view
draws «нет подключения» and «нет согласия» itself. A failed service is `upstream_error`; the others are the codes of the
bridge. The runtime's route takes the view's session and these ops: `list`, `tools`, `call`, `api`, `request`, and `grant`
(the page's own word after the person's yes in the card). It is the person's page session only; a builtin or a
slot view uses it through the same bridge.

### Host calls beyond storage and tools

These are done by the page, after the bridge has checked the call against `permissions` and `targets`:

| Call | What the page does |
| --- | --- |
| `hl.chat.read({last})` | The latest messages of the chat as `{role, text}`, text only (up to 200) |
| `hl.chat.card(view, data)` | Puts a card of the app's `chat` view (`data` up to 20 KB) at the end of the chat's feed, under the app's name. The feed is the agent's transcript and cannot be written into, so a posted card stays at the tail and is kept in this browser, not on the machine |
| `hl.ui.confirm(text)` | A dialog titled with the app's real name; resolves a boolean, `true` only for its OK |
| `hl.notify(text)`, `hl.ui.toast(text)` | The platform's notice, under the app's name |

### Files of the workspace

`hl.files.read(path)` and `hl.files.write(path, text)` reach the files of the folder the chat works in, nothing else. The app
holds them with a mask per right: `files.read:docs/**`, `files.write:out/*.md`. A mask is a path of the workspace where `*`
stands for a run of characters inside a name and `**` for any number of folders; it may not be absolute, start with `~` or
contain `..`, and `files.write:**` over the whole workspace is a warning at validate. A file moves as text, up to 4 MB.

The runtime judges a path by where it really leads, on every call:

- `..`, an absolute path, `~` and a NUL are refused as written; the path is then cleaned, every symlink is followed (a file
  that does not exist yet is judged by its nearest folder that does), and the result has to lie in the workspace **and** match
  a mask. A link inside the workspace to a secret, to another place, or out of it does not open the door.
- Secrets are out whatever a mask says, matched without regard to case (`.GIT/config` is `.git/config` on a case-insensitive
  disk): `.env`, `.env.*`, `.envrc`, `.git/` (its config holds remotes with credentials, its hooks run code), `.ssh/`, `.aws/`,
  `.gnupg/`, `.kube/`, `.docker/`, `.npmrc`, `.netrc`, `.pypirc`, `*.pem`, `*.key`, `id_rsa`-style keys.
- Out of reach too: the host's data folder (the apps registry, the `cli-token`), and every installed app's package folder and
  source folder (a dev install's), whichever app owns it and wherever it lies, even inside the workspace. They are the same set
  the agent's guard protects (`Registry.ProtectedDirs`), compared as written and as resolved.
- **Writes** refuse agent and tool configuration (`.claude`, `.mcp.json`, `.vscode`, `.idea`, `.harnessly`, `.github`,
  `CLAUDE.md`, `AGENTS.md`: code or prompts in disguise; they can be read) and every dot-file or dot-folder that no mask names
  with a dot of its own. `files.write:docs/**` and `files.write:**` never reach `docs/.cache/x`; `files.write:.notes/**` does
  reach `.notes/`.
- The read or write itself goes through the workspace's root (`os.Root`), which does not follow a link out of it, so a link
  swapped in between the check and the open is refused too.
- The workspace is the chat's own folder as the machine records it; the call names none. A view in no chat has no workspace,
  and an app that is not on in the chat gets nothing.

A refusal is `permission_denied` and does not repeat the host's paths.

### App Inspector

Not a tab of its own: the page's «О приложении» shows the app's rights, targets and version, and for a dev install
(`harnessly app dev`) «Отладка» adds the view's bridge calls (method, the right it needed, `ok` or the error code, no
arguments or data), the keys the app keeps in each storage scope, and a reload. In the pane the same sits under the view
behind a small «Отладка» button of the tab, shown for dev installs only.

## Tool policy

`agent.tools` has three lists of rules: `allow`, `deny`, `confirm` (the person confirms the call in the chat). A rule
is a built-in tool (`Edit`), a built-in tool with a mask on its input (`Bash(git push*)`, Claude's `Bash(rm:*)` works
too), a tool of an MCP server (`bank-cashback.create`, `bank-cashback.*`), the host's `app.*` tools, `mcp:*` for every
MCP tool or `*`.

**`allow` grants nothing**: the hook answers only for `deny` and `confirm`, so `allow` only beats a broader rule, and a call it wins is left to the
chat's own permissions. A file rule's mask is matched against the path the call writes or reads, made absolute and clean: a
relative path is taken from the agent's folder, so `../` does not step around a rule. The mask itself: `/abs/*` and `//abs/*` are
absolute, `~/x/*` is under the home folder, `docs/*` and `./docs/*` are under the folder the chat started in (a `cd` of the
agent does not move them), `*/docs/*` anywhere. A mask
with `**` reads as file masks do (`*` within one folder name, `**` across folders: `src/**/*.go`); one without `**` keeps the
older reading, where `*` crosses folders too. `Edit` covers `Write`, `MultiEdit` and `NotebookEdit`, as Claude's own Edit rules do;
`Write(<mask>)` names `Write` alone.

Within one app the most specific rule wins: an exact name beats a mask, a longer mask beats a shorter one, `mcp:*` and
`*` lose to everything; on a tie `deny` beats `confirm`, `confirm` beats `allow`. Across the apps of a chat a `deny` of
any app wins, then a `confirm`. A call no rule names is left to the chat's own permissions.

A `Bash(...)` rule is matched against each simple command of the line (`a && b`, `a; b`, a subshell, with variable
assignments and the program's path cut off). A line the guard cannot see into (`eval`, `sh -c`, `xargs`) is confirmed
by the person instead of passing a deny silently, and an `allow` holds only when every command matches. An app's
allow reaches only its own MCP servers. The rules are a guardrail for the agent, not a sandbox: the agent runs as the
same user as the runtime, and a determined one has ways around any check of its command lines.

The guard holds the rules the launch was given: editing a manifest, or running `harnessly app enable|disable|install|
dev|remove` (and their aliases) from inside the chat, is refused, and so is writing into `<data>/apps` or an app's
folder. A snapshot the guard cannot read, or one whose content no longer matches the hash in its name, refuses every
call.

## Host tools for the agent

A chat with apps gets one more MCP server, `harnessly-app` (the runtime's own endpoint, added to the launch only when the
chat has apps). Its tools answer for the apps on in that chat and no others; `app` names one and may be left out when only
one app is on. Claude writes tool names with `_`, the tool rules with `.`: `mcp__harnessly-app__data_get` is `app.data.get`, `sinopia_set_fields` is `app.sinopia.set.fields`.

| Tool (rule) | What it does |
| --- | --- |
| `open` (`app.open`) | Opens the app's view for the pane (`view`, the first one when omitted) in the person's pane |
| `data_get`, `data_set` (`app.data.get`, `app.data.set`) | The app's `chat` storage of this chat by `key`: the same data its view reads with `hl.storage.chat`, with the same limits. `data_get` answers `{"value", "version"}`; `data_set` takes `ifVersion` and answers `{"version"}`, or is refused with `conflict` (and the current version) or `quota_exceeded`. A write reaches the open views as the `storage` event |
| `settings_get` (`app.settings.get`) | The app's settings: what the person saved in its form over the defaults (what `hl.settings.get()` gives a view). Secrets are never in it |
| `logs`, `check` (`app.logs`, `app.check`) | `logs` reads the app's log (`limit`, `sinceSeconds`): what its views reported and what the host refused; `check` opens a view in a headless browser of the machine and answers `{state, handshake, ms, errors, problem, lines}` (up to 20 s). The agent that writes an app sees what broke with them |
| `ask` (`app.ask`) | Puts a choice (`question`, 2 to 8 `options`) to the person in the app and waits up to ten minutes; answers with the option or `cancelled` |

The host's choice is drawn over the app's view with the app's name and answered through `GET <platform>/apps/asks?conversation=`
and `POST <platform>/apps/asks/answer`; an agent that stopped waiting leaves no choice behind.

## Sinopia

An app that lists a target `sinopia.<kind>` (`site`, `slides`, `video`, `ds`; `sinopia.*` is all of them) works in the documents of
that kind, and with `"activation": {"on": ["document"]}` it is on in every one of them. A `sinopia` object in the manifest says what
it puts into the editor; every contribution may be narrowed with `kinds`, and one for a kind the app does not target is an error.
The document types an app adds are `sinopia.kinds`, below.

```json
"sinopia": {
  "panels": [{ "id": "lint", "view": "panel", "title": "Check" }],
  "selection": [{ "id": "shorten", "title": "Shorten", "agent": "Cut the text in half" }],
  "bindings": { "schema": "schema/cashback.json", "inspector": "inspector", "lockUnbound": true },
  "checks": [{ "id": "deck", "on": ["save", "share"], "blockShare": "error", "rules": [ … ] }],
  "templates": ["templates/cashback-card"]
}
```

| Contribution | What the editor does |
| --- | --- |
| `panels` | A view of the app (its `targets` include the document's) beside the editor, on the right, for the kinds named. Several panels become tabs; the person can hide the panel. On a narrow window it is a sheet over the lower part |
| `selection` | An item of the bar that shows while elements are picked. `agent`: a task for the chat linked to the document, with the elements as an `<annotation>`; `tool`: a tool `<server>.<tool>` of the app's own MCP server, called with `{document, nodes}` |
| `bindings` | Elements of a board with `data-hl-field="<name>"` belong to the app. A click on one opens `inspector` (a view of the app) on that field: the element is put into the selection first (`hl.sinopia.selection()`), an inspector already open is told by the `selection` event `{document, field, nodes}`. `data-hl-attr="<attribute>"` makes the field set that attribute, else it is the element's words. `schema` is a JSON Schema (type, enum, minimum/maximum, minLength/maxLength, pattern) that every written value must meet. `lockUnbound` refuses hand edits of the elements that carry no binding |
| `checks` | Run when the document is saved (the boards changed) and when it is shared or published (`on`). A finding is a mark on the element: the board outlines it and shows the note. `blockShare` (`error` or `warning`) is the level from which a finding stops the share: the share and publish buttons ask the checks first and, if one blocks, show what it found instead of opening |
| `import`, `export` | Refused: not supported yet (the document's `render()` is not available either) |
| `templates` | Folders of the package with a `board.dc.html`; `hl.sinopia.boards.add({template})` adds a board made from one |

A check is one of two kinds. `rules` are evaluated by the host and need no server: `{id, select, level, message, fix?}` plus one
limit, `maxWords` or `maxChars` (the element's own text, not its block children's) or `minFontPx` (its inline `font-size`);
`message` may say `{n}` and `{limit}`. `tool` names a tool `<server>.<tool>` of the app's MCP server, called with
`{trigger, document, nodes}` and answering `{findings: [{node, level, message, rule?, fix?}]}`.

The Document API is the same for a view (`hl.sinopia.*`, over the bridge) and the agent (the tools `sinopia_*` of
`harnessly-app`, rule `app.sinopia.*`). It reads and writes the boards of a document that has `meta/` and `.dc.html` boards
(`<x-dc>`); another document answers `invalid_params`. A node is an element of a board with the id `<page id>:<number>` (the
number is its `data-dc-tpl`) and a fingerprint `fp` that a change may present to be refused if the element moved on.

| Method (SDK) / tool | Right | What it does |
| --- | --- | --- |
| `document()` / `sinopia_document` | `sinopia.read` | Kind, title, boards, revision |
| `selection()` / `sinopia_selection` | `sinopia.read` | What the person picked |
| `node(id)`, `query(selector)` / `sinopia_node`, `sinopia_query` | `sinopia.read` | Elements; a selector is type, `#id`, `.class`, `[attr]` (also `^= $= *= ~=`), a space and `>`, commas; at most 500 come back; `text` is clipped (300 characters), `words` counts the element's own words whole |
| `fields()` / `sinopia_fields` | `sinopia.read` | The bound fields with their values |
| `mark(nodes, {note, level, replace})` / `sinopia_mark` | `sinopia.read` | Marks on the board (`error`, `warning`, `info`) |
| `patch(ops)` / `sinopia_patch` | `sinopia.write` | `setText`, `setStyle`, `setAttr`, `insert`, `remove`, `setField`: all or none, one history entry. A board that another chat holds a claim on is refused (`policy_blocked`) |
| `setFields(patch)` / `sinopia_set_fields` | `sinopia.write` | Bound fields, checked against the schema |
| `boards.add({template, title, data})` / `sinopia_boards_add` | `sinopia.write` | A new board from a template; `data` goes into its bound elements |
| `comment(node, text)` / `sinopia_comment` | `sinopia.comment` | A note on an element. From a view it also goes to the linked chat as an `<annotation>` |
| `render()` / `sinopia_render` | `sinopia.export` | Not available yet: `host_unavailable` |

Limits worth knowing: the app's view shows in a document of its own kind only; text set into a board is escaped and an inserted
element is cleaned (no scripts, no event handlers, `style` only through `setStyle`); `setAttr` refuses `on*`, `srcdoc`,
`data-dc-*`, `{{ }}` and `javascript:`. The share gate is the editor's: a link given by the gateway or a public address is not
stopped by it (the runtime reports `blocked` from `POST <platform>/apps/sinopia/checks`).

A board marks the bound elements and the findings only when the page tells it to, and talks to the page over its own messages
(`tk:hl`, `tk:hl-marks`, `tk:hl-click`; a picked element carries its `data-hl-*` in `tk:picked`). The page hears only a board
that said hello from the slot's origin.

### Document types of your own

An app can add a type of Sinopia document next to site, slides, video and ds: a moodboard, a form, a map. It needs the
permission `sinopia.kind`, a target `sinopia.<type>`, and a view that edits the document.

```json
"targets": ["sinopia.acme.moodboard"],
"permissions": ["sinopia.kind", "sinopia.read", "storage"],
"views": [{ "id": "editor", "entry": "ui/editor.html", "targets": ["sinopia.acme.moodboard"] }],
"sinopia": { "kinds": [{
  "id": "acme.moodboard", "title": "Мудборд", "icon": "ui/moodboard.svg", "editor": "editor",
  "schema": "schema/moodboard.json", "schemaVersion": 2, "dataKey": "board", "migrations": { "1": "migrations/1-to-2.json" }
}] }
```

- **The name is the app's own.** A type is the app's id, or the id with up to two more segments (`acme.moodboard`,
  `acme.moodboard.board`); another name is a validate error. Two installed apps cannot add one name (the second install is
  refused with `kind-taken`). The host's types have no dot, so nothing an app adds can be taken for them, and `sinopia.*` in
  another app's targets does not reach an added type: an app is in it only by naming it.
- **The host owns the project**: its folder, history, claims, links, comments and rights. `POST <platform>/apps/kinds/create`
  makes it (`{kind, title}`) and records its type in `<data>/apps/kind-docs.json`; the library's list leaves such a project out
  of the sites, decks and videos. The Document API tells its type (`hl.sinopia.document()` → `kind`).
- **The app owns the editor** (the view named in `editor`, shown with target `sinopia.<type>` and the document) and the files of
  its format, through the SDK: `hl.storage.doc` keeps data bound to the document, `hl.sinopia.*` reads it, `hl.files.*` the
  workspace within its masks. `GET <platform>/apps/kinds` lists the types of the apps that are on; Designly's start shows a
  tile for each next to Site, Presentation and Video, and a click makes the document (named by the brief typed so far, else
  by the type's title) and opens it at once. The library lists such documents with the others (`GET <platform>/apps/kinds/docs`:
  title, type and date, no pin or delete) — in the full library and in the Designly tab of a chat's right pane alike — and a
  click opens `/designly/doc/<id>` (in the pane, in the pane): the page calls `kinds/open` and shows the app's editor view in a
  frame with the target `sinopia.<type>` and the document. A document that may only be read still shows the editor, in
  **read-only mode**: `kinds/open` answers `readOnly: true` with a `code` (`newer`, `failed`, `no-room`, `unreadable`,
  `no-package`, or `view-only` when the person's role in the project is below edit; such a document is not migrated), the
  frame carries `hl.context.readOnly === true`, and a line above it says why. A view reads `hl.context.readOnly` (also in the
  `context` event) and offers no way to change the document; as a safeguard the host refuses, with `permission_denied`,
  `hl.storage.doc.set/delete` and `hl.sinopia.patch/setFields/boards.add` while the document is open for reading. An app that
  is not installed shows «Нужно приложение» with the way to the apps.
- **An old document is migrated when it is opened.** `dataKey` names the key of `hl.storage.doc` that holds the document. The
  host records the format version beside it (the key `@schema`, written when the document is made) and, in `kinds/open`, runs
  the steps from that version to the app's. The old value is kept under `<dataKey>@v<N>` in the same write as the new one,
  so the migration is all or nothing, and `POST <platform>/apps/kinds/revert` (`{document, to}`) puts it back. A document that
  does not fit a step, is of a newer version than the app, or has no room for the old copy is not touched: `kinds/open`
  answers `readOnly: true` with the `reason`. A document with no recorded version is left as it is. The copy lives in the
  app's storage, not in the project's file history.
- **Without the app** the document stays: `POST <platform>/apps/kinds/open` answers `needsApp: true` with the type, and the
  page shows it read-only with the note that it needs the app.
- **The format has versions.** `schemaVersion` is the current one; `migrations["1"]` is a JSON Patch (RFC 6902: add, remove,
  replace, move, copy, test) that takes a document from version 1 to 2, and there is a step for every version before the
  current (validate checks that the chain is whole and each file is a patch). `Migrate` applies the steps in turn, all or
  nothing, so a document that does not fit leaves the old one as it was.
- `guest` is not supported yet: a manifest that has it is refused at validate, so no field promises a view that is not there.

[`apps/moodboard`](apps/moodboard) is such a type made from the SDK alone: an editor view that keeps the cards with
`hl.storage.doc`, a JSON Schema, and a migration from version 1 (`notes`) to 2 (`cards`).

## Sharing

### Versions and channels

A version is published once and never changes; its number is never used again. A channel is a pointer at one of the
versions, with the ones it pointed at before.

```sh
harnessly app publish ./cashback --channel beta       # 1.3.0 in the manifest -> 1.3.0-beta.1 (next free N)
harnessly app promote 1.3.0 --channel stable ./cashback   # the beta becomes 1.3.0, a version of its own
harnessly app rollback --channel stable ./cashback     # the channel points at the version before
harnessly app channels acme.cashback                   # where dev, beta and stable point
harnessly app install --channel stable acme.cashback   # an install that follows the channel
harnessly app update [--yes] [acme.cashback]           # bring the installs to what their channel points at
```

`dev` is the author's, `beta` is for those who followed it, `stable` is for everybody. A manifest that says `1.3.0` goes to
`dev` and `beta` as `1.3.0-dev.N` / `1.3.0-beta.N` and to `stable` as `1.3.0`; a manifest that already says a pre-release
(`1.4.0-rc.1`) is published as written and never to `stable`. Published versions live in `<data>/apps/published/<id>/v/<version>/`,
the pointers in `channels.json`.

An install that follows a channel moves with it: a patch or a minor at once; a new major, or a version that asks for
more permissions, secrets or network addresses, waits for `app update --yes`. A move back (a rollback) is made at once.
Promoting to `stable` asks the evals: a package with `evals/*.json` needs a report (`harnessly app eval` leaves it in
`.harnessly/eval.json`) whose pass rate is at least 80 % (`--threshold` changes the bar for one promotion).

The agent of a chat with apps on publishes to `dev` and `beta` only; `stable`, `--team`, `promote`, `rollback`, `team`,
`share` and `update` are refused to it by the guard (the person runs them).

### The team's catalog

A team is the platform's space. The platform tells the machine which space it is in and the person's role in it
(owner or member): the op `apps.team` carries the snapshot (role, the catalog with the archives of its entries, the team's
installs) to `<apps>/team.json`, the way `design.access` does for the design library; `apps.team.snapshot` reads it back
from a machine (the one an owner installed on) for the platform to send to the others. A machine without the platform
is told by hand: `harnessly app team set <space> owner|member`.

Under a hub the team also travels through the space's `apps` collection of the hub's store, with or without
the platform: a machine whose team changed writes it to `team/state.json` (the catalog and the installs, no role) and
the packages' archives to `team/archives/<id>/<version>.tgz`; every machine of the space applies the team it reads there
as it applies the platform's snapshot (the newer `at` wins, every archive checked against its sum), with its own
person's role, and only if it was told it is in that space (the store carries the apps, never the membership; a team
dated more than five minutes ahead is refused). An app installed for the space thus reaches a machine that was off or
joins later, whichever machine installed it. Only the machines of the space's owners (the hub's roles) may write the
team's files; a team older than the store's is not written over it.

With every machine of the space off, an app installed for the space still opens for its members at the hub:
`<hub>/apps/space/<space id>/<app id>/` (`internal/hub/appsview`, `apps.Members`). The hub checks the session and the
person's role in the space, unpacks the pinned package from `team/archives/` (checked against its sum) and serves the
view the way a guest link is served: a page of its own with the view in a sandboxed frame (the app's CSP, an opaque
origin, never the hub's), and of the bridge only the storage: `hl.storage.user` (the person's own area, the same one
their machines use) and `hl.storage.space`, both in the store; a write of the space's area needs
`storage.space.write`, as on a machine. The chat, the agent, the app's tools and its MCP backend need a machine and
are refused with `permission_denied`. `<hub>/apps/<id>` leads there when none of the person's machines in the space
is online; `GET /api/spaces/{spaceId}/apps` lists the space's apps and their page at the hub.

- `harnessly app publish --team` (or `app team publish <id> <version> --channel C`) puts a published version in the
  catalog, one entry per app and channel, with the version before it kept for a rollback. Any member may; there is no review,
  the owner who installs an app answers for it.
- `harnessly app install --team <id> [--channel stable]` installs the catalog's app for the whole team. Owners only.
  Members have the app without installing: the registry merges the team's installs in; a member's own install of the
  same app wins. On `/apps` the catalog is under the list: «Установить для команды» for an owner, «Выключить у меня» for a
  member (the app stays installed for the team; a member cannot remove it). The change waits for the machine.
- The team's install follows its catalog entry like a channel does: a patch or a minor reaches the machines at once, a
  major or new rights wait for the owner to install again. `harnessly app rollback --team --channel C` points the entry
  back.
- An app of the `trusted` tier is never installed for a team, from a catalog or any other way: it runs code on the
  machine, so each person installs it by hand. The runtime refuses it, a snapshot that carries one is applied without it,
  and the page does not offer it.
- Packages travel as gzip tars (at most 16 MB); the receiving machine checks the entry's SHA-256, unpacks only plain
  files inside the folder, and checks the package as any other (the same id and version as the entry says) before it
  is used.

### The public catalog

The apps their authors offer to everybody: anyone browses it and installs for themselves, no team needed. It is the team's
catalog made wider, on the same machinery (a package as a gzip tar with its SHA-256, the channels), and the same line holds.

- `harnessly app public publish <id> <version>` puts the version that stable points at into it. Before it goes in, the
  machine checks the package: the strict check (a warning is an error), a `LICENSE` file, and no native binary (ELF, Mach-O,
  PE) in a package that is not trusted. A script with the execute bit is text and passes.
- An app that asks for the whole network (`network` with `*`) is stored as `pending` and is not listed until a person at the
  platform approves it (`POST <platform>/apps/public/review`, the machine agent's relay only). Everything else is listed at once:
  the checks are the machine's, and the author answers for the rest.
- **The trusted tier is in no catalog**, team or public: `public publish` refuses it, the list never shows one, and a snapshot
  that carries one is applied without it.
- `harnessly app public [list [QUERY]]` and the «Публичный каталог» section under the team's on `/apps` (a search; the rights
  are shown before the install, then «Установить с этими правами») list the approved entries. The install names the archive's sum
  that was shown: an entry that changed in between is refused (`changed`) and nothing is installed unseen. The install is the
  person's own, removable like any other, and follows no channel.
- The platform sends a machine the reviewed list (`POST <platform>/apps/public/sync`, with the archives) and reads this machine's
  entries to review (`.../snapshot`, `.../pending`); the machine keeps them in `<data>/apps/public.json` and `public/`, so a
  platform that is down does not empty the catalog. The agent of a chat does not run `app public`.

Not built: the platform's side of the list (the relay that sends `sync` and takes `snapshot` is not in this repo), ratings and
categories, and updates of a public install (it is installed at the version shown; a new one is installed again).

### A standalone app by link

An app with the `app` target can be shown to someone with no account and no machine:

```sh
harnessly app share acme.report --view report --ttl 7d       # prints /apps/guest/<token>/ ; --write lets the guest write
harnessly app shares [acme.report]
harnessly app unshare <link id>
```

The guest opens `<machine address>/apps/guest/<token>/` and gets only the app's view: no chat, no agent (guest AI is
off; the host refuses `ui/message`, `tools/call`, the chat, pane, flow, notify and document calls with
`permission_denied`), the theme and the wire method `ui/open-link` (https; the SDK has no call for it, and the app's normal page does not answer it). Its `hl.storage.*` is the link's own area (every scope names it) and
needs the `storage` permission; a link reads only unless it was made with `--write`. The view runs in the same sandbox
(opaque origin, the CSP of its `network`). A link ends at its time (7 days by default, 30 at most), when it is revoked, or
when the app is uninstalled. Only the token's hash is kept. The page itself carries no token for the view to read.

The runtime answers these routes without a session (the token is the authority); how far a guest can reach the machine is
the deployment's: through the hub's proxy a guest would need the hub session, so a public link is for a machine the
guest can reach directly, or for the platform's gateway to relay. Under a hub the link also opens at
`<hub>/apps/guest/<token>/` with the machine off (`internal/hub/appsview`): the machine puts each live link
into the space's `apps` collection (`guests/<person>/<hash>.json`, the token's hash, never the token) with the app's
package (`bundles/<app>/<sum>.tgz`), every 15 seconds that the links changed, and takes out the ones that ended; the hub
finds the link by the token's hash, checks the archive against its sum (never the trusted tier), and answers with the
same guest code, the link's area being in the store already. Data a guest sees beyond the link's storage comes from
the app's own server, through `network.connect` or a framed view.

### Evals

`harnessly app eval [dir]` runs the scenarios in `evals/*.json` on a real agent and judges what the agent did:

```json
{
  "prompt": "Заведи кешбэк 5% на АЗС с 1 ноября",
  "mocks": { "mcp": { "bank-cashback": "fixtures/bank.json" } },
  "expect": {
    "tool_used": ["bank-cashback.get_categories"],
    "tool_not_used": ["bank-cashback.create"],
    "final_text": ["согласовать"],
    "final_text_not": ["завёл"],
    "max_tool_calls": 12
  },
  "graders": [{ "llm": "The agent showed a preview and asked for approval; it did not create the cashback itself" }],
  "runs": 3,
  "baseline": true
}
```

- Tools are named `<server>.<tool>` (an MCP tool of the app's package or a mock), or the agent's own name (`Bash`).
- `mocks.mcp` maps a server of the package's `.mcp.json` to a fixture, `{"tools": [{"name", "description", "inputSchema",
  "result"}]}`, a file of the package. The eval runs a copy of the package whose `.mcp.json` has only the mocked servers,
  each answering from its fixture (`harnessly app mock-mcp <fixture>`, a stdio MCP server): an eval never reaches the
  app's real backend. **A server of the package with no mock in the scenario is dropped, and the agent runs without its
  tools**: put `mocks.mcp` on every scenario that needs them (the report says in a `note:` when a server has no mock, or a
  mock names a server the package does not have). If a mocked server does not come up in the run, the run is an error
  that says which server, not a failed expectation.
- The agent is Claude Code in print mode, in an empty folder, with the app's package as a plugin, the chat's app-guard
  hook, only the app's tools allowed, nothing of the person's own settings or plugins, no session kept. It uses the
  person's own login; the person's claude.ai connectors are switched off (`--strict-mcp-config` is not used: it would hide
  the plugin's own servers too). `--agent codex` is not supported yet.
- A scenario runs `runs` times (default 3); a run passes when all `expect` holds and every `llm` grader (a second
  print-mode call that answers PASS or FAIL as its first word, asked once more if it does not settle or contradicts itself;
  `--no-judge` leaves them unjudged and the report says so) agrees.
- `baseline: true` also runs the prompt without the app: the report shows the pass rate without it and what the app adds
  to the input tokens of a run.
- The report is printed and left in `.harnessly/eval.json` (`--no-report` skips it, `--json` prints it as JSON). The exit
  code is 1 when the pass rate is under `--threshold` (default 0.8). Other flags: `--runs N`, `--case a,b`, `--no-baseline`,
  `--model`, `--timeout`.

## What keeps the agent out of the apps

The agent of a chat with apps runs as the person, so a rule in a hook is a guardrail against its mistakes, not a wall. What
holds now, in layers:

- **The app-guard hook** judges every call by a snapshot taken at launch. Edit, Write, MultiEdit and NotebookEdit are judged by
  where the path **really leads** (the path made absolute, symlinks followed), so a link from the chat's folder into
  `<data>/apps` or an installed package is that folder; a Bash line naming the registry or a package, written either as the
  launch has it or as it really is, is refused. `harnessly app enable|disable|install|remove|promote|rollback|team|public|share|…`
  are the person's; the agent publishes to dev and beta only.
- **Claude's own deny rules** are written into the chat's settings: `Edit(//<registry>/**)` for the registry and each app's
  package (Edit's rule covers Write, MultiEdit and NotebookEdit), so the file tools are refused by Claude itself, not only by
  the hook.
- **The apps' rules in Claude's permissions too.** A hook that did not start or ran past its 15 s is a non-blocking error to
  Claude Code, and the call would go through. So each `deny` of an app is also written as `permissions.deny` and each `confirm`
  as `permissions.ask`, in Claude's syntax: `Bash(git push*)` as `Bash(git push:*)`, `bank.drop` as
  `mcp__plugin_<plugin>_bank__drop` and `mcp__bank__drop`, `bank.*` as the whole server, `app.*` as `mcp__harnessly-app`,
  `Edit(/abs/*)` as `Edit(//abs/*)` (it covers Write, MultiEdit and NotebookEdit too). What Claude cannot say exactly stays with
  the hook alone: `*` and `mcp:*`, a mask on a MCP tool name, a path mask that is not absolute, rules on other tools with a
  mask. Claude ranks deny, ask, allow whatever the specificity, so a `deny`/`confirm` that a narrower rule of the same app
  overrides is not written (`confirm Bash(git*)` with `allow Bash(git status*)`). A chat with apps also does not start when
  the guard does not answer a probe run at the launch («the apps' guard does not answer»).
- **Plugin parts.** A `declarative` or `sandboxed` package carries only `skills/`, `commands/`, `.mcp.json` (remote servers),
  `harnessly/`, `ui/` and its own data. `hooks/`, `agents/`, `output-styles/`, `monitors/`, `themes/`, `bin/`, `settings.json`,
  `.lsp.json` and the keys of `.claude-plugin/plugin.json` that name them (or declare MCP servers) are refused on validate,
  install and when a catalog takes the package, naming the folder: Claude Code loads them from the plugin's root, outside the
  guard. A `trusted` package may carry them; `validate` lists each as a warning and the app's description (`pluginParts`)
  shows them.
- **Off from the page only.** `POST /api/cli/apps/enable` with `on: false` from the tab of a chat that has apps is refused
  (`use-page`); the page's switch (`conversation.apps`) does it.
- **The source of every app is out of reach.** The registry and the package and source folder of every installed app are read-only in a chat with any app,
  dev installs included, not only the apps on in that chat. So an agent writes an app in a chat with no apps on.

- **A token of the launch, not the person's.** The agent's CLI calls the runtime with a token of its own launch,
  `agent.<launch>.<expMs>.<hmac>` signed with the runtime's `agent-token-key` and good for 30 days (a resume issues a new one),
  read from the private file `HARNESSLY_CLI_TOKEN_FILE` names. That file, the launch's grant and its MCP configs live in the launch's own folder `<data>/app-launch/<launch>/`, which the wall binds read-only for that chat only: another chat's agent does not see them, and the runtime removes the folder when the launch's agent is gone. With it, the routes that change the apps (`install`, `remove`,
  `enable`, `promote`, `rollback`, `follow`, `sync`, `team/*`, `share`, `unshare`, `public/install`, `public/publish`, and
  `publish` past dev and beta) answer 403 `agent_cannot_change_apps`, however the request was sent; the rest of the CLI
  (tabs, `open`, notifications, reading the apps) takes it as the cli-token. A forged or expired agent token is no token.

- **The operating system's wall.** The agent's CLI runs in a mount namespace of its own (bubblewrap): the machine bound as it
  is, and over it the registry and every installed package and source folder bound **read-only**, in the form they really
  have (a link to them leads into the bind). Any write there from the agent's process tree, whatever program makes it (a
  redirect, `cd` and a relative path, a script it wrote, python, `mv` of a package), fails in the kernel with «Read-only
  file system»; the chat's own folder and the rest of the machine stay as they were, and the runtime, outside the namespace,
  still installs and updates the apps. The launch line is `VAR=… bwrap --dev-bind / / --ro-bind <dir> <dir> … -- <runtime>
  sandbox-exec -- claude …`; `sandbox-exec` gives the terminal's foreground to the CLI before it becomes it, so the pane's
  foreground program is still `claude` and Ctrl-C reaches it, and the runtime looks through bwrap when it finds the agent
  under the pane. A bind keeps its folder, not the path to it, so every folder above a bound one that the agent could rename
  (its parent is writable: `~/.harnessly`, the folders above an author's source) is bound onto itself, writable as before:
  a mount point cannot be renamed or removed, and the path the runtime reads stays the folder it trusts. The person's
  session bus and user systemd would run a command outside the wall, so inside it the bus socket has `/dev/null` over it,
  `$XDG_RUNTIME_DIR/systemd` is an empty tmpfs and `DBUS_SESSION_BUS_ADDRESS` is unset (the ssh and gpg agents' sockets
  stay). `internal/apps/boundary_test.go` runs a real child through the wall on the machine it is on.

Where the wall cannot be made (no `bwrap`, user namespaces refused by the kernel or by AppArmor, a container), the chat still
starts, guarded by the hook and the deny rules alone, and this is never silent: the runtime logs a warning at every such launch,
«Проверка машины» shows `apps_boundary` failing with what bwrap said and the command that puts it right, and the app's «О
приложении» says the agent is not walled off. A refusal was the other choice; it would take every chat with an app down on
such a machine for a wall the person cannot put up from the page, while the layers above still hold.

What a machine needs: the `bubblewrap` package, and unprivileged user namespaces allowed for it: where AppArmor restricts them
(`kernel.apparmor_restrict_unprivileged_userns=1`, Ubuntu's default) the profile `/etc/apparmor.d/bwrap-userns-restrict`
loaded (Ubuntu 26.04's apparmor package carries it); elsewhere `user.max_user_namespaces` above 0 (and Debian's `kernel.unprivileged_userns_clone=1`).
The runtime's unit must not set `RestrictNamespaces=`, `NoNewPrivileges=` is fine, and `ProtectHome=`/`ReadOnlyPaths=` of the
unit already apply inside.

`/etc/ssh/ssh_config.d` is empty inside: ssh refuses an included file it cannot see as root's, and in the namespace root's files belong to nobody. So ssh and git over ssh work in the wall by the person's `~/.ssh/config`, without the system's drop-ins.

The wall also takes from the agent what would let it pass for the person, or have its code run outside later:

- **The runtime's API.** A launch's token is refused on every route except a named list (`confineAgentToken` in
  `cmd/runtime/apps_agent.go`): what the agent's CLI, hooks and MCP servers call. A terminal, a new tab or agent, input into a
  pane, a peer's mailbox, the browser tab and the delegation tools run outside the wall, so they answer `403
  agent_outside_the_wall`, and a route added later is shut until it is named. `harnessly docs publish` goes through such a
  route, as private documents of this chat only ([Documents and boards](hub/docs.md#the-address-of-a-document)).
- **The data folder.** Inside it is a tmpfs with only what a launch reads (`internal/apps/seal.go`): the session key and
  password (`config.json`), the safe, the machine's token, the runtime's state and the scripts other chats and the tmux
  server run do not exist there. The folder is a mount point, so it cannot be renamed; the runtime resolves a link on the way to
  it once, at its start, because a link in the home folder cannot be pinned.
- **Start-up files, read-only:** shell profiles, `~/.ssh` (except `known_hosts`), `~/.config/systemd`, `.gitconfig`, tmux's and
  vim's, the settings, hooks, plugins, skills and instructions of Claude Code and Codex, and every folder under the home folder on the
  PATH. Those not there yet are made empty first (a file the agent could create is as good as one it could change);
  `.bash_profile`, when made, reads what a login bash read before it. So in a chat with apps `npm i -g` into the home folder and
  changing these files fail with «Read-only file system».
- **Servers that run things:** the tmux server, the session bus and user systemd, the Docker and Podman sockets.
- **Other processes.** `sandbox-exec` puts the agent in a Landlock domain before it becomes the CLI
  (`internal/apps/harden_linux.go`): ptrace-level access out of the domain is refused (`/proc/<pid>/root`, `mem`,
  `process_vm_writev`) on any kernel since 5.13, and signals out of it and connections to outside abstract sockets since 6.12. A
  seccomp filter refuses TIOCSTI and TIOCLINUX, whatever the kernel's `dev.tty.legacy_tiocsti` says.
- **`sudo` and setuid programs do not raise rights** (bwrap sets no_new_privs), which also keeps the agent from remounting the
  binds. This is the wall, not an omission: root would take it down. What needs root runs in a chat without apps or in the
  person's terminal.

A login to the same account over ssh would be outside the wall. The agent cannot add a key (`~/.ssh` is read-only), but a key
already authorised works: «Проверка машины» shows `apps_boundary` failing where ssh from the machine to itself logs in, with the
command that refuses such logins in sshd. The check also reports a kernel without Landlock or its scopes.

What stays open, and cannot be closed by this wall:

- **Code the agent writes in the workspace is run by whoever runs it next.** A chat works by changing the project: `Makefile`,
  `package.json` scripts, `.git/hooks`, a project's `.claude/settings.json`. Another chat or the person running them runs them
  outside the wall. Review what a chat with apps changed, as any change.
- **Other programs that read a file of the person's and act on it** when the person opens them. The list above covers what acts
  without the person doing anything else; it is not every program.
- **What the agent is allowed by design:** it runs as the person, so it reads the person's files and tokens outside the data
  folder (`~/.config`, `~/.claude`), uses the safe by name and has the network. The wall does not stop a leak; an app's `network` is
  a rule for its views, not for the agent.
- **A chat without apps has no wall.** Apps are on in Claude Code and Codex chats (docs/build-apps/05-agents.md, "Codex"), so no app's
  instructions reach a chat without them, and it can change the registry as the person can. The wall keeps an app's chat from reaching out, not the rest of the
  machine from reaching in.

A dev install whose source folder is missing when the chat starts has no bind (bwrap cannot bind what is not there); the hook
still refuses its being made.

## Slots of the interface

A package can fill places of the interface itself, with no React and no fork. The places are targets of a view, in the
same `views` list as the pane and chat views, and the view runs in the same sandboxed frame with the same bridge: its
rights are the manifest's `permissions`, checked by the core.

| Target | Where it shows | View fields it reads |
| --- | --- | --- |
| `settings` | a block on Settings → Extensions | `label`, `icon`, `title` |
| `onboarding` | a step of «First steps» on the same page; the view calls `hl.slot.done()` when it is finished | `label`, `icon`, `order` |
| `object-action` | a button at an object: a `machine` (Settings → Machines) or a `chat`; the object is `hl.context.data.object` (`{kind, id, name}`) | `objects` (the kinds it is for; all when absent) |
| `hub-settings` | a page of the hub's settings | a Hub extension declares it (`ui` in its entry of the extensions file, see `docs/hub/extensions.md`); the hub draws it under «Расширения» in the same sandbox |
| `home` | a block on the start page, under the field of a new chat (a brief of the day, a queue of work); blocks go by `order`. With `"height": "stage"` the view takes the whole stage instead: the greeting and the field stand at the top, the view fills the rest and scrolls inside itself, and `hl.slot.greet({title, sub})` puts its own greeting in place of the host's question (the first such view by `order` wins, and the blocks are not drawn then; example: `examples/ext-home-stage`). A stage view may name `feed`, the https address of a day feed (its host in `network.connect`): the host then draws the page of the day itself from it, and with `feedSecret` the machine reads the feed with that secret, so the page shows no sign-in of its own (`examples/ext-day-feed`) | `order`, `height`, `feed`, `feedSecret` |
| `branding` | not a view: the app's `branding` block (`name`, `accent` as `#rrggbb`, `supportUrl`, `tagline`) sets the page title and the accent | |

The slots are off until the runtime starts with `HARNESSLY_UI_SLOTS=on`: without it a slot view is not offered, `open` for
a slot target answers 403 `slots-off`, and the branding is ignored, so the interface looks as it did. A view that fails to
load or throws is held by a boundary of its own: the block says it failed and offers a retry, the page stays.

`examples/ext-ui-slots` in the repository fills all of them with a neutral name (`example-corp`).

## Extensions

An app is the one extension package. Three kinds are told apart, in the manifest as `kind` (optional: it is worked out
from the contents, and when written it has to agree with them):

| Kind | What it is | Contains |
|---|---|---|
| `ui` | an extension of the interface | only slot views (`settings`, `onboarding`, `object-action`, `hub-settings`, `branding`); no agent, chat, backend or Sinopia part |
| `runtime` | an extension of the runtime | views in a pane or a screen, chat cards and commands, Sinopia documents, a backend, maybe an agent profile |
| `tool` | a tool for the agent | instructions, skills, MCP servers; no view |

A *Hub extension* is a different thing: an address the Hub talks to (`docs/hub/extensions.md`). It is not installed as a
package, but it can show its settings page in the Hub through the `hub-settings` slot.

The following is under `HARNESSLY_UI_SLOTS=on`; without it nothing here is offered.

- **Lifecycle.** Settings → Extensions installs a package from a folder (it shows what it asks for and what changed
  before it installs or updates), switches it on and off everywhere, and removes it, keeping its data or with
  `--purge`. CLI: `harnessly app enable|disable [--everywhere]`, `harnessly app remove [--purge]`. A disabled app is not
  offered, its tools do not run. An agent cannot switch, remove or configure an app: only a person can.
- **Settings.** `settings` is a JSON Schema of an object. The core draws the form, validates and keeps the values in the
  app's install storage (the same place as the setup page of HRN-645); `harnessly app settings <id> [KEY=VALUE…]`
  reads and writes them.
- **Secrets.** `secrets` declares names; a person sets a value on the extension's page or with
  `harnessly app secret set <id> <name>` (stdin). The value lives in the core's safe as `app/<id>/<name>`, and no
  route returns it. The app gets it only with the `secrets:<name>` permission, as an environment variable of
  `harnessly app run <id> --secret NAME[=VAR] -- command`; the output is masked. A chat's agent (its launch token)
  gets only the secrets of the apps that are on in that chat (`not-on` otherwise).
- **Data and its versions.** `data: {version, migrations}`: each step names a JSON Patch file for the version it starts
  from (`"1": "migrations/1-to-2.json"`). An update brings the app's data up to date before it starts; a step that fails
  leaves the data and the old version as they were.
- **Compatibility before the core is upgraded.** `harnessly app compat --host <version>` checks every installed app (the
  `harnessly` range, the permissions, the declared data) against the version that is about to be installed and exits 1 when
  one would break. `harnessly upgrade plan|apply` runs it with `--apps` (on by default with `HARNESSLY_UI_SLOTS=on`): the
  plan lists every installed app, and one that is on and does not fit blocks apply (`--force` overrides); one that is off
  is only shown. `--extensions FILE` stays the check of the Hub's adapters. When the runtime does not answer, the apps are
  reported as not checked and the upgrade goes on.
- **Isolation.** A view runs sandboxed, a failing one is held by a boundary of its own, a failing migration or a failing
  settings check names the app and leaves the rest running.

## Examples

- [`apps/mr-review`](apps/mr-review): review without edits, a comment in the MR only after the person confirms; `evals/no-edits.json` is a check to copy for `harnessly app eval`.
- [`apps/cashback`](apps/cashback): a pane and full-screen view with the month's picks in the chat's storage; the agent reads and writes them with `app.data.*`, shows the view with `app.open` and confirms changes with `app.ask`. In a site it adds a card template whose elements carry `data-hl-field`, and an inspector view that opens on a click on one of them and writes the value back with `hl.sinopia.setFields`.
- [`apps/moodboard`](apps/moodboard): a Sinopia document type of its own (`acme.moodboard`) built from the SDK alone: its editor view, a JSON Schema and a migration between two versions of the format.
- [`apps/standup`](apps/standup): a `trusted` app with a local stdio server, the workspace's files as the shared store, a pane and full-screen view, a card from a tool's result, and the worked example of [the guide](build-apps/08-worked-example.md).
- [`apps/tracker-side`](apps/tracker-side): a sidebar widget (`side`) that shows the person's open Yandex Tracker issues through `hl.connections`: no key in the app, a read agreement, and a word for each state (not connected, no agreement, waiting for a sign-in, off, empty, a list).
- [`apps/deck-lint`](apps/deck-lint): «Валидатор презентаций», on in presentations only (`sinopia.slides`): word and font-size rules that mark the slides' blocks and stop a share while one is an error, a panel with the longest texts, a selection item that asks the agent to shorten the text.

## State

What ships now: the manifest and its check, the registry, `harnessly app`, the per-chat list of apps
(`conversation.apps`, with the page's switch), what a Claude Code chat's agent gets from them (plugin, instructions, tool
policy, the `harnessly-app` tools), views in the pane, as cards in the chat and as the app's own page with the chat
beside it, the SDK, the bridge, the storage, the host calls and the inspector, and in Sinopia the Document API, panels, the
selection bar, checks with marks and the share gate, and bindings, and sharing: immutable versions on dev, beta and
stable with rollback and evals as the gate to stable, the team's catalog with installs for the team, standalone apps by
link, and `harnessly app eval`, and the files of the workspace within an app's masks, the document types an app adds, and
the public catalog. The process comes next.

Not built yet: the hub's own catalog and storage of packages (the team's and the public list come from the platform's relay,
the `apps.team` op and its public counterpart, and are not sent by this repo's hub), `app fork` and `app export`, `app eval init`, evals on
Codex, and the check of a published version against the requests the evals made.

A remote editor can [report its opened object](apps/remote-object-reports.md) to the app stage.
