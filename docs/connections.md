# Connections: trackers, wikis and code hosts

A person connects their own tools once, in **Settings → Connections**, by pasting any link of them: an issue, a page, the
start page. The runtime finds out which product it is, where it runs and which version, asks for the right credentials,
checks them, and from then on the tracker app, link previews, task cards and the agents read that tool through one
common format. No agent ever holds the token.

The code is `internal/connections` (the core and one file per product) and `cmd/runtime/routes_connections.go` (the
routes). Remote MCP servers are connected in the same section and given to the agents as tools: see
[MCP servers as connections](mcp-connections.md).

## Products

| Product | Kind | Reads | Where it runs |
| --- | --- | --- | --- |
| Jira | `jira` | issues | Atlassian Cloud (REST v3), Server / Data Center 7.x–11.x (REST v2), any domain and context path (`/jira`) |
| Confluence | `confluence` | pages | Atlassian Cloud (under `/wiki`), Server / Data Center; login and password before 7.9, tokens after |
| YouTrack | `youtrack` | issues | YouTrack Cloud (`*.youtrack.cloud`, `*.myjetbrains.com`) and self-hosted, any context path (`/youtrack`) |
| Linear | `linear` | issues | linear.app |
| GitLab | `gitlab` | issues, code | gitlab.com and self-managed (the token page moves at GitLab 16) |
| GitHub | `github` | issues, code | github.com, GitHub Enterprise Cloud (`*.ghe.com`) and Server (API under `/api/v3`) |
| Gitea / Forgejo | `gitea` | issues, code | self-hosted |
| Redmine | `redmine` | issues | self-hosted (API key) |
| Yandex Tracker | `yandex-tracker` | issues | tracker.yandex.ru, with the organization id |
| Notion | `notion` | pages | notion.so (an integration token) |
| MediaWiki, Outline, BookStack, Wiki.js | `mediawiki`, `outline`, `bookstack`, `wikijs` | pages | self-hosted or their clouds |

Issues of every product come in one shape: key (`ABC-12`, `group/project#12`, `owner/repo#12`), title, status with a
category (`todo`, `doing`, `done`, `unknown`), type, priority, project, assignee, reporter, parent, labels, dates,
description as plain text or Markdown and the last comments. Pages: id, title, space, excerpt, author, date and body.

## How a link is recognised

Every product looks at the pasted link at once (`connections.Detect`); the first that recognises it wins. A product
claims a link only by its own signature: a known host (atlassian.net, youtrack.cloud, linear.app, github.com, …), its
JSON answer (Jira's `serverInfo`, YouTrack's `/api/config`, GitLab's `/api/v4/version`, …) or its own header — never a
plain page that answers 200. The context path is found by cutting the link before the product's own routes
(`https://h/jira/browse/X-1` → `https://h/jira`). Anonymous requests are shared between products and capped at 12 s per
link; addresses of cloud metadata services (169.254.0.0/16) are refused.

A Linear link belongs to the connection of its own workspace (`linear.app/<workspace>/…`): workspaces repeat each
other's keys, so another workspace's connection does not open it. The workspace comes from the account that signed in, at
connecting and at every check.

The answer names the sign-in methods in the order the page offers them (an API token with an email for Atlassian
Cloud, a personal access token, a login and password for old Server versions, …), with the address where the token is
created on that very instance.

## Where it is kept

- `connections.json` in the runtime's data folder: product, address, version, sign-in method, the non-secret login, who
  the credentials signed in as, the state of the last check, which connection is primary. No credential.
  A spent rate limit (GitHub also says it with a 403) is `unreachable`, never `denied`: the token is good.
- The credentials: in [the safe](safe.md) as the secret `conn-<id>`, encrypted with the machine's key. Each read is
  recorded in the safe as a use by «connection <name>».
- A command gets no value of them: `harnessly secret run` and `secret file` refuse the credentials of connections,
  connectors and MCP servers (`integration`). The runtime uses them itself.
- Connecting the same instance with the same login again replaces the credentials: that is how a token is rotated.
- Log lines name connection ids, kinds and reasons; never a credential or an address with a login in it.

## On every machine of the person

With [the hub's safe](safe.md) (`RUNTIME_SECRETS_MODE=hub`) the credentials `conn-<id>` already lie in the person's
folder of the hub, which every machine of theirs reads. The list itself goes there too, so a machine the person enrolls
has their connections without connecting again:

- The record `sys/connections` of the person's folder holds what `connections.json` holds (no credential) and when each
  removed connection was removed (kept 180 days). No route that takes a plain name sees it: it is not in the safe's
  list, `harnessly secret run` cannot reveal it.
- Each change on a machine (connect, reconnect with a new token, rename, primary, remove) goes to the record; the list
  takes the changes of the other machines at most every 30 seconds, and a machine with no list of its own yet waits for
  the record before it answers. Of two copies of a connection the later change wins; a removal wins over every change made
  before it, so a connection removed on one machine leaves the others, and its credentials leave the safe at once.
- Rotation: connecting again with the same login on any machine keeps the connection and replaces `conn-<id>`, so every
  machine uses the new token (each one may keep the old one for up to 30 seconds in its cache). Two machines that
  connected the same instance and login on their own keep the later one, and the other's credentials are removed.
- The hub away: each machine keeps its own list and changes it as before; its next sync gives the record what it changed
  meanwhile. A machine whose safe cannot read `conn-<id>` shows the connection as `denied`; connecting it again (one
  sign-in) puts the credentials in the person's folder for every machine.
- A machine of another person reads another folder: it never gets the record or the credentials.
- The hub keeps the record only behind its rollout switch `connections-shared` (docs/hub/rollout-switches.md), by the
  owner's email and the machine. It is on unless a row says otherwise; a row that turns it off makes the hub refuse the
  record, the machine asks again in 10 minutes and its list is its own. Other safe modes keep the list on the machine.

## The primary connection

Each capability (issues, pages) has one primary connection: the one the person marked, else the first of their own,
else the deployment's. The tracker app and bare task keys (`ABC-12`) use the primary connection with issues; `harnessly
issues` and `harnessly pages` use the primary one unless `--conn` names another.

## The deployment's tracker and GitLab

A deployment that names `RUNTIME_TRACKER_URL` (a YouTrack) gets it listed as the connection `env-tracker`, with the
token the tracker routes already read (`YOUTRACK_TOKEN`, else a `youtrack-token` file in `RUNTIME_SECRET_CONFIG_DIRS`
under the home). The first of `RUNTIME_GITLAB_HOSTS` is listed as `env-gitlab` with `GITLAB_SELF_TOKEN` (or
`gitlab-self-token`). Both are read-only on the page (409 `read-only` to rename or remove), can be made primary, and
the agents read them like any other connection. An instance the person connects themselves hides the deployment's
copy of it.

While `env-tracker` is the primary tracker, the tracker app, task cards (`RUNTIME_TASK_KEY_RE` keys) and the tracker's
link previews keep their own reads, answer for answer. A connection of the person's that is primary is read through
its product instead, in the same answer shapes. Links on any connection (an issue on Jira, a page on Confluence, an
issue on the deployment's GitLab) get a preview whatever is primary.

## Routes

`<platform>` is `RUNTIME_PLATFORM_API` (default `/api/platform`). The page's routes want a page session of the same
origin; the CLI's want the cli-token and allow reading and writing issues and pages (adding, renaming or removing
connections stays page-only).

| Route | Answer |
| --- | --- |
| `GET <platform>/connections` | `{connections: Conn[], kinds: Kind[]}` |
| `POST <platform>/connections/detect` `{url}` | `{detection}` |
| `POST <platform>/connections` `{detection, method, credentials, name?}` | `{connection}` after the credentials are checked |
| `POST <platform>/connections/<id>/check` | `{connection}` with the new state |
| `PATCH <platform>/connections/<id>` `{name?, primary?: true}` | `{connection}` |
| `DELETE <platform>/connections/<id>` | 204; the credentials leave the safe |
| `GET <platform>/connections/<id>/projects` | `{projects}` |
| `GET <platform>/connections/<id>/issues?q=&mine=1&open=1&project=&native=&limit=` | `{issues}` |
| `POST <platform>/connections/<id>/issues` `{project, title, description?, type?, priority?, assignee?, parent?, labels?}` | `{issue}` |
| `GET <platform>/connections/<id>/issue?key=` | `{issue}` |
| `PATCH <platform>/connections/<id>/issue?key=` `{title?, description?, status?, priority?, assignee?, labels?}` | `{issue}` |
| `POST <platform>/connections/<id>/issue/comments?key=` `{text}` | `{comment}` |
| `GET <platform>/connections/<id>/mrs?q=&state=opened\|merged\|closed\|all&limit=` | `{mrs}`: merge requests of a connection with the `code` capability (GitLab), up to 10, each with the pipeline at its head |
| `GET <platform>/connections/<id>/pages?q=&limit=` | `{pages}` |
| `POST <platform>/connections/<id>/pages` `{space?, parent?, title, body?}` | `{page}` |
| `GET <platform>/connections/<id>/page?id=` | `{page}` |
| `PATCH <platform>/connections/<id>/page?id=` `{title?, body?}` | `{page}` |
| `GET <platform>/connections/resolve?url=` | `{connection, target: {kind, key}, issue?, page?}`; 404 when no connection owns the link |
| `GET /api/cli/connections`, `/api/cli/connections/resolve`, `GET/POST/PATCH /api/cli/connections/<id>/projects\|issues\|issue\|issue/comments\|mrs\|pages\|page` | the same reads and resource writes for agents |

Refusals are `{error: reason}`: `unknown-product` 422, `denied` 424 (the service refused the credentials — never 401 or
403, which the page reads as its own session), `not-found` 404, `unsupported` and `bad-request` 400, `read-only` 409,
`unreachable` 502.

The existing routes answer connections too: `<platform>/link-meta?url=` gives an issue of a connection as
`{kind: "issue", key, title, state, resolved, assignee, type, parent}` and a page as `{kind: "page", id, title, space,
excerpt}`; `?key=` takes a bare key of the primary tracker. `<platform>/task?key=[&conn=<id>]` gives an issue in the
task card's shape. Both answer once the person connected something of their own, whatever the deployment names. The
page's config carries `connectionHosts`, the hosts of the connections with issues or pages as they are at page load.

## Opening a link

A link of the chat, a chip, the context menu and `harnessly open task <url>` go through one rule, and a connection's
link is looked at before the remote browser is. The runtime asks the connections (`Resolve`: no network call, by host
and path), then the documents provider (`resolve`, see [documents and boards](doc-adapters.md)):

- An issue opens in the pane's task tab, read through the connection that owns the link. The tab's target is
  `conn:<connection id>:issue:<key>`, so two trackers that share a key on different hosts each open their own, and the
  key keeps its case and hyphens. The web reads it with `<platform>/task?key=&conn=`.
- A wiki page opens in the same tab as a reader (`conn:<id>:page:<id>`): Markdown with no raw HTML and no pictures, and
  a link to the original page.
- A document or board of the documents provider opens by the provider's embed address.
- When the connection's sign-in was refused, or the provider answers 401/403, the answer is `{tab: "link", reason:
  "connect"}` and the page shows a "Connect" action that leads to Settings → Connections. When the provider cannot be
  embedded it is `reason: "embed"` and the action is "Open original link". Nothing is opened and the remote Chrome is
  not started; frame and CSP restrictions are never lifted.
- A link nobody claims, an unreachable service or a provider without `resolve` open in the browser as before. A
  click with ctrl, cmd or the middle button keeps navigating outside.

The agent's `open` command refuses a `link` answer with the same words instead of starting the browser.

## From the person's other machines

With the hub's switch `connections-local-tools` on, a machine publishes its trackers and wikis (and its own MCP servers)
to the hub without their keys, and the agents of the person's other machines read and write them through the hub:
`projects`, `search_issues`, `issue`, `create_issue`, `update_issue`, `comment_issue`, `search_pages`, `page`,
`create_page`, `update_page`. Only the machine that keeps the keys answers; while it is off the call
says so and waits. Details: docs/hub/sources.md «Подключения машины для других машин».

## For agents

```
harnessly connections                       what is connected: id, product, address, capabilities, state, primary
harnessly issues --mine --open              my open issues in the primary tracker
harnessly issues --conn ID --project ABC login bug
harnessly issue ABC-12                      one issue with its description and last comments
harnessly issue https://acme.atlassian.net/browse/ABC-12   a link is read by the connection that owns it
harnessly issue create --project org/repo --title "Bug" --body "Details" [--conn ID] [--labels bug]
harnessly issue update org/repo#12 --status closed [--conn ID]
harnessly issue comment org/repo#12 "Fixed" [--conn ID]
harnessly mrs --state opened HRN-796        merge requests that name a task, with their pipelines (GitLab, capability code)
harnessly pages onboarding                  search the primary wiki
harnessly page ID|URL                       read one page
harnessly page create --space ENG --title "Runbook" --body "..." [--conn ID]
harnessly page update 123456 --title "Runbook" --body "..." [--conn ID]
```

By default (`unified-connections`, on unless `RUNTIME_WEB_FEATURES` lists `-unified-connections`), a command
without `--conn` uses the only eligible account or an explicitly marked
primary. If neither decides it, the runtime returns `account-required`: use `harnessly connections` to find the intended
ID, then pass `--conn ID` (also for `issue URL` and `page URL`). A provider refusal is not a reason to try another account.
For URLs with an explicit account, the CLI refuses runtimes that cannot guarantee this choice; use the resource key
with `--conn ID` on those runtimes.
Tracker cards with only a bare issue key and the tracker feed use the same choice; choose a primary in Settings →
Connections, or open a task by its full link to identify its tracker. `-unified-connections` brings back the old screen
and the old selection behavior.

`--json` prints the runtime's answer. Every agent's prompt says the same next to the safe's block: read trackers and
wikis with these commands, never ask for their tokens in the chat, and when a service is not connected ask the person to
connect it in Settings → Connections. The person's MCP servers reach the agents as
tools of their own ([MCP servers as connections](mcp-connections.md)).
