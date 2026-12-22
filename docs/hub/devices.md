# Devices: the desktop app as a device of the hub

The person's Mac with the desktop app is a **device** of the hub. The app holds its own link to the hub, so
an agent running on any of the person's machines can use the Mac even when the app's window is closed: take a
screenshot, open a site, read files from the folders the person chose, open an app, read or write the clipboard.

The person grants every right on the Mac itself. The rights show in the hub under Profile → «Устройства», and each one
can be taken away there or in the app.

The feature ships dark behind the switch `hub-devices`, set per person by the owner's email
([rollout-switches.md](rollout-switches.md)). While the switch is off, every route below answers 404, and the tab is
not shown.

## Pieces

| Where | What |
| --- | --- |
| `native/src/device_link.rs` | The link. It holds an Ed25519 key in the keychain (service `ru.harnessly.desktop`, account `device-key:<id>`), dials `GET /device/v1`, answers `device.call` and `device.revoke`, and reconnects with backoff. It runs on the app's runtime, with or without a window. |
| `native/src/device.rs` | The bridge methods `hub.device.*` ([native/bridge/schema.json](../../native/bridge/schema.json)). The hub page uses them to pair this computer and set its rights. |
| `internal/hub/devices` | Pairing, the list, revoking, the device's dial, and the agents' calls. |
| `internal/hub/link` | The device's dial: a `device` link next to the machines' `agent` links. Replicas pass a call to the replica that holds the link. |
| `internal/agent/devices.go` | The agent's relay. It signs the call with the machine's key and forwards it to the hub. |
| `cmd/runtime/routes_devices.go`, `harnessly desktop` | What an agent on the machine runs. |

## Pairing

There are two desktop apps, and only they make a device; `harnessly connect` ([connect.md](../connect.md)) does not.

- **Harnessly for Mac** (`native/cef`, Apple Silicon, macOS 14 or later, release `desktop-cef-nightly`) pairs the Mac by
  itself once the person signs in to the hub in it, and gives agents the `computer_*`, `files_*` and `mac_browser_*`
  tools ([INSTALL.md](../../native/cef/INSTALL.md)).
- **The older desktop app** (`native/src`, release `desktop-latest`) is paired by hand, as below, and has only the tools
  of the table «Rights».

The device belongs to the account that signed in. An agent sees the devices of the account that linked its machine to
the hub, so a Mac paired under another account is not found.

1. The person opens Profile → «Устройства» inside the desktop app and presses «Подключить».
2. `hub.device.begin` makes a new key and returns `{ name, os, arch, publicKey }`. Only macOS is supported; other
   systems get `unsupported`.
3. The page sends that to `POST /api/me/devices`. This needs the person's session; a personal token is refused with 403.
   The hub stores the public key and returns the device with id `dv_…`. A person can pair at most 20 devices.
4. `hub.device.finish {id}` puts the key in the keychain, saves `{id, hub, grants: {}}` in the app's config, and starts
   the link. From then on, the bridge methods answer only to the page of that hub.

The device starts with **no rights**.

## Rights

| Right | Tools | On the Mac |
| --- | --- | --- |
| `screen` | `screenshot` | Screen Recording permission (System Settings → Privacy & Security). The app asks for it when the right is turned on. |
| `browser` | `browser.open` (http and https only) | opens the default browser |
| `files` | `files.list`, `files.read` | only inside the folders added with the system's folder picker (`hub.device.folder`); a path is resolved and must stay inside one of them |
| `apps` | `apps.open` | `open -a` |
| `clipboard` | `clipboard.read`, `clipboard.write` | |

- **Turning a right on** happens only in the app. `hub.device.grants` shows a system dialog, and the right is set only
  after the person clicks «Разрешить». A page cannot add a folder by path; it can only remove one.
- **Taking a right away** works from either side:
  - In the app, it takes effect at once.
  - In the hub, it goes through `PATCH /api/me/devices/{id} {revoke: [...]}`. The hub stops calling that right at once
    and sends `device.revoke` over the link. The app removes the right from its settings.
  - If the Mac is offline, the right stays in `pending` and is revoked when the Mac next connects.
- The app reports its rights in the `device.hello` and `device.grants` events. The hub keeps them and calls a tool
  only when both the hub and the app hold its right.
- **Disconnecting** a device (`DELETE /api/me/devices/{id}`) closes its link with code 4010. The app then forgets the
  pairing and removes the key from the keychain.

## The link

The app dials `GET /device/v1` with the header `Authorization: Harnessly-Ed25519 m=<id>, t=<unix>, n=<nonce>, s=<sig>`.
The signature is Ed25519 over:

```
harnessly-device-dial-v1
<id>
<t>
<nonce>
<host>
```

`t` must be within the clock skew allowed for machines, and each nonce is accepted only once. The link uses link
protocol 2 ([api.md](api.md#agent-link-protocol-2)):

- The hub sends `{"op":"device.call","id","tool","params","by"}`, where `by` names the machine that asked.
- The app answers `{"id","ok":true,"result"}` or `{"id","ok":false,"error":"<code>: <text>"}`. The codes are
  `policy_denied`, `unsupported`, `busy`, `not_found`, `invalid` and `failed`.
- A call times out after 60 s.

## The agent's side

An agent on any of the person's machines runs `harnessly desktop`:

```
harnessly desktop list                     # paired devices, online or not, and what each allows
harnessly desktop screenshot [--device ID] # prints the PNG's path
harnessly desktop open URL
harnessly desktop app NAME
harnessly desktop files FOLDER
harnessly desktop read FILE
harnessly desktop clipboard [--set TEXT]
harnessly desktop call TOOL '{json}'
```

The runtime passes these through `/api/cli/devices/{list,call}` to the agent process. The agent signs the request with
the machine's key and posts it to the hub's `POST /agent/devices/list` or `POST /agent/devices/call`, signed under
`harnessly-agent-devices-v1`. The hub serves only the devices of the machine's owner.

Errors the agent can get:

| Error | Meaning |
| --- | --- |
| `devices_off` | The hub has no devices, or the switch is off for this person. |
| `device_not_found` | The account has no paired Mac, or none by that name. A computer on Harnessly Connect is not one: the person signs in to this hub in Harnessly for Mac. |
| `device_offline` | The app is not running, or the Mac is asleep. |
| `grant_missing` | The right is not granted on the device. Tell the person what to turn on; don't look for another way in. |
| `invalid` / `not_found` | Bad parameters, or a path outside the chosen folders. |

The workspace prompt tells the agent about these tools (`desktopPromptText` in `cmd/runtime/agent_skills.go`), and
`evals/agent/desktop-screenshot.yaml` checks that the agent uses them.
