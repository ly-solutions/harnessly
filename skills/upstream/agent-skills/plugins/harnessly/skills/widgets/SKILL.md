---
name: widgets
description: Pick and build the card that ends a turn or shows a result — in the chat («карточка хода»), in the feed of the hub's assistant, or under the chat's right column — from the design's widget primitives (card, kv, list, stages, preview, stats, bars, options, draft, files, media, meeting, agenda, steps, notice, silence, keys, chart, table, progress, diff, timeline, form, calendar…) and catalog blocks (ticket, deal, metric, mr, draft-message, choice, alert, compare, rollout, kpi-row, gallery, progress-list…), check it with `harnessly widget check` (codes W1xx schema, W2xx style, W3xx render) and show it. Use when a turn ends with something the person should look at, confirm, choose or answer, when a result is better seen than read (progress, numbers, a meeting, files, a draft to send), when the person asks for a card or a widget in the chat, when you write your own widget markup, or when a widget check fails.
---

# Widgets: the card of a turn

A widget is a **tree of the design's primitives**: `{"type": T, "props": {…}, "children": […]}` with a `card` root. The
interface draws it natively, in the design system's tokens, in both themes; it has no colours, fonts or sizes of its own
— only `tone` (neutral, ok, warn, danger, info) and the fields of each primitive. Time is ISO 8601 and stays live
(«через 12 мин», «идёт, ещё 8 мин», «закончилась» change by themselves): never write relative time as text.

```bash
harnessly widget catalog              # every primitive and block with its fields
harnessly widget catalog stages       # one, with its schema and examples (a block also as the tree it expands into)
harnessly widget catalog icons        # icon names; an unknown one draws nothing
harnessly widget check @card.json --json
harnessly widget check @card.json --render   # schema, then drawn in both themes at 320 and 560 px and measured
harnessly widget tree @card.json      # shows it in this chat (MCP: widget_tree; check first: widget_check)
harnessly widget create deploy --title "Выкат" --tree @card.json   # the same tree as a card under the right column
```

The hub's assistant (its workers) puts the same tree in `harnessly dot … --result` as `{"kind":"tree","tree":{…}}`.

## When the person asks for a card in chat

Show the card in this turn, including when it asks for a choice or compares options. Use this sequence:

1. Build the tree once, in `card.json` or as a tool argument.
2. Run `harnessly widget check @card.json` or call `widget_check` on that tree. For scripts, add `--json` to read `ok` and `findings`. Fix findings and recheck until it passes.
3. Show the same checked tree with `harnessly widget tree @card.json` or `widget_tree`, then finish the turn.

For a choice, put `options` and a primary `keys` item with action `choose` in the same card. Set the key's `choice` to
the options' `id`, and include a `silence` node saying what happens without an answer. For a comparison, use
`harnessly widget catalog compare` and its `compare` block with `choose: true`, or a `table` with selection keys.
Include the recommendation and its reason when asked. Treat the card as the question. `AskUserQuestion` and `notice_ask`
are for answers needed before the current turn can continue.

## When a card, and which

Most turns end in text. A card earns its place when the person will **act** on it or **see** something faster than they
would read it. Pick the finale by what you need from the person, then the primitives by what they must see:

| The turn ends with | What the card holds | Keys |
| --- | --- | --- |
| **готово** — done, nothing asked | what changed, as `kv` / `list` / `stats`; a link | `open` to the result; «могу ещё» as one `reply` key at most |
| **посмотри** — look before it goes on | `preview` (frame or log), `media`, `files`, `chart` | `open`, then a `reply` «ок» / «поправь» |
| **подтверди** — a yes before an action | what will happen (`kv`, `steps`) and a `silence` line | primary `reply` «да», a second «нет» |
| **выбери** — one of a few ways | `options` (`single` or `multi`, `other` for «своё») | primary `choose` with the options' id |
| **ответь** — a fact only the person knows | the question in the card's title, what you know in `kv` | `reply` keys for the likely answers |
| **сделай сам** — only the person can (a login, a call, a payment) | `steps`, the `draft` to send with Copy | `open` the place, `copy` the text |
| **не получилось** — failed, with what was tried | `notice` tone danger, `steps` of what was tried | `reply` «попробуй иначе», `open` the log |
| **в фоне** — work goes on after the turn | `stages` with live `eta`, `preview` log | `reply` «остановить» |
| **сравни** — options side by side | block `compare` (a `table`, the recommended column lit, `why`) | `choose: true` gives «Беру …» keys |
| **заполни** — a few facts at once | `form` (text, long, number, date, select, toggle) | primary `choose` with the form's id |
| **пачка** — many jobs of one kind | block `progress-list` / `progress` (state, %, live `eta` each) | `reply` «остановить» |

- **A card or `notice_ask`.** A question you wait for *inside* the turn (a minute or two, the work goes on with the
  answer) is `notice_ask` (or AskUserQuestion). A choice the person may answer later — after the turn, by a deadline,
  «карточкой в чате» — is a card: it stays in the chat, its keys answer as the person, its `silence` says what happens
  meanwhile. Then end the turn; do not wait in it.
- **«Что при молчании».** Every card that asks something says what you will do if the person says nothing: a `silence`
  node, «Через 2 ч напомню», «Если не ответишь до 18:00 — отправлю как есть» with its `at` time. Never a question that
  waits forever; never act on silence for anything that spends money, sends to people or deletes.
- **Keys:** at most one `primary`; 1–3 keys; the label is the action in the person's words («Отправить Анне», not «OK»).
  `reply` sends its `text` into the chat as the person's answer, `choose` sends what was picked, `open` opens a link,
  `copy` copies. A key with `until` (a meeting's «Подключиться») hides itself when the time passes.
- **Short:** a card is read in two seconds. Title ≤ 6 words, rows ≤ 6, lists fold with `collapse`. A card over 480 px
  tall fails the check (W302): split it or fold it.
- **Before your own HTML, look here:** a table → `table`; progress of several jobs → `progress`; a deploy →
  block `rollout`; numbers of a period → block `kpi-row`; a change of code → `diff`; what happened when →
  `timeline`; dates of a month → `calendar`; pictures → block `gallery`; fields to fill → `form`.
- **Blocks first:** a catalog block (`ticket`, `deal`, `metric`, `mr`, `draft-message`, `choice`, `alert`, `watch`, `compare`, `rollout`, `kpi-row`, `gallery`, `progress-list`…)
  is a ready card for a common case; use it when it fits, a tree of primitives when nothing does.

## Build, check, show

1. Write the tree to a file (`card.json`). Start from the example closest to it: `harnessly widget catalog <type>`.
2. `harnessly widget check @card.json`. Add `--render` when a browser is available to measure the layout. «ok» — go on. Otherwise one line per finding, `Wxxx path: what` —
   fix exactly that and check again. **At most three rounds**: still failing, give up the card and end the turn in
   plain text (say nothing about the card).
3. Show it: `harnessly widget tree @card.json` in the chat, `--tree` for a side card, `--result` for the hub's feed.
   The check also prints the pictures it drew: look at one when the layout matters.

| Code | Means | Fix |
| --- | --- | --- |
| W100–W108 | not a widget, unknown type or field, wrong value, past a length | by the path: drop the field, cut the text, use a listed value |
| W109–W111 | too many children, the tree too deep or too big (32 KiB, depth 6, 150 nodes), a key's action without what it needs | fold or split; give `url`/`text`/`choice` |
| W201–W206 | your own markup: a colour written out, inline style, unknown token, own font, fixed width > 320 px, inline script | tokens `var(--t-…)` (`harnessly widget catalog tokens`), classes, `max-width` |
| W301 | something sticks out of a 320 px card | shorter labels, fewer columns, let text wrap |
| W302 | taller than 480 px | `collapse`, fewer rows, a second card |
| W303 | text too faint against its background | do not put text on a toned background you chose; use `tone` |
| W304 / W305 | the page failed to draw it / it draws nothing | check the tree's types; give it content |

## Your own markup (only when no primitive fits)

`harnessly widget render --html @w.html --css @w.css` (chat) and `widget create --html` (side column) take a page of
your own. Prefer a tree: it follows the theme and the design by itself. When you must, use only the host's tokens
(`var(--t-…)`) and classes (`.hl-*` of hl-ui.css), no colours, no inline styles, no fixed widths, and check it first:
`harnessly widget check --html @w.html --css @w.css` (W2xx).

## Prototypes

For a mockup of a new widget, write it as a tree too and show it with `harnessly widget tree`, or many at once on the
gallery page of the interface: `?dev=widgetkit` draws every primitive and block in every state, both themes, 320–760 px.
A primitive the catalog lacks is a proposal for the catalog, not a page of your own: say so to the person.

## Examples

Done, with a link:

```json
{"type":"card","props":{"title":"Выкат 0.367 прошёл","icon":"rocket","tone":"ok"},"children":[
  {"type":"kv","props":{"items":[{"label":"Версия","value":"0.367.0"},{"label":"Тесты","value":"412 из 412","tone":"ok"}]}},
  {"type":"keys","props":{"items":[{"label":"Открыть релиз","action":"open","url":"https://example.com/r/0.367","primary":true}]}}]}
```

Choose, with what happens on silence:

```json
{"type":"card","props":{"title":"Кому отдать ревью?"},"children":[
  {"type":"options","props":{"id":"who","mode":"single","options":[{"label":"Анне","recommended":true},{"label":"Илье"}],"other":"Кому-то ещё"}},
  {"type":"silence","props":{"text":"Не ответишь до 18:00 — отдам Анне","at":"2026-12-05T15:00:00Z"}},
  {"type":"keys","props":{"items":[{"label":"Назначить","action":"choose","choice":"who","primary":true}]}}]}
```

In the background, with a live ETA:

```json
{"type":"card","props":{"title":"Пересборка индекса"},"children":[
  {"type":"stages","props":{"items":[{"label":"Выгрузка","progress":100},{"label":"Индекс","progress":35},{"label":"Проверка","progress":0}],"now":"индексирую 12 из 34 таблиц","eta":"2026-12-05T11:40:00Z"}},
  {"type":"keys","props":{"items":[{"label":"Остановить","action":"reply","text":"Остановить пересборку"}]}}]}
```

The fields above are an illustration: the catalog (`harnessly widget catalog <type>`) is the truth, and the check says
what it does not accept.
