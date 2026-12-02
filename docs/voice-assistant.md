# Voice assistant: one pinned chat that runs many agent chats

Until now the voice belonged to the chat it was started in: an agent chat's voice handed every request to
that chat's agent as a message, so the person saw the voice's prompts in the agent's feed and the talk itself nowhere.
The assistant turns this around. The voice is one place of its own, the **Assistant** chat, pinned at the top of the
sidebar: its feed is the talk (the person's words and the assistant's, like ChatGPT's voice mode), and from it the
assistant creates agent chats, picks the one in focus, gives them work, follows them, stops them and tells their
results. What it writes to an agent stays in that agent's chat; the assistant's feed shows only a folded event
(«Передал в «Лендинг»»), which opens on a click.

## Model

One assistant per machine data folder (the person's own; same-origin page session only, never an agent's cli-token,
like the ChatGPT integration). Kept in `<data>/assistant/talk.json`.

```
Talk  { rev: number, focus: ConvId | null, chats: Followed[], lines: Line[] }
Followed { conv: ConvId, title: string, since: unixMs }          // chats under the assistant's control, in order
Line  { id: string, at: unixMs, role: "user" | "assistant" | "event", text: string,
        kind?: "created" | "sent" | "focused" | "stopped" | "done" | "asked" | "failed" | "note",
        chat?: ConvId,          // the chat an event is about
        detail?: string }       // an event's long part (the prompt sent to an agent): folded in the feed
```

- `rev` grows on every change; the page re-reads when it changes.
- Lines are capped at the last 2000 (older ones dropped); `GET` returns the last 300 unless `?before=<id>`.
- `role:"user"`/`"assistant"` are what was said or typed; `"event"` is what the assistant did.

## Runtime routes (`cmd/runtime/routes_assistant.go`)

```
GET    <platform>/assistant                    ?before=<lineId>  -> {talk}
POST   <platform>/assistant/lines              {lines: [{role, text, kind?, chat?, detail?}]} -> {lines, rev}
DELETE <platform>/assistant/lines              -> {rev}                      (clear the history)
PUT    <platform>/assistant/focus              {conv: ConvId | null} -> {rev}
POST   <platform>/assistant/chats              {conv, title} -> {rev}        (take under control; idempotent)
DELETE <platform>/assistant/chats/<conv>       -> {rev}                      (let go; focus cleared if it was it)
GET    <platform>/assistant/stream             text/event-stream: `changed {rev}` on every change, `ping` every 25 s
```

Setting focus to a chat not under control also takes it under control. Bad input → 400 `{error}`.

## Voice

- `internal/voice/realtime`: mode `assistant` (`VOICE_MODE.assistant` on the page). Its prompt: the assistant is the
  coordinator of the person's agent chats; it never does the work and never answers about work itself; every request
  to do, find, check or look at something is handed over at once as one self-contained instruction; it may answer
  itself small talk and questions about which chats there are and what they are doing — from the note about its chats
  the page sends (context). When a chat's result comes back it retells it in one or two sentences, naming the chat.
- `internal/voice/router`: `Request.Mode` = `"assistant"` and `Request.Focus` (the focused chat id or ""). In that
  mode there is no "current chat": the `agent` action is never planned; work goes to `send` (to the chat the person
  names, else the focus) or `new_chat` (when they ask for a new one or there is no fitting chat). New actions, in every
  mode:
  - `{"do":"focus","chat":"<id>"}` — make that chat the current one («переключись на лендинг»);
  - `{"do":"stop_chat","chat":"<id>"}` — interrupt that chat's agent («останови второй чат»).
  «Что сейчас делают чаты?» is a `show` of `chats` plus a short spoken answer.

## Page

- Route `/assistant` (`ROUTE.assistant`), a pinned row «Ассистент» at the top of the sidebar.
- Screen: the talk as a ChatGPT-like feed (the person's lines on the right, the assistant's on the left, events as one
  folded line with a link to the chat; `detail` opens on a click); the live partial line while someone speaks; a bar of
  the chats under control (title, state: работает / ждёт ответа / ждёт разрешения / готов / ошибка; the focus marked;
  open, focus, stop, let go; «+ Новый чат»); at the bottom the voice button and a text field. Typed text during a call
  goes into the talk as the person's words; without a call it goes through the router like a voice task and the plan's
  result is written as an assistant line.
- The voice: `VoiceLiveAssistant` (web/app/next/bindings/voice-live-assistant.tsx), mounted by the voice layer for the
  conv id `assistant:` (`ASSISTANT_CONV`). It runs wherever the person is; its tasks go through the hands with no chat
  of their own; what the hands send to a chat is recorded as an event, not as a line of the talk.

## Migration

- Setting `voiceAssistant` (Settings → Voice): `true` by default. On: the voice button of an agent chat starts (or
  joins) the assistant's talk with that chat in focus, and does not leave the screen; the chat's field shows a small
  bar «Ассистент слушает · в фокусе этот чат» with a link to the assistant. Off: the old voice of the chat.
- A design board's chat (a board open for quick edits) keeps the old in-chat voice: quick edits need the board.
- The ChatGPT talk's voice is unchanged.
- Nothing to move in the data: the old voice lines lived in the agent chats' feeds and stay there.
