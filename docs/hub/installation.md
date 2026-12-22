# The installation document

One YAML file in which whoever runs the hub says what the installation does by default: the flags of the organizations,
the rollout switches, and what a machine does without a line in its own environment. It lives in git beside the rest of the
deployment, is checked before it is used, and `explain` says where every value came from. Русская версия:
[docs/ru/hub/installation.md](../ru/hub/installation.md).

The document changes defaults, not screens: people see the same settings, and each still has its own say unless the
document locks it.

- [Turning it on](#turning-it-on)
- [The format](#the-format)
- [Machines](#machines)
- [Flags](#flags)
- [Switches](#switches)
- [Who wins](#who-wins)
- [An upgrade changes nothing by itself](#an-upgrade-changes-nothing-by-itself)
- [Commands](#commands)
- [Kept in git](#kept-in-git)

## Turning it on

Start from [`deploy/installation.example.yaml`](../../deploy/installation.example.yaml), check it, and name it:

```sh
hub config check --file installation.yaml
HUB_INSTALLATION_FILE=/etc/harnessly/installation.yaml     # in the hub's environment; restart the hub
```

| Where the hub runs | How it gets the document |
| --- | --- |
| compose ([deploy.md](deploy.md#one-host-with-docker-compose)) | uncomment the mount in `compose.hub.yaml`, set `HUB_INSTALLATION_FILE` in `.env` |
| systemd | a file in `/etc/harnessly`, readable by the hub's account, and the line in `hub.env` |
| Helm ([the chart](../../deploy/helm/harnessly-hub/README.md)) | the value `installation`, which the chart renders to a ConfigMap; or `installationExistingConfigMap` with the key `installation.yaml` |
| anywhere else | the text itself in `HUB_INSTALLATION` |

The hub reads the document at start: a change needs a restart. It uses the whole document or does not start: a problem in
any field stops it, and all of them are printed at once with the file, the line and what to write instead
([HUB-C010](doctor.md#hub-c010)). An empty `HUB_INSTALLATION_FILE` is the same as none. Several replicas read the same
document each ([replicas.md](replicas.md)).

## The format

```yaml
schemaVersion: 1

machines:
  safe: auto
  memory: { value: auto, applyTo: new }
  messages: { value: on, mode: default, applyTo: new, approve: others }
  profile: off

features:
  secrets.vault: on
  env: { value: on, mode: locked }

switches:
  connections-shared: on
```

Every section and every key may be left out. A setting has a short form, the value alone, and a full one:

| Field | Values | Meaning |
| --- | --- | --- |
| `value` | see each section | the value itself |
| `mode` | `default` (when left out), `locked` | `default`: a lower level may choose otherwise. `locked`: it may not |
| `applyTo` | `new` (when left out), `all` | machines only: those registered from now on, or the ones that exist already as well |
| `approve` | `others` (when left out), `none` | `machines.messages` only: whether a message of another person's agent waits for the machine's owner |

`on` and `off` may also be written `true` and `false`. A name the hub does not know is an error with the nearest known one,
except for a switch, where it is a warning. YAML anchors may be used, and a key written twice is an error.

**No secret belongs here.** A value that looks like a key or a token is refused and not shown
([HUB-C011](doctor.md#hub-c011)): the document is kept in git. The sections `providers`, `providerPresets` and `checks` have
their names taken and are not supported by this version yet.

## Machines

What a machine does when nothing on it says otherwise. The hub sends these values with the environment list; the machine
checks them again and decides by itself.

| Key | Values | Without a document | A line on the machine that wins |
| --- | --- | --- | --- |
| `machines.safe` | `auto`, `hub`, `local` | `auto` | `RUNTIME_SECRETS_MODE` ([safe.md](../safe.md)) |
| `machines.memory` | `auto`, `on`, `off` | `auto` | `RUNTIME_MEMORY_SYNC_URL` ([memory-sync.md](memory-sync.md)) |
| `machines.messages` | `auto`, `on`, `off` | `auto`, `approve: others` | `RUNTIME_PEER_RELAY_URL` ([peers.md](peers.md)) |
| `machines.profile` | `on`, `off` | `off` | `RUNTIME_PROFILE_SYNC` ([store.md](store.md)) |

`auto` is on when the hub can serve it: the safe and the profile with `HUB_SECRETS_VAULT_ADDR` and the organization's flag
`secrets.vault`, memory with `HUB_MEMORY_SYNC=on`, messages with `HUB_PEERS=on`. `on` (or `hub`) that the hub cannot serve
is a warning of `hub config check`, and it is kept as asked: a machine told to use the hub's safe then refuses new secrets
instead of putting them into its own file quietly.

- **`safe: hub`** needs no account of a secret server on the machine. When the value comes from this document and the hub is
  away, secrets already on the machine stay readable and new ones are refused until the hub is back. The secrets a machine
  kept before are not copied to the hub.
- **`messages`** lets the machine write to agents on other machines and take their messages. Other people's messages wait
  for the owner; `approve: none` takes that away for machines whose owner has not chosen in the settings. `off` written
  here also makes such a machine refuse incoming messages.
- **`profile: on`** carries the person's settings, skills, hooks and rules. Hooks run code, so it cannot be locked: the
  person's switch in the settings always decides.
- **`mode: locked`** does not beat a line that the machine's operator wrote. The line stays in force, and the settings page
  of the machine shows a failing check that names it.

### What the machine's operator can refuse

| Where | What | Effect |
| --- | --- | --- |
| the runtime's environment | a line from the table above | wins over the document, locked or not |
| the runtime's environment | `RUNTIME_HUB_DEFAULTS=off` | the machine takes none of these values |
| the runtime's environment | `RUNTIME_HUB_DEFAULTS=-messages,-memory` | all but the named ones (`safe`, `memory`, `messages`, `profile`). A word that is not understood refuses all of them |
| [policy.toml](machine.md#the-local-policy) | `peers = false` | no messages either way, whatever the hub says |

The hub never writes or edits `policy.toml`. In a file written before `peers` existed the key is missing, and a missing key
means no: the machine then shows a check with the line to add. A machine that a closed cluster runs and the hub only
observes needs its operator's `AGENT_HUB_SAFE=on`, `AGENT_HUB_MEMORY=on` or `AGENT_HUB_PEERS=on`, seen by both the agent and
the runtime, as before.

A hub that is away changes nothing: the last values a machine got stay in force. They reach every machine of the hub,
also in spaces outside organizations and in organizations without the flag `env`.

## Flags

`features` are the flags of the organizations ([api.md](api.md#feature-flags) has the list). `on` is what an organization
gets until it chooses; with `mode: locked` it cannot choose, and the screen shows the flag as fixed by the installation.

## Switches

`switches` are [rollout switches](rollout-switches.md): the answer when no row of the hub speaks. A row always wins, for
everyone or for one person or machine, so a switch cannot be locked.

## Who wins

From the weakest to the strongest:

| | Flags | Switches | Machine settings |
| --- | --- | --- | --- |
| 1 | built in | built in | built in |
| 2 | the document, `mode: default` | the document | the document |
| 3 | `HUB_FEATURES_DEFAULT` | rows, `HUB_SWITCHES` included | the person's choice: `profile` unless locked, and who may write and what waits for `messages` |
| 4 | the organization's choice | | a line in the machine's environment |
| 5 | the document, `mode: locked` | | |
| 6 | `HUB_FEATURES_FORCE` | | |

A `HUB_` variable that names the same flag beats the document, so an existing deployment keeps its behaviour while things
move into the document; `hub config check` warns about each such pair ([HUB-C012](doctor.md#hub-c012)). A compose
installation has `HUB_FEATURES_DEFAULT=ui.hx` from `compose.hub.yaml`.

## An upgrade changes nothing by itself

Without a document the flags and switches are what they were. The built-in `auto` values are taken only by machines
registered for the first time by a version that knows them (`"hubDefaults": true` in the machine's `machine.json`). A machine
registered before keeps its behaviour until the document says `applyTo: all`, or until somebody adds a line on the machine. A
machine moved to another hub counts as new; `--re-register` on the same hub does not.

The hub does not start on a document written for a newer version, so upgrade the hub first and add the new fields after.

## Commands

On the hub (`harnessly-hub` in a systemd installation, `docker compose -f compose.hub.yaml run --rm hub …` in compose):

```sh
hub config check [--file F] [--json]             # exit 0: usable, warnings are printed; 2: not
hub config explain [KEY] [--org SLUG] [--json]   # what a value is, where from, what is beneath it
hub config schema                                # the JSON Schema, for an editor
```

```
$ hub config explain machines.messages
installation document: installation.yaml, hash 1602bcd7
machines.messages = on
  from:      installation document (installation.yaml:3)
  beneath:   built-in: auto
  note:      messages that wait for the machine's owner: those of other people
  note:      taken by machines registered from now on; the ones that exist already stay as they are
```

`check --file` needs no other setting, so it runs in CI beside the document; with the hub's environment it also says what the
hub cannot serve. `--org` reads the hub's database for the organization's own choices and the switches' rows. `hub doctor` has
the same warnings in its part `installation` ([doctor.md](doctor.md)).

On a machine:

```sh
harnessly doctor config [KEY] [--json]           # what is in force here, where from, and what keeps a value out
```

## Kept in git

The document holds no secrets, so keep it with the deployment and review its changes like any other. A CI step is enough:

```sh
hub config check --file installation.yaml
```

For an editor's hints save the schema once (`hub config schema > installation.schema.json`) and start the document with
`# yaml-language-server: $schema=installation.schema.json`. The hash that `check` prints is of what the document says, not of
its bytes: comments and the order of keys do not change it, and `explain` and `harnessly doctor config` show the same one, so
it tells whether a machine has the current document.
