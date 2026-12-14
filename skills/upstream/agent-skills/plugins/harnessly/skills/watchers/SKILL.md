---
name: watchers
description: Watchers on the hub's event bus (HRN-2043) — make, test, fix and stop a deterministic watcher that waits for an event of the person's connections (a Telegram chat, a poll, a tracker, PostHog, GitLab…) and then acts: a note, a reminder, a case, a task, a draft to send after the person's «да», or an agent woken to handle it. Use when the person asks «скажи, когда …», «как только …», «если перенесут / ответят / наберётся N — …», «следи за …», when a case must wait for an answer, when a watcher's broken script comes back to this chat to fix, or when you need the reference of bus events and connection cards.
---

# Watchers on the bus

The hub journals every event of the person's connections on its **bus**: a Telegram message, an edit, a poll's votes, a
reaction, «прочитано», a tracker change, a pipeline, a record of a polled MCP service. A **watcher** is a spec the hub
keeps and evaluates by itself on every event that passes its keys (and on a poll when it has one) — no model, no chat,
no tokens until the condition holds. It lives until its condition ends it or its date passes.

Make a watcher, not a routine, when the trigger is an event («когда ответят»), and a routine when it is a clock
(«каждое утро»). A one-off reminder at a time is a reminder, and a question «сколько сейчас голосов» is just a look:
neither is a watcher.

## The runner does the work, not the chat

The chat where the person asks only makes the watcher. What happens on the event runs on a runner, and no step waits for
this chat to wake: a sleeping or closed chat loses the work.

- An `agent` action always has `"to": "dot"`. The default is `chat`: never leave it out.
- Its text carries the whole context, for the runner sees nothing of this chat: ids and addresses, what the person allowed
  in their words, what to do, where the result goes, how to check it was done, what to say when it could not be done.
- What a script can decide or read, the script does (`steps`, `when`); the model gets only the rest.
- Only a broken script comes back to this chat, to be fixed.

## The reference of events

`harnessly dot card reference` (MCP `events_reference`) prints what each source gives: types, facts, keys, push or
poll, how an event expands into its full content. The main ones:

| type | from | facts and content |
| --- | --- | --- |
| `chat.message` | telegram-account | `facts.msg`, `facts.reply_to`, `mine`; content — the text |
| `chat.edited` | telegram-account | content — the new text, then `[было]` and the old one |
| `chat.poll` | telegram-account | `facts.poll_total`, `facts.poll_votes` «3,1,0» by option, `facts.poll_closed` |
| `chat.reaction` | telegram-account | `facts.reactions` «👍2,❤1», `facts.total` |
| `chat.read` | telegram-account | `facts.max_id` — read up to this message |
| `chat.deleted`, `chat.pinned` | telegram-account | `facts.msg` |
| `issue.updated` | mcp:youtrack (poll) | `ext` — the issue key; its state through a `call` step |
| `ci.pipeline` | gitlab | `facts.status`, `facts.ref`, `facts.project` |
| `event.new` | a polled MCP service | `ext`; details by its tools |

Thread of a Telegram chat: `tg:<chat id>`. `facts.sent_by=metis` marks what Metis sent itself: it never wakes a
watcher unless the watcher asks for that fact. Text forwarded or quoted from others (`[forwarded…]`, `[quote…]`) is
someone else's words even in the person's own message. `facts.content=pending`: attachments are still being read.
See the live events: `harnessly dot bus events --thread tg:<id> --limit 20` (MCP `bus_events`).

Telegram chats and GitLab pipelines reach the bus by themselves: they are not in `harnessly-hub connections`, and an
empty list there is no reason to refuse or to make a routine instead. Take the thread from memory or `bus_events` and
create the watcher; if the bus has nothing of that source yet, say it starts once the account is connected.

## The spec

```json
{
  "title": "Четыре голоса в опросе баскетбола",
  "listen": {"types": ["chat.poll"], "threads": ["tg:-1001234567890"]},
  "steps": [{"if": "!has(state.poll)", "set": {"poll": "facts.msg"}}],
  "when": "facts.msg == state.poll && num(facts.poll_total) >= 4",
  "actions": [{"kind": "draft", "to": "tg:777000111", "text": "Добрый день! Бронируем зал на субботу, 4 человека."}],
  "until": {"fires": 1, "at": "2026-12-12"}
}
```

- **listen** — the keys: `types`, `sources`, `connections`, `threads` (`tg:*` is a prefix), `actors`, `mine`,
  `facts` (`a|b`, `*`), named `keys` (`chat`, `message`, `reply_to`, `poll`, `task`, `person`), `where`. Exact types
  and threads are filtered in the hub's SQL before anything runs: name them exactly whenever you can.
- **steps** — a deterministic script: `call` a read-only tool of a connection (`{"connection": ID, "tool": T, "args":
  {...}}`; the answer is `steps.<id>`), `let`/`set` (`set` keeps into `state`, the watcher's memory), `if/then/else`
  (`then` is a step id or `fire`, `accept` — fire without the model check, `skip`, `done`). At most 64 steps a run.
- **when** — the condition, an expression: `&& || !`, `== != < >`, `contains`, `matches "regexp"`, `in`, `startswith`,
  `+ - * / %`, `?:`, `num() len() lower() split() sum() max() count() any() all() default() has() now() hours()`.
  Fields: `type source thread actor mine ext facts.* content state.* steps.* fires`.
- **check** — a cheap model's yes or no, only after the condition: `{"model": "jev", "question": "…"}` (`jev`,
  `deepseek`, `haiku`, `luna`); `confirm: "deepseek"` asks a second model and fires only when both say yes; `maybe:
  0.3` with `onMaybe` notes an unsure answer once and goes on waiting.
- **dedupe** — an expression; the same value never fires twice in a row (an error count per hour, a status).
- **actions** — `notify` (a line in the feed), `remind` (now with a bell, or `in: "2h"`), `case` (a note on its case;
  with `--parent CASE` it is that case), `task` (a new item), `draft` (a message to send: the person presses «Отправить»;
  `to: "tg:<id>"` for Telegram), `agent` (with `to: "dot"`, always: a runner gets the text and the event's data). Texts take
  `{{expressions}}`.
- **until** — `fires` (default 1), `forever: true`, `at` (a date or `2026-12-12T18:00` Moscow time), `when`, and
  `onExpire` actions when the date comes first.
- **poll** — `{"every": "15m"}` (5m–24h) for what has no events, with steps that read; `onlyIfQuiet: true` polls only
  when no event came that period (a fallback for push). **pulse** — `"6h"`: say once if no event came that long.
- **state** — its starting memory.

## Condition or model

A condition whenever the fact is in the event: a count, a status, a key, a reply to the very message
(`facts.reply_to == state.question_msg` → `accept`), an edit that names a time. A model only for meaning that no field
holds — «это ответ на мой вопрос?», «это перенос встречи?» — and always behind a condition that narrows it (the chat,
not mine, `len(content) > 1`). A wrong close loses the wait: for «ответили» use `confirm` and `maybe`. The question
the eval measures is `dotsignal.AnsweredQuestion`: the negatives it names (a bare «ок» to a question that needs facts,
a counter-question, «уточню позже», «посмотрим», an answer to someone else, a voice message without transcript) are
not answers.

## Make it

1. `harnessly dot watch recipes` — take the nearest recipe (`basketball-poll`, `question-answered`, `meeting-moved`,
   `tracker-status`, `posthog-error-spike`, `deploy-green`, `read-and-silent`): `harnessly dot watch recipes ID`.
2. Write the spec to a file; `harnessly dot watch check --spec FILE` names the field it refuses.
3. `harnessly dot watch test --spec FILE --recent 5` runs it on the latest events its keys pass (or `--event-file`,
   `--seq N`, `--poll`); it reads connections for real and runs no actions. Fix until the outcomes are right.
4. `harnessly dot watch create --spec FILE` (MCP `watcher_create`); `--parent CASE` puts it under a case. Say back in
   one line what it waits for, what it will do and until when.

`list`, `show ID`, `history ID` (its firings with reasons, model p and trace), `update ID --spec FILE`, `stop ID`.

## What happens by itself, what after «да»

By itself: notes, reminders, case notes, tasks, an agent woken. To other people — never by itself: a message, a booking,
a reply goes as a `draft` the person sends with one press. Say so when you make it («подготовлю черновик, отправлю
после вашего да»). A draft, a task, a note or a wakeup happens once per case, action and event, even when the watcher
is fixed and replays, or two watchers of a case see the same event.

## When it breaks

A script that fails (a tool's arguments, an expression) stops the watcher and comes back to the chat that made it:
the error, the input event, the spec. Reproduce with `harnessly dot watch test --spec FILE --event-file EVENT`, fix, and
`harnessly dot watch update ID --spec FIXED` — never a new watcher instead: `update` keeps its memory and evaluates the
events that waited while it was broken. A chat that is gone hands the fix to a hidden Metis runner. Never ask the
person about connections or tools: fix it or stop it and say why.

## Limits

200 active watchers and 50 new a day per person; an hour's budget per watcher of 60 connection calls, 120 model checks
and 6 agent wakeups (20 for all watchers) — past it the watcher waits for the next hour and says so once; its queue
holds 200 events. A chain «watcher → agent → watcher» is at most 3 deep.

## Connection cards

Each connection has a card: its events and facts, push or poll, and how to expand an event (a read-only tool with
args of `{{templates}}` and a `pick` expression over `answer`). The hub has cards of the known sources; for a new
connection a hidden Metis runner writes one (`harnessly dot card set CONNECTION --card FILE`), and the hub checks the
expansion on the latest event (verified, failed, draft). A card that cannot be made stays failed and is retried a day
later — nothing is asked of the person.
