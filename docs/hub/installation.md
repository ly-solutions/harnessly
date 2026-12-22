# The installation document

One YAML file in which whoever runs the hub says what the installation does by default: the flags of the organizations,
the rollout switches, what a machine does without a line in its own environment, the model providers every machine has, and
checks of your own on the machine's page.
It lives in git beside the rest of the deployment, is checked before it is used, and `explain` says where every value came
from. Русская версия:
[docs/ru/hub/installation.md](../ru/hub/installation.md).

The document changes defaults, not screens: people see the same settings, and each still has its own say unless the
document locks it.

- [Turning it on](#turning-it-on)
- [The format](#the-format)
- [Machines](#machines)
- [Model providers](#model-providers)
- [Templates of the add form](#templates-of-the-add-form)
- [Checks of your own](#checks-of-your-own)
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

providers:
  - id: company-gateway
    title: { en: Company gateway, ru: Шлюз компании }
    api: openai
    baseUrl: https://llm.example.com/v1
    key: company-llm-key
    models:
      - { id: code-large, label: Code Large, window: 200000 }

providerPresets:
  - { id: openrouter, hidden: true }

checks:
  - id: vpn
    title: { en: Company VPN, ru: VPN компании }
    check: curl -fsS --max-time 5 https://git.example.com/healthz >/dev/null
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

**No secret belongs here.** A value that looks like a key or a token, or that has one inside an address, a header or a note,
is refused and not shown ([HUB-C011](doctor.md#hub-c011)), and so is an address with a password: the document is kept in
git. In a script only a key of a known vendor or a private key is
refused; a long word there may be a checksum and is a warning.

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
  kept before are not copied to the hub, and on a machine that was handed over an app's secret of the former owner does not go
  there with a new value either ([safe.md](../safe.md#apps-secrets-on-a-machine-the-installation-gave-the-hubs-safe)).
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
the runtime, as before; [the settings of harnessly](settings-sync.md) need `AGENT_HUB_SETTINGS=on` there. The document says
nothing of those settings and locks none of them.

A hub that is away changes nothing: the last values a machine got stay in force. They reach every machine of the hub,
also in spaces outside organizations and in organizations without the flag `env`.

## Model providers

`providers` are the model providers every machine of the hub has, beside the accounts people add themselves: a gateway of the
company, a model server of the region. A person finds one in Settings → Providers under its title, picks its models, and
cannot change or remove it there.

| Field | Values | Meaning |
| --- | --- | --- |
| `id` | `[a-z0-9][a-z0-9-]{0,39}`, not `custom` or `local` | what the provider is known by. Another title keeps it the same provider; another id makes a new one and takes the old one off |
| `title` | up to 60 characters | the name people see |
| `description` | up to 300 characters | a line on the provider's card, before the words that say it is not changed here |
| `mode` | `default` (when left out), `locked` | `default`: a person may switch it off for their machines |
| `order` | 0 to 100000 | a lower one comes first; without it, in the order they are written, after the ones that have it |
| `hidden` | `true` | the entry stays in the document and no machine gets it |
| `preset` | an id | the template it belongs to, one of `providerPresets` or a built-in one: accounts of one template are kept together |
| `api` | `openai`, `anthropic` | which API it speaks |
| `baseUrl` | an address | plain `http://` with a secret is a warning |
| `key` | the name of a secret | see below |
| `models` | up to 64 | ids, or `{id, label, window, efforts, defaultEffort, price: {input, output}}`; the price in US dollars per million tokens. Left out: the machine asks the provider for its list |
| `defaultModel` | one of `models` | comes first in the list |
| `env`, `secretEnv` | `NAME: value`, `NAME: <secret>` | variables of an agent's launch on it, by the same rules as an organization's provider ([environment.md](environment.md#model-providers)) |

A text is one string for both languages, or `{en: …, ru: …}`. With one language written, the other shows the same text.

**Secrets are named, never written.** `key` and the values of `secretEnv` are the name of a secret in the person's own safe,
or `vault:<path>#<key>`, which every machine reads from the safe's server by itself. A machine whose person has no secret of
that name opens the usual request in the safe; it names the server, and the provider works without the key until it is
answered. A secret the person has already goes to the provider only after they allow it for that server.

**Where they go.** To every machine that lets the hub set it up (`setup = true` in [policy.toml](machine.md#the-local-policy)),
also in spaces outside organizations and in organizations without the flag `env`, which get nothing else of the environment.
In an organization with `env` they stand in its layer as items it can see and not change. An older agent gets a provider
without the models' labels, windows and prices.

**A person's choice.** A `default` provider is switched off with «Моё окружение» on the hub, or with
`PUT /api/me/env/builtin-installation-<id>` and `{"off": true}`; it leaves all of that person's machines, in every space, and
nobody else's. A provider of the installation never becomes the main account where the person has one of their own.

**Taking one out** of the document, or `hidden: true`, removes it from the machines. The secrets people put for it stay in
their safes.

## Templates of the add form

`providerPresets` change the list «add a provider»: people choose a template and give only their key.

- An id of your own adds a template: `title`, `api` (`openai`, `anthropic` or `higgsfield`) and `baseUrl` are required;
  `description`, `keyUrl` (the page where a key is made), `models`, `defaultModel` and `order` are optional. It shows the
  first letter of its title for a logo.
- The id of a built-in template changes that one, and only its `title`, `description`, `order` and `hidden`. The built-in ids:
  `hub config explain providerPresets` lists what you wrote, and an unknown id in `preset` is answered with all of them.
- Templates with an `order` come first, the lowest at the top, then your own, then the built-in ones. `custom` and `local` cannot be hidden.

A template is not an account: when it is hidden or leaves the document, the accounts people made from it stay and keep
working. A machine follows a changed list within seconds of getting it, without a restart.

## Checks of your own

`checks` adds checks to the page of a machine («Machine check»), each with your text, and a button that runs your script. The
same section changes the words of the built-in checks.

```yaml
checks:
  - id: vpn
    title: { en: Company VPN, ru: VPN компании }
    description: { en: Without it the internal Git does not answer, ru: Без него не отвечает внутренний Git }
    check: |
      curl -fsS --max-time 5 https://git.example.com/healthz >/dev/null || {
        echo "git.example.com does not answer"; exit 1; }
    fix:
      button: { en: Connect, ru: Подключить }
      script: |
        "$HOME/bin/company-vpn" up
  - id: ffmpeg
    description: { en: Install it from the company store, ru: Поставьте из каталога компании }
```

> **These scripts run on people's machines, as the person whose machine it is.** They can do whatever that person can:
> read their files, use their logins. Review a change of this section like a change of a program you install everywhere. A
> machine runs them only when its own [policy.toml](machine.md#the-local-policy) says `setup = true`; the hub cannot change that
> file.

| Field | Values | Meaning |
| --- | --- | --- |
| `id` | `[a-z0-9][a-z0-9-]{0,31}`, or a built-in id | a new id is a check of your own, a built-in one changes that check |
| `title` | up to 60 characters | required for your own |
| `description` | up to 300 characters | the line under the title |
| `order` | 0 to 100000 | a lower one comes first. Without it your own stand before the built-in ones, in the order they are written |
| `platforms` | `linux`, `darwin` | left out: both. A check is sent only to machines it is for |
| `check` | a script, up to 16 KiB | required for your own. It only looks |
| `timeoutSeconds` | 1 to 30, 10 when left out | how long it may take |
| `secrets` | up to 16 names | what both scripts get as variables: `vpn-token` as `VPN_TOKEN`. A name of a secret in the person's safe, or `vault:<path>#<key>` |
| `fix.button` | up to 48 characters | the words on the button |
| `fix.script` | a script, up to 16 KiB | what the button does |
| `fix.timeoutSeconds` | 1 to 600, 120 when left out | |
| `hidden` | `true` | your own is sent to no machine; a built-in one is not shown |

There may be 32 of them. **What a check says is its exit code:**

| Exit code | The page |
| --- | --- |
| 0 | in order |
| 3 | nothing: the check is not for this machine |
| anything else, or no end in time | not in order; the last line it printed is shown, up to 300 characters |

**When it runs.** A check runs when the list with it arrives, and again when somebody opens the page and the last result is
older than a minute; four at once at most. The page does not wait for a slow one longer than 12 seconds: it appears the next
time. A check should be quick and change nothing.

**A fix runs only when a person presses its button.** Opening the page does not run it, and «Fix all» leaves it out. After it
the check runs again. Of a fix that failed the person sees the last line it printed. One fix runs at a time, and none during a
run of the machine's setup. A program the fix leaves running should not hold its output: `company-vpn up >/dev/null 2>&1 &`.

**What a script gets.** `/bin/bash -c` in the person's home, without root, with `HOME`, `USER`, `PATH`, `LANG`, `SHELL` and the
secrets it names. Nothing of harnessly's own environment is there. The values of its secrets are masked in what the page and
the log show. When the time is over the script and everything it started is stopped. A secret the safe does not have makes
the check fail with its name; only a pressed fix asks the person for it. `brew` is refused in a check that is for Linux too.

**Trying it by hand**, as the person, with an environment as bare as the real one:

```sh
env -i HOME="$HOME" USER="$USER" PATH="$PATH" LANG=C.UTF-8 /bin/bash -c "$(cat check.sh)"; echo "exit $?"
```

**The built-in checks.** With a built-in id only `title`, `description`, `button`, `order` and `hidden` can be written; what is
checked and what the button does stay. The ids:

```text
tmux  git  agent_cli  agent_cli_version_claude  agent_cli_version_codex  git_identity  local_bin_path  cli  linger
ffmpeg  voice_engine  voice_download  agent_browser  disk  preview_dns  pane_shell  pane_program  pane_keys
screen_reading  cli_version

cannot be hidden:
apps_boundary  apps_boundary_kernel  launch_env_reserved
installation_peers_off  installation_setup_off  installation_deviation
```

A text written in one of the two languages is used for that language, and the other keeps the built-in words.

**A machine that does not allow setup** gets no script and none of these words. If its policy file does not mention `setup`
at all, its page has a check with the line to add; `setup = false` is an answer, and nothing is said.

## Flags

`features` are the flags of the organizations ([api.md](api.md#feature-flags) has the list). `on` is what an organization
gets until it chooses; with `mode: locked` it cannot choose, and the screen shows the flag as fixed by the installation.

`env.app.boards` and `env.app.docs` are the platform's apps ([environment.md](environment.md#built-in-apps)), on by
themselves while the hub has the address of their service. `off` turns the app off for everybody: it is not shown and gives
the agents no tools. A machine that has no package of it does not download one; a machine that has keeps it, for the day it is
turned on again. `HUB_ENV_APPS=off` takes both apps off the machines altogether.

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
registered for the first time by a version that knows them (`"hubDefaults": true` in the machine's `machine.json`). Without
the sections `providers` and `providerPresets` the list of providers and the form are the ones of the release, and without
`checks` the page of a machine is. A machine registered before keeps its behaviour until the document says `applyTo: all`, or until somebody adds a line on the machine. Its safe the
person can move without either, in Settings → Machines ([the move](../safe.md#moving-a-machine-to-the-hubs-safe)). A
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
harnessly doctor config providers                # each provider of the installation on this machine
harnessly doctor config checks                   # what each check of the installation said last, and how long ago
```

A provider is `applied`; or waiting for a secret, which is named; or switched off by its person; or kept out by a policy that
does not allow `setup`; or not there because the agent is too old. `checks` runs none of them: one that has not ended yet is
«not finished yet». On the hub `hub config explain checks.vpn` prints the check as machines get it.

## Kept in git

The document holds no secrets, so keep it with the deployment and review its changes like any other. A CI step is enough:

```sh
hub config check --file installation.yaml
```

For an editor's hints save the schema once (`hub config schema > installation.schema.json`) and start the document with
`# yaml-language-server: $schema=installation.schema.json`. The hash that `check` prints is of what the document says, not of
its bytes: comments and the order of keys do not change it, and `explain` and `harnessly doctor config` show the same one, so
it tells whether a machine has the current document.
