# Documentation

Every guide here is also compiled into harnessly: open **/help** in any install to browse by section, or let agents
search and read it with `harnessly docs`. Sections are folders with a `section.json` ([Getting started](start/README.md),
[For agents](agents/README.md), [Architecture](inside/README.md), [Self-hosting](self-host/README.md), and
[Apps and plugins](build-apps/README.md)); teams can add their own pages without rebuilding
([your own documentation](self-host/own-docs.md)). UI screenshots are captured from the real interface by
`web/e2e/docs-shots.spec.ts`.

## Start here

| Page | What it covers |
| --- | --- |
| [First steps](start/README.md) ([RU](ru/start/README.md)) | What harnessly is, your first chat, the right pane, settings, and built-in docs |
| [Getting started](getting-started.md) | Build from source, run standalone, open agent tabs, connect the machine agent |
| [Compared](comparison.md) | harnessly next to Claude Code/Cowork/Design, Cursor, Hermes Agent, OpenClaw, Paseo, T3 Code, Orca, and Happy |
| [Capabilities](capabilities.md) | `GET /api/capabilities` and how the UI discovers what a runtime or hub serves |

## Team hub, routines, and analytics

| Page | What it covers |
| --- | --- |
| [Hub deploy](hub/deploy.md) | Running a team hub with Docker Compose, Caddy TLS, systemd, or Helm |
| [Installation document](hub/installation.md) ([RU](ru/hub/installation.md)) | Your own defaults for flags, switches and machines in one file kept in git, checked and explained |
| [Connecting machines](hub/machine.md) | Outbound machine tunnels (no open inbound ports), profiles (`dir`, `container`, `full`) |
| [Organizations & access](hub/orgs.md) | Orgs, spaces, teams, roles, invitations, and sign-in providers |
| [Routines](hub/routines.md) & [Automations](hub/automations.md) | Recurring agent tasks with cross-run memory, deterministic checks, and event-driven triggers |
| [Analytics & economics](hub/analytics.md) & [Usage](hub/usage.md) | Org/team spend (`list` vs `paid`), subscriptions, KPIs, and provider limits |
| [Environment & catalog](hub/environment.md) | Shared team skills, apps, MCP servers, and rollout presets |
| [Hub architecture](hub/architecture.md) & [API contract](hub/api.md) | Hub internals, event bus, store replication, and client/agent contracts |

## Sinopia Studio: prototypes, sites, decks, and video

| Page | What it covers |
| --- | --- |
| [Board engine](design-engine.md) | Built-in engine, optional vendor engine, Chromium and ffmpeg setup |
| [Design pages](design-pages.md) | Page model (`meta/`), design commands, and migrations |
| [Render kit](render-kit.md) | Pinned headless Chromium + ffmpeg for PDF, PPTX, PNG, and H.264 MP4 video; `harnessly doctor render` |
| [Guest links](design-sharing.md) | Sharing prototypes safely and verifying containment with `harnessly doctor share` |
| [Published sites](hub/sites.md) | Content-addressed static site hosting with immutable versions and rollback |
| [Sinopia with the machine off](hub/sinopia-machine-off.md) & [Render worker](hub/render-worker.md) | Hub store serving boards, covers, decks, videos, and queued comments 24/7 |

## Apps, plugins, security, and connections

| Page | What it covers |
| --- | --- |
| [Build apps and plugins](build-apps/README.md) ([RU](ru/build-apps/README.md)) | Step-by-step guide from an empty folder to a published app on `@harnessly/app-sdk` (Apache-2.0) |
| [Apps reference](apps.md) | Every `harnessly/app.json` field, SDK call, permission, and trust tier |
| [Example apps](apps) | Complete packages: `mr-review`, `cashback`, `standup`, `deck-lint`, `moodboard` |
| [Day feed & Inbox](apps/day-feed.md) & [Connectors](connectors.md) | Telegram, IMAP, CalDAV, RSS, Obsidian, Webhooks, and local folder rules |
| [The safe](safe.md) & [Hub vault](hub/vault.md) | Secrets for agents without leaking tokens into chats or logs |
| [Connections](connections.md) & [MCP servers](mcp-connections.md) | Jira, Confluence, YouTrack, Linear, GitLab, GitHub by link; remote OAuth MCP proxy |
| [Model profiles](model-profiles.md) | Custom providers, reasoning effort levels, pricing, and corporate LLM proxies |
| [Documents](apps/documents.md), [Boards](apps/boards.md) & [Integrations](integrations.md) | Optional team documents catalog and Excalidraw boards beside every chat |

## Clients, voice, and self-hosting

| Page | What it covers |
| --- | --- |
| [Deploy](deploy.md) | One-command installer, release verification, Docker, Compose, systemd, Helm, Argo CD |
| [Self-hosting overview](self-host/README.md) ([RU](ru/self-host/README.md)) | Choosing standalone vs team hub vs Kubernetes, update channels, observability, telemetry |
| [Configuration](configuration.md) | Every `RUNTIME_*` and `AGENT_*` environment variable |
| [Voice input](voice.md) & [Voice takes](hub/voice-takes.md) | Built-in local `whisper.cpp` dictation and hub recording sync |
| [Native desktop (Tauri 2)](../native/README.md) | The desktop app for macOS, Windows, and Linux |

## Internals & reference

| Page | What it covers |
| --- | --- |
| [For agents](agents/README.md) ([RU](ru/agents/README.md)) | Agent orchestration, design kits, and how agents read docs |
| [Agent CLIs](inside/harnesses.md) ([RU](ru/inside/harnesses.md)) | What Claude Code, Codex and Antigravity can do in a chat, and what is not possible and why |
| [Architecture](architecture.md) | Runtime gate, Go core, tmux management, machine agent, repository layout |
| [Slices](slices.md) & [Pane opening](pane-opening.md) | Route slices and how `harnessly open` drives the right pane |
| [Agent evals](agent-evals.md) | Gating app releases and agent behaviors with automated evals |
| [Live session](live-session.md) | How a chat's goal is done on the person's computer, and its end-to-end test |

Brand assets (wordmarks, avatar, and GitHub social preview) live in [brand/](brand).
