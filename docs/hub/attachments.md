# Attachments in Metis

Metis reads a chat as text. Before this a voice message was an empty line and a photo a guess; now what a message
carries is turned into text on the machine that holds the Telegram session (`internal/attachread`), before the event
goes to the hub and before the cheap filter and the sorting read the chat.

| What | How | Model / tool |
| --- | --- | --- |
| voice, audio of speech | Telegram's own transcription first (free with Premium), else an audio model | `google/gemini-3.1-flash-lite` (1.5–3 s), then `qwen/qwen3.8-omni-flash` (more exact, 7 s) |
| round video, video | three frames (ffmpeg) described with the text on them, and the sound read as a voice | the vision and audio models |
| photo, picture sent as a file | a description and all the text on it (OCR) | `google/gemini-2.5-flash-lite`, then `openai/gpt-6-luna` |
| pdf, docx, xlsx, pptx, odt, txt, csv, html… | local extraction (pdftotext, a pure-Go pdf reader, the office XML); a scan goes to the vision model; a text over 4500 characters becomes a gist plus its beginning | no model for short texts |
| a link | the page (title, description, text) through a guarded fetch; Telegram's preview when the page is not reachable; a long page becomes its gist | `google/gemini-2.5-flash-lite` |

The models are chosen by the eval in `evals/attachments` (30 synthetic attachments: pictures with a deadline, a receipt,
a poster, speech with dates and numbers, round videos, a pdf with an item on page 7, an xlsx, a scan, links). Run it with
`ATTACHREAD_EVAL_DIR=evals/attachments harnessly secret run --env OPENROUTER_API_KEY=openrouter-key -- go test ./internal/attachread -run Eval -v`;
`ATTACHREAD_EVAL_MODELS=a,b` compares models, `ATTACHREAD_EVAL_ONLY=voice` narrows to a kind. The recordings are kept in
`evals/attachments/data`; `make_fixtures.py` remakes the rest.

### The models compared (eval of 06.12.2026, every model reads everything it can)

| Model | voice (8) | photo (10) | video (3) | voice $/item | photo $/item | voice p50 |
| --- | --- | --- | --- | --- | --- | --- |
| `google/gemini-2.5-flash-lite` | 6–7 | 10 | 3 | 0.00008 | 0.00005 | 2–5 s |
| `google/gemini-3.1-flash-lite` | 7 | 10 | 3 | 0.00013 | 0.00036 | 1.5–3 s |
| `google/gemini-3.5-flash-lite` | 7 | 10 | 3 | 0.00013 | 0.00048 | 4 s |
| `meta/muse-ember` | 8 | 10 | 3 | 0.00020 | 0.00022 | 8 s |
| `qwen/qwen3.8-omni-flash` | 8 | 10 | 3 | 0.00004 | 0.00011 | 7–11 s |
| `xiaomi/mimo-v2.6-flash` | 7 | 10 | 3 | 0.00002 | 0.00009 | 10 s |
| `anthropic/claude-haiku-5.5`, `openai/gpt-6-luna`, `openai/gpt-5-nano` | no audio | 10 | 3 | – | 0.00009–0.00014 | – |

The set is synthetic and the pictures are easy: every model reads them, so the choice for pictures went by price and
speed; speech differs (the slang «прод» is heard as «рот» by Gemini 3.1, right by Qwen).

## The hard set (06.12.2026)

`evals/attachments/hard`: 274 variants in 13 scenarios, made by `make_hard.py` (pictures rendered by Chrome and spoiled with
ffmpeg: blur, noise, low resolution, tilt, dim light, heavy jpeg, handwriting fonts, tables, 15 px text; speech by
`openai/gpt-audio-mini` in five styles, then spoiled: pink, white and street noise, a music bed, 8 kHz, clipping, echo,
a faster tempo; scans as photographed pages and image-only pdf; mixed Russian and English; long recordings and
documents with the fact buried in the middle; broken files, archives, silence, an hour-long voice that must be skipped;
messages of two parts). Everything is made up, no real person's data. Run: `ATTACHREAD_HARD_DIR=$PWD/evals/attachments/hard
ATTACHREAD_EVAL_ARMS=defaults,defaults+chatgpt,chatgpt,<model ids> harnessly secret run --env OPENROUTER_API_KEY=openrouter-key --
go test ./internal/attachread -run HardEval -v -timeout 60m`, k=3 runs of each item (`ATTACHREAD_EVAL_K`), a run passes
when every fact of its gold is in the text; a broken file passes on no text, a picture with no content on no invented fact.

Share of runs passed (k=3), the production chain (Telegram → Gemini 3.1 flash-lite → Qwen omni; pictures Gemini 2.5
flash-lite → gpt-6-luna) against the other speech engines:

| Scenario (items) | defaults | with the ChatGPT plan first | ChatGPT alone | Gemini 3.1 alone | Qwen omni alone |
| --- | --- | --- | --- | --- | --- |
| voice (22) | 91% | 80% | 82% | 91% | 86% |
| noisy voice (22) | 95% | 59% | 62% | 95% | 65% |
| mixed languages (22) | 95% | 77% | 64% | 95% | 61% |
| round video (20) | 90% | 58% | 57% | 90% | 68% |
| long (20) | 100% | | 88% (voices) | 100% | 88% |
| video (20) | 100% | | 45% | 100% | 90% |
| photo (24) | 96% | | | 100% | 100% |
| scan, photographed page or image pdf (20) | 100% | | | 100% | 88% |
| office pdf/docx/xlsx (24), link (20), several parts (20), no content (20), broken (20) | 100% | | | 100% | 62–100% |

Whole set, defaults: 95–97% of runs, about $0.00015 a voice and $0.0004 a link. What is left: «прод» heard as «рот» with a
loud music bed, one handwriting font (Marck Script) read wrong, a name in the dative heard as another name.

**The ChatGPT plan's recognition** (`internal/voice/cloud/chatgpt.go`, the Codex sign-in; `cloud.ChatGPTTranscribe` reuses the
dictation's code) is free, takes about 0.7 s, but hears noise, accents, mixed languages and slang much worse than a paid
audio model, which costs a fraction of a cent. So it is **off by default** and turned on by `HARNESS_ATTACH_CHATGPT=1`
(then the order is Telegram → ChatGPT plan → Gemini → Qwen, for voices, round videos and the sound of videos). This machine's
Codex is signed in by a ChatGPT plan (`auth_mode chatgpt`), so the switch works here.

## Where the text lives

- **Never in the event.** An event carries only the fact `content` (`voice:ok`, `photo:unparsed,link:ok`; status ok,
  unparsed or skipped) and the signals found in the caption plus the content, so a deadline on a screenshot is a
  `time` signal like a deadline in text. `bus_events` keeps no text.
- **Encrypted per owner.** `<data>/attach/<keyed hash of owner>/…`: AES-256-GCM, a key of its own per owner derived from
  `<data>/attach/master.key` (0600). A result is looked up by the hash of the file (the same file sent twice is read once)
  and by the message; another connection never sees it. Entries older than 14 days are removed.
- **Where agents see it.** The reads `messages`, `message`, `search` and `pinned` of the Telegram connection show what
  was read under the message (`↳ расшифровка (прочитано автоматически): …`), `understand chat= id=` reads one message's
  attachment and link now. For messages the event path has not read (older ones, muted chats) a read understands up to
  three of the newest attachments within 40 seconds.

## Waiting for the text (the filter and the sorting)

The event leaves the machine only after its attachment is read, so **an event with the fact `content` is ready**: its
signals already include the text, and `messages`/`message` show it under the message. An event without `content` has
nothing to read (a text message, a sticker, a muted or archived chat). Nobody waits for a promise: the wait is inside
the connector, at most 30 seconds (`eventTimeout`); when it runs out the event goes on with `content=voice:unparsed`,
and the next read of that message tries again (after a minute). A video reads its frames and its sound at the same time.

## Limits, budget, failures

- Left out: stickers and gifs, music, voice over 20 minutes or 25 MB, video over 6 minutes or 60 MB, a picture over
  12 MB, a document over 25 MB; events of archived chats and of muted groups nobody addressed the person in.
- A day's budget per owner (`HARNESS_ATTACH_DAILY_USD`, default $0.5, a negative number leaves only the free means):
  every call is reserved before and settled by the price OpenRouter reports; over it the item is `skipped`.
- Four items are read at once; more than 40 waiting go on without content.
- A failure never reaches the feed: the event goes on without content, the fact says `unparsed`, a read shows
  «не разобрано». A failed item is retried at the next read, not remembered.
- Links are fetched only over http(s) on ports 80/443/8080/8443, never to an address of this machine or its network
  (checked on the connection really made, so redirects and names that resolve to private addresses are refused).
- The key is the safe's `openrouter-key`, revealed on this machine only.

## What costs what

Measured on the eval set: a voice $0.00004, a photo $0.00005, a video $0.00012, a link $0.00009, a document with text
$0.00003; the whole 30 items cost $0.0015, a few seconds each (voice 7 s, photo 3 s, video 6 s).
