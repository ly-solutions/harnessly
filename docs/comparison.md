# harnessly and similar tools

This page compares **harnessly** with eight widely used AI-agent environments and orchestration tools, based on each
project's public documentation and repositories. A `?` means the project's public docs do not state the detail, and we
did not guess.

## When to pick harnessly — and when to pick something else

- **Pick harnessly** when you want a **self-hosted team workspace and hub** where real coding CLIs (**Claude Code**,
  **OpenAI Codex**, **Google Antigravity**, and plain shells) run on servers you control, stay alive when your laptop
  closes, and produce shared deliverables — code, diffs, MRs, clickable prototypes, slide decks, H.264 MP4 videos,
  published sites, scheduled digests, and custom apps — with team auth, roles, and spend/KPI visibility.
- **Pick Claude Code / Cowork / Claude Design** if you are all-in on Anthropic's hosted ecosystem, want zero
  self-hosting, and only need Anthropic models under a claude.ai subscription.
- **Pick Cursor** if you want an AI-native desktop code editor (VS Code fork) for interactive local pair programming on
  your laptop.
- **Pick Hermes Agent or OpenClaw** if you want a personal autonomous agent harness with self-improving Markdown skills
  and chat-gateway triggers (Telegram/Teams) rather than a team IDE/studio workspace.
- **Pick Paseo, T3 Code, Orca, or Happy** if you want a single-developer multi-worktree wrapper with polished native
  mobile apps and broader experimental CLI coverage (e.g. OpenCode, Pi, Copilot, Grok Build) without needing a team hub,
  visual studio, or org economics.

## Comparison table

| | harnessly | Claude Code / Cowork / Design | Cursor | Hermes Agent | OpenClaw | Paseo | T3 Code | Orca | Happy |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| **License** | AGPL-3.0-only (`@harnessly/app-sdk`: Apache-2.0) | Proprietary | Proprietary | MIT | Open source (MIT) | Apache-2.0 | MIT | MIT | MIT |
| **Primary model** | Team workspace, hub & visual studio on your machines | Hosted assistant, CLI, cowork & design suite | Local AI code editor (IDE) | Self-improving autonomous agent | File/Markdown-driven agent workspace | Local/remote multi-worktree CLI wrapper | Cross-platform CLI control plane | Multi-worktree agent IDE & fleet | Terminal-to-mobile encrypted CLI harness |
| **Where the agent runs** | Your Linux/macOS server or machine in `tmux` | Your machine (CLI / Remote Control) or Anthropic cloud | Your laptop (or SSH/WSL; Cloud Agents optional) | $5 VPS, local server, Modal/Daytona, or SaaS | Local or cloud node (`~/.openclaw/workspace`) | Your machine or server (daemon) | Your machine or server (`t3`) | Your machine; remote over SSH or `orca serve` (beta) | Your machine |
| **Supported agents / models** | Claude Code, OpenAI Codex, Google Antigravity (`agy` ACP), plain shells; BYOK/proxy (Anthropic, OpenAI, Google, Grok, Kimi, GLM, Ollama) | Anthropic Claude models only | Cursor models + BYOK inside IDE | Own agent harness; any OpenAI-compatible or local model | Own workspace runtime; configurable models | Claude Code, Codex, Copilot, OpenCode, Pi, Antigravity, Muse Code | Claude Code, Codex, Cursor, Grok Build, OpenCode, Antigravity, Pi, Muse Code | Any CLI agent (Claude Code, Codex, OpenCode, Pi, etc.) | Claude Code, Codex, Grok, Gemini (Antigravity), ACP agents |
| **Clients** | Web UI, native desktop (Tauri 2 & Electron), mobile PWA + web push, Obsidian, Raycast | Web (`claude.ai`), Claude Desktop, iOS & Android | Desktop IDE (macOS, Windows, Linux) | CLI, TUI, desktop app, Telegram & Teams gateways | CLI, local workspace, chat gateways | Desktop, iOS, Android, web, CLI | Desktop, iOS, Android, web (`app.t3.codes` & local) | Desktop, iOS & Android companion apps | Desktop, iOS, Android, web |
| **Self-hosted server / relay** | Yes: standalone runtime or full self-hosted Hub (Docker, systemd, Helm) | No (traffic & cloud sessions go through Anthropic) | No | Yes (self-hosted anywhere) | Yes (self-hosted local or cloud) | Yes (daemon; self-hosted relay: ?) | Yes (`t3 serve`; T3 Connect relay is hosted) | Yes (`orca serve` beta; Orca Relay self-host: ?) | Yes (open-source `happy-server` Docker relay; hosted default) |
| **Remote access** | Hub outbound tunnel (no open inbound ports); standalone via LAN/VPN/proxy | Outbound HTTPS through Anthropic | Local / SSH / Cloud Agents | Outbound chat gateways or SSH/web | Local / gateway | Relay, direct TCP, Tailscale, SSH | T3 Connect, LAN, Tailscale, SSH | Orca Relay, LAN, Tailscale, SSH | E2E-encrypted relay |
| **Multi-user & teams** | Hub: orgs, spaces, teams, roles, invites, passkey/GitHub/Yandex/OIDC; shared store | Team & Enterprise plans in Anthropic cloud | Team billing & admin in Cursor cloud | Personal-first | Multi-agent roles; personal/team setup varies | Single-user daemon documented | Guest links (beta); no org spaces documented | Multiple paired devices per server | Session invites; team server details: ? |
| **Diffs, files, dev browser & forges** | File editor, diffs, per-turn git checkpoints, in-browser terminal, dev-server browser + DevTools MCP, GitHub/GitLab MRs, Jira/YouTrack/Linear | Diff pane in git repo; browser in Cowork; MCP integrations | Full VS Code IDE, inline diffs, multi-file Composer | Shell & tool execution | Workspace files & scripts | Diffs, file editing, PRs, built-in browser, worktrees | Per-turn diffs, branch compare, worktrees, 6 forges | Diffs with line comments, worktrees, browser, GitHub & Linear | Conversation + diffs; terminal in original CLI |
| **Prototypes, decks & video** | Sinopia Studio: clickable prototypes with pinned comments, viewer replays & click maps, decks (PDF/PPTX/PNG/HTML), H.264 MP4 video render, published sites with rollback; works with machine off | Claude Design (prototypes & decks; no MP4 video render, no self-host) | No | No | No | No | No | No | No |
| **Apps, plugins & connectors** | `@harnessly/app-sdk` (Apache-2.0): pane tabs, chat cards, full screens, Day Feed / Inbox (Telegram, IMAP, CalDAV, RSS, Obsidian, Webhooks), Sinopia checks, OAuth MCP | Claude Code plugins & MCP | VS Code extensions & MCP | Self-written Markdown skills & MCP | Markdown skills & folders | TypeScript SDK & `paseo-plugin` | ? | `orca-plugins` marketplace | MCP & automations |
| **Routines, approvals & secrets** | Scheduled routines with cross-run memory, `harnessly ask approve` with Telegram buttons, Secrets Safe (zero tokens in chat), `agent-guard` hooks | In-app confirmations; no built-in secrets safe or Telegram approval bot | In-IDE confirmations | Cron/background tasks, persistent `MEMORY.md`, Telegram gateway | File-based memory & schedules | Phone/desktop step approval | Per-thread permission modes | Phone/desktop step approval | Phone approval & voice |
| **Team economics & KPI** | Hub analytics: org/team/personal spend (`list` vs `paid`), pooled subscriptions, KPIs, provider quota forecasts | Anthropic Admin billing | Cursor team usage | Local token logs | ? | ? | Personal usage totals across providers | ? | ? |
| **Vendor account required** | No (bring your own CLI subscriptions, API keys, or Ollama) | Yes (`claude.ai` Pro/Max/Team/Enterprise) | Yes (Cursor account) | No | No | No | Only for T3 Connect | Only for Orca Relay | Only for hosted relay |

## Honest caveats about harnessly

- **Runtime OS:** the machine runtime and agent sessions require Linux or macOS (`tmux` + POSIX shells). Windows users
  can use the web UI or the native Tauri 2 desktop app connected to a Linux/macOS machine or hub, not run the runtime
  natively on Windows.
- **Native mobile apps:** harnessly ships a mobile-ready PWA with install onboarding and web push notifications, plus a
  Tauri 2 crate that supports iOS/Android builds, rather than App Store / Play Store binaries today.
- **Maturity:** harnessly is in active `0.x` development; minor versions can change internal APIs.

## Project notes

- **Claude Code / Cowork / Claude Design** ([claude.com](https://claude.com)). Anthropic's first-party agentic suite:
  Claude Code for engineering (plus `claude remote-control` for up to 32 sessions bridged through Anthropic's servers),
  Cowork for knowledge-work folders and desktop sandboxes, and Claude Design for visual prototyping and slide decks.
  Deeply integrated, closed-source, and tied to Anthropic's cloud and subscription plans.
- **Cursor** ([cursor.com](https://cursor.com)). AI-first VS Code fork for interactive pair programming, codebase
  indexing, and multi-file editing. Different primary job from a server-side team agent hub; many engineers use Cursor
  locally alongside server-side agents.
- **Hermes Agent** ([NousResearch/hermes-agent](https://github.com/NousResearch/hermes-agent)). Open-source (MIT),
  model-agnostic autonomous agent designed to live on a server, keep persistent `MEMORY.md`/`USER.md`, synthesize its
  own reusable skills, and interact over CLI, desktop, Telegram, or Teams.
- **OpenClaw** ([openclaw.ai](https://openclaw.ai)). Modular file-driven agent workspace centered on human-readable
  Markdown directories (`~/.openclaw/workspace`) and isolated multi-role agent folders.
- **Paseo** ([getpaseo/paseo](https://github.com/getpaseo/paseo)). Apache-2.0 daemon with desktop, mobile, web, and CLI
  clients, parallel git worktrees, built-in browser, and TypeScript plugin SDK across seven coding CLIs.
- **T3 Code** ([pingdotgg/t3code](https://github.com/pingdotgg/t3code)). MIT control plane wrapping multiple coding CLIs
  with dedicated git worktrees per thread, per-turn diffs, six forge integrations, and T3 Connect remote access.
- **Orca** ([stablyai/orca](https://github.com/stablyai/orca)). MIT cross-platform desktop orchestrator running CLI
  agents in parallel git worktrees with line-level diff comments, built-in browser, plugin marketplace, and phone
  companion apps.
- **Happy** ([slopus/happy](https://github.com/slopus/happy)). MIT harness wrapping Claude, Codex, Grok, Gemini, and
  ACP agents with end-to-end encrypted relay sync (`happy-server`), voice support, and native mobile/desktop clients.

---

Checked on 2026-12-02 against each project's public README and documentation. Corrections and updates are welcome:
please open an issue.
