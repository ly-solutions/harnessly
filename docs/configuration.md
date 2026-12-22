# Configuration

Both programs are configured only through the environment. Everything that names a deployment (paths, header and
cookie names, hosts, URL prefixes) is a variable with a neutral default, so the code never knows which deployment it
runs in. Unset values mostly mean "not here": the feature is off, or in [gate mode](architecture.md#gate-and-standalone)
it stays with the previous runtime.

- [Machine agent](#machine-agent)
- [Runtime](#runtime): [gate and process](#gate-and-process), [tmux, tabs and agents](#tmux-tabs-and-agents),
  [prompt delivery](#prompt-delivery), [folders and files](#folders-and-files), [notebook execution](#notebook-execution),
  [links and external services](#links-and-external-services), [usage and statistics](#usage-and-statistics),
  [conversation snapshots](#conversation-snapshots), [machine and web push](#machine-and-web-push),
  [design library](#design-library), [preview proxy](#preview-proxy), [voice](#voice),
  [settings described on their own pages](#settings-described-on-their-own-pages)
- [Standalone runtime](#standalone-runtime)

## Machine agent

`cmd/agent`, one process per Unix account.

| Variable | Default | Meaning |
| --- | --- | --- |
| `AGENT_PORT` | — (required) | loopback port of the agent |
| `AGENT_HOST` | `127.0.0.1` | address to listen on |
| `AGENT_SECRET_FILE` | — | file with the pair's session secret; else `authSecret` from `AGENT_CONFIG` |
| `AGENT_DATA_DIR` | `~/.harnessly` | the runtime's data directory |
| `AGENT_CONFIG` | `$AGENT_DATA_DIR/config.json` | runtime config holding `authSecret` |
| `AGENT_CLUSTER_URL`, `AGENT_RUNTIME_ID` | — | with both set the agent dials the cluster itself |
| `AGENT_AUDIENCE`, `AGENT_DIAL_AUDIENCE` | `agent`, `ingest` | token audiences for each direction |
| `RUNTIME_PORT`, `FILES_PORT` | `0` | the runtime's API and the disk service on loopback; `0` — not here |
| `AGENT_RUNTIME_API` | `/api/agent` | prefix of the runtime routes the agent calls |
| `AGENT_RUNTIME_PLATFORM_API` | `/api/platform` | prefix of the runtime platform routes a hub's design ops go to (`design/access`, `design/guest-token`) |
| `AGENT_RUNTIME_V2` | `<runtime base>/api/v2` | the runtime's v2 API prefix (replica and conversation turns) |
| `AGENT_RUNTIME_STATUS`, `AGENT_RUNTIME_SYNC` | `/api/status`, `/api/sync` | the runtime's sockets |
| `AGENT_RUNTIME_CONSOLE_API` | `$AGENT_RUNTIME_API` | prefix of the runtime console routes (`/policy`, `/terminal-tab`, `/console-state`, `/load`, `/restart`) when the runtime serves them apart from the rest |
| `AGENT_RUNTIME_STATE_CHANGED` | `$AGENT_RUNTIME_API/state-changed` | where the runtime hears about a layout the cluster wrote |
| `AGENT_RUNTIME_COOKIE` | `session-token` | session cookie name the runtime checks |
| `AGENT_RUNTIME_CLI_HEADERS` | `x-cli-token` | headers carrying the runtime's `cli-token` |
| `AGENT_LOCAL_TOKEN_HEADER` | `x-agent-local-token` | header of the loopback routes' token |
| `AGENT_REPORT_PORT_ENV` | `AGENT_REPORT_PORT` | variable an automation conversation finds the agent's port in |
| `AGENT_EXTRA_STATE_FILES` | — | more root files of the data directory to keep in step, comma-separated |
| `AGENT_SCAN_MS` | `30000` | full transcript scan, the safety net under the file watcher |
| `AGENT_VERSION` | build version | version the agent reports |
| `AGENT_AUTH` | `auto` | `auto` signs the dial to a hub with the Ed25519 key when `AGENT_MACHINE_FILE` exists, else with the pair's secret (the closed-cluster way); `ed25519` and `hs256` force one |
| `AGENT_MACHINE_FILE` | `$AGENT_DATA_DIR/machine.json` | this machine's registration with a hub: its id, the hub's address and its two private keys (0600) |
| `AGENT_HUB_OBSERVE_FILE` | — | a closed cluster's agent that a hub should also see: the machine.json of that hub, registered into a folder of its own (`AGENT_MACHINE_FILE=$AGENT_DATA_DIR/hub/machine.json harnessly-agent register …`). The agent keeps its cluster link and dials the hub besides; the hub sees the machine, its agents, preflight and spend, under a policy that allows nothing else (no tunnel, keys, logins, installs or limits); it does take the environment list of the hub (skills, MCP servers, references) into its folder. No file yet: no link. Ignored when the agent is a hub's machine already |
| `AGENT_POLICY_FILE` | `/etc/harnessly/policy.toml` if it exists, else `~/.config/harnessly/policy.toml` | the local policy the hub cannot change |
| `AGENT_ENV_DIR` | `$AGENT_DATA_DIR/agent-env` | the env files agent launches source: keys, delivered secrets, the proxy (the runtime reads the same variable) |
| `AGENT_RUNTIME_PEERS` | `<runtime base>/api/peers` | the runtime's inbox and directory of messages between machines ([hub/peers.md](hub/peers.md)) |
| `AGENT_HUB_PEERS` | — | `on` lets an observe link (`AGENT_HUB_OBSERVE_FILE`) carry messages between machines; a hub's own machine follows the policy's `peers` |
| `AGENT_HUB_TBOT_JOIN` | — | `on` lets an observe link carry the machine's request for a tbot join token ([hub/tbot-join.md](hub/tbot-join.md)); a hub's own machine always sends it |
| `AGENT_TBOT_JOIN_FILE` | `~/.tbot/join.json` | the request the operator's setup wrote (`{bot, token, machine, publicKey}`); the agent writes `join-approved` beside it once the person approved |
| `AGENT_HUB_DESIGN` | — | `on` lets an observe link keep the access to the machine's designs: the snapshot, the guest tokens and tunnels to the guest read of a shared design only ([hub/design-access.md](hub/design-access.md)) |
| `AGENT_HUB_HISTORY` | — | `on` lets an observe link hand the machine's chats to the hub as well, beside the cluster's own copy ([hub/history.md](hub/history.md)) |
| `AGENT_WORK_DIR` | `$RUNTIME_WORKSPACE_DIR`, else the home | the folder the agent's sign-in and status commands run in |

Registered with a hub (`harnessly-agent register`), the agent dials it instead of a cluster: `AGENT_CLUSTER_URL` and
`AGENT_RUNTIME_ID` are ignored, and the four `AGENT_RUNTIME_*` paths above start with the machine's base path
(`/m/<id>/api/agent`, …) because the runtime serves its API under it. The commands `register`, `status`, `off`, `on` and
`policy` read `AGENT_DATA_DIR`, `AGENT_MACHINE_FILE` and `AGENT_POLICY_FILE` from the environment, or from
`/etc/harnessly/agent.env` / `~/.config/harnessly/agent.env` when the environment has none. Profiles, files, the policy
and the kill switch are in [hub/machine.md](hub/machine.md).

## Runtime

`cmd/runtime`, one per person on a machine. The variables are grouped by what they touch.

### Gate and process

| Variable | Meaning |
| --- | --- |
| `RUNTIME_GATE_LISTEN` | the runtime's port, e.g. `127.0.0.1:8022` |
| `RUNTIME_GATE_UPSTREAM` | the previous runtime on its inner port; empty runs the runtime [standalone](#standalone-runtime) |
| `RUNTIME_GATE_COUNT_SECONDS` | how often the paths still handed to the previous runtime are logged (default 600) |
| `AGENT_DATA_DIR` | the data directory holding `state-mode.json` (default `~/.harnessly`) |
| `AGENT_VERSION` | version the gate reports |
| `AGENT_CONFIG`, `AGENT_SECRET_FILE` | where the pair's secret is, to check page session cookies |
| `RUNTIME_SESSION_COOKIE` | session cookie name (`session-token`) |
| `RUNTIME_CLI_TOKEN_HEADERS` | headers carrying the runtime's `cli-token` between the gate and the previous runtime |
| `RUNTIME_PLATFORM_API` | prefix of the routes the platform's own pages call (default `/api/platform`) |
| `RUNTIME_ACCESS_HOST` | the previous runtime's `HOST`: who may call the hook and agent routes (unset: the config's `networkAccess`; `HOST` itself is still read) |
| `INIT_PASSWORD` | an initial password (4 characters or more) that guards the first-run setup: while no password is set, the page asks for it before it lets anyone choose one, and sign-in with it works until the real one is chosen. Unset, a runtime that listens beyond loopback makes a one-time one at start and prints it once (`Initial password: …` in its log); one on `127.0.0.1` leaves the first visitor to choose ([deploy](deploy.md#the-first-visit)) |
| `RUNTIME_GENERATE_INIT_PASSWORD` | `1` makes the initial password at start even on loopback (a runtime behind a reverse proxy), `0` never does; unset decides by the listen address ([deploy](deploy.md#the-first-visit)) |
| `HOST` | the hook route's network access rule, as the previous runtime read it (`localhost`, `tailscale`, `lan`, `all` or CIDRs, comma-separated); unset takes `networkAccess` of the runtime config (`localhost`, `tailscale` or `all`, default `all`) |
| `RUNTIME_AGENT_TOKEN_HEADER` | header of the machine agent's loopback routes, for committing state to the cluster |
| `RUNTIME_RELEASE_FILE` | the release file (`{"version", "commit"}`) the snapshot and `/api/health` report (unset: none; health then says `0.0.0-development`) |
| `RUNTIME_LOCALE` | the language of every text the runtime shows people (error bodies, notifications, the shared snapshot page, the command catalog, the design library pages and the agent prompts it writes): `en` (default) or `ru`, the previous runtime's texts byte for byte. The page itself speaks the person's choice (Settings → General), else this setting when it is set, else the browser's language |
| `RUNTIME_HEALTH_APP` | the app name `/api/health` reports (default `harnessly`) |
| `RUNTIME_MANIFEST_FILE` | the installable app's manifest served at `/api/manifest` (unset: the previous runtime's) |
| `RUNTIME_API_GUIDE_FILE` | the CLI's API guide served at `/api/cli/api-guide` (default `runtime-static/api-guide.md` beside `RUNTIME_RELEASE_FILE`; no file: the previous runtime's) |
| `RUNTIME_REACT_SCAN_FILE` | the render inspector script a developer's page may ask for at `/api/react-scan` (unset: none) |
| `RUNTIME_LAYOUT_KEY` | the runtime config's field holding the workspace's column widths (default `layout`) |
| `RUNTIME_PEER_RELAY_URL` | the relay of messages to other machines' agents: on a hub's machine its agent, `http://127.0.0.1:<AGENT_PORT>/peers` ([hub/peers.md](hub/peers.md)); unset: a new machine of a hub follows [the installation](hub/installation.md), else messages stay on this machine |
| `RUNTIME_OWNER_EMAIL` | the owner of automations when the runtime config names none (`automationOwnerEmail`) |

### tmux, tabs and agents

| Variable | Meaning |
| --- | --- |
| `AGENT_ENV_DIR` | the machine agent's env files (default `$AGENT_DATA_DIR/agent-env`): every Claude and Codex launch line, resume and the runtime's own side-chat and title calls get the variables in `all.env` and the provider's file |
| `RUNTIME_TMUX_SOCKET`, `RUNTIME_TMUX_LEGACY_SOCKET` | the runtime's tmux servers (`-L`; default `harnessly`, no legacy one) |
| `RUNTIME_TMUX_EVENTS` | `0` makes the runtime ask tmux for its panes with a command a second instead of following the servers' events over one `tmux -C` client (the default; needs tmux 3.2+, older ones are polled) |
| `RUNTIME_TRANSCRIPT_INDEX` | `0` makes every reader of an agent's transcript (the conversation's feed, its background work, what the session says about itself) open and read the file with a cursor of its own instead of taking the lines from one shared read (the default) |
| `RUNTIME_PANE_FEED` | `0` stops the runtime sending what the page's right pane reads of a chat (links, files, pictures, agents' messages) in the chat's own channel; the page then opens the Legacy timeline socket for its pane and reads the conversation a second time, as before. The default sends it, from the read of the transcript the chat's feed makes anyway. Takes effect at the runtime's restart; open pages follow at their next connection |
| `RUNTIME_SESSION_OWNER` | `0` gives the chats' tmux sessions back to the keepers of the agent tabs, as before the conversations owned them: the tabs' idle sleep (`RUNTIME_AGENT_SLEEP_IDLE_MIN`) and startup resume act on chats too, the layouts start a shell again at a start for every chat whose agent was up, and a chat cut short by a restart waits for that resume before it resumes itself. By default a chat's session is made, stopped and resumed by the conversations alone: an idle chat's terminal stops after the runtime's idle-stop setting when nobody has the chat open; a Claude chat with no activity for `RUNTIME_AGENT_SLEEP_IDLE_MIN` (or `RUNTIME_AGENT_SLEEP_PRESSURE_MIN` while the machine is short of memory) stops whatever the setting and whoever has it open, as the tabs' sleep stopped it; and a chat that was at work when the runtime went down resumes its own agent |
| `RUNTIME_SESSION_PREFIX`, `RUNTIME_LEGACY_SESSION_PREFIX` | tab session name prefixes (default `hs-`); a legacy one may live on either server |
| `RUNTIME_TMUX_CONF` | the tmux.conf a new tmux server reads and is re-read after each new session (set but empty: tmux defaults; unset: none in front of the previous runtime, and standalone `tmux.conf` in the data directory, written with the status bar off when missing). Whatever the file, the runtime sets its scroll overlay over it on every server: the mouse on, the wheel to copy mode (or to a program that asked for the mouse) and the window title `hx-scroll:<0|1>` for the terminal's "Down" |
| `RUNTIME_PANE_BIN_DIR` | folder put first on a new pane shell's `PATH` (pane-side wrappers; default `RUNTIME_AGENT_BIN_DIR` while the [agent skills](integrations.md#agent-skills) are on). Debian-style login shells rebuild `PATH` from `/etc/profile`, which keeps `~/.local/bin` when it exists but drops this folder |
| `RUNTIME_AGENT_NICE` | niceness of a tmux server the runtime starts, 0–19, `0` = off (default 10) |
| `RUNTIME_FOLDER_TRUST` | `ask` leaves Claude's and Codex's "trust this folder?" dialog to the person in the terminal; unset, the runtime answers yes for the folder the conversation was started in (the dialog is not shown on the page, and the agent would wait at it unseen) |
| `RUNTIME_TAB_META_KEY` | the layout tab field holding the platform's own metadata (launch choice, mode) |
| `RUNTIME_CLAUDE_LAUNCHER` | the managed Claude launcher (an absolute path) typed instead of `claude`; unset types `claude` |
| `RUNTIME_LAUNCH_DEFAULTS_KEY` | key of the runtime config (`AGENT_CONFIG`) holding the remembered model and effort per agent CLI |
| `RUNTIME_AGENT_SLEEP_IDLE_MIN`, `RUNTIME_AGENT_SLEEP_PRESSURE_MIN` | minutes an idle Claude may stay before it is stopped (default 360) and the shorter limit under memory pressure (default 20); `0` turns a rule off. For an agent tab that is no chat the tabs' sleep ends the agent and keeps the pane's shell; for a chat the conversations stop its terminal (see `RUNTIME_SESSION_OWNER`) |
| `RUNTIME_AGENT_RESUME_RECENT_MIN` | at startup, resume conversations active this recently too (default 0, only those mid-turn); the startup resume is the core's with the `launch` slice on, the previous runtime's otherwise |
| `RUNTIME_START_ENV_PREFIX` | prefix of the variables a started conversation may be given (`<prefix>NAME='value'` before its launch line; default `HARNESS_`) |
| `RUNTIME_FIRST_WORKSPACE_NAME` | the workspace made when a conversation starts on a machine that has none (default `Workspace`) |
| `RUNTIME_EVAL_RUNNER`, `RUNTIME_NODE_BIN` | the eval runner script an eval run starts detached, and the Node that runs it (default `node`); no script, no eval runs (501) |
| `RUNTIME_SIDE_CHAT_CONFIG` | the machine's runtime config naming the Claude binary (`claude_binary`) and login folder (`auth_directory`) a side chat runs (unset: `claude`, the default login) |
| `RUNTIME_MCP_SERVER`, `RUNTIME_MCP_PATH`, `RUNTIME_MCP_TOKEN_ENV` | the runtime's MCP server as Codex is told about it: its name, its route (default `/api/cli/preview/mcp`, on the gate's port) and the variable the Codex launcher puts the CLI token in (the server is called `harnessly` and the variable `HARNESSLY_CLI_TOKEN` unless set) |
| `RUNTIME_SCRIPT_DATA_DIRS` | data folders the Codex launcher looks for the runtime in, home-relative or absolute, comma-separated; default the runtime's own data folder (`.harnessly`). A standalone runtime writes the launcher itself with the defaults, so Codex needs neither this nor `RUNTIME_MCP_TOKEN_ENV`; in front of a previous runtime, with both set, the core writes a missing launcher |
| `RUNTIME_CODEX_SANDBOX` | `container`: start Codex with `sandbox_mode="danger-full-access"` and `approval_policy="never"` because the container is the sandbox (Codex's own cannot start without user namespaces); `codex` (default; `container` in the Docker image): leave them to Codex ([integrations](integrations.md#agent-skills)) |
| `RUNTIME_CODEX_APPSERVER` | `1`: a new Codex chat starts beside its own `codex app-server` (the terminal attached with `codex --remote`), and its messages, the ends of its turns and its approvals go over the server instead of being typed and read off the screen. Experimental and off by default. Only a fresh chat on Codex's own account and without apps, with Codex 0.147.0 or newer; a resumed or forked chat, a chat on a backend profile, a line the terminal reads as a command (`/compact`, `! ls`) and any chat whose server does not answer are typed in the terminal as before |
| `RUNTIME_CODEXBAR_BIN` | the codexbar binary the core polls for Claude's usage limits (unset: none) |
| `CLAUDE_CONFIG_DIR`, `CODEX_HOME` | the agent CLIs' own folders, `~/.claude` and `~/.codex` by default |
| `RUNTIME_TMUX_BIN` | the tmux program the runtime runs (default: the first `tmux` on an absolute `PATH` entry that is a program, not a guard script) |
| `RUNTIME_CODEX_MEMORY` | `off`, `0` or `false` starts Codex chats without the memory feature this runtime turns on by default; a `features.memories` in the person's own `config.toml` wins |
| `RUNTIME_CLI_AUTOUPDATE` | `off` leaves the Claude Code and Codex programs alone: the runtime then does not install new versions beside the running one |
| `RUNTIME_AGENT_NETWORK_CHECK` | `off`, `0` or `false` keeps the machine check from looking whether the models of Claude Code and Codex answer from this machine. The look is one connection to `api.anthropic.com`, `chatgpt.com` or `api.openai.com` when the Settings page opens, with no key and nothing about the person; it is not made for an agent that goes to an address of your own or that has answered in the last 15 minutes |
| `RUNTIME_MACHINE_NAME`, `RUNTIME_FLEET_ID` | the machine's display name for messages between machines (default the host name) and the id the fleet's gateway knows it by (default the host name made of lowercase letters, digits and dashes) |
| `RUNTIME_EVAL_NOTICE_FIRST` | `1` answers a choice the agent asks the person with its first option; for an evaluation stand where nobody answers |

### Image generation

`generate_images` and the platform images API share the same asynchronous job service. Codex remains the default.
The optional `provider` argument accepts `codex` or `antigravity`; it selects the generator, independently of which
agent prepared the brief. `wait_images` and the existing chat cards work with either provider.

| Variable | Default | Meaning |
| --- | --- | --- |
| `RUNTIME_IMAGE_PROVIDER` | `codex` | provider used when a request omits `provider`; `antigravity` selects the experimental official Antigravity ACP integration |
| `RUNTIME_ANTIGRAVITY_BIN` | `agy` | path to the official Antigravity CLI, resolved on the runtime's `PATH`; use an absolute path when it differs from the interactive shell |

For Antigravity, install the official CLI and run `agy acp --login` as the **same Unix user and HOME as the runtime**.
Harnessly launches `agy acp --sandbox --disable-telemetry`, reusing that login. Tool permission requests are denied.
It does not extract browser cookies, copy OAuth credentials, impersonate a first-party client, or automatically fall
back to a different paid provider on failure.
The Antigravity process inherits the runtime environment, not the Codex-only agent environment.

The integration delegates once to the native `image-generator` subagent and keeps ACP alive after the parent turn
ends. Only finished, decodable images in that ACP session's artifact directory are imported into the normal job
store; arbitrary file paths in model replies are ignored. Native JPEG output is preserved. References (`source`),
counts, framing, progressive chat cards and permission-checked `save_to` use the existing job flow. Transparency and
background-cut requests are refused for Antigravity; select `provider: "codex"` for those. Missing CLI/login, ACP
errors and timeouts are reported by the job. Partial output is kept with a warning, not silently regenerated.

This provider is **experimental**: the CLI's native image-generation capability may vary by version/account.
Successful authentication or generation does not establish permission under a subscription's terms. Google's
[Antigravity FAQ](https://antigravity.google/docs/faq) says wrapping the CLI in third-party agents/applications is not
supported under consumer plans; review the current terms before enabling it. Changing the environment variables
requires restarting the runtime. No additional public/S3 reference hosting is required for this local-file path.

### Native Antigravity chats (experimental)

Antigravity is a third native CLI provider (`antigravity`, panel `antigravity-cli`, executable `agy`), distinct from a
Claude/Codex backend profile. Image generation above is independent of enabling ordinary Antigravity chats.

| Variable | Default | Meaning |
| --- | --- | --- |
| `RUNTIME_ANTIGRAVITY_NATIVE` | off | only `on` advertises/enables ordinary native chats, after native hook, input and MCP setup has been verified |
| `RUNTIME_ANTIGRAVITY_BIN` | `~/.local/bin/agy` when present, otherwise `agy` on PATH | explicit official-compatible executable used for native launches; image generation also honors this variable |

Use an updated **CLI and runtime**. `harnessly antigravity prepare` creates a fresh deployment-owned official plugin
containing `plugin.json`, `hooks.json`, and a credential-free stdio `mcp_config.json`. It does not install anything or
edit a project's `.agents` directory. Its output gives the explicit `agy plugin install '<directory>'` command;
installation changes the official CLI's user configuration and is a separate opt-in step. Uninstall with
`agy plugin uninstall harnessly-native`. Keep the prepared host executable available at its recorded absolute path.
Native first-run setup must also be completed in the terminal. Managed launches explicitly request the native
`toolPermission: "request-review"` session policy. Native permission/question dialogs are initially handled in the
native terminal, not through Claude-style web approval key sequences; Harnessly never auto-approves them.

Models come from the bounded, cached `agy models` probe. A successful model listing alone does **not** prove that a
text request is eligible or that hooks/MCP are installed. Verify a real native request before enabling the feature.
Harnessly does not patch binaries, install an unlocker, alter proxies, or bypass regional checks during setup/launch.
An explicitly configured alternate executable is the deployment's responsibility, not an automatic fallback.

Managed launches receive a unique generation and read the runtime's private `cli-token` file via `HARNESSLY_DATA_DIR`
(never a token in argv, plugin JSON, or logs). Authenticated hooks bind only the same tab, process generation, workspace and native UUID;
nested sessions and stale launches cannot replace that binding. Transcript paths accept exactly `transcript.jsonl`
or `transcript_full.jsonl` under that UUID's native brain folder. A native `PreInvocation` is a model step, **not** a
new-user-prompt acknowledgement; actual `USER_INPUT` records confirm delivery. `Stop` closes the turn only with
`fullyIdle=true`. The input adapter recognizes the native frame and rechecks live ownership before paste/Enter;
unknown screens, foreign input, permission dialogs and a shell block automated delivery.

#### Chats over ACP (the bridge)

When native chats are on and the runtime knows its harnessly CLI (`HARNESSLY_BIN`, or the CLI beside the runtime), a
native chat runs as `harnessly antigravity-acp`: a bridge to the official CLI's Agent Client Protocol (`agy acp`), as ACP
clients drive it, instead of its terminal UI. The bridge owns the ACP session, draws the conversation in
the chat's terminal (the person can type there: Enter sends, Escape stops the turn, y/a/n answer an approval) and
listens on a socket of the tab (`<data>/antigravity-input/<tab>.sock`; a private folder in the temporary folder when
the data folder's path is too long for a unix socket). Over it the runtime:

- sends messages, pictures included (ACP image blocks), and steers: a message during a turn joins that turn;
- stops the turn (`session/cancel`);
- puts approvals on the chat's cards (`session/request_permission`); the bypass mode allows by itself;
- changes the model, the thinking level and the mode while the chat runs (`session/set_config_option`): the picker
  offers the model families of `agy models` with their levels, and `canSwitchModel` is on;
- learns the session and its transcript from the bridge itself (ACP fires no `SessionStart`/`Stop` hooks), and every
  turn's end; reconnecting after a runtime restart ends a turn that finished meanwhile.

No folder-trust dialog stands in the way of a launch. When the `harnessly-native` plugin is not installed, the bridge
gives the session the harnessly MCP server itself, so an `agy` update that drops the plugin no longer drops the tools.
Still unsupported: fork/rewind, question cards, apps, fast/ultracode and backend profiles; these are refused
server-side and hidden in the UI. Without a CLI for the bridge, chats run in the native terminal UI with the
limitations of the section above. Codex and Claude retain their existing defaults and launch paths. The official
consumer-plan support caveat in the image section applies here too.

### Prompt delivery

| Variable | Meaning |
| --- | --- |
| `RUNTIME_PROMPT_EDITOR` | the prompt editor script (full path): new Claudes get it as `VISUAL`/`EDITOR`, and a running Claude started with it takes long prompts through it (unset: no editor, long prompts go as a paste; the earlier `RUNTIME_PROMPT_EDITOR_NAME`, a name under `$AGENT_DATA_DIR/bin/`, is still read) |
| `RUNTIME_PROMPT_EDITOR_LEGACY` | older paths of that script whose `VISUAL` still counts, comma-separated |
| `RUNTIME_PROMPT_HANDOFF_DIR` | the folder the editor script takes its hand-off files from (default `$AGENT_DATA_DIR/prompt-handoff`) |
| `RUNTIME_PROMPT_HANDOFF_UNKEYED_SOCKET` | the tmux server whose panes' hand-off files carry no server name (default `RUNTIME_TMUX_LEGACY_SOCKET`) |
| `RUNTIME_PROMPT_HUMAN_EDITOR_VAR` | the variable the editor script finds the person's own editor in, set in front of every Claude launch (the earlier `RUNTIME_HUMAN_EDITOR_VAR` is still read) |

### Chat titles

A chat is called by its first message until its first exchange is over: the first sentence that says something, without
the greeting, the code and the markup. Then it gets a title, once:

1. the agent's own, where it makes one: Claude Code writes one into its transcript (`ai-title`), and a name given in
   the agent itself (`/rename` in Claude Code and in Codex) is taken as the person's;
2. else one small call on the CLI, the account and the backend profile the chat runs on (Haiku for Claude Code, a «mini»
   model for Codex when the machine has one, Antigravity's own default): the first message and the start of the answer,
   700 characters of each, no saved session, one call at a time on the machine. Claude Code runs it with no tools, MCP
   servers, hooks or `CLAUDE.md`, Codex with its tools, hooks, `notify` and MCP servers off, and Antigravity's tool calls
   are refused. A chat on another vendor's profile, or on a provider set in Codex's own `config.toml`, asks the chat's
   own model, for there is no cheaper one it surely has;
3. else the first message stays.

A chat with a title is looked at again only after three new messages of the person's and ten minutes since the last
look, when fewer than a third of those messages share a word with what the title stands for, never past 70% of the
plan's window, and at most eight times in its life; the model is told to keep the title unless the subject has clearly
changed. A title the person wrote, here or in the agent, is never replaced, and neither is the title of a chat another
chat delegated. A chat keeps its title when it is forked, handed to another agent or moved to another machine.

**Settings → Virtual machines → «Name chats automatically»** (`runtime.autoTitles`, `autoTitles` in `runtime-settings.json`; on by
default) turns it off, on all your machines ([settings sync](hub/settings-sync.md)): chats then keep the words of their first message until somebody names them, and
«Update title» in a chat's menu still works. Turning it on renames nothing by itself: a chat is named when its next turn
ends.

### The hint of the next message

When the agent has finished and the field is empty, the page may show in it, half transparent, what the person might
want to write next, with a small mark of the key that takes it. A space typed into the empty field takes it, on a
phone's screen keyboard as on any other; so does Tab, and on a touch screen a tap on the hint. Typing anything else or
Esc hides it, and nothing is ever sent by itself. A pasted or dictated text is only that text, whatever it begins with.
It does not show over a draft, an attachment, a dictation or the live voice, while the agent works or asks, and while
the chat has a queue or waits for a usage limit. Where it comes from:

1. Claude Code's own [prompt suggestion](https://code.claude.com/docs/en/interactive-mode#prompt-suggestions), read off
   its input box. harnessly does not turn that feature on or off: `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION` and `/config`
   stay the person's.
2. else, twelve seconds after the page asked, one small call on the CLI, the account and the backend profile the chat
   runs on, as for a title: the person's last message (800 characters), the end of the answer (3000) and up to three
   earlier messages of the person's (200 each). They go to no other provider. Codex and Antigravity suggest nothing in
   their CLIs, so their hints are always made this way. After a turn that the end of a background task or another
   agent's message opened, the message is still the person's last one, and the answer the agent's last.

A call is made only for a page that shows the chat with an empty field, once a turn, for a turn that ended done at most
24 hours ago, with no question, permission or queue open. Subagents, workflows and commands that go on in the background
do not hold it back: the agent has answered and the person may write. At most one call a minute in a chat, three between
two messages of the person and 30 an hour on the machine; never past 70% of the window of the plan or the profile's
account the chat runs on, as far as it is known. A person who turned prompt suggestions off in Claude Code
(`promptSuggestionEnabled`, `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION`) gets none made for their Claude chats either. After
three hints in a row that the person wrote something else over, only every fourth turn asks. For Claude the answer is limited to 1024 tokens, and any answer is cut off at
400 characters. A hint that adds nothing («continue», «yes», the last message again), speaks as the agent, or holds a
link, a destructive command or what looks like a secret is dropped. Delegated and test chats get none.

**Settings → Virtual machines → «Hint of the next message»** (`runtime.nextPrompt`, `nextPrompt` in `runtime-settings.json`):
`off`; `native`, only what the CLI itself suggests, with no call of harnessly's; `everywhere` (default).

### Folders and files

| Variable | Meaning |
| --- | --- |
| `RUNTIME_WORKSPACE_DIR` | the workspace folder (home by default): a root the viewer and the «@»-context picker may open, and under which (or a workspace's folder) a tab may look up commands; when set, new conversations start there and an explicit launch folder must lie inside it (unset: a workspace's own folder, no explicit folders) |
| `RUNTIME_UPLOADS_DIR` | uploaded attachments (default `$AGENT_DATA_DIR/uploads`) |
| `RUNTIME_UPLOAD_HEADER_PREFIXES` | prefixes of an upload's headers (`<prefix>filename` and the like), the current one first, comma-separated (default `x-harnessly-`) |
| `RUNTIME_SESSION_MEMORY_DIRS` | folders whose `<entry>/memory` hold synced copies of memory notes, comma-separated (Claude Code's `projects` is always read) |
| `RUNTIME_SECRET_CONFIG_DIRS` | home-relative folders holding credentials (`.config/<app>`), refused by the viewer like `.ssh`, comma-separated |
| `RUNTIME_SECRETS_KEY_FILE` | the safe's key (32 bytes, created on the first secret): default `$XDG_STATE_HOME/harnessly/safe.key`, else `~/.local/state/harnessly/safe.key`, outside the data folder ([the safe](safe.md)) |
| `RUNTIME_SECRETS_FILES_DIR` | where `harnessly secret file` writes its short-lived files (default `/dev/shm`, else the system temp folder; a `harnessly-safe-<uid>` folder inside) |
| `RUNTIME_DATA_DIR_LABEL` | how messages name the data folder (default `~/` and its path under the home) |
| `RUNTIME_CHECKPOINT_NAMESPACE`, `RUNTIME_CHECKPOINT_TMP_TAG` | the turn checkpoints' git refs (`refs/<ns>/checkpoints/`, `refs/<ns>/saved/`) and author (`<ns>@localhost`), default `harnessly`; and the tag of the files a rewind stages (`<file>.<tag>-<hex>.tmp`, default `hs`) |
| `RUNTIME_CHECKPOINT_POOL` | `on` keeps one object store per working folder (`checkpoints/pool-<folder>`), which the checkpoint repositories of its tabs borrow from through git alternates and hand their packed objects to once an hour; the repositories that exist are swept once after a start. Default `off`: a repository per tab with loose objects. A runtime without the setting still reads the repositories made with it |

Whatever the workspace folder is, the file viewer and downloads never serve the machine's credentials: the data folders
(`AGENT_DATA_DIR`, `~/.harnessly`; uploads, pictures, media and the design library inside them stay), the safe's key,
`~/.codex` (its generated pictures stay), `~/.config/{harnessly,gh,glab-cli,gcloud,…}`, `~/.kube`, `~/.docker`,
`~/.git-credentials`, `~/.claude.json`, shell histories (`internal/files/credentials.go`).

### Notebook execution

See [Jupyter notebooks in the file pane](notebooks.md) for opening, editing, running and saving notebooks.

| Variable | Default | Meaning |
| --- | --- | --- |
| `RUNTIME_NOTEBOOK_PYTHON` | first executable `python3` in `/usr/local/bin`, `/usr/bin`, `/bin` | absolute path of the Python interpreter used for native `.ipynb` execution; one executable path, not a shell command. It must have `jupyter_client` and `ipykernel` installed. A virtualenv's `bin/python` is supported |

These Python packages are optional. Opening a notebook or asking for its kernel state does not start Python or
probe dependencies. An explicit execute/restart reports an actionable error if they are unavailable. For example:

```sh
python3 -m venv /path/to/notebook-env
/path/to/notebook-env/bin/python -m pip install jupyter_client ipykernel
# Set this in the runtime's service environment:
RUNTIME_NOTEBOOK_PYTHON=/path/to/notebook-env/bin/python
```

Only the fixed Python 3 kernel is supported initially. Notebook kernelspec metadata and installed kernelspec launch
commands are never executed. Both the embedded helper and the kernel start with Python's `-I` flag; Jupyter and
IPython use private temporary configuration directories. The child environment is an allowlist (a fixed machine
`PATH`, locale, `HOME`, `TZ`, and the private configuration directories), not the runtime's environment: runtime,
connector, proxy-auth and agent tokens are not inherited.

`GET /api/v2/conversations/{id}/notebook?path=…` returns `{state:"stopped"|"idle"|"busy", kernel?:"python3"}`.
`POST` to the same route accepts `{action:"execute", code:"…"}` or `{action:"interrupt"|"restart"|"shutdown"}`.
Execute returns nbformat outputs, `execution_count` and `status:"ok"|"error"`; Python exceptions are cell outputs,
not HTTP failures. Other actions return state. Busy execution/restart and kernel-count limits return HTTP 409;
code/output limits return 413; missing dependencies and execution timeouts return 503, with the ordinary file-route
`{r:"refused", code, message}` envelope. Restart explicitly creates a fresh kernel, even when stopped; interrupt
and shutdown of a stopped notebook are no-ops. The page adds `timeout=150` to execute requests so the hub proxy uses
its existing long-request header budget instead of cutting off a running cell after 60 seconds; this hint does not
raise the runtime's own startup/execution limits.

A session is private to the authenticated identity, conversation and canonical notebook path. Variables survive
cells. Execution is allowed only for an existing, readable nbformat 4 `.ipynb` file inside the canonical conversation
folder, with a writable file and directory, and outside the existing credential-path denylist. Absolute paths inside
that folder are accepted; viewer-accessible handovers or files in another workspace place are not execution access.
The kernel's initial working directory is the notebook's directory. Execution does not persist notebook outputs or
source: the page uses the existing revision-aware file save route.

There are at most 16 kernels per runtime and 4 per identity, at most 256 KiB of UTF-8 code per execution, and at most
4 MiB/1000 accumulated output objects. Kernel startup has a 30-second budget and each execution a 120-second budget.
A concurrent execute/restart is refused rather than queued; interrupt and shutdown remain available during execution.
Timeouts, disconnected executing requests and helper failures discard the kernel. Idle kernels expire after 30 minutes
(with a minute's sweep interval); reading state does not keep them alive. Shutdown, conversation deletion and runtime
stop tear down helpers and kernels, and no session is restored after a runtime restart.

**Execution is not a security sandbox.** Explicitly run code has the runtime Unix account's filesystem and network
access, can change its own working directory, and may read credentials from disk just as a local terminal can. The
path checks and clean environment prevent unintended launch locations/token inheritance, not hostile Python code.
Run only trusted cells. The machine agent treats notebook routes as terminal access: a hub connection with
`terminal = false` cannot reach them.

### Links and external services

| Variable | Meaning |
| --- | --- |
| `RUNTIME_STAND_DOMAIN`, `RUNTIME_DOCS_HOST`, `RUNTIME_PLATFORM_HOST`, `RUNTIME_DOCS_READER_PATH` | what an agent may open in its right pane: feature stands, published documents and boards, the platform's reader ; a turn's cards for the stands and published pages it made are told by the same hosts |
| `RUNTIME_HUB_DOCS_URL`, `RUNTIME_HUB_DOCS_OLD_HOSTS` | where the hub's documents are read, before the slug (`https://hub.example.com/agents/docs/`; `none`: the hub keeps none), and the hosts whose `/a/<slug>` is one of them, comma-separated. The hub names both to the machine by itself ([Documents and boards](hub/docs.md#the-address-of-a-document)) and its word wins; set the first by hand only for a hub too old to say it, and the agents are then told to publish documents through it. (`RUNTIME_HUB_DOCS_LINK` the runtime sets for itself and its panes: the hub of the machine's link, while the hub says nothing) |
| `RUNTIME_BOARDS_CLI` | the boards CLI an agent reads a board with (`<cli> read <link>`), named on a board a message points at (unset: only the link) |
| `RUNTIME_GITLAB_HOSTS`, `RUNTIME_TASK_KEY_RE`, `RUNTIME_TASK_EXAMPLES` | GitLab servers (comma-separated) and the tracker's task keys a pane tab may show; a `!12` in a chat opens a merge request only of these servers, which are asked with the tokens below whether it exists |
| `RUNTIME_GITLAB_API_ORIGIN` | for tests: the origin the GitLab API is read from instead of `https://<host>` |
| `RUNTIME_TRACKER_URL`, `RUNTIME_TRACKER_HOSTS`, `RUNTIME_TRACKER_KEYS` | the issue tracker's origin (also listed as the read-only connection `env-tracker`, see [connections](connections.md)), the hosts its issue links use (comma-separated) and its project keys (comma-separated; unset: the alternatives of `RUNTIME_TASK_KEY_RE` when it is the plain `^(KEY\|KEY)-…` form), by which the conversation sources tell issues apart |
| `RUNTIME_APPS_INTERNAL_HOSTS`, `RUNTIME_APPS_CA_FILE` | the internal hosts the apps' MCP calls (a view's `hl.tools.call`, a Sinopia check) may reach besides public ones: names and `*.suffix`es, comma-separated, whose addresses may be private, loopback or shared and which may be plain `http://` (link-local stays closed); and a PEM file of the organization's root certificates added to the system's |
| `RUNTIME_APPS_REQUIRE_WALL` | `1`: a chat with apps does not start where the operating system's wall around the apps cannot be made (no bubblewrap, user namespaces refused); the chat says why and the command that puts it right. Unset: the chat starts without the wall and says so |
| `RUNTIME_APPS_PERMISSIONS` | `on`: the apps' permissions hold — the install screen and the person's consent, the apps' rules for the agent's tools and `RUNTIME_APPS_REQUIRE_WALL`. Unset (the default for now): they are off — an installed app works without consent, its rules for the agent's tools are not applied, no wall is required, and the page shows no rights; the rights its manifest lists still hold |
| `RUNTIME_ICON_USER_AGENT` | the User-Agent of site icon requests |
| `RUNTIME_NOTIFY_BOT_TOKEN` | a self-hosted installation's own shared Telegram bot: the runtime reads its messages (a /start with the one-time code links the person's chat, /stop forgets it) and sends through it. Unset: the cloud's shared bot through the machine agent, if the cloud has one |
| `RUNTIME_NOTIFY_OWN_BOTS` | bots of the person's own by token in Settings → Notifications: `auto` (default) only while there is no shared bot, `on` always, `off` never |
| `RUNTIME_TELEGRAM_API_URL` | Telegram's Bot API (default `https://api.telegram.org`), for a proxy or a test |
| `RUNTIME_ORGANIZER_FILE` | the person's organizer (projects, which project a conversation belongs to, pins), a JSON file (unset: those routes stay with the previous runtime) |
| `GITLAB_SELF_TOKEN`, `GITLAB_TOKEN`, `YOUTRACK_TOKEN` | the person's tokens the `services` slice calls with: the first of `RUNTIME_GITLAB_HOSTS`, any other GitLab, the tracker; when unset, read from a file (`gitlab-self-token`; `gitlab-token` or `glab-token`; `youtrack-token`) in one of the `RUNTIME_SECRET_CONFIG_DIRS` of the home |
| `RUNTIME_LINK_TRACKER_URL`, `RUNTIME_TRACKER_ISSUE_URL`, `RUNTIME_LINK_GITLAB_HOSTS` | the same addresses as the three above, taken from the organization's settings on the hub: they only decide which links are tasks, merge requests and commits and where a task key leads, never where the runtime sends a token (`RUNTIME_TRACKER_ISSUE_URL` is the task address with `{key}`) |
| `RUNTIME_APPS_CLAUDE_BIN` | the `claude` program the apps' model calls run (default `claude`) |
| `RUNTIME_APP_MCP_STDIO` | `0` keeps the apps' MCP server of a chat on the runtime's HTTP endpoint instead of a CLI's stdio proxy |
| `RUNTIME_CHATGPT_AUTH_URL`, `RUNTIME_CHATGPT_API_URL` | for tests: a fake ChatGPT sign-in and API on this machine instead of OpenAI's (loopback addresses only) |
| `RUNTIME_PROJECTS_FEED` | `off` stops the runtime telling the hub the list of its projects |

### Usage and statistics

| Variable | Meaning |
| --- | --- |
| `RUNTIME_USAGE_CACHE_FILE`, `RUNTIME_USAGE_TIMEZONE`, `RUNTIME_USAGE_OWNER` | the usage report's facts file under `$AGENT_DATA_DIR/stats` (default `usage-v2.json`; the previous runtime's name to share its file), the zone name the report gives its days (default `UTC`; the days themselves follow `RUNTIME_USAGE_TZ_OFFSET_MINUTES`) and the person a session without an e-mail `sub` stands for (default `user@host`) |
| `RUNTIME_USAGE_TZ_OFFSET_MINUTES` | the zone (minutes east of UTC) whose weekend the limits forecast learns the person's usual hours by (default 0) |
| `RUNTIME_PROJECTS_ROOT` | the folder name under which the usage report names projects by their repository (unset: by folder) |
| `RUNTIME_STATS_CWD_REWRITES` | more home-relative project folder prefixes the statistics pages shorten, `prefix=to` comma-separated |
| `RUNTIME_USAGE_REFRESH` | how often the usage collector passes over the transcripts in the background, a duration (default `2m`; `0` or `off`: only when the report is asked for) |
| `AGENT_USAGE_FACTS_FILE` | the machine agent: the runtime's facts file by name, when it is not found in the runtime's `stats` folder |

### Conversation snapshots

| Variable | Meaning |
| --- | --- |
| `RUNTIME_SHARE_BASE_HEADER`, `RUNTIME_SHARE_TOKEN_HEADER`, `RUNTIME_SHARE_TOKEN_SALT`, `RUNTIME_SHARE_TOKEN_AUDIENCE`, `RUNTIME_SHARE_FILE_PREFIX` | snapshot links: the header the platform gives the links' address in, the header of the share gateway's read token, the token key's HKDF salt (keyed by the pair's secret) and audience, and the start of a downloaded file's name; with `RUNTIME_APP_NAME` (the page's brand). Each has a default (`X-Harnessly-Share-Base`, `X-Harnessly-Share-Token`, `harnessly`, `harnessly-share-read`, `harnessly`), so the snapshot routes are always on; links are made only when the platform or the hub names their address in the base header |
| `RUNTIME_SHARE_DROP_HOST`, `RUNTIME_PROFILE_HOMES` | links to the platform itself (this host suffix under `RUNTIME_APP_BASE_PATH`) a snapshot page drops, and the folder of per-person profiles whose homes a snapshot shortens to `~` |

### Machine and web push

| Variable | Meaning |
| --- | --- |
| `RUNTIME_PUSH_SUBJECT`, `RUNTIME_PUSH_TAG_PREFIX` | the web push VAPID subject (a reachable `https:` or `mailto:` URL) and the start of a notification's tag (`<prefix><tab id>`); the core sends no push without both |
| `RUNTIME_APP_NAME` | the app's name in the notifications the `machines` slice sends (a test push, a new release); without it, the push subject and the tag prefix those two routes stay with the previous runtime |
| `RUNTIME_MACHINE_NAME_PREFIX` | cut from the start of the host name to name the machine in its snapshot |
| `RUNTIME_RELEASE_ROOT` | where the platform is installed: the machine load counts anything run from there as the platform's |
| `RUNTIME_RESERVED_PORTS` | the platform's own ports, comma-separated, never listed in the machine load (the gate's and the previous runtime's are added) |

### Design library

| Variable | Meaning |
| --- | --- |
| `RUNTIME_DESIGN_LIBRARY_DIR` | the library folder; unset: `design-artifacts` under `RUNTIME_WORKSPACE_DIR`, else `RUNTIME_WORKSPACE`, else the workspace root of `RUNTIME_WORKSPACE_CONFIG` (default `RUNTIME_SIDE_CHAT_CONFIG`), else the data directory |
| `RUNTIME_WORKSPACE`, `RUNTIME_WORKSPACE_CONFIG` | the fallbacks above for finding the library |
| `RUNTIME_DESIGN_HISTORY_DIR` | where the boards' private history repositories live (default the data directory) |
| `RUNTIME_DESIGN_KITS_DIR` | where UI kits are installed by version (`<dir>/<id>/<version>/`), served by the library server at `/kit/<id>/<version>/<file>`; default `design-kits` in the data folder. Install with `harnessly design kit install` |
| `RUNTIME_DESIGN_KIT_ORIGINS` | comma-separated origins (`https://host[:port]`) of pages that show boards: they may read kit files across origins, frame the library server's pages (its `frame-ancestors` names them besides itself and loopback) and talk to the board script; the library server's own loopback origins always may, any other origin gets no CORS header. Boards shown through a preview slot get the slot's own `frame-ancestors`. Default empty |
| `RUNTIME_DESIGN_RELEASES_DIR` | a checkout of a design-upstream mirror: its `releases.json` lists the releases of the board format (Claude Design) with their engines and status; a project with `meta/` gets its release's engine (`"release"` in `meta/project.json`, default `legacy`) as `support.js`, new projects start on the newest stable one, and the panel offers newer stable releases. Unset: the engine folder of this machine (`RUNTIME_DESIGN_ENGINE_DIR`), which `harnessly design engine fetch` keeps as such a mirror |
| `RUNTIME_DESIGN_LIBRARY_PORT` | the library server's preferred loopback port |
| `RUNTIME_DESIGN_ENGINE_DIR` | where the board engine fetched with the owner's own account is kept, laid out as a releases mirror (default `design-engine` in the data folder); see [the board engine](design-engine.md) |
| `RUNTIME_DESIGN_CHROME` | the headless browser a check drives (unset: the usual places, then `chromium`, `google-chrome` and the like on `PATH`) |
| `RUNTIME_DESIGN_CHROME_ARGS` | extra switches for that browser, space separated (the container image sets `--no-sandbox`) |
| `RUNTIME_DESIGN_FFMPEG` | the ffmpeg of video exports and recordings (unset: `ffmpeg` on `PATH`) |
| `RUNTIME_DESIGN_FFPROBE` | the ffprobe of `harnessly doctor render` (unset: next to ffmpeg, else `PATH`) |
| `RUNTIME_DESIGN_READY_PROBE` | `1`: the design engine's `ready` in the API is the result of `harnessly doctor render` (cached), not "always true" ([render kit](render-kit.md)) |
| `RUNTIME_CLI_NAME` | the command agents are told to run (`<cli> design check …`, the DevTools hints; default `harnessly`) |
| `RUNTIME_DESIGN_TAG`, `RUNTIME_DESIGN_HISTORY_EMAIL` | what this runtime writes into shared places (the history's author and markers, a check's temporary profile; default `harnessly-design`) and the history's author address (default `design@localhost`) |
| `RUNTIME_DESIGN_SHARED_DIR` | the team's shared library on the machines, named in the library's rules file (default `/srv/design`) |
| `RUNTIME_DESIGN_KIT_GLOBAL`, `RUNTIME_DESIGN_PAGES_GLOBAL`, `RUNTIME_DESIGN_ARGS_GLOBAL` | the window globals of a project's UI kit, its page renderer and the renderer's arguments (default `DesignKit`, `DesignPages`, `__DESIGN_ARGS`) |
| `RUNTIME_DESIGN_CANVAS_KEY` | the key of a project's `project/canvas.json` under which the runtime keeps its page data (ids, routes); default `harnessly` (see [design pages](design-pages.md)) |
| `RUNTIME_DESIGN_ENGINE_FILE` | the board engine (`support.js`) a new project gets when the library has no `.template/`; unset: the engine of the release new projects start on; none is shipped with the runtime (see [the board engine](design-engine.md)) |
| `RUNTIME_STORE` | where the library's main copy is ([the store](hub/store.md)): `auto` (default: a hub's machine syncs with its hub's store when the hub has one, a runtime paired with a cluster's agent — `AGENT_SECRET_FILE` or `AGENT_CLUSTER_URL` — keeps its data as it is, a runtime on its own keeps a store inside, in `store` of the data folder), `hub`, `embedded` or `off` |
| `RUNTIME_STORE_DB` | where a store inside the runtime keeps its metadata: `postgres://user@host/db` (the password in `PGPASSWORD` or `~/.pgpass`) or `sqlite:///folder`; empty (default) is SQLite in `store` of the data folder. A database of its own: it takes the layout of a design-sync hub (`ds_rooms` and a schema per collection). Only for a runtime without a hub: a hub's machine keeps its store in the hub |
| `RUNTIME_STORE_BLOBS` | where that store keeps the files' contents: `file:///folder` or `s3://bucket/prefix?endpoint=…&region=…` (keys in `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`); empty is `store` of the data folder |
| `RUNTIME_STORE_LIBRARY` | `off` keeps the Sinopia library out of the store (its history stays in git) while another sync, such as a design-sync agent, still keeps the folder; the store stays linked for the rest |
| `RUNTIME_STORE_MACHINE` | this machine's name in what a lost write leaves behind in `.conflicts/` (default the host name) |
| `RUNTIME_DESIGN_LEASES` | where the leases on boards are kept: `folder` (default; `.claims` in the library, for runtimes that see one folder) or `center` (the design-sync center: every machine sees the same holder, a machine that went away frees its boards after two minutes, a person can take their own lease off by force). With `center`, the next three are required |
| `RUNTIME_DESIGN_HUB_URL` | the base of the center's API for the room that holds the library, e.g. `https://design-sync.example.org/v1/rooms/design` (`/v1` alone is the room the token names first) |
| `RUNTIME_DESIGN_HUB_TOKEN`, `RUNTIME_DESIGN_HUB_TOKEN_FILE` | this machine's token for the center: the value, or a file read on each call (the token file design-sync's agent reads, `<state>/token`); the value wins when both are set. An unreachable center, a refused token or an old center without leases never stops an edit: the board is edited without a lease until it answers |
| `RUNTIME_PEOPLE` | names a claim shows, by the local part of the owner's address: `local=Name,local2=Name2` |
| `RUNTIME_DESIGN_HEADLESS_SHELL` | the `chrome-headless-shell` that records board videos (default: on `PATH`, then the usual cache folders) |
| `RUNTIME_DESIGN_READER_PATH` | where the design library opens in the page, for notifications about it (default `/agents/design/`) |
| `RUNTIME_SCENE3D_ROOTS` | more folders whose children are searched for 3D scenes, separated like `PATH` |

### Preview proxy

| Variable | Meaning |
| --- | --- |
| `RUNTIME_PREVIEW_PROXY_PATH` | the proxy's own path (default `/agents$RUNTIME_PLATFORM_API/preview/proxy`) |
| `RUNTIME_PREVIEW_CLAIM_HEADER`, `RUNTIME_PREVIEW_CLAIM_AUDIENCE` | the header carrying the gateway's claim, signed with the pair's secret, and its audience (default `x-preview-claim`, `preview-proxy`) |
| `RUNTIME_PREVIEW_PRIVATE_HEADER_PREFIX` | headers only the gateway sets, never passed upstream (default `x-preview-`) |
| `RUNTIME_PREVIEW_SIGN_IN_HOSTS`, `RUNTIME_PREVIEW_STAND_SESSION_HEADER` | where a feature stand (`RUNTIME_STAND_DOMAIN`) sends a person without a session, comma-separated, and the header carrying the person's stand session |
| `RUNTIME_PREVIEW_SELF_IPS` | the machine's public addresses no interface carries (behind NAT), comma-separated |
| `RUNTIME_PREVIEW_BRIDGE_FILE` | the page bridge script injected into previewed pages (unset: a standalone runtime takes `preview-bridge.js` of its web build, `RUNTIME_WEB_DIR` or the embedded one; a gate sends those requests to the previous runtime) |
| `RUNTIME_PREVIEW_LISTEN` | standalone only: `host:port` of the first of the 8 preview slot listeners, the other 7 take the next ports (default: the gate's host and the 8 ports after its port, so `8023`–`8030` next to `8022`); `off` turns the preview off. See [the preview without a gateway](deploy.md#the-preview-without-a-gateway) |
| `RUNTIME_PREVIEW_MODE` | standalone only: how the preview's slots are reached — `auto` (default: public origins when named, the slot ports for a plain-http page, else by path), `ports`, `origins`, or `path`: under `<base>/__pv/<slot>-<key>/` of the page's own origin, no extra names, ports or certificates. See [the preview without subdomains](deploy.md#the-preview-without-subdomains-one-host-one-certificate) |
| `RUNTIME_PREVIEW_PUBLIC_ORIGINS` | standalone only: the 8 origins a reverse proxy serves the slots at, comma-separated, in slot order (`https://p1.example.com,...`); needed when the page is opened over https |
| `RUNTIME_PREVIEW_DOMAIN` | standalone only: the domain the slots' origins live under; without `RUNTIME_PREVIEW_PUBLIC_ORIGINS` the slots are `https://s1-<id>.<domain>` … `https://s8-<id>.<domain>`. Needs a wildcard DNS record and certificate; `harnessly doctor preview` checks the names resolve. See [preview domains](deploy.md#preview-domains) |
| `RUNTIME_PREVIEW_ID` | the `<id>` of those names (lowercase letters, digits, dashes; default: the hub's machine id, else one made on the first start and kept in `<data>/preview-id`) |
| `RUNTIME_WORKTREES_ROOT` | the git worktrees folder whose dev servers the pane lists (default `~/.worktrees`) |

### Voice

| Variable | Meaning |
| --- | --- |
| `RUNTIME_VOICE_SOCKET` | the machine's speech recognition service, a Unix socket (default `/run/harnessly-voice/asr.sock`) |
| `RUNTIME_VOICE_FFMPEG_BIN` | ffmpeg's absolute path (unset: the usual places) |
| `RUNTIME_VOICE_SUBSCRIPTION` | `on`: the voice mode over a ChatGPT plan (an unofficial route) is on for everyone who never turned it; a person who turned it off keeps it off. Unset: off until each person turns it on in Settings |
| `RUNTIME_VOICE_ENGINE` | `off` keeps the built-in speech recognition from starting ([voice.md](voice.md)) |
| `RUNTIME_VOICE_MODEL` | the built-in engine's model: `tiny`, `base` or `small` (unset: `small` from 4 processors up, `base` below) |
| `RUNTIME_VOICE_MODEL_FILE` | a ggml model file of your own for the built-in engine (no download, no checksum) |
| `RUNTIME_VOICE_WHISPER_BIN` | a `whisper-server` of your own for the built-in engine |
| `RUNTIME_VOICE_THREADS` | processors the built-in engine may use (default: up to 4) |
| `RUNTIME_VOICE_DOWNLOAD` | `off` never touches the network: only files that are already in place are used |
| `RUNTIME_OWN_TOOLS` | `off` keeps the runtime from fetching Node.js, ripgrep and jq into its own folder on a machine without the root service of the base package ([hub/machine.md](hub/machine.md)) |
| `RUNTIME_VOICE_PREFETCH` | `1` fetches the model when the runtime starts, not at the first dictation |
| `RUNTIME_VOICE_CALL_URL`, `RUNTIME_VOICE_LIVE_URL` | for tests: a fake of the live voice endpoints on this machine; both must be loopback addresses, else OpenAI's own are used |
| `RUNTIME_VOICE_EDIT_MODEL`, `RUNTIME_VOICE_EDIT_GPT` | the fast model of quick voice edits, and the ChatGPT model that plans them when the plan's lightest one is not wanted |
| `RUNTIME_VOICE_ROUTER_MODEL` | the model that routes a spoken phrase (default: the ChatGPT plan's lightest) |

### Settings described on their own pages

| Variable | Where |
| --- | --- |
| `RUNTIME_V2`, `RUNTIME_V2_FAKE`, `RUNTIME_V2_FAKE_STEP_MS` | `RUNTIME_V2=off` leaves the runtime without the v2 API (a page reads that as "update the runtime"). `RUNTIME_V2_FAKE=1` serves fixtures and a scripted agent instead of the conversations, paced by `RUNTIME_V2_FAKE_STEP_MS`: for the page's development and end-to-end tests |
| `RUNTIME_SECRETS_MODE`, `RUNTIME_SECRETS_VAULT_*`, `RUNTIME_SECRETS_EXEC`, `RUNTIME_SECRETS_EXEC_PREFIX`, `RUNTIME_SECRETS_REF_PREFIXES`, `AGENT_HUB_SAFE` | [the safe](safe.md). Without `RUNTIME_SECRETS_MODE` the person chooses between the machine's file and the hub's safe in Settings → Machines ([the move](safe.md#moving-a-machine-to-the-hubs-safe)) |
| `RUNTIME_APPS_PROXY`, `RUNTIME_APPS_NO_PROXY`, `RUNTIME_APPS_CLIENT_CERT_FILE`, `RUNTIME_APPS_CLIENT_KEY_FILE`, `RUNTIME_APPS_REQUIRE_SIGNED`, `RUNTIME_VOICE_MODEL_HOST`, `RUNTIME_VOICE_RUNTIME_HOST` | [a closed network](self-host/closed-network.md) |
| `RUNTIME_APPS_SYNC`, `RUNTIME_APPS_SYNC_CONSENT`, `RUNTIME_APP_OPEN_EVENT` | [the hub's set of apps](hub/apps-set.md), [apps](apps.md) |
| `RUNTIME_OTLP_ENDPOINT`, `RUNTIME_OTLP_LOGS_ENDPOINT`, `RUNTIME_OTLP_HEADERS`, `RUNTIME_OTLP_SERVICE_NAME`, `RUNTIME_OTLP_RESOURCE_ATTRIBUTES` | [observability](self-host/observability.md) |
| `RUNTIME_PROFILES_FILE`, `RUNTIME_PROFILES_ADAPTER_URL`, `RUNTIME_PROFILES_ADAPTER_TOKEN_FILE`, `RUNTIME_PROFILES_SECRET_CMD` | [model profiles](model-profiles.md) |
| `RUNTIME_CONNECTION_ADAPTERS_FILE`, `RUNTIME_DOC_ADAPTERS_FILE`, `RUNTIME_DOCUMENT_READER_PACKAGES`, `RUNTIME_MEMORY_ADAPTERS_FILE` | [connection adapters](connection-adapters.md), [document adapters](doc-adapters.md), [memory adapters](memory-adapters.md) |
| `RUNTIME_MEMORY_LOCAL_FOLDERS`, `RUNTIME_MEMORY_SYNC_URL`, `AGENT_HUB_MEMORY` | [memory sync](hub/memory-sync.md); the person switches it for a machine by the setting `sync.memory` |
| `RUNTIME_SETTINGS_SYNC`, `AGENT_HUB_SETTINGS` | [settings sync](hub/settings-sync.md); the person switches it for a machine by the setting `sync.settings` |
| `RUNTIME_DELEGATE_FULL_CONTEXT` | [orchestration](agents/orchestration.md) |
| `RUNTIME_CONNECT_URL`, `RUNTIME_CONNECT_RELEASES`, `RUNTIME_CONNECT_DOWNLOAD` | [Harnessly Connect](connect.md): the address a computer reaches the runtime at, the GitHub repository of the app's releases (default `ly-solutions/harnessly-connect`), a folder of release files instead |
| `RUNTIME_IMAGEGEN_BIN`, `AGENT_EVAL_TOOL_DIRS`, `AGENT_EVAL_WORKSPACE`, `AGENT_HUB_EVAL` | [agent evals](agent-evals.md), [hub evals](hub/eval.md) |
| `RUNTIME_DATA_MOVE`, `RUNTIME_DATA_MOVE_DELAY` | [the data move to the hub](migrations/0001-data-to-hub.md) |
| `RUNTIME_UPDATE_MODE`, `RUNTIME_UPDATE_INTERVAL`, `RUNTIME_UPDATE_MIN_GAP`, `RUNTIME_DISK_ROOTS`, `RUNTIME_ENV_SETUP`, `AGENT_CLI_LOGINS_FILE`, `AGENT_HUB_SETUP` | [the machine](hub/machine.md) |
| `RUNTIME_HUB_DEFAULTS`, and on the hub `HUB_INSTALLATION_FILE`, `HUB_INSTALLATION` | [the installation document](hub/installation.md): what this machine takes of the hub's defaults (`off`: nothing; `-messages,-memory`: all but these) |
| `RUNTIME_HUB_ENV_OWN` (its earlier name `RUNTIME_HUB_ENV_SWITCH` still works), `RUNTIME_HUB_ENV_UI`, `RUNTIME_LAUNCH_ENV_RESERVED` | [the hub's environment](hub/environment.md) |
| `RUNTIME_FLEET_*`, `RUNTIME_ROLLOUT_DRIVER`, `RUNTIME_ROLLOUT_FLEET`, `RUNTIME_ROLLOUT_SSH` | [fleet rollout](hub/fleet-rollout.md) |
| `AGENT_HUB_AUTOMATIONS`, `AGENT_HUB_DOCS`, `AGENT_HUB_JOBS`, `AGENT_JOBS_CAPS`, `AGENT_JOBS_SLOTS`, `AGENT_JOBS_TOOLS`, `AGENT_USAGE_SKILL_METRICS` | [automations](hub/automations.md), [documents](hub/docs.md), [builders](hub/builders.md), [analytics](hub/analytics.md) |

### Environment of the process

The `fsread` preflight builds the login shell's environment from the gate's own (`HOME`, `USER`, `SHELL`, `PATH`,
`LANG`, `LC_*` and the like) and Codex keeps sessions in local-day folders, so the gate should start with the
environment and time zone the person's shell has.

## Standalone runtime

These apply when `RUNTIME_GATE_UPSTREAM` is empty and the runtime does the start-up work itself (see
[architecture](architecture.md#gate-and-standalone)).

| Variable | Meaning |
| --- | --- |
| `RUNTIME_LOCK_FILE` | the single-instance lock, a path or a name in the data directory (default `runtime.lock`). It names the running process and its port; the lock itself is an exclusive `flock` on `<file>.flock` beside it, held while the process lives |
| `GOMEMLIMIT` | the Go collector's soft memory limit, as Go reads it (`512MiB`). Unset, the runtime sets its own at start and logs it: a forty-eighth of the machine's memory, between 384 MiB and 2 GiB, and under 70% of its unit's memory cap when there is one |
| `RUNTIME_MCP_ALLOW` | the permissions the hook settings grant, comma-separated (default `mcp__$RUNTIME_MCP_SERVER`) |
| `RUNTIME_PROMPT_EDITOR_TITLE` | the name the prompt editor script's comment gives it |
| `RUNTIME_WORKSPACE_PROMPTS_FILE` | the agents' per-workspace prompts, `{"claude": …, "codex": …}` with `{{workspaceId}}` (default the release's `runtime-static/workspace-prompts.json`; none: the built-in prompts, which tell both agents about the `harnessly` command and, when configured, the `artifacts` and `boards` commands) |
| `RUNTIME_CODEX_LAUNCHER_FILE` | the Codex launcher script as the platform ships it (default the release's `runtime-static/codex-launcher.js`; none: a neutral one) |
| `RUNTIME_TELEMETRY_URL`, `RUNTIME_TELEMETRY_KEY` | a PostHog-compatible batch endpoint and project key a released runtime reports corrected tab states to (unset: logged only) |
| `RUNTIME_TELEMETRY_PROPERTIES`, `RUNTIME_TELEMETRY_ANONYMOUS_ID`, `RUNTIME_TELEMETRY_MISMATCH_EVENT` | the properties every event starts with (a JSON object), who the events are about without an owner e-mail (default `runtime`), the event's name (default `platform_status_mismatch`) |
| `RUNTIME_JOURNAL`, `RUNTIME_JOURNAL_DAYS`, `RUNTIME_JOURNAL_EXPORT` | the machine's journal of the page, the runtime, app views and tool calls (`harnessly logs`): `off` keeps none; how many days it is kept (1–7, default 3); `telemetry` also sends its warnings and errors to the telemetry endpoint above (unset: it stays on the machine, the default). A runtime with no hub also takes the page's timings (`POST /api/v2/web-vitals`: Sinopia's home to every card drawn, LCP) as `web-vital` lines of the journal; behind a hub the hub answers the same call and counts them (docs/hub/deploy.md) |
| `RUNTIME_PLUGIN_RELOAD_MARK` | the plugin reconciler's mark file (`{"plugins": ms, "skills": ms}`); unset: no reloads |
| `RUNTIME_PROVIDERS_SYNC` | `on` or `off`: whether this machine's API accounts follow the person's list in the hub's safe, for a machine whose safe is the hub's; set, it locks the switch in Settings → Providers and the setting `sync.providers`. Unset: the person's own choice, on by default (`docs/hub/store.md`, «API accounts») |
| `RUNTIME_CONNECTIONS_SYNC` | `on` or `off`: the same for the person's connections to trackers, wikis and code hosts; set, it locks the switch in Settings → Connections and the setting `sync.connections`. Unset: the person's own choice, on by default ([connections](connections.md), «On every machine of the person») |
| `RUNTIME_MCP_SYNC` | `on` or `off`: the same for the person's MCP services and their sign-ins; set, it locks the switch in Settings → Machines and the setting `sync.mcp`. Unset: the person's own choice, on by default ([MCP servers as connections](mcp-connections.md), «On every machine of the person») |
| `RUNTIME_PROFILE_SYNC` | `hub`: the person's Claude profile (`~/.claude` settings, CLAUDE.md, skills, agents, commands, rules, hooks) syncs through their room in the hub's store, sealed with the room key the hub's safe keeps (`profile-room-key`), and the plugins the settings enable are installed here (`docs/hub/store.md`, «The Claude profile»); unset: the person's switch, else [the installation](hub/installation.md); without either design-sync's profile agents keep it |
| `RUNTIME_CHAT_RESUME` | `hub`: after each turn a sealed snapshot of the chat goes to the person's room in the hub's store (key `chat-resume-key` in their folder of the hub's safe), and this machine continues the person's chats of another machine that is off from theirs (`docs/hub/resume.md`); unset: nothing is sent |
| `RUNTIME_PROFILE_WORKSPACE` | the workspace the profile's paths are written against (else `RUNTIME_WORKSPACE`) |
| `RUNTIME_PROFILE_STATE_DIR` | the HOME-relative folder of the profile sync's staging, lost edits and lock, design-sync's identities (`agent-*/identity.age`) and the reload mark (`claude-reload.json`); default `.local/state/profile-sync` |
| `RUNTIME_PROFILE_LOCAL_KEYS` | `settings.json` keys that stay on the machine besides hooks, the status line and the API helpers, dotted for nested ones (`env.MY_ROOT`), comma-separated |
| `RUNTIME_PROFILE_CLAUDE` | the `claude` CLI the profile's plugins are installed with (else `claude` on `PATH`) |

### Web page

The browser page in `web/` (see the [README](../README.md#the-web-page)). A standalone runtime serves it at
`RUNTIME_APP_BASE_PATH` (default `/agents`; `/` redirects there) and fills that base and the API prefixes into the page.
It answers its API under that base too (`<base>/api/…` besides `/api/…`), so one proxy prefix covers both. In front of
the previous runtime the pages are someone else's and the gate leaves those paths alone.

| Variable | Meaning |
| --- | --- |
| `RUNTIME_UPDATE_CHECK` | `0` (or `off`, `false`) turns off the check for a new release; see [updates](deploy.md#updates). A runtime a hub carries and a `dev` build never check |
| `RUNTIME_UPDATE_CHANNEL` | `stable` (the default) or `latest`: which releases the check offers; see [update channels](self-host/update-channels.md). A machine a hub carries follows its hub and has no channel |
| `RUNTIME_UPDATE_STABLE_URL` | the address of the stable pointer (default: the project's `stable.json`); for a mirror or a test |
| `RUNTIME_UPDATE_CHECK_URL` | the address of the latest-release check (default: the project's GitHub releases API); for a mirror or a test |
| `RUNTIME_CODEX_RESETS_URL` | the open sources of the news of [Codex resets](hub/machines-resources.md#the-news-of-codex-resets), comma-separated in the order they are asked (default `https://codex-resets.com/api/v1/status,https://gpt-resets.com/api/v1/status`); `off` asks nobody. Asked only while a page of a person with Codex is open, once in 30 minutes for everybody; the request carries nothing about you or the machine. A page of a hub asks its hub (`HUB_CODEX_RESETS_URL`) |
| `RUNTIME_WEB` | `on` serves the page in front of the previous runtime too, `off` never; unset: standalone only |
| `RUNTIME_WEB_DIR` | a built page (`web/dist`) to serve instead of the one compiled in (`-tags webui`); without either there is no page; its files go out gzipped to browsers that accept it; a page that carries its contract (`web-release.json`, `tools/web-compat.mjs`) is served only when this runtime answers every call it makes, else the compiled-in page is (the log names the missing calls) |
| `RUNTIME_WEB_FROM_HUB` | `on`: a machine with `RUNTIME_HUB_URL` takes the page its hub hands out (`/dl/web.json`, `/dl/web.tar.gz`, checked against the SHA-256 the hub names and against this runtime's routes) into `<data>/web-hub` every 5 minutes and serves it from its next start as `RUNTIME_WEB_DIR`; a new page restarts the runtime unless `RUNTIME_AUTO_UPDATE` is off. Off by default; `RUNTIME_WEB_DIR` set by hand wins |
Every page variable below is read the same way by `runtime web export <dir>`: it writes the page this runtime would serve
into `<dir>` (its files and `index.html` with the base and the settings filled in), so a proxy in front of the runtimes
can serve the same build while the machine behind it is down.

| Variable | Meaning |
| --- | --- |
| `RUNTIME_APP_NAME` | the product name the page shows in its titles and brand (default `harnessly`) |
| `RUNTIME_DESIGN_NAME` | the design tool's name in the page's texts: sidebar, pane, tab, hints (default `Designly`) |
| `RUNTIME_APP_MARK_URL` | the URL of the product mark the page shows in place of the harnessly one and gives the browser as the tab icon (default: the harnessly mark). The logo the organization sets in its hub (Settings, «Логотип») goes over it |
| `RUNTIME_LOCALE` | the API's language, and the page's until a person chooses another or, with this unset, their browser's: `en` (default) or `ru` |
| `RUNTIME_WEB_FEATURES` | optional parts of the page, comma separated: `chats` (plain chats through an OpenWebUI next to the runtime), `efficiency` (the team report), `vault` (the password safe), `design` (the design library tab of the old panel); none by default. Unknown names, including the retired `next-ui`, are ignored |
| `RUNTIME_WEB_COPY_FILE` | a JSON file of product copy the page uses instead of its defaults (welcome line, suggested first prompts) |
| `RUNTIME_PEOPLE` | `login=Name` pairs, comma separated: display names of the people of this installation (greeting, statistics, mentions) |
| `RUNTIME_PANE_HOSTS` | extra hosts whose pages the side pane's browser tab may open |
| `RUNTIME_DEFAULT_PINS` | pages every person finds pinned in the browser tab until they change their pins: comma separated `address` or `address=Name` (none by default) |
| `RUNTIME_HUB_LINK` | where the page's «Хаб» link leads, for a machine no hub carries (default: `RUNTIME_HUB_URL`). Only a link: unlike `RUNTIME_HUB_URL` it changes neither the sign-in nor the chat's terminal |
| `RUNTIME_HUB_URL` | the public address of the [hub](hub/machine.md) that carries this runtime (the installer sets it); the page gets it as `hubUrl`. It also closes the first-run password setup (the hub signs people in) and lets the machine agent open a login console at `<base>/console/<id>` |
| `RUNTIME_HUB_ANALYTICS` | `on` (with `RUNTIME_HUB_URL`; default off): the personal «Manage» screen takes its figures (spend by day and model, chats, MRs, KPI) from the hub's `/api/me/usage`, `/api/me/sessions` and `/api/me/kpis`, over the page's existing link to the hub (`hubUrl`, the person's hub session). The runtime builds and keeps no usage report: no collector, no `usage-v2.json`, and `<platform API>/stats` answers `503 hub-analytics`. When the hub does not answer, the screen says «data from the server is unavailable» and counts nothing locally. The machine agent keeps sending the facts the hub pulls (it reads the transcripts itself while no runtime keeps a facts file). The «Statistics» page reads the hub's `/api/me/stats` the same way (the runtime's report shape, built from the hub's calls and sessions); the blocks the hub holds no facts for (hours of the day, projects/folders, task keys, interrupts and refusals) say «No data in the hub» |
| `HARNESSLY_TELEMETRY`, `RUNTIME_TELEMETRY`, `DO_NOT_TRACK` | `off` (or `0`, `false`, `no`; `DO_NOT_TRACK=1`) turns off the anonymous error reports and heartbeat a release sends its makers, and the deployment's own reports above; the page's Settings → Privacy switch does the same per data directory ([Telemetry](self-host/telemetry.md)) |
| `HARNESSLY_TELEMETRY_URL`, `HARNESSLY_TELEMETRY_KEY` | a PostHog batch endpoint and project key the anonymous reports go to instead of the one linked into the release |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`, `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `RUNTIME_OTLP_*`, `RUNTIME_OTLP_LEVEL` | the journal's lines as OTLP/HTTP JSON logs to your collector; `RUNTIME_OTLP_LEVEL` `info`, `warn` (default) or `error` ([Logs and metrics](self-host/observability.md)) |
| `RUNTIME_METRICS_LISTEN` | `host:port` (or a port, on loopback) serving Prometheus metrics at `/metrics`, `harnessly_runtime_*`; unset: none |
| `RUNTIME_SPEED_POSTHOG_HOST`, `RUNTIME_SPEED_POSTHOG_KEY` | a PostHog project the page reports its own speed to (load, long tasks); unset: nothing is sent |

The runtime writes these into the page as `<meta name="hl-config">` when it serves `index.html`, together with the
service addresses below, the tracker and GitLab settings, `RUNTIME_LAYOUT_KEY` and `RUNTIME_LAUNCH_DEFAULTS_KEY`. No token
ever reaches the page.

### Boards and artifacts

The sibling services [boards](https://github.com/ly-solutions/boards) (whiteboards) and
[artifacts](https://github.com/ly-solutions/artifacts) (documents); see [integrations](integrations.md). With an address
set, every tab this runtime starts (Claude Code, Codex, a shell; resumed ones too) gets the service's variables in its
shell, and the page shows a board and a document pane. Tokens stay on the machine: the page asks the runtime for a
board sign-in hand-off and for a conversation's documents. In front of the previous runtime nothing changes until an
address is set, and only tabs this runtime starts get the variables.

| Variable | Meaning |
| --- | --- |
| `RUNTIME_BOARDS_URL` | the boards server's origin, e.g. `https://boards.example.com`; agents get it as `BOARDS_URL` |
| `RUNTIME_BOARDS_TOKEN` | an API token of the boards server (one of its `BOARDS_API_TOKENS`): the runtime mints sign-in hand-offs with it (`POST /b/api/handoff`); unset, the pane loads the board directly and boards signs people in its own way |
| `RUNTIME_BOARDS_AGENT_TOKEN` | the token agents get as `BOARDS_TOKEN` (default `RUNTIME_BOARDS_TOKEN`); give agents their own so it can be revoked alone |
| `RUNTIME_ARTIFACTS_URL` | the catalog's origin, e.g. `https://artifacts.example.com`; agents get it as `ARTIFACTS_URL` and the tab's id as `ARTIFACTS_SESSION` |
| `RUNTIME_ARTIFACTS_TOKEN` | the editor token agents publish with (`ARTIFACTS_TOKEN`) |
| `RUNTIME_ARTIFACTS_READ_TOKEN` | the viewer token the runtime lists a conversation's documents with (default `RUNTIME_ARTIFACTS_TOKEN`) |
| `RUNTIME_ARTIFACTS_SHARE_TOKEN` | a sharer token for the reader's public-link switch (default `RUNTIME_ARTIFACTS_TOKEN`) |
| `RUNTIME_ARTIFACTS_AUTHOR` | who agents publish as (`ARTIFACTS_AUTHOR`); default `<RUNTIME_OWNER_NAME> (agent)` when that is set |
| `RUNTIME_OWNER_NAME` | the person's display name, for board hand-offs and the default author; the hand-off's e-mail is the session's, else `RUNTIME_OWNER_EMAIL` |

#### Agent skills

A standalone runtime installs the [agent skills](integrations.md#agent-skills) for Claude Code and Codex when it starts:
the `harnessly` skill always, `boards` with `RUNTIME_BOARDS_URL`, `artifacts` with `RUNTIME_ARTIFACTS_URL`.

| Variable | Meaning |
| --- | --- |
| `RUNTIME_AGENT_SKILLS` | `off` (also `0`, `false`, `no`, `none`) installs nothing, loads no skills plugin into Claude and adds no `PATH` folder; anything else, or unset, installs them |
| `RUNTIME_HEAVY_LAUNCHERS` | `off` (also `0`, `false`, `no`, `none`) writes no launchers of heavy checks; anything else, or unset, puts `go`, `vitest`, `playwright`, `tsc`, `eslint`, `npx`, `npm` and `pnpm` into `RUNTIME_AGENT_BIN_DIR` (while the agent skills are on). A heavy call (`go build/test/vet/install`, `vitest`, `playwright test`, `tsc`, `eslint`, `npx` of those, `npm`/`pnpm` `test` and `run` of a `test`, `vitest`, `playwright`, `tsc`, `eslint`, `lint`, `build`, `check` or `typecheck` script, also `test:unit` and the like; watch modes take none) takes one of the machine's shared slots (1 up to 4 cores, 2 up to 16, one per 8 above), runs under `nice`/`ionice` with `GOMAXPROCS=2` and `-p=2`, waits up to 15 minutes for a slot and then exits with 75 and tells the agent to go on without the check. A file of the person's own under those names stays. The launchers read `HARNESSLY_HEAVY=off`, `HARNESSLY_HEAVY_SLOTS`, `HARNESSLY_HEAVY_WAIT` and `HARNESSLY_HEAVY_DIR` (default `/var/lib/harnessly-heavy` when it exists, else `/tmp/harnessly-heavy`); `harnessly heavy stats` counts the calls that ran, waited, were refused and ran remotely. With `HARNESSLY_HEAVY_REMOTE=<ssh destination>` a heavy `go test`, `go vet`, a `go build` whose result go drops (several `./` packages, a `...` pattern, `-o /dev/null`), a node check (`tsc --noEmit`, `vitest run`, `eslint` without `--fix`, `npx`/`npm exec`/`pnpm exec` of those, an `npm`/`pnpm` script made only of them joined by `&&`, `prettier --check` among them) or a node build (`tsc` that emits, `tsc -b`, `vite build`, `next build`, a script of them and checks such as `pnpm build`) runs on that machine: the git working tree is copied there with rsync (without `.git` and `node_modules`, under `HARNESSLY_HEAVY_REMOTE_ROOT`, default `~/.cache/harnessly-remote` plus the tree's path here), a node check's `node_modules` is installed there from the nearest `pnpm-lock.yaml` or `package-lock.json` (`pnpm install --frozen-lockfile` or `npm ci`, once per lockfile and `package.json`, one install at a time; a lockfile that failed is not tried again until it changes), the call runs over ssh (`BatchMode`, 5 s to connect) and its output and exit code come back, and after a node build the files it wrote are copied back into the tree (`rsync --update`: a file changed here meanwhile stays, nothing here is deleted; when the copy back fails the call exits non-zero); stopping it here stops it there. Calls that write files (`go test -c`, `-o`, profiles, `-fuzz`, `-args`, a test's own flag such as `-update`, `go vet -vettool`, `go build` of one package or with `-o`, `eslint --fix`, `vitest -u`, `--coverage` or `--browser`), `playwright`, watch modes, workspace runs (`-r`, `--filter`, `--prefix`) and scripts with pipes or `;` stay here, and when the copy or the connection fails the call runs here in a slot after one line saying why. A `harnessly` on the remote machine's PATH runs the call in that machine's own slots |
| `RUNTIME_AGENT_BIN_DIR` | where the `artifacts`, `boards` and `harnessly` launchers go (default `~/.local/bin`, which login shells put on the `PATH` when it exists) |
| `CODEX_HOME` | Codex's folder (default `~/.codex`); its user skills go to `$CODEX_HOME/skills/harnessly/` |

### GitHub

Issues and pull requests of GitHub (or GitHub Enterprise) for the page: an issue key `owner/repo#12` opens as a task
tab, issue and pull request links show as chips with their state.

| Variable | Meaning |
| --- | --- |
| `RUNTIME_GITHUB_TOKEN` | a token with read access to the repositories (public repositories work without one, rate limited) |
| `RUNTIME_GITHUB_HOST` | the web host, default `github.com`; for GitHub Enterprise its host (the API is then `https://<host>/api/v3`) |
| `RUNTIME_GITHUB_API` | the REST API root when it is elsewhere |
| `RUNTIME_GITHUB_REPOS` | repositories the page may read, `owner/repo` or `owner/*`, comma separated; empty allows any |

### Agent browser

The agent browser is the one browser of a chat: the agent drives it with its `chrome_*` tools, and the person sees it in
the right pane and opens sites in it too (an outside site typed into the pane's browser tab opens as a tab here; the
machine's dev servers and the team's own sites stay in the pane's proxied tab). It starts lazily with a
project-specific profile. Chrome runs with `--disable-blink-features=AutomationControlled`: the debugging pipe alone
would make it tell every page it is automated (`navigator.webdriver`), and Google's sign-in then refuses it.
Its detached `browser-host` process keeps Chrome alive across runtime restarts. Managed
profiles live in `<data>/agent-browser/profiles/<id>/chrome`; metadata and the bounded
`host.log` live beside that directory. Private sockets live in `<data>/agent-browser/run`,
with a private hashed directory under `/tmp` when the Unix socket path would be too long.
The runtime service must use `KillMode=process` to preserve the host on restart.

| Variable | Meaning |
| --- | --- |
| `RUNTIME_BROWSER` | `off` disables the agent browser; unset enables lazy startup |
| `RUNTIME_BROWSER_CDP` | external Chrome HTTP debugging address, e.g. `http://127.0.0.1:9333`; uses a WebSocket attached profile without launching or stopping processes; unset uses the private host pipe |
| `RUNTIME_BROWSER_CHROME` | optional Chrome executable; otherwise searches system Chrome/Chromium, macOS applications, then the pinned cache; downloads on first use. Snap is the last resort and must pass a private-pipe probe |
| `RUNTIME_BROWSER_DOWNLOAD` | `off` forbids automatic downloads; system browsers and the verified installed cache remain usable |
| `RUNTIME_BROWSER_CHROME_URL` | full archive URL for an internal mirror; the pinned SHA-256 is still mandatory |
| `RUNTIME_BROWSER_MODE` | `auto` (default), `xvfb`, or `headless`; auto uses a private Xvfb when available, otherwise `--headless=new`. Headless Chrome names itself `HeadlessChrome` to sites and Google's sign-in refuses it: keep Xvfb on the machine where people sign in to Google |
| `RUNTIME_BROWSER_CHROME_ARGS` | extra whitespace-separated Chrome arguments; managed agent profiles follow the Settings → Browser sandbox preference, and `--no-sandbox` here turns their sandbox off as well (the container image sets it) |
| `RUNTIME_BROWSER_IDLE` | idle shutdown as a Go duration; default `3m`, `0` or `off` keeps browsers running. A profile with no viewers or calls stops and restores its tabs on next use; the host keeps the session cookies across the stop, so sites stay signed in. A host left without a runtime (an update, a crash) closes itself after the same time |
| `RUNTIME_BROWSER_MAX_HOSTS` | managed agent browsers running at once, default `3`; one more closes the longest idle and is refused while all are busy; `0` is no bound |
| `RUNTIME_BROWSER_MAX_TABS` | tabs of one agent browser, default `8`; also its `--renderer-process-limit`; `0` is no bound |
| `RUNTIME_BROWSER_NICE` | priority of the agent browser's Chrome and Xvfb (`nice`), default `10` |
| `RUNTIME_BROWSER_DOWNLOAD_LIMIT` | largest download in bytes, default 100 MiB; files land in the profile's `downloads/` (never `~/Downloads`), which holds up to five times the limit; `0` or `off` refuses downloads |

The agent browser keeps no network rule of its own: Chrome goes out with its own network settings, and what it reaches
(private networks and every port of `localhost` included) is the deployment's network to decide. A proxy for it goes in
`RUNTIME_BROWSER_CHROME_ARGS` (Chrome's `--proxy-server` and `--proxy-bypass-list`).
A page opens only at `http(s)` or `about:blank`: `file:`, `chrome:`, `javascript:` and `data:` are refused for every
client of the host. After an update the runtime replaces hosts of the previous build (`Host.hello`); with
`RUNTIME_BROWSER=off` it closes the hosts already running.

Profiles and machine-local project/chat permissions are stored atomically in
`<data>/agent-browser/profiles.json` with mode `0600`. Each project gets its own managed profile on first use.
Chats without a project use the existing `common` directory. Sharing requires a person to grant access through
Settings → Browser, project settings, or a `chrome_request_profile` card. MCP and CLI share the same permission
checks; `chrome_profiles` and `chrome_use_profile` never enumerate other projects' profile names.

Settings → Browser can copy an existing Chrome user-data folder after its Chrome has stopped. Every import shows an explicit warning that cookies depending on a system key store may require signing in again;
managed profiles use
`--password-store=basic`. The sandbox switch is an explicit fallback for machines without a usable sandbox,
affects new managed launches, and never changes the externally owned browser of an attached profile.

### Browser preparation and diagnostics

The runtime pins Chrome for Testing 157.0.8103.38 for Linux and macOS on amd64/arm64. Archives install atomically
under `<data>/agent-browser/chrome/<version>/` after SHA-256 verification. Interrupted downloads restart from zero;
profiles and runtime processes share a download lock. Old versions are removed only after their browser hosts exit;
active hosts retain a shared lease on their Chrome resources.

The first request starts preparation. Panels use `Manager.ReadyFor(ctx, conv)` before `InstanceFor`: `preparing` includes
`progress` (0–100) and `hint`; retry in 20 seconds. The panel receives the same status until ready. Readiness `up` means
the executable passed its pipe/renderer probe; a profile still starts through `InstanceFor`. A failed preparation
reports `error` with a copyable `command`. After a system repair, `Ready` retries once 15 seconds have passed;
`Manager.Retry(ctx)` or the panel socket command `{t:"browser.retry"}` retries immediately. No runtime restart is
needed for system repairs. Changing the service environment still requires restarting the runtime.

Settings → machine checks includes `agent_browser`: executable, version, Xvfb/headless and sandbox. Opening checks
does not download Chrome. Missing Xvfb selects headless in `auto`; explicitly requesting `xvfb` requires it installed.
`--no-sandbox` is never silently added. See [deployment](deploy.md#browser-sandbox) for sandbox remedies.
