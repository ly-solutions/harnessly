// The assistant's voice (docs/voice-assistant.md «Voice»), mounted by the app's voice layer for its pinned
// talk: it does no work itself, it hands it to the chats. What it hears goes through the router in mode «assistant»
// (voice-hands.tsx): to the chat in focus, or a new one when nothing is in focus. The talk keeps the person's and the
// voice's lines; every action on a chat is written there as an event, the prompt sent to the agent folded in its
// detail, never in a line. The chats it touches come under its control; their answers and questions are told.
import { useEffect, useLayoutEffect, useRef } from 'react';
import { followChat, setFocus, ASSISTANT_CONV, type TNewAssistantLine } from '@/next/features/assistant/api';
import {
  appendToTalk,
  setAssistantLive,
  setAssistantTextHandler,
  setLiveLine,
  useAssistantTalk,
} from '@/next/features/assistant/store';
import {
  doneAssistantAsk,
  setAssistantFocusNow,
  type IAssistantAsk,
  type IAssistantClip,
} from '@/next/features/voice-live/assistant-call';
import { VOICE_MODE } from '@/next/features/voice-live/api';
import { isNoiseText } from '@/next/features/voice-live/noise';
import { spokenTask } from '@/next/features/voice-live/spoken';
import type { IVoiceLine } from '@/next/features/voice-live/use-voice-call';
import VoiceLive, { type IVoiceLiveControls } from '@/next/features/voice-live/voice-live';
import { useVoiceHands, type IAssistantHands } from '@/next/bindings/voice-hands';
import { stateOf, type IChatEvent } from '@/next/bindings/voice-router';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { conversationsStore } from '@/next/stores/conversations';

interface IVoiceLiveAssistantProps {
  machine: MachineId;
  /** An agent chat's button asked for the talk with that chat in focus (assistant-call.ts). */
  ask?: IAssistantAsk | null;
}

/** An action on a chat as a line of the talk: a short text, the chat, the long part folded. */
export const eventLine = (e: IChatEvent): TNewAssistantLine => ({
  role: 'event',
  kind: e.kind,
  text: t(`next.voice.assistant.event.${e.kind}`, { title: e.title }),
  ...(e.chat ? { chat: e.chat } : {}),
  ...(e.detail?.trim() ? { detail: e.detail } : {}),
});

/** Actions that take a chat under control. */
const TAKES = new Set<IChatEvent['kind']>(['created', 'sent', 'focused']);

/** The voice's note of where things are: the chats under control, their states, the focus. */
export const assistantNote = (
  chats: readonly { conv: ConvId; title: string }[],
  focus: ConvId | null,
): string => {
  const rows = chats.map((c) => {
    const conv = conversationsStore.get(c.conv);
    const state = conv ? stateOf(conv) : 'unknown';
    return `- «${conv?.title || c.title || 'untitled'}» (${state})${c.conv === focus ? ' — in focus' : ''}`;
  });
  return [
    "You are the assistant: you run the person's agent chats and do not do their work yourself.",
    rows.length ? `Chats under your control:\n${rows.join('\n')}` : 'No chats under your control yet.',
    focus ? '' : 'Nothing is in focus: new work goes to a new chat.',
  ]
    .filter(Boolean)
    .join('\n');
};

const quiet: IVoiceLiveControls['say'] = () => Promise.resolve(false);

const VoiceLiveAssistant = ({ machine, ask = null }: IVoiceLiveAssistantProps) => {
  const talk = useAssistantTalk(machine);
  const controls = useRef<IVoiceLiveControls | null>(null);
  const start = useRef<((clip?: IAssistantClip) => void) | null>(null);
  // Read when used: the router's hands and the text handler outlive a render.
  const now = useRef(talk);
  useLayoutEffect(() => {
    now.current = talk;
  });
  // A typed task with no call: the plan's line is written as the assistant's answer.
  const typed = useRef<{ said: string } | null>(null);

  const onChat = (e: IChatEvent) => {
    void appendToTalk(machine, [eventLine(e)]);
    const chat = e.chat;
    if (!chat || !TAKES.has(e.kind)) return;
    if (!now.current.chats.some((c) => c.conv === chat))
      void followChat(machine, chat, e.title).catch(() => undefined);
    // A new chat made when nothing was in focus is the focus now: what follows goes there.
    if (e.kind === 'created' && !now.current.focus) void setFocus(machine, chat).catch(() => undefined);
  };
  const assistant: IAssistantHands = {
    focus: () => now.current.focus,
    setFocus: (chat) => void setFocus(machine, chat).catch(() => undefined),
    onChat,
    chats: talk.chats.map((c) => c.conv),
    said: (text) => {
      if (typed.current) typed.current.said = text;
    },
    seedHistory: () =>
      now.current.lines
        .filter((l) => (l.role === 'user' || l.role === 'assistant') && l.text.trim())
        .slice(-12)
        .map((l) => `${l.role === 'user' ? 'person' : 'voice'}: ${l.text}`),
  };
  const hands = useVoiceHands({ machine, conv: null, controls, assistant });
  const handsRef = useRef(hands);
  useLayoutEffect(() => {
    handsRef.current = hands;
  });

  // The plaque in the focused chat's field (voice-layer.tsx) knows the focus while the talk goes on.
  useEffect(() => {
    setAssistantFocusNow(talk.focus);
  }, [talk.focus]);
  useEffect(() => () => setAssistantFocusNow(null), []);

  // An agent chat's button asked: that chat in focus, under control, and the talk started (or joined).
  const taken = useRef<IAssistantAsk | null>(null);
  useEffect(() => {
    if (!ask || ask.machine !== machine || taken.current === ask) return;
    taken.current = ask;
    if (ask.clip && (ask.clip.signal.aborted || !start.current)) {
      ask.clip.cancel();
      doneAssistantAsk(ask);
      return;
    }
    const chat = ask.focus;
    if (chat) {
      const title = conversationsStore.get(chat)?.title || t('next.voice.cards.untitled');
      void setFocus(machine, chat).catch(() => undefined);
      if (now.current.focus !== chat) onChat({ kind: 'focused', chat, title });
      else if (!now.current.chats.some((c) => c.conv === chat))
        void followChat(machine, chat, title).catch(() => undefined);
    }
    if (start.current) {
      if (ask.clip) start.current(ask.clip);
      else start.current();
      // The layer keeps this instance mounted until the new field is published.
      // Releasing the ask here would unmount a voice opened outside its own screen.
      return;
    }
    doneAssistantAsk(ask);
  });

  // Typed text: during a call it is the person's words in the talk; with no call it is a task for the router.
  useEffect(
    () =>
      setAssistantTextHandler(async (text) => {
        const call = controls.current;
        if (call?.type) {
          call.type(text);
          return;
        }
        // The machine did not take the words: they go back to the field, and nothing is started for them.
        if ((await appendToTalk(machine, [{ role: 'user', text }])) === false) return false;
        typed.current = { said: '' };
        const h = handsRef.current;
        // A plan the router could not make is said so; the person's words never go to an agent on their own.
        const done = await h.route(
          { id: `typed-${Date.now()}`, text },
          quiet,
          (words) => void h.work(words ?? text),
        );
        const said = typed.current.said;
        typed.current = null;
        await appendToTalk(machine, [
          {
            role: 'assistant',
            text: said || t(done ? 'next.voice.assistant.handed' : 'next.voice.assistant.failed'),
          },
        ]);
      }),
    [machine],
  );

  const onLine = (line: IVoiceLine) => {
    hands.onLine(line);
    if (!line.done || !line.text.trim()) return;
    void appendToTalk(machine, [{ role: line.role, text: line.text }]);
  };

  return (
    <VoiceLive
      machine={machine}
      conv={ASSISTANT_CONV}
      mode={VOICE_MODE.assistant}
      controlsRef={controls}
      startRef={start}
      onLive={setLiveLine}
      onTask={(task, { say }) => {
        const words = spokenTask(task);
        if (!words) return;
        // A noise the recognizer made words of (noise.ts) is not a task.
        if (isNoiseText(task.said?.trim() || task.text)) {
          void say('That was background noise, not the person: ignore it and say nothing.', task.id, false);
          return;
        }
        // When the router fails nothing goes anywhere: the voice says so, the words never reach an agent unasked.
        void hands
          .route(task, say, (text) => void hands.work(text || words))
          .then((done) => {
            if (!done)
              void say(
                'It did not work out: nothing was done and nothing was sent to any chat. Tell the person in a few words and ask them to say it again.',
                task.id,
              );
          });
      }}
      onBegin={() => {
        hands.onBegin();
        setAssistantLive(true);
      }}
      onEnd={() => {
        hands.onEnd();
        setAssistantLive(false);
        setLiveLine('assistant', null);
      }}
      onLine={onLine}
      context={() => assistantNote(now.current.chats, now.current.focus)}
      primer={() => ({ conv: ASSISTANT_CONV })}
    />
  );
};

export default VoiceLiveAssistant;
