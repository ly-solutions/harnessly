<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/harnessly-wordmark-dark.svg">
    <img src="docs/brand/harnessly-wordmark-light.svg" alt="harnessly" width="420">
  </picture>
</p>

<p align="center">
  <strong>Team workspace and self-hosted hub for AI agents.</strong><br>
  Run <strong>Claude Code</strong>, <strong>OpenAI Codex</strong>, and <strong>Google Antigravity</strong> on your own servers —
  ship code, prototypes, presentations, videos, and apps in one window, keep agents working with the laptop closed,
  and share results with your team from anywhere.
</p>

<p align="center">
  <a href="https://github.com/ly-solutions/harnessly/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/ly-solutions/harnessly/ci.yml?branch=main&label=ci"></a>
  <a href="https://github.com/ly-solutions/harnessly/actions/workflows/lint.yml"><img alt="Lint" src="https://img.shields.io/github/actions/workflow/status/ly-solutions/harnessly/lint.yml?branch=main&label=lint"></a>
  <a href="https://pkg.go.dev/github.com/ly-solutions/harnessly"><img alt="Go Reference" src="https://pkg.go.dev/badge/github.com/ly-solutions/harnessly.svg"></a>
  <a href="https://goreportcard.com/report/github.com/ly-solutions/harnessly"><img alt="Go Report Card" src="https://goreportcard.com/badge/github.com/ly-solutions/harnessly"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/ly-solutions/harnessly"><img alt="OpenSSF Scorecard" src="https://api.scorecard.dev/projects/github.com/ly-solutions/harnessly/badge"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/ly-solutions/harnessly"></a>
  <a href="https://github.com/ly-solutions/harnessly/releases"><img alt="Release" src="https://img.shields.io/github/v/release/ly-solutions/harnessly?sort=semver"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/github/license/ly-solutions/harnessly"></a>
</p>

<p align="center">
  <a href="#why-harnessly">Why harnessly</a> ·
  <a href="#supported-agents-and-models">Agents</a> ·
  <a href="#team-hub-routines-and-economics">Team Hub</a> ·
  <a href="#sinopia-studio-prototypes-decks-and-videos">Sinopia Studio</a> ·
  <a href="#apps-plugins-and-connectors">Apps SDK</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="docs/comparison.md">Compared</a> ·
  <a href="docs/README.md">Docs</a>
</p>

<p align="center">
  <img src="https://raw.githubusercontent.com/ly-solutions/harnessly/assets/demo.gif" alt="Three coding agents work on one server; one asks a question and gets the answer from a phone; then the statistics page shows what they did and what it cost" width="960">
</p>

```sh
curl -fsSL https://raw.githubusercontent.com/ly-solutions/harnessly/main/install.sh | sh
```

One command for Linux and macOS: downloads the latest signed release, verifies checksums, installs `tmux` and `git` if
missing, and starts the runtime on <http://127.0.0.1:8022>. Open the page and pick your password.
[Docker, binaries & team hub](#quick-start) · [How harnessly compares](docs/comparison.md) · [Website](https://harnessly.ru)

---

## Why harnessly

Coding agents already write real code, build UI prototypes, and assemble decks — but their work is scattered across
local terminals, browser tabs, and personal chats. Close your laptop and the session stops; hand a task to a colleague
and the context is gone; ask what the team spent across models and subscriptions and nobody knows.

**harnessly** turns your own servers and workstations into a **shared workspace for people and AI agents**:

```mermaid
flowchart LR
    clients["Web · Desktop (Tauri) · Phone PWA · Telegram · Voice"] --> hub["Team Hub (optional)<br/>Auth · Orgs · Store · Routines · Economics"]
    hub -->|"outbound tunnel (no open ports)"| rt["Machine Runtime (Go static binary)"]
    clients -.->|"standalone mode"| rt
    rt --> agents["Claude Code · OpenAI Codex · Google Antigravity · Shell (tmux)"]
    rt --> studio["Sinopia Studio<br/>Prototypes · Sites · Decks · MP4 Videos"]
    rt --> apps["Apps & Connectors<br/>@harnessly/app-sdk · Safe · MCP · Boards · Docs"]
```

| Pillar | What you get |
| --- | --- |
| **Real CLI agents, zero lock-in** | Runs real **Claude Code**, **OpenAI Codex**, **Google Antigravity** (`agy` ACP), and plain shells in `tmux` on your own machines with your subscriptions, API keys, local models, or org proxy. |
| **One window per task** | Conversation timeline, turn git checkpoints, prompt queue, and a right pane with terminal, file editor, diffs, dev-server browser (with DevTools MCP), GitHub/GitLab MRs, boards, and docs. |
| **Built for teams, not just solo laptops** | Optional self-hosted **Hub** with orgs, spaces, roles, OIDC/passkeys, outbound machine tunnels, agent-to-agent handoff, scheduled **Routines**, Telegram approvals, and team cost/KPI analytics. |
| **Sinopia Studio** | Interactive prototypes with pinned guest comments, session replays and click maps, slide decks (PDF, PPTX, PNG, offline HTML), **H.264 MP4 video rendering**, and static site publishing with rollback — still viewable when the author's machine is off. |
| **Extensible without forking** | Build apps and plugins on **`@harnessly/app-sdk`** (**Apache-2.0** — your apps are not bound by AGPL): right-pane tabs, chat cards, full screens, Day Feed / Inbox, and Sinopia checks. |
| **Self-hosted & verifiable** | Small static Go binaries (no cgo), signed releases with Sigstore/cosign provenance, Secrets Safe (no tokens in chat), and `agent-guard` safety hooks. |

---

## Supported agents and models

- **Claude Code** — full CLI in tmux with hooks, status line, transcript timeline, turn git checkpoints, automatic idle
  stop/resume, and browser link login.
- **OpenAI Codex** — full CLI with multi-account `CODEX_HOME` profiles, device-code / app-server login, and shared team
  connections.
- **Google Antigravity** — native ACP bridge (`harnessly antigravity-acp`) over the official `agy` CLI with Gemini
  models, thinking effort levels, live permissions, subagents, and transcript sync.
- **Plain shells & any CLI** — standard terminal tabs on the runtime's own tmux server for scripts, runners, and any
  other command-line tool.
- **Bring your own subscriptions, keys & proxies** — Anthropic, OpenAI, Google, Grok, Kimi, GLM, local Ollama, or your
  company's OpenAI/Anthropic-compatible proxy via [model profiles](docs/model-profiles.md), with zero token markup.

---

## Workspace and right pane

- **Live agent state** (`busy`, `needs-input`, `ready-for-review`, …) derived from hooks, status lines, transcripts,
  screens, and process trees, pushed to every connected client.
- **Conversation timeline** over transcripts: turns, tool calls, plans, approval prompts, subagents, token and cost
  economics, and per-turn git checkpoints. Send follow-ups into a per-tab queue or steer immediately.
- **Agent-to-agent handoff** — agents start, brief, and read peers in neighboring tabs using the `harnessly` CLI
  (`harnessly tab ...`, `harnessly peers`).
- **Right pane tools** — terminal, file editor, changed files and diffs, dev-server browser proxy (with DevTools
  console/network/DOM inspection exposed to agents via MCP), GitHub and GitLab MRs, documents, boards, subagents, and
  session economics. Agents can open any pane tab for you via `harnessly open`.

---

## Team hub, routines, and economics

Run harnessly standalone on one box, or add the **self-hosted Hub** so a whole team shares one address:

- **Organizations, spaces & access** — accounts, teams, invites (`HUB_SIGNUP=invite`), sign-in via email code, passkey,
  GitHub, Yandex ID, or any OIDC provider.
- **Outbound machine tunnels** — connect any server or workstation with one command (`curl ... | sh -s -- --token ...`);
  machines dial out, so they need **no open inbound ports**. Serve machines on `<id>.<machines-domain>` or `/m/<id>/`.
- **Routines & automations** — ask in plain language (*"every Monday send release analytics"*, *"watch deploys and alert
  me on failure"*); the hub schedules runs on your machine, preserves cross-run memory, runs deterministic checks, and
  delivers reports and artifacts ([docs/hub/routines.md](docs/hub/routines.md),
  [docs/hub/automations.md](docs/hub/automations.md)).
- **Team economics & KPI** — organization, team, and personal spend across API keys and pooled subscriptions (`list` vs
  reconciled `paid` cost), provider quota forecasts, and session KPIs ([docs/hub/analytics.md](docs/hub/analytics.md)).
- **Ask a human (Telegram & web)** — agents request decisions or explicit approvals with interactive buttons and wait
  for the answer:
  ```sh
  harnessly ask people                                  # who may be tagged, who may approve
  harnessly ask --to NAME --option A --option B QUESTION...
  harnessly ask approve --to NAME --link URL WHAT...
  ```
- **Works when your machine is off** — the hub's content-addressed store and render worker serve shared Sinopia
  projects, published sites, decks, and videos 24/7, and queue agent comments until the machine comes back
  ([docs/hub/sinopia-machine-off.md](docs/hub/sinopia-machine-off.md)).

---

## Sinopia Studio: prototypes, decks, and videos

Sinopia is the visual studio built directly into harnessly. Every project is a plain folder on disk with revision
history, synced to the hub store when connected:

- **Interactive prototypes & sites** — agents design screens and offer clickable variants. Share a guest link so
  stakeholders can pin comments directly on the UI; every comment routes back to the agent's chat.
- **Viewer recordings & click maps** — watch session replays and click heatmaps of shared prototypes to see where users
  hesitated or clicked.
- **Presentations (decks)** — generate slide decks from a brief or outline with speaker notes, presentation recording,
  and one-click export to **PDF, PowerPoint (PPTX), PNG, and standalone offline HTML**.
- **Video studio (H.264 MP4)** — script, animate, voice over, and render MP4 clips using the built-in **Render Kit**
  (pinned headless Chromium + `ffmpeg`, verified with `harnessly doctor render`) and the optional hub
  [render worker](docs/hub/render-worker.md).
- **Published static sites** — publish any folder or Sinopia project to its own address with content-addressed immutable
  versions and instant rollback (`harnessly site rollback`, [docs/hub/sites.md](docs/hub/sites.md)).

Works out of the box on the built-in engine; optional vendor engine support is documented in
[docs/design-engine.md](docs/design-engine.md), [docs/design-pages.md](docs/design-pages.md), and
[docs/render-kit.md](docs/render-kit.md).

---

## Apps, plugins, and connectors

Extend harnessly without forking it. An **app** is an agent plugin plus one manifest (`harnessly/app.json`); a
**plugin** is an app without views.

- **UI targets** — a right-pane tab, a card inside the chat, a full standalone screen, a Home Day Feed / Inbox, or a
  check / custom document type inside Sinopia.
- **Sandboxed security** — every view runs in an isolated iframe on its own origin with manifest-declared permissions,
  trust tiers (`declarative`, `sandboxed`, `trusted`), secrets injected only from the safe, and release channels
  (`dev`, `beta`, `stable`) gated by evals.
- **Apache-2.0 App SDK** — `@harnessly/app-sdk` is Apache-2.0, so apps you build stay yours and are not bound by AGPL.
- **Connections & Day Feed** — connect Jira, Confluence, YouTrack, Linear, GitLab, GitHub, and wikis by pasting a link
  (`harnessly issues`, `harnessly pages`), add remote OAuth MCP servers in Settings, and plug in **connectors**
  (Telegram, IMAP, CalDAV, RSS, Obsidian, Webhooks, local folders) to power an automated daily inbox
  ([docs/connections.md](docs/connections.md), [docs/connectors.md](docs/connectors.md),
  [docs/mcp-connections.md](docs/mcp-connections.md)).
- **The safe & `agent-guard`** — tokens and passwords stay in [the safe](docs/safe.md) (never printed into chats,
  masked in command output); [`agent-guard`](https://github.com/ly-solutions/agent-guard) hooks inspect and safely
  rewrite or block risky shell commands before execution.

```sh
harnessly app new acme.cashback --template pane-chat   # scaffold from a template
harnessly app dev ./cashback                           # load the folder live while developing
harnessly app validate ./cashback --strict             # validate manifest, schema, and permissions
harnessly app publish ./cashback --channel beta        # publish to beta; evals gate stable
harnessly app docs                                     # full guide built into the binary
```

Start with [the app developer guide](docs/build-apps/README.md) ([in Russian](docs/ru/build-apps/README.md)) and
[the apps reference](docs/apps.md), or copy one of the five complete examples in [docs/apps](docs/apps):

| Example | What it demonstrates |
| --- | --- |
| [mr-review](docs/apps/mr-review) | Plugin-only: reviews a merge request in chat, reads the diff, edits and pushes nothing |
| [cashback](docs/apps/cashback) | Right-pane view + interactive card on a Sinopia site: person picks, agent sees the choice |
| [standup](docs/apps/standup) | End-to-end [worked example](docs/build-apps/08-worked-example.md): agent collects updates, view edits them, local backend stores them |
| [deck-lint](docs/apps/deck-lint) | Sinopia presentation check: flags overcrowded slides and blocks sharing until fixed |
| [moodboard](docs/apps/moodboard) | Brand-new Sinopia document type built entirely on the App SDK, with schema and migrations |

---

## Clients and voice

- **Web UI & mobile PWA** — responsive interface compiled right into the Go runtime binary, with mobile install
  onboarding and web push notifications when a turn finishes or needs input.
- **Native desktop app** — lightweight Rust/[Tauri 2](native/README.md) desktop app for macOS, Windows, and Linux
  (fast startup, system webview, multi-window, deep links `harnessly://open/...`, local or remote hub), alongside the
  [Electron shell](desktop/README.md).
- **Obsidian & Raycast** — companion clients in [`clients/obsidian`](clients/obsidian) and
  [`clients/raycast`](clients/raycast).
- **Local voice dictation & voice assistant** — built-in on-machine [whisper.cpp](https://github.com/ggml-org/whisper.cpp)
  speech-to-text (nothing sent to an external service; disable with `RUNTIME_VOICE_ENGINE=off`, see
  [docs/voice.md](docs/voice.md)), synced voice takes in the hub, and an assistant that reads chats and memory to answer
  questions directly.

---

## Quick start

### One command (Linux & macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/ly-solutions/harnessly/main/install.sh | sh
```

Installs the latest signed release into `~/.local/bin`, verifies `checksums.txt` (and Sigstore signature when `cosign`
is installed), ensures `tmux` and `git` are present, and starts a systemd user service (Linux) or launchd agent (macOS)
on `127.0.0.1:8022`. Run again to update; `--help` lists options (`--version`, `--port`, `--no-service`, `--uninstall`).
Details: [docs/deploy.md](docs/deploy.md#quick-start-with-the-installer).

### Docker

```sh
docker run -d --name harnessly -p 127.0.0.1:8022:8022 -v harnessly-home:/home/agent ghcr.io/ly-solutions/harnessly:with-agents
docker logs harnessly | grep -i password
```

Open <http://127.0.0.1:8022>, sign in with the printed `Initial password`, and choose your own. The `:with-agents` tag
includes Claude Code and Codex; use `:latest` (or pinned `:X.Y.Z` in production) for the runtime without agent CLIs.
Images are built for `linux/amd64` and `linux/arm64`.

### Self-hosted team hub

```sh
git clone https://github.com/ly-solutions/harnessly && cd harnessly
docker compose -f compose.hub.yaml up -d --build      # hub + one machine at http://hub.localhost:8040
```

Only `HUB_PUBLIC_URL` is required. Without SMTP configured, the sign-in code is printed to the hub log (`DEV`). Connect
additional machines with the installer served by your hub:

```sh
curl -fsSL https://hub.example.com/install | sudo sh -s -- --token <code> --profile dir
```

Profiles: `dir`, `container`, `full`. Production deployment with Caddy TLS, systemd, Helm, and subdomain mode:
[docs/hub/deploy.md](docs/hub/deploy.md) · [docs/hub/machine.md](docs/hub/machine.md).

### Release binary or from source

<details>
<summary>Manual release binary download</summary>

Needs `tmux` and `git`. Each [release](https://github.com/ly-solutions/harnessly/releases) ships
`harnessly_<version>_<os>_<arch>.tar.gz` (`linux`/`darwin`, `amd64`/`arm64`) with `runtime`, `agent`, and `harnessly`:

```sh
VERSION=$(curl -fsSL https://api.github.com/repos/ly-solutions/harnessly/releases/latest | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
OS=linux ARCH=amd64
BASE=https://github.com/ly-solutions/harnessly/releases/download/v$VERSION
ARCHIVE=harnessly_${VERSION}_${OS}_${ARCH}.tar.gz
curl -fsSLO "$BASE/$ARCHIVE" -O "$BASE/checksums.txt" -O "$BASE/checksums.txt.sigstore.json"
tar xzf "$ARCHIVE"
RUNTIME_GATE_LISTEN=127.0.0.1:8022 RUNTIME_GATE_UPSTREAM= RUNTIME_APP_BASE_PATH=/ ./runtime
```

Read [the first visit](docs/deploy.md#the-first-visit) before listening beyond `127.0.0.1`.

</details>

<details>
<summary>Build from source</summary>

Needs Go (version in [`go.mod`](go.mod)), Node.js 22 with `pnpm`, `tmux`, and `git`:

```sh
git clone https://github.com/ly-solutions/harnessly.git && cd harnessly
make run        # builds web/ and the Go runtime with embedded UI on http://127.0.0.1:8022
```

`docker compose up -d --build` starts the full stack with boards and documents. To install agent CLIs manually:
`npm install -g @anthropic-ai/claude-code`, `npm install -g @openai/codex`, or install Google Antigravity (`agy`).
See [what the agents need](docs/deploy.md#what-the-agents-need).

</details>

---

## How harnessly compares

| | harnessly | Claude Code / Cowork / Design | Cursor | Hermes Agent / OpenClaw | Paseo / T3 Code / Orca / Happy |
| --- | --- | --- | --- | --- | --- |
| **License & self-host** | AGPL-3.0 (App SDK: Apache-2.0); self-hosted runtime & hub | Proprietary, Anthropic cloud | Proprietary local IDE | MIT / OSS; self-hosted agent | Apache-2.0 / MIT; local daemon |
| **Agents** | Claude Code, Codex, Antigravity, any shell | Anthropic models only | IDE agent (Cursor / BYOK) | Own autonomous agent (BYOM) | Multi-CLI wrappers (worktrees) |
| **Team hub & roles** | Orgs, spaces, roles, OIDC, outbound tunnels | Cloud Team/Enterprise | Cloud team billing | Personal / gateway-first | Single-user focus |
| **Prototypes, decks, video** | Sinopia Studio: prototypes, sites, PDF/PPTX, H.264 MP4 | Claude Design (no video / self-host) | — | — | — |
| **Apps SDK & connectors** | `@harnessly/app-sdk` (Apache-2.0), Day Feed, Safe, MCP | Plugins & MCP | VS Code extensions & MCP | Markdown skills / gateways | Plugins (Paseo/Orca), MCP |
| **Team economics & routines** | Org spend/KPI, scheduled routines, Telegram approvals | Org billing | Subscription limits | Cron / memory / Telegram | Personal totals (T3 Code) |

Pick **Cursor** when you want an interactive AI code editor on your laptop. Pick **Hermes** or **OpenClaw** when you
want a personal autonomous agent in Telegram or Markdown folders. Pick **Paseo / T3 Code / Orca / Happy** for a
single-developer multi-worktree wrapper. Pick **harnessly** when you want a **self-hosted team workspace and hub** for
real CLI agents plus prototypes, decks, videos, routines, and apps.

Full side-by-side matrix with sources and caveats: **[docs/comparison.md](docs/comparison.md)**.

---

## Releases and verification

Every pushed `vX.Y.Z` tag runs [`.github/workflows/release.yml`](.github/workflows/release.yml) with keyless GitHub OIDC
signing (no long-lived signing keys):

- GoReleaser publishes `linux`/`darwin` (`amd64`/`arm64`) archives, `checksums.txt`, Sigstore bundle
  `checksums.txt.sigstore.json`, and build provenance attestations.
- Multi-arch Docker images (`ghcr.io/ly-solutions/harnessly:latest` and `:with-agents`) are signed keyless with `cosign`
  and attested.

<details>
<summary>Verify archive or container image with cosign and gh</summary>

```sh
# Archive
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/ly-solutions/harnessly/.github/workflows/release.yml@refs/tags/v$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
grep " $ARCHIVE\$" checksums.txt | sha256sum -c -
gh attestation verify "$ARCHIVE" --repo ly-solutions/harnessly

# Container image
cosign verify ghcr.io/ly-solutions/harnessly:latest \
  --certificate-identity-regexp '^https://github.com/ly-solutions/harnessly/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/ly-solutions/harnessly:latest --repo ly-solutions/harnessly
```

</details>

---

## Documentation

The built-in **/help** page of every harnessly install serves the same documentation (and agents read it with
`harnessly docs`). Full index: **[docs/README.md](docs/README.md)**.

- **Start**: [Getting started](docs/getting-started.md) · [First steps guide](docs/start/README.md) ([RU](docs/ru/start/README.md)) · [Compared](docs/comparison.md)
- **Self-hosting & Hub**: [Deploy](docs/deploy.md) · [Configuration](docs/configuration.md) · [Self-host overview](docs/self-host/README.md) · [Hub deploy](docs/hub/deploy.md) · [Connecting machines](docs/hub/machine.md) · [Routines](docs/hub/routines.md) · [Team analytics](docs/hub/analytics.md)
- **Sinopia Studio**: [Board engine](docs/design-engine.md) · [Design pages](docs/design-pages.md) · [Render kit (PDF/PPTX/MP4)](docs/render-kit.md) · [Guest links](docs/design-sharing.md) · [Published sites](docs/hub/sites.md) · [Works with machine off](docs/hub/sinopia-machine-off.md)
- **Apps, Security & Connections**: [Build apps & plugins](docs/build-apps/README.md) ([RU](docs/ru/build-apps/README.md)) · [Apps reference](docs/apps.md) · [The safe](docs/safe.md) · [Connections](docs/connections.md) · [Connectors & Inbox](docs/connectors.md) · [MCP servers](docs/mcp-connections.md) · [Model profiles](docs/model-profiles.md) · [Voice](docs/voice.md)
- **Clients & Internals**: [Native desktop (Tauri 2)](native/README.md) · [Electron desktop](desktop/README.md) · [Architecture](docs/architecture.md) · [Hub architecture](docs/hub/architecture.md) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

harnessly is under active `0.x` development; minor versions may change internal APIs.

## License

[GNU Affero General Public License v3.0](LICENSE) (`AGPL-3.0-only`). If you run a modified harnessly as a network
service, the AGPL asks you to offer its source to the people who use it. Commercial licenses are available from
[Ly Solutions](https://github.com/ly-solutions).

The app SDK **`@harnessly/app-sdk`** stays **Apache-2.0**, so apps and plugins built on it are not bound by the AGPL.
Releases published prior to the license change remain Apache-2.0. Third-party notices:
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
