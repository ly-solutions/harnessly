# Harnessly Agent XPC

The GUI user LaunchAgent advertises `ru.harnessly.desktop.agent`. The app uses
`NSXPCConnection(machServiceName:options: [])`, exports `HLAppBrowser`, then calls
`HLAgentControl.attachWithReply:` after resuming the connection. The Agent is the
only listener and calls the app on that connection. Both peers set the code-signing
requirement before resuming the connection. The requirement pins the peer's
identifier and the shared Developer ID team under the Apple generic anchor.
Ad hoc builds pin the exact bundled peers during the same check.

`invoke:reply:` and `updateWorkspace:reply:` accept UTF-8 JSON in `NSData`.
The [schema](agent-xpc.schema.json) defines the messages. Run
`node tools/native-agent-xpc.mjs --write` to regenerate the Rust and ObjC types.

The app selects the browser profile from the call's workspace UUID. The hub
supplies the conversation ID outside of the tool arguments and the app scopes
its tab selection and ownership checks to that conversation. It checks
the deadline and workspace again just before input. It returns an MCP tool
result in `result`, or a structured refusal in `error`. If a connection drops
after the Agent sent a call, the outcome may be unknown. Both endpoints must
avoid replaying input on reconnect. A key identifies one call and must stay
bound to its original method, arguments and deadline within its workspace.

When needed the Agent opens the app with `--agent-background`, without
activation. The app establishes XPC before any call is forwarded. Browser calls
remain subject to workspace permissions and the person's control in the panel.

`upsert` binds a local workspace UUID to a hub origin and returns a public key
and the device name, OS and architecture. Pair through the hub's authenticated
`POST /api/me/devices`, then report the returned ID using `pair` and the same
origin. Repeating `upsert` gives the same key and the device ID if already known.
The private key and three permissions are managed by the Agent. `activate`
pauses old-space GUI input. `remove` clears the workspace pairing and permissions.
Both actions acknowledge with an empty result object.

`permissions:reply:` returns the workspace's effective file, computer use and
browser access. `requestPermission:reply:` adds a kind (`files`, `computerUse`
or `browser`) and shows an Agent-owned native window. Invoke it from a person’s
gesture. Its reply reports the effective access whether the person granted or
declined it. Computer use also needs both macOS privacy permissions.

On Developer ID builds, both peers check the expected identifier under the
common Apple developer team. On ad hoc builds, both peers verify the static
signature of the installed sibling and pin its exact CodeDirectory hash and
identifier. The expected path comes from within the app bundle.

## Access requests

`access:reply:` takes the same version and local workspace UUID. The supported
actions are:

| Action | Additional fields | Result |
| --- | --- | --- |
| `list` | | `{policy,requests,folders}` |
| `configure` | `kind: files\|computerUse\|browser`, `mode: ask\|off` | updated list |
| `decide` | `requestId`, `decision: allow\|deny` | `{state: allowed\|denied}` |
| `folders` | | updated list after the native folder picker |
| `repositories` | | `{repositories:[{path,name}],candidates:[{id,path,name,isRepository}]}` |
| `grantCandidates` | `candidateIds` from the last local scan | updated repositories and candidates |

Use the folder picker and candidate actions only on an explicit local gesture.
The scan lists repository markers within approved roots and checks the metadata
of a fixed `.git` marker in non-protected home candidates. It does not read
candidate files or send the list to a hub. Choosing additional folders retains
previous grants. Folder bookmarks help recover moved folders when the Agent restarts.

Each scope defaults to `ask` when the workspace has no saved policy. Explicit
`off` is persisted and prevents prompts for missing access. Existing approvals
remain in effect. A tool with missing access returns `needs_permission`. In
ask mode, the response also carries `permissionRequest` with `requestId`,
`workspaceId`, `kind`, `tool`, `target`, `reason`, `agent` (machine and
conversation IDs), `startedAt` and `expiresAt` (Unix milliseconds). The native
state feed exposes the same `permissionRequests` array. The queue is bounded and
expires requests after ten minutes. Stop and revoke invalidate pending requests.

An allowed Files request adds the exact folder presented in the request, with
symlink traversal refused. Browser and Computer approvals grant the workspace
category. A permission decision never executes the original call. A subsequent
tool call must have a fresh idempotency key. macOS privacy authorization is
requested at the first permitted computer use.

The owning hub session reads `GET /api/me/devices/{deviceID}/permission-requests`
and posts `{decision}` to the same route with `/{requestId}` appended. The hub
adds `deviceId` to DTOs and carries both operations over the authenticated
device link. The local MCP socket cannot make approval decisions.

### Hub opt-in requests

The hub lists requests for a signed-in chat at `GET /api/me/desktop-requests?machineId=…&conversationId=…`.
Each request has `requestId`, `kind` (`enableDevices` or `openMacApp`),
`agent` (`machineId`, `conversationId`), `startedAt`, and `expiresAt` in Unix milliseconds.
The owner sends only `{"decision":"allow"}` or `{"decision":"deny"}` to
`POST /api/me/desktop-requests/{requestId}`.

A paired Agent may use the signed, read-only `/device/requests/v1` link while the
regular tool link is disabled. The `device.chat_feed` frame carries `desktopRequests`
and `enableToolLink`. An opt-in request grants the switch for the account.
The Mac's file, computer, and browser grants are checked on their own tool calls.

For a decision from native UI, the Agent sends the optional
`HLAppBrowser.desktopRequestDecision:reply:` request with `version`,
`workspaceId`, `requestId`, and `decision`. The app uses that workspace's
owner session and confirms the hub's `state` (`allowed` or `denied`).
