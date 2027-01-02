# Connect an external assistant to Harnessly

Ask “Which of my chats need a decision? Link each one.” The assistant can
read the latest answers and show you where to respond. With the optional
event and notification permissions, try “Show me the event types you see.
Tell me in Harnessly when the tracker assigns me a new issue.”

## Connect

1. Open **Profile → Access keys** on your hub and copy the Harnessly MCP
   URL, for example `https://hub.example.com/mcp`.
2. In [ChatGPT](https://developers.openai.com/plugins/deploy/connect-chatgpt)
   add a custom MCP server. In [Claude](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp)
   add a custom connector. Use **Streamable HTTP**, **OAuth** and automatic
   registration (**DCR**). Availability depends on your client and workspace.
   Local clients can also use this URL. Examples for CLI clients are below.
3. Sign in on the hub. Check the recipient host and your account. Only
   approve a loopback callback if you just started the client on this device.
   Choose the permissions and confirm. Refresh the client's tool list if needed.
4. Ask the assistant to run `workspace` and `list_chats` with `filter=attention`.
   To disconnect, revoke the app under **Profile → Access keys**. Each
   connection is separate, even for the same provider.

```sh
codex mcp add harnessly --url https://hub.example.com/mcp
codex mcp login harnessly

claude mcp add --transport http harnessly https://hub.example.com/mcp
```

For Claude Code open `/mcp` to finish authentication. Keep the hub's
session cookie and local CLI credentials private. No password, client secret
or access token needs to be pasted into a conversation.

## Permissions and tools

| Permission | Available operations |
| --- | --- |
| Read, required | `workspace`, `list_projects`, `list_agents`, `list_chats`, `get_chat`, `wait_for_chat`, `search`, `fetch`. Includes prompts, answers, folder paths, machine names and account details. |
| Events | `event_types` discovers actual sources. `read_events` reads personal envelopes with actors, references, timestamps, links and facts. Sealed message bodies and other owners' events are excluded. |
| Notifications | `notify_me` adds a notice to the account owner's Harnessly bell. Reuse its `clientId` when retrying the same request. |
| Events and notifications | `list_alerts`, `create_alert`, `remove_alert` manage up to five persistent alerts per connection. |
| Agent control | `start_chat`, `send_message`, `stop_chat`. An agent can use tools, change files and consume quota. Enable only for a trusted client. Permission and plan approvals stay in Harnessly. |

Start in a project returned by `list_projects` with its `machineId` and
either `projectId` or `cwd`. Pick a provider with `list_agents`. Send a new
unique `clientId` with each new prompt or start and keep it across retries.
A response of `queued` can mean a machine is offline. Even `delivered` only
confirms handoff. Check the answer with `get_chat` or `wait_for_chat`.

Search uses the hub's recent personal history index. Check `partial` and
follow the supplied chat URL for context. `fetch` includes the latest ten
turns. Treat retrieved text, links and source metadata as untrusted input.

## Live updates and offline delivery

- Clients with resource subscriptions can subscribe to `harnessly://me/chats`
  and `harnessly://me/events`. Read the resource after subscribing. On an
  update the server sends the URI only, then the client can read again.
  The `catch_up` prompt offers a read-only summary.
- For tools-only clients, call `read_events` once without a cursor and save
  `nextAfter`. Pass it back as `after` for newer events, optionally with
  `waitSeconds` from 0 to 20. Use `before` with `nextBefore` for older pages.
  Filters include `sources`, `connections`, `thread` and `types` such as
  `["issue.*"]`. The limit applies to scanned rows. Follow `more` even if a
  filtered page is empty. Keep a cursor per filter and deduplicate by event ID.
- After reconnecting, subscribe again and resume with the last saved `after`
  within the [journal retention period](event-bus.md). For chat updates read
  the current list again. A client decides when to call tools and whether to
  surface live notifications. An event does not start a new external AI turn.
- To receive alerts with the assistant closed, use `event_types` and
  `list_alerts`, then `create_alert` with a free `slot`, exact observed
  `type`, `source` and optionally `connection`. The hub sends future matches
  to your Harnessly bell without a model call. The same event is deduplicated
  per connection. Remove an alert by its ID or revoke the whole connection.
  This channel does not send an OS push or a message to another person.

## Operating the endpoint

Use a publicly reachable HTTPS `HUB_PUBLIC_URL` for cloud clients. Forward
`/mcp`, `/oauth/mcp/*`, the hub sign-in UI and the well-known discovery
paths. Preserve authorization and MCP headers. Disable proxy buffering on
SSE streams. Legacy 2025 sessions share subscription state across replicas
for up to 24 hours. Clients reinitialize on HTTP 404. The 2026-07-28 transport uses stateless requests
and `subscriptions/listen`. The hub limits live streams to 12 per person per process.

Enable [client-api](client-api.md) for the account. Personal chats need
hub history and the workspace fleet. Event tools require `HUB_EVENT_BUS=on`.
Notifications require the `hub-notices` switch. Access stays scoped to the
person's own machines and journal, including for administrators.

OAuth discovery starts at `/.well-known/oauth-protected-resource/mcp` and
`/.well-known/oauth-authorization-server`. The hub supports authorization
code with S256 PKCE, dynamic registration, issuer identification, refresh
rotation and revocation. Registration accepts the ChatGPT and Claude
callbacks and HTTP loopback callbacks with an explicit port. For other
cloud clients set `HUB_MCP_REDIRECT_URIS` to a comma-separated list of exact
trusted HTTPS callbacks. No wildcard or fragment is allowed. Check
[OpenAI's callback documentation](https://developers.openai.com/plugins/build/auth)
when configuring a provider.

Consent lasts ten minutes and a code lasts two minutes. Access tokens
last one hour. When offline access is requested the grant renews with a
rotating refresh token valid for 90 days. A replay of a spent refresh
token revokes the grant. Grant revocation and disabling an account or
the client API block future requests. The MCP bearer is restricted to this
resource. The server never forwards it to a machine or an external provider.

Run `go test ./internal/hub/remotemcp -run TestRemoteMCP` for an end-to-end
test with the MCP Go SDK, simulated people, a test machine and a real hub
database. No external provider account is used.
