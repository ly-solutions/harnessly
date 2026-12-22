# When the right pane opens by itself

The right pane shows what the agent works on, but it is the person's space: it comes out only when someone asked for
it. An address the agent writes in its answer is a chip in the text, not an opening.

## Rules

- The pane comes out by itself only for the agent's explicit `open` (`harnessly open …`, or the deployment's name of
  the command) and for what the person clicks.
- An address in the text of an answer becomes a chip; the pane stays as it is.
- Each address opens once: the agent's second `open` of the same tab and target within 10 minutes is answered
  «already opened» and asks nothing of the page.
- The tab the person is in is never taken away: while they are busy in a tab of the open pane, a new one goes behind it
  with a dot.
- Beside another screen (a design open full screen, an app's space such as the boards or the documents) the person is
  busy with that screen: while the pane is shut there, the agent's `open` and `open show` neither bring it out nor
  change its front tab. The tab waits behind with a dot until the person opens the pane. A click of the person (a chip,
  a card, a view's button) opens it as everywhere.
- On a phone the pane is a sheet over the chat and never comes out by itself; the tabs wait under its button.

## Triggers

| Trigger | Where it is decided | What happens |
|---|---|---|
| The agent's `open <tab> <target>` / `open show` | `internal/coreapi/layoutapi` `cliPanel`, applied by `web/app/next/bindings/right-pane.tsx` | On a chat's page: its tab in front, the pane comes out (not on a phone) |
| The same beside a design or an app's space, the pane shut | `requestsOf` in `web/app/next/features/pane/intents.ts` | Its tab behind with a dot; the pane stays shut |
| The same `open` again within 10 minutes | `paneauto.Repeated` | Nothing; the agent is told it was already opened. A quiet tab of a design or a document is no such `open`: the first `open` of it brings that tab forward |
| The agent's `open` of a word that is no address | `internal/coreapi/layoutapi` `cliPanel` (`name`) | The file of that path, or the document published from this machine under that slug; anything else is refused at once, and no tab is kept. The runtime looks, not the command, which may see other files (the apps' wall, another host) |
| A design file the agent writes | `internal/paneauto` `Detect` (auto) | Its tab behind with a dot; the pane does not come out |
| A document or board the agent publishes (`harnessly docs publish`, `artifact publish`, `board create`) | `internal/paneauto` `Detect` (auto) | Its tab behind with a dot; the pane does not come out |
| The same document published again | `internal/paneauto` (auto, reload) | The tab that shows it reloads; nothing opens |
| The agent's browser tool (`chrome_*`) | `internal/paneauto` `Detect` (auto) | Nothing by default; with «Браузер агента» on, the agent's browser tab behind with a dot |
| The agent's `open` of a stand or a dev server (the `browser` tab) | `planIntents` in `web/app/next/features/pane/intents.ts` | Nothing by default: its card in the chat opens it on a click; with «Браузер агента» on, as any `open` |
| A file the agent hands over (`deliver`, `deliver_file`) | `paneauto.OpenOnce` (auto) | Its tab behind with a dot; a card in the chat opens it |
| An address in the agent's answer (document, board, stand, dev server, MR, task) | `web/app/next/features/chat` chips and cards | A chip or a card; the pane opens on its click |
| A dev server the agent starts, a stand it deploys | — | Nothing by itself: the agent runs `open` or names it as a chip |
| The person's click on a chip, a card, a view's button | `right-pane.tsx` `openRef`, `applyRequests(…, asked)` | Its tab in front, the pane comes out |

The quiet tabs are rationed: within ten minutes the runtime's own opens are three at most, the newest first
(`web/app/next/features/pane/intents.ts`, `AUTO_PER_WINDOW`); the rest stay cards in the chat. A turn that made many
things asks the agent to `open` one of them, or none: tasks, merge requests and screenshots are cards, never tabs.

The person can turn off even the quiet tabs, or some kinds of them: Settings → General → «Open what the agent works on»
and, under it, the design it draws, documents and boards, the agent's browser, files it hands over (one synced key,
`hl:pane-auto-open`: `0` off, absent the defaults (all on but the agent's browser), a JSON record of the kinds otherwise).

## A report left in a file

A text for the person belongs in a document, which has an address, comments and a place in «Документы»; a .md opened by
its path is seen on this machine only. When the agent opens a .md or .html by its path alone, the file opens as asked, and
the answer has one more line for the agent: how to publish it (`cmd/runtime/doc_hint.go`). The line is given only where a
document can be published through the hub, and only for a file outside a repository, or one git does not track that is no README, changelog or
instruction and not in the project's `docs/` or build folders. `harnessly open files <path>` names the file itself and
gets no line. Nothing is published by itself.

## Kinds of addresses

One set of rules (`internal/panel` `Targets.Classify`) tells every address, for the agent's `open`, for the chips the
person clicks and for the runtime's own opening. The chat's cards for documents and boards use the same patterns
(`web/app/next/features/chat/link-card.tsx`), and so do the cards of what a turn made (`internal/outputs`).

| Kind | Exact pattern | Opens in |
|---|---|---|
| Document | `https://<hub>/agents/docs/<slug>` of the machine's own hub, `https://<docs host>/a/<slug>` or `https://<platform host><reader path><slug>` (`/agents/docs/<slug>`) | the documents tab |
| Board | `https://<boards host>/b/<slug>` (`?k=<key>` keeps the board's own frame) | the documents tab |
| Stand | `https://<one label><stand domain>/…` (`stand-1.preview.example.org`), no port; `ai-…` and `auth` are not stands | the browser |
| Dev server | `http(s)://localhost:<port>`, `127.0.0.1`, `0.0.0.0`, `[::1]`, a bare port | the browser |
| Merge request, commit | `https://<GitLab host>/<project>/-/merge_requests/<n>`, `/-/commit/<sha>`; GitHub pull requests, commits and issues | the GitLab tab |
| Task | a tracker key (`PROJ-12`) or `https://<tracker host>/issue/<key>` | the task tab |

The hub names its reader to the machine by itself ([Documents and boards](hub/docs.md#the-address-of-a-document)), so a
document opens with no address of a documents service set on the machine. No other host's `/agents/docs/…` is a document.

In the web pane a document and a board have one place: the tab of the «Документы» app
(`harnessly.docs`) and of the «Доски» app (`harnessly.boards`), one tab per app, which comes forward with the object
when it is open already. Every way of opening goes through `objectPlaceOf` (`web/app/next/features/pane/doc-link.ts`):
the agent's `open`, a chip, a card of the turn, «Документы» of the right column, the old documents list (its tab is
handed over, `web/app/next/legacy/handed.ts`). The old documents tab is left only for what the apps do not show: a
version or a thread of the reader, a document of another service (`x-…`), and an installation without the apps.

A document is never the browser: a page of the portal or the platform that is no `/a/<slug>`, `/b/<slug>` or reader
path is a plain site, and a «stand» card is made only for a stand or a port of this machine.
