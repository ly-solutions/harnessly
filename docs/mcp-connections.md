# MCP servers as connections

A person connects remote MCP servers (Atlassian, Linear, Notion, Sentry, GitHub, …) once, in **Settings → Connections →
MCP servers**, and every Claude Code and Codex chat started after that has their tools. The runtime keeps the
credentials and signs every request; an agent never holds the service's token.

The code is `internal/mcpconn` (storage, probing, the OAuth client, the catalog), `cmd/runtime/routes_mcp.go` (the page's
routes, the sign-in callback and the agents' proxy) and `cmd/runtime/mcp_agents.go` (what a launch is given).

## Connecting

The page offers a catalog of well-known servers and a field for any MCP URL (streamable HTTP or the legacy HTTP+SSE
transport). Connecting always probes the URL first (`initialize` without credentials), so a catalog entry is only a
starting point. The probe finds how the server signs in:

| Sign-in | Found by | What the person does |
| --- | --- | --- |
| `none` | `initialize` answers without credentials | nothing: the server is connected at once |
| `oauth` | a 401 with OAuth metadata: `WWW-Authenticate: Bearer resource_metadata=…` (RFC 9728), the `.well-known` protected resource document, or the MCP 2025-03-26 fallback on the server's origin | **Sign in** opens the service's own sign-in in a popup; it comes back to harnessly and the row turns connected |
| `header` | credentials required and no OAuth metadata, or OAuth without dynamic client registration | pastes a token; the header name defaults to `Authorization`, a bare token gets `Bearer ` |

The OAuth client registers itself dynamically (RFC 7591) as a public client named `harnessly`, uses PKCE S256, sends the
server's canonical URL as `resource` (RFC 8707) and refreshes the access token a minute before it expires. A refresh the
service refuses puts the server back to "Sign-in expired".

## Where it is kept

`<data>/mcp-connections.json` (0600) holds the servers: id, name, slug, URL, transport, sign-in kind, header name,
whether agents get it, the last state and the tools `tools/list` named. Credentials are in the safe as `mcp-<id>`: the
typed header value, or the OAuth client and tokens. Client registrations are cached per authorization server and
redirect URI; a client secret, when a service hands one out, is in the safe too.

## On every machine of the person

With [the hub's safe](safe.md), whether the installation gave it (`RUNTIME_SECRETS_MODE=hub`) or the person
[moved the machine to it by a press](safe.md#moving-a-machine-to-the-hubs-safe), a service connected on one machine is on every machine of the
person with its sign-in: catalog services, OAuth sign-ins (mail, calendars), typed keys, the person's own APIs and MCP
servers. The code is `internal/mcpconn/shared.go`, `sharedplan.go`, `renew.go`, `apart.go` and
`choice.go`, and `cmd/runtime/mcp_sync.go`.

- **The list** is the record `sys/mcp` of the person's folder in the safe: names, addresses and settings of the services
  as `mcp-connections.json` holds them (without states, which each machine finds out for itself), when each removed
  service was removed (kept 180 days), and the names of what stays on a machine with the reason. The credentials are the
  secrets `mcp-<id>` of the same folder, not in the record. An address is kept as it was typed, though: a key that is
  part of it (`…/mcp?key=…`) is in the record, as it is in `mcp-connections.json`. Give a key as a header where the
  service takes one. A service keeps its id everywhere.
- **When.** At the start of the runtime (tried again until the hub answers), every five minutes, two seconds after a
  change, and when somebody opens the list, at most every 30 seconds. After a refusal of the hub, again in 10 minutes.
- **Which copy wins.** The later change; a removal wins over every change made before it. Only a removal by the person
  makes one: a missing or unreadable `mcp-connections.json` or an empty record removes nothing. One
  service that two machines connected each on its own, before they shared anything, is held apart: both keep theirs and
  say so until the person removes one. A connection made as a separate account is never such a clash.
- **Removing** a service removes it, and its credentials, for every machine. A sign-in that failed on one machine does not
  sign the others out: the state of a sign-in is each machine's own. Declining an agent's sign-in card in a chat takes
  back only a connection that this card made and nobody has signed in to.
- **Editing** a service of one's own writes its credentials only when the edit gives new ones, and over what the safe has
  at that moment: a new name or description leaves the sign-in alone, also while another machine renews it. A new address
  does not get the sign-in of the old one: sign in again, on any machine. The credentials of such a service say which
  address they were given for, and a machine that has another address for it does not send them.

### What stays on its machine

| What | Why |
| --- | --- |
| a program of the person's own, and a catalog program that signs in with nothing | it works with this machine |
| a server at a loopback address (`localhost`, `127.0.0.1`), or with a file of the machine in its settings | the address and the file mean something else elsewhere |
| servers of an agent's own config | they are the agent's; connected in Settings → Connections they travel |
| anything that signs in with a Claude account, or has such a token in its address or settings | Claude sign-ins never leave their machine |
| a service whose key is a secret of the safe named by the person, when that name is another secret on the other machines or none | another machine would send its own secret of the name to the service. Settings names the secret; once it is one everywhere the service goes. A machine that takes a service looks too, and uses the copy that came with it where the name is a secret of its own |
| a service with another sign-in or address here than on the others | see «Two sign-ins for one service» |
| a service nobody is signed in to | there is nothing to share yet |
| what was there before the machine became this person's | it may be the previous owner's; connecting it again makes it the new owner's. A renewed sign-in that had not reached the previous owner's safe is dropped |

A service that is on several machines already is not changed into one of these: an address of this machine, a file of it or
a Claude sign-in given for it is refused (`stays-here`), nothing is written, and the others go on with what they have.
Connect it here a second time, as a separate service or another account; that one stays.

A catalog service that runs as a local package (`npx`, `uvx`) does travel. Where the program is missing, the machine says
which one. The other machines show, by name and with the reason, what a machine keeps to itself.

### Two sign-ins for one service

A machine that was on its own for a while (its safe went back to its file, or `sync.mcp` is off) may have got another key,
sign-in or address for a service the others have too. Then neither is written over and nothing of the two is mixed: this
machine goes on with its key at its address, the others with theirs at theirs. Settings → Machines lists the service by
its name with both choices, and so does `harnessly settings get safe.place`:

- **Put this machine's on all machines** writes its credentials into the safe under the lease, then its address into the
  record. The machine notes the choice before the first write. When the hub stops answering in between, or the runtime
  stops, the credentials may be in the safe already, so the machine renews nothing from its file: a token that is still good
  goes on, and the choice is finished without the person as soon as the hub answers, with `sync.mcp` off too. Another key
  for the service is refused until then. If the others got another sign-in meanwhile, the person is asked again.
- **Use the hub's here** takes theirs, address and all. This machine's own are removed.

A sign-in found in the file of which nobody can say whether the hub's followed it is not renewed before the choice: sending
a refresh token that was spent already may end the sign-in everywhere. The service says so, and signing in to it anew on
this machine helps too.

### After the way back

When the safe of a machine [goes back to its file](safe.md#moving-a-machine-to-the-hubs-safe), the services stay on it, and
their list does not follow the person there any more.

- **A sign-in with a refresh token is not copied.** It stays in the hub's safe and is read and renewed there under the
  lease, as on every other machine, so neither machine spends the other's token. A renewal the hub has not got yet, also
  one that was going on during the press, is used here and handed to the hub when it answers. While the hub is away a token
  that is still good goes on until it runs out or the runtime restarts.
- **Keys and tokens nothing spends** are copied into the file and work without the hub, also of a service that was never
  used here. When the hub does not answer during the way back they come when it does.
- **A service whose key is a secret named by the person** follows the file's secret only while that is the one the hub had
  at the way back. One that was another here, also after a way back without the hub, or that is put here later, is not sent
  to the service: the copy that came with the credentials is.
- **A service only this machine has** is its own again, and its credentials leave the hub's safe once the file has them. When
  that did not work (the hub was away), the next move drops them: they are no second sign-in to choose.
- **What is given here afterwards**, a key, a sign-in or an address, is this machine's alone. The next move asks which of
  the two to keep.
- **A machine that leaves the hub for good** cannot reach the shared sign-ins: the service asks to sign in again, and that
  sign-in is the machine's own. The others keep theirs. A renewal the hub never got stays with the machine, as it is the
  only one that works.
- **A machine that is somebody else's by then** uses nothing of the former owner's sign-ins from the hub.

### One sign-in on several machines

Many services give a refresh token that is good once: two machines that send the same one lose the sign-in, and some
services then revoke the whole family. So one machine at a time renews a shared sign-in, by a lease of the hub
([safe.md](safe.md), «One machine at a time»):

1. It takes the lease of `mcp-<id>` and reads the credential anew. If another machine has renewed it, that one is used and
   the service is not asked.
2. It asks the service, and writes the answer to its own encrypted file before anything else.
3. It writes the answer to the safe under the lease, which gives the lease up, and removes the copy of step 2.

What happens when something fails:

- **Another machine holds the lease.** A token that is still good goes on; else the call waits up to 40 seconds for the
  new one and then fails as unreachable. The service stays connected.
- **The hub is away before a renewal.** Nothing is renewed. A token that is still good goes on, also from memory; when it
  runs out, calls fail as unreachable until the hub is back. Nobody is asked to sign in again.
- **The hub goes away after the service answered.** This machine works with the new sign-in from its file and writes it to
  the safe when the hub is back. The others wait: a lease that nobody gave up is taken by force only five minutes after
  it was taken or later.
- **The machine dies after its own write.** The same: it finishes at its next start.
- **The machine dies between the service's answer and its own write.** The new token is lost. A service with one-time
  tokens then refuses the old one, and the person signs in once more, on any machine, for all of them.

A new sign-in on any machine that follows the list replaces the credential for all. Other machines may use the previous access token for up to
30 seconds, as they do after the rotation of any secret.

**An older hub or machine agent** cannot give leases (`who` does not answer `leases`). Then nothing of this goes or comes:
each machine keeps its services and renews the sign-ins that it alone has, and Settings says so. A machine whose runtime is
older than this does not see the record. Do not go back to such a runtime on a machine that already shares: it would renew
the shared sign-ins without a lease.

**A hub or an agent that goes back** to such a version after sign-ins were shared pauses them: nobody renews a shared
sign-in without a lease, so each stops when its access token runs out, often within an hour. With an older hub that is on
every machine; with one older agent on its machine only, which still takes what the others renew. The service then says
that the hub or the agent is of an earlier version, and Settings → Machines says it too. Nothing is lost and nobody is asked to sign in:
after the update the sign-ins go on. Signing in anew meanwhile helps for the life of one access token. Keys and services
without a sign-in are not touched.

**Triggers and watchers** that name a connection keep working, since its id does not change. They are not copied by this:
they run where they were made. The copy of a service that a machine published for the person's other machines
(`connections-local-tools`) is hidden on a machine that has the service itself.

**The switch.** On from the start. Settings → Machines has it in the group of what follows the person, with the last sync,
«Sync now» and what did not travel; `sync.mcp` is the setting and `RUNTIME_MCP_SYNC=on|off` sets it for the machine and
locks it. Off, the machine neither reads nor writes the record, and a removal is of its own copy only; the sign-ins it
already shares are still renewed by lease, and a key, a sign-in or an address given on it is this machine's alone
(«Two sign-ins for one service»). The hub keeps the record behind the rollout switch `mcp-shared`
([rollout-switches.md](hub/rollout-switches.md)), on unless a row says otherwise. `GET <platform>/sync` has the state as
`mcp`; `PUT <platform>/sync/mcp {on}` switches it and `POST` makes a round now.

## Routes

The page's routes need the page session and the same origin (`sameorigin`), like the other connections:

| Route | Answer |
| --- | --- |
| `GET <platform>/mcp` | `{servers, catalog, shared?}`; `shared` are the ids the person's other machines have too |
| `POST <platform>/mcp/probe {url}` | `{probe: {url, transport, auth, name?, oauthUnavailable?, headerName?}}` |
| `POST <platform>/mcp {url, name?, catalogId?, transport?, header?}` | `{server, authStart}` (`null` when connected at once); an OAuth server waits in state `signin` |
| `POST <platform>/mcp/<id>/signin {origin, returnTo?}` | `{authUrl}` |
| `GET <platform>/mcp/callback?code&state[&error]` | the small page that ends a sign-in (below) |
| `PUT <platform>/mcp/<id>/header {name, value}` | `{server}`, after a check with the new credential |
| `POST <platform>/mcp/<id>/check` | `{server}` with its tools read again |
| `PATCH <platform>/mcp/<id> {name?, enabled?}` | `{server}` |
| `DELETE <platform>/mcp/<id>` | 204 |

Errors are `{error: reason}`: `bad-request` 400, `not-found` 404, `signin-required` 409, `stays-here` 409 (what was given
works only on this machine or may not leave it, and the service is on the person's others too), `denied` and
`oauth-failed` 424, `unreachable` 502. None is a 401 or 403, which the page reads as its own session.

### The sign-in's way back

The page sends `location.origin`; the runtime takes it only when it is the origin the request came from (the `Origin`
header, else the host asked directly or through a proxy's `X-Forwarded-Host`). The redirect URI is that origin, the
prefix the browser put before `/api` (the app base path, `RUNTIME_APP_BASE_PATH`, `/m/<machine>` in a hub, when the
request came under it) and `<platform>/mcp/callback`.

The callback is a top-level navigation from the service's site, so it is not refused as cross-site; it needs the page
session (the cookie is `SameSite=Lax` and comes with it), and the state of a sign-in this runtime started (once, within
10 minutes). It answers a page without outside resources (CSP `default-src 'none'`, its script and style by a nonce)
that posts `{type: "harnessly-mcp", id, ok, reason}` to `window.opener` at the origin the sign-in started from and
closes; opened without an opener, it says how it went and links back.

A repeat consent (more scopes) that was declined or failed leaves a working connection as it was: only this page says so.
A client the authorization server no longer knows is forgotten when a refresh is refused, and the next sign-in registers a
new one.

## For agents

Every enabled server that is not waiting for a sign-in goes to each Claude Code and Codex launch (and resume) as one
more MCP server named `mcp-<slug>`, at the runtime's proxy on loopback:

- Claude Code gets one more `--mcp-config <data>/mcp/servers-<hash>.json` (0600, by content) with the runtime's own
  token header, and a copy of its settings whose `permissions.allow` adds `mcp__mcp-<slug>`: the tools are
  `mcp__mcp-<slug>__<tool>` and run without asking.
- Codex gets `-c mcp_servers.mcp-<slug>.url=…` and `-c mcp_servers.mcp-<slug>.env_http_headers={"x-cli-token"=…}`,
  the same token variable as the runtime's own MCP server.
- In a chat with apps the agent runs behind the operating system's wall, where the data folder and the person's token
  read as nothing. Its config is the same servers with the launch's own agent token (written next to the apps' other
  launch files), which the proxy takes as it takes the runtime's token. The app guard decides these tools like any other.
- The prompt's connections block says the servers are there as tools and to send the person to Settings → Connections
  for a missing one.

The list and state are read at every launch: a server connected while a chat runs reaches that chat when it starts
next.

### The proxy

`ANY /api/cli/mcp-proxy/<id>` takes the runtime's cli-token or a launch's agent token and forwards to the server's URL:

- Only the transport's headers pass (`Accept`, `Content-Type`, `Mcp-Session-Id`, `MCP-Protocol-Version`,
  `Last-Event-ID` up; `Content-Type`, `Mcp-Session-Id`, `MCP-Protocol-Version`, `Retry-After` down). The agent's token
  and cookies never go upstream; the server's sign-in challenge never comes back.
- Fresh credentials come from the service at every request. A 401 from the server refreshes the sign-in once and sends
  the buffered request again (bodies up to 4 MiB); a second 401 answers 409 `signin-required`, not a 401 the agent's
  CLI would try to answer with a sign-in of its own, and the page asks for a sign-in (`signin`) or a new token
  (`denied`). When the refresh itself gets no answer the state stays: the sign-in may be good.
- Event streams are copied as they come, flushed at every write.
- The legacy SSE transport: the `endpoint` event of the stream is rewritten to `/api/cli/mcp-proxy/<id>/message?to=…`,
  and a POST there goes to the announced endpoint, only on the server's own origin.
- Redirects are not followed, there is no overall timeout (a stream lasts as long as the agent keeps it), and cloud
  metadata addresses (169.254.0.0/16) are refused. Log lines name the server id and the status only.
- A server turned off for agents answers 404.

## Local servers, APIs and the hub

The catalog has three kinds of entries (`internal/mcpconn/catalog*.go`, 336 in all, in 23 groups):

- **Remote MCP servers** (`transport: http|sse`): the vendor's own hosted server, signed in with OAuth (dynamic client
  registration), a typed header or nothing. `TestRealRemoteServers` (`HARNESSLY_E2E_REMOTE=1`) probes every one as the
  page does. Not here, and why: Figma's and Slack's hosted servers admit only their own list of clients; Google's and
  Microsoft's (Gmail, Drive, Graph) have no client registration; T-Invest's needs the Russian root CA.
- **Local servers** (`transport: stdio`): an open-source MCP server the runtime starts itself, `npx -y <pkg>@<version>`
  or `uvx <pkg>==<version>` (uv is installed into `~/.local/bin` on first need). The person types the entry's fields
  (`env`); they are kept in the safe as one credential `mcp-<id>` and given to the process as environment variables,
  with nothing else of the runtime's environment. One process serves every chat of the machine: the runtime makes the
  handshake once, answers the agents' `initialize` from it, gives every request an id of its own, refuses the server's
  requests to the client (sampling, roots) and stops a process idle for 15 minutes. A server that answers with an error
  goes on serving the other chats; one that did not answer its only call starts anew. A managed sign-in's access token is
  renewed before the process gets it. `PUT <platform>/mcp/<id>/env`
  changes the keys (an empty one keeps its value) and restarts the process. `Server.problem` says why one does not start
  (no npx, the package does not run, the keys were refused). `TestRealLocalServers` (`HARNESSLY_E2E_MCP=all|<ids>`)
  starts every one with made-up keys.
- **APIs** (`transport: api`): a service with no MCP server worth running (Moscow Exchange ISS, Steam, T-Invest,
  Tochka, Yandex Music/Disk/Metrica/Webmaster/Direct/Tracker, Selectel, Figma REST, Higgsfield, Telegram Bot, VK,
  Mattermost, amoCRM, Bitrix24, exchanges, arXiv, OpenAlex, PubMed…). The entry has a base address (it may hold a
  `{FIELD}`: a self-hosted Mattermost, a Bitrix24 webhook), where the keys go (`apiHeaders`, `apiQuery`, `{BASIC:A:B}`
  for basic auth), a `checkPath` asked when the keys are typed, and a `guide` of the main paths for the agent. A path
  never leaves the base; an answer never carries a key back, and neither does an error, which does not name the base: a
  key can be in it.

A local server that takes a setting as a command-line argument, not an environment variable (SQLite's file path), puts
`{FIELD}` into its `Command`; the person's value for that field goes in its place, and an empty field drops the argument.
Not here, and why: Playwright, Chrome DevTools and Puppeteer (the agent has its own browser, `chrome_*`;
a second, empty one would duplicate it, and Puppeteer's reference package is archived); Atlassian's server already
covers Jira and Confluence; HubSpot's and Box's hosted servers admit no client registration (HubSpot is here as the
local server with a private app token, Box's local package does not import); Zendesk has no vendor server, only
community packages with a few hundred weekly downloads.

### A service's page and how to add an entry

Each entry has its own page, `/settings/connections/<id>`, written by hand: a description, three to
five things an agent can do with the service, the numbered steps to connect and official links, in Russian and in
English. It is text for the person; an agent is never given it. The pages are in `internal/mcpconn/service_pages*.go`:
`service_pages.go` holds the type and the first pages, the others one map per group of the catalog.

To add a service:

1. Put the entry in `catalog_new.go` (or the file of its kind): the pinned package or the vendor's address, the
   sign-in, `Blurb` and `BlurbRu` (one sentence each). For a local server start it with made-up keys first:
   `HARNESSLY_E2E_MCP=<id> go test ./internal/mcpconn -run TestRealLocalServers -v`, for a remote one
   `HARNESSLY_E2E_REMOTE=1 … -run TestRealRemoteServers`. An entry that does not start does not go in.
2. Write its page in the `guides…` map of a `service_pages_<group>.go` file under the same id: facts about the service
   and the server's real tools (read the package's tool list, not its marketing), steps that match the entry's fields
   or sign-in, and only official links, each one opened with `curl` (200, or a real page behind a bot check; a link
   you are not sure of stays out).
3. `TestCatalogGuides` fails an entry without a page, a page without steps or links, English text with Russian in it and
   a Russian text that is not Russian. `go test ./internal/mcpconn` runs it.
4. The catalog is part of the agent's surface (`evals/agent/surface.txt`): a new group of services or a change of how
   the hub finds them comes with a scenario in `evals/agent/hub-*.yaml`.

### The hub

Agents get one MCP server for all of it, `harnessly-hub` (`/api/cli/mcp-hub`, `internal/mcpconn/hub.go`), so a
hundred connections do not put thousands of tool descriptions into every chat:

| tool | what it does |
|---|---|
| `search_tools(query)` | ranks the tools of every turned-on connection by the words of the task (Russian or English); names catalog services that are not connected but would fit |
| `connections(query?)` | the connections in one line each; with a query, the matching ones with their tools |
| `tool_schema(connection, tool)` | the tool's input schema, read live (kept 10 minutes) |
| `call(connection, tool, arguments)` | calls it on the account selected by its connection ID. Setup may be retried before dispatch. If the answer is lost after dispatch, check what the call changed before trying again. A 401 renews an OAuth token and sends the call once more; a 403 is that tool's refusal and leaves the connection as it is. An answer over 12 000 characters is saved to a file and only its start comes back with the path |
| `api_request(connection, method, path, query, body)` | a request to an API connection with the person's keys |
| `manage(connection, action)` | checks a connection again (`check`) or turns it `on` or `off` |
| `connection_add(…)` | plans a custom connection and asks the person to approve it. Available when the chat can ask for confirmation |
| `trigger_add(…)` | discovers, drafts and verifies a trigger. Applying it requires the person’s approval. Available when the chat has the trigger planner and can ask for confirmation |

The hub and the servers through the proxy come with the runtime's token in a header, never with a sign-in. The agent
of a chat with apps (behind the apps' wall) gets neither: it reads an app's content, and through them it could call
any tool of any of the person's connections, a send too, without a card. Its launch leaves them out of its config
(`retokenMCP`, `internal/apps/launch.go`), and the runtime refuses its token on both routes (`agentRoutes` in
`cmd/runtime/apps_agent.go`); an app's agreed connections go their own way, through `/api/cli/apps/mcp/`.
A refusal of the runtime's (401, 403) is taken by Claude Code for an OAuth sign-in: it writes the server into
`mcp-needs-auth-cache.json` of the profile and offers only `authenticate` in every session after. So each launch takes
the runtime's own servers out of that file (`cmd/runtime/mcp_needsauth.go`).

When the turned-on servers have at most 40 tools together, agents also get them as servers of their own
(`mcp__mcp-<slug>__<tool>`), as before; past that, only the hub. The scenarios `evals/agent/hub-*.yaml` check that an
agent finds and uses connections through the hub (`setup.connections` connects keyless catalog entries on the stand).

## For apps

The same connections reach an app's views through `hl.connections` of `@harnessly/app-sdk` (docs/apps.md, «The person's
connections»; the guide `harnessly app docs connections`): `list`, `tools`, `call`, `api` and `request`, over
`POST <platform>/apps/connections` (`cmd/runtime/routes_apps_connections.go`). An app names the catalog entries (or groups,
the catalog's `kind`) it needs in its manifest, the person agrees to each for each app, and what it reads is only what the
server marks `readOnlyHint` and GET requests (`mcpconn.APIReads` also lists the searches of an API that are POSTs, such as
Yandex Tracker's `/issues/_search`); a change goes out only after the person's yes to that call, in the page. An answer is
scrubbed of the connection's keys (`Service.Redact`), at most 512 KiB, 20 calls in 10 seconds per app and connection. The
connections' service tells the apps when it writes (`Service.OnChange`), which is the event `connections`. Connections made
by a pasted address are services of the person's own and are named in a manifest as `custom-<slug>`, below.

## The person's own services

A service that is in no catalog (the company's internal API, a self-made MCP server, a local server of one's choice) is a
connection of the same record as the catalog's, with an id of its own, `custom-<slug>` (`Server.catalogId`; the slug is
made once from the name and made unique, the machine's id of the record stays `m…`). It is kept in `mcp-connections.json`
and its keys in the safe as `mcp-<id>` like the others, so the hub, the proxy, the apps' `hl.connections` and the page
treat it as one of them. A server added by a pasted address gets the same id and an empty description (older records are
given theirs when the file is first read). The description, which the catalog writes by hand in `service_pages.go`, is
`Server.custom`: the group (`category`: any of the catalog's groups, `utility` when none fits), the one-letter mark,
`about`/`aboutRu`, `can`, `steps`, `links`; an API's `guide` is the record's own. `entryOf(srv)` reads a catalog entry or
makes one from the record, which is what the hub's search, the page and the apps' groups use.

| Kind | What it keeps | Check on connecting |
| --- | --- | --- |
| `mcp` | the address, `http` or `sse` (the probe decides), a header name and the one key of it, or OAuth, or nothing | `initialize`, then `tools/list` with the key; OAuth waits for the person's sign-in |
| `api` | the base address (it may hold `{KEY}`), where each key goes (`apiHeaders`, `apiQuery`, `{BASIC:A:B}`), `checkPath`, the guide of the main paths | a GET of `checkPath` with the keys |
| `local` | `npx -y <package>@<exact version> …` or `uvx <package>==<exact version> …` and its keys as environment variables; a Docker image, a script, `latest` are refused | started once, only after the person's yes |

A key is never a value of the record. `keys[]` names the variables (`API_KEY`), `apiHeaders`/`apiQuery` carry only
`{API_KEY}` placeholders (a header whose value is a literal secret is refused), and the value is typed by the person on the
service's page or copied by the runtime from a secret of the safe the key names (`keys[].safe`, which must start with the
service's id: an agent cannot point a service at another secret of the safe).

### How an agent connects one

The hub's `connection_add` (only on a runtime that can show a card; `connection_add {help: true}` prints the steps):

1. The agent finds out the kind from the address, the docs or the OpenAPI file, and writes the record: for an API the
   base address (`servers[0].url`), where the key goes (from the security scheme), a cheap `checkPath`, a guide of the main
   paths; the description in the person's language; the category.
2. It asks for each key with `harnessly secret ask custom-<slug>-<key> --why …` (a card of the safe) and names the secret in
   `keys[].safe`. A key is never an argument, a command line or a message.
3. `dry_run: true` tries it (an MCP address is initialised and its tools listed with the key; an API's check path is asked
   with the key from the safe; a local server is never started) and says what would be made.
4. Without `dry_run` the person gets a card in the agent's own chat, the card of `harnessly connector act`
   (`<platform>/connector-actions`, a proposal of the connectors' service made by `ProposeRun`), listing the kind, the
   address, where each key goes and from which secret, what was tried, the description and, for a local server, the command
   and a warning that it runs someone else's code. Only a yes makes the record (`Service.SaveCustom`); the call waits 90
   seconds and answers "waiting", to be called again with `proposal=<id>`. The same id changes a service made before. The
   card is shown on the page only, never in a chat bot (a one-tap «Send» would not show the command that runs).
5. The answer says what was made and how to use it (`api_request(connection, path)`, `call`, or the sign-in the person still
   has to make). The proposal and its yes are in the journal of sends (`connector-sends`), without any key.

### By hand

Settings → Connections → **Your own service**: «Connect with the agent» opens a new chat with the request written in its
field; «Add by hand» has an MCP address (the probe finds the sign-in), an API (base address, the header and prefix the key
goes in, a check path, the key) and a local server (a command, with a checkbox saying that it runs someone else's code).
The page of a service of one's own is the page of a catalog one with an editor of its name, group and description
(`PATCH <platform>/mcp/<id> {name?, custom?, guide?}`), the keys form, check, turn off and remove. `POST <platform>/mcp/custom
{input, values}` makes or changes one (`input` is `mcpconn.CustomInput`, `values` the keys typed).

The scenarios `evals/agent/own-api-by-spec.yaml` and `own-mcp-by-address.yaml` check the agent's way.

## The agents' servers

Every MCP server Claude Code or Codex is configured with outside harnessly becomes a connection by itself, with no
button: one registry for agents, triggers and rules. The runtime only reads the agents' files and never changes them.

- **What is read** (`internal/mcpconn/agentscan.go`): `~/.claude.json` (its `mcpServers` and each
  `projects.<path>.mcpServers`), the `.mcp.json` of those projects, the `.mcp.json` (and an inline `mcpServers` of
  `.claude-plugin/plugin.json`) of each installed plugin at the version `~/.claude/plugins/installed_plugins.json`
  names (a plugin turned off in `~/.claude/settings.json` is passed over), and `[mcp_servers.*]` of
  `~/.codex/config.toml` (`$CODEX_HOME`). `${VAR}`, `${VAR:-default}` and `${CLAUDE_PLUGIN_ROOT}` in an address or a
  command line are expanded with **the agent's environment**: a pane starts `env -i <a few variables> $SHELL -l`, so the
  runtime runs a login shell the same way and reads its `env` (`cmd/runtime/mcp_agent_env.go`, again when a login file
  changes; the runtime's own environment only when that shell does not answer). A default is used only when the agent's
  environment has no such variable, and the trace says so («expanded by default»). An address that needs a variable
  that is not set is skipped with that reason.
- **Local servers must answer**: an address on loopback is probed (initialize, 20 s); one where nothing answers MCP is
  not taken — a default may point at an old process or at someone else's — and is tried again at the next minute. A
  connection made before keeps its address while its server does not answer.
- **Another value moves the connection**: the template (`agent.template`) is kept; when the agent's environment
  expands it to another address, the next sync moves the connection made from it (outcome «moved»; same id, checked
  again) — harnessly's own expansion, not the person's change. Two agents writing two ports for the same local server
  (a plugin's `${PORT:-17380}`, Codex's literal `17380`) make one connection, at the address the template expands to;
  the other port is noted in the trace.
- **One server, one connection**: servers are matched by a normalized address (`normKey`): a local
  server (loopback) by its path, the port aside; a remote one by host:port (the scheme's default port filled in) and
  path; a command line by its program and package, the version aside. A connection an agent made before at another
  address is moved, never doubled. Duplicates already in the file (an older sync made `crm` at the literal port and
  `crm-2` at the expanded one) are merged at the next sync, at the runtime's start: the one with a key in the safe
  stays, else the oldest; the agents' names and places are joined, the address the agents write now is taken, the
  other's key moves to it when it had none, and the other's id and slug become its `aliases`, so a trigger, an app or
  a hub call that names them still finds it (`Server.Is`). Outcome «merged» in the sync's report.
- **Not taken**: harnessly's own entries — the hub, the runtime's proxy (`/api/cli/…`), anything at the runtime's own
  address, its preview server, a `harnessly` command (`ownMCP` in `cmd/runtime/mcp_agent_sync.go`).
- **What is made** (`SyncAgents`, `agentsync.go`): a connection per address or command line; the same server found in
  several places (a plugin and Codex) is one connection with all of them in `agent.from` («plugin example-infra»,
  «project <path>», «codex», «claude user»). The same address as a catalog entry, or the same npx/uvx package as a
  local entry, gives its `catalogId`; anything else is a service of one's own (`custom-<slug>`). A server the person had
  connected already is only marked (`agent.adopted`). New connections are checked in the background.
- **Keys**: a value written literally in a header or `env` goes to the safe (`mcp-<id>`, as a typed header or a local
  server's keys); `mcp-connections.json` never holds it. A value that only refers to a variable (`${TOKEN}`, `$TOKEN`,
  Codex's `bearer_token_env_var` / `env_http_headers`) leaves the connection in «signin» with `agent.missing`, and the
  safe asks the person for it under `mcp-agent-<slug>-<key>`; the next sync takes it from there (one reference in
  `Bearer ${TOKEN}` is replaced by the value). The scan is never held up by it.
- **A rescan** does not double connections and does not undo the person's changes: a server is found again by its key
  (`agent.key`) and only its agent mark changes. One gone from the agent's config is kept, `agent.present: false` with
  `goneAt`. One the person removed is remembered (`agentDismissed` in the file) and not made again. A sync that changes
  nothing writes nothing.
- **When**: at the runtime's start, once a minute when one of the files changed (or a key is awaited), and on the
  page's «Rescan» — `POST <platform>/mcp/sync` → `{outcomes, new}`.
- **No server twice**: the agents' configs are left as they are, so an agent that has a server directly does not get
  it again as `mcp-<slug>` from harnessly (`Server.HasAgent`, `mcpDirect`): a server of Claude's plugins still goes to
  Codex, one of Codex's still goes to Claude. The hub reaches all of them. The page marks such a connection «the agent
  has it directly (plugin …)».
- **Trace**: each outcome — taken, already there, skipped and why, waits for a key, key taken, gone — goes to the
  developer mode's trace under `mcp-sync` (`connectors.TraceSyncSeen`, docs/connectors.md «Developer mode»).
