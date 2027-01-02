// The voice's hands, one for both kinds of talk — a chat with an agent («Задача») and a ChatGPT talk
// («Разговор»): what the voice hands over goes through the router (voice-router.ts) and the plan is carried out on the
// whole page; chats that wait for the person are told by voice; a long text is read out loud part by part.
// The assistant's voice has no chat of its own: work goes to its focus or a new chat, every action on a chat
// and what the chats under its control came to (done, a question) is told back to be written in its talk.
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { ItemsBuilder } from '@/next/bindings/feed-items';
import { chatLines } from '@/next/features/app-views/host-handlers';
import {
  newChatWith,
  routeRequest,
  routeVoice,
  runPlan,
  watchWaiting,
  type IChatEvent,
  type IPlanHands,
  type IRouteAction,
} from '@/next/bindings/voice-router';
import { permissionWhat, sayable } from '@/next/features/voice-live/permission';
import {
  nextPart,
  readInstruction,
  reading,
  pauseReading,
  resumeReading,
  startReading,
  stopReading,
} from '@/next/features/voice-live/reader';
import { ChatsCard, ReadingCard, TextCard } from '@/next/features/voice-live/stage-cards';
import { showOnVoiceStage } from '@/next/features/voice-live/voice-stage';
import type { IVoiceLiveControls } from '@/next/features/voice-live/voice-live';
import type { IVoiceLine, IVoiceTask } from '@/next/features/voice-live/use-voice-call';
import { useThemeMaybe } from '@/platform/theme';
import { useRail } from '@/next/bindings/rail';
import { goTo, parseRoute, ROUTE } from '@/next/routes/routes';
import Router from '@/platform/router';
import { quickPlan } from '@/next/bindings/voice-quick';
import { captureVoiceControl, desktopWords, type TVoiceControl } from './desktop-commands';
import { ACT, addAct, clearActs, updateAct } from '@/next/features/voice-live/voice-acts';
import { useVoiceState } from '@/next/features/voice-live/use-voice-state';
import { hub } from '@/next/core/realtime/hub';
import { sendMessage } from '@/next/commands';
import { sendModeNow } from '@/next/stores/chat-state';
import { spokenResult } from '@/next/features/voice-live/spoken';
import { conversationsByActivity, conversationsStore } from '@/next/stores/conversations';
import { gatesStore, openGates } from '@/next/stores/conversation';
import { startFolder } from '@/next/bindings/home-composer';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';

interface IVoiceHandsArgs {
  machine: MachineId;
  /** The agent's chat the talk is in; null in a ChatGPT talk. */
  conv: ConvId | null;
  /** A ChatGPT talk: its title (the router's «agent» is that talk writing). */
  chatHere?: string | null;
  /** A board or a file is open for quick edits («тёмная тема» may be the board's). */
  overBoard?: boolean;
  controls: { current: IVoiceLiveControls | null };
  /** The assistant's voice: its focus, its talk, the chats under its control. */
  assistant?: IAssistantHands | null;
}

/** What the assistant's voice gives its hands. */
export interface IAssistantHands {
  /** The chat in focus now (work without a chat named goes there). */
  focus: () => ConvId | null;
  setFocus: (chat: ConvId) => void;
  /** Something done to a chat or a chat's news: written in the talk as an event. */
  onChat: (e: IChatEvent) => void;
  /** The chats under control: their turns are followed while the hands are on. */
  chats: readonly ConvId[];
  /** The plan's short line (with no call on, the talk writes it as the assistant's). */
  said?: (text: string) => void;
  /** Recent turns from before this call began (e.g. talk.json), oldest first. */
  seedHistory?: () => string[];
}

/** A chat the voice gave work to, followed until its agent is done. */
interface IFollowed {
  act: number;
  /** Its agent was seen working since. */
  started: boolean;
  /** Stopped since (the answer lands a moment after the state). */
  quietAt: number | null;
  since: number;
  /** Its answer is told (the voice's own chat tells its answers itself, voice-live-agent.tsx). */
  speak: boolean;
  /** A chat under the assistant's control: followed turn after turn, never dropped. */
  keep?: boolean;
}

/** How long a followed chat stays stopped before its turn counts as over. */
const SETTLE_MS = 2500;
/** A chat that never started working in this long is not waited for any more. */
const NEVER_MS = 90_000;

export const useVoiceHands = ({
  machine,
  conv,
  chatHere = null,
  overBoard = false,
  controls,
  assistant = null,
}: IVoiceHandsArgs) => {
  // The assistant's hands are read when used: they change every render, the watches below must not restart.
  const asst = useRef(assistant);
  useLayoutEffect(() => {
    asst.current = assistant;
  });
  const isAssistant = assistant !== null;
  const theme = useThemeMaybe();
  const resolvedTheme = theme?.resolvedTheme ?? 'dark';
  const setTheme = (next: string) => theme?.setTheme(next as Parameters<typeof theme.setTheme>[0]);
  const railFolded = useRail();
  const [voiceState] = useVoiceState(machine);
  // The call's last lines, for the router (what «второй», «да», «продолжи» answer).
  const history = useRef<string[]>([]);
  const [live, setLive] = useState(false);
  // The part of a long reading the voice was given and has not finished saying (reader.ts).
  const readingSent = useRef(false);

  // During a call every chat that starts waiting for the person (a question, a permission) is told by voice: the
  // person answers out loud and the router answers the chat. Its channel is opened so its words are known.
  useEffect(() => {
    // The assistant writes a question of a chat under its control in its talk even with no call on.
    if (!live && !isAssistant) return;
    const release = watchWaiting();
    const told = new Set<string>();
    const waitingNow = () =>
      conversationsByActivity().filter(
        (c) => !c.test && (c.state.k === 'waiting-question' || c.state.k === 'waiting-permission'),
      );
    // What waits already when the call starts is told too, once its words arrive.
    const check = () => {
      for (const c of waitingNow()) {
        const g = openGates(gatesStore.get(c.id) ?? { questions: [], permissions: [] });
        const q = g.questions[0]?.items[0];
        const p = g.permissions[0];
        const key = `${c.id}:${q ? g.questions[0]?.id : p?.id}`;
        if (told.has(key) || (!q && !p)) continue;
        // The voice's own chat's short permission is asked by the old way (permission.ts); a long or chained one is
        // told here too, in gist, with the whole command on the screen («почему просит до сих пор»).
        if (c.id === conv && p && !q && sayable(p)) continue;
        told.add(key);
        const a = asst.current;
        if (a && (a.chats.includes(c.id) || followed.current.has(c.id)))
          a.onChat({
            kind: 'asked',
            chat: c.id,
            title: c.title || t('next.voice.cards.untitled'),
            detail: q
              ? [q.question || q.header, ...q.options.map((o, i) => `${i + 1}) ${o.label}`)].join('\n')
              : p
                ? permissionWhat(p)
                : '',
            key,
          });
        const what = q
          ? `asks: «${q.question || q.header}»; options: ${q.options.map((o, i) => `${i + 1}) ${o.label}`).join('; ')}`
          : `wants permission to run: «${(p ? permissionWhat(p) : '').slice(0, 400)}» (the whole of it is on the ` +
            'screen; tell its gist in a few words, not the command itself)';
        void controls.current?.say(
          `The chat «${c.title || 'untitled'}» ${what}. Tell the person in one or two short sentences (options by ` +
            'their short names) and ask what to answer; when they answer, hand it over.',
        );
      }
    };
    const timer = window.setInterval(check, 2000);
    const unsub = conversationsStore.subscribeAll(check);
    return () => {
      window.clearInterval(timer);
      unsub();
      release();
    };
  }, [live, isAssistant, conv, controls]);

  // The chats the voice gave work to are followed: when an agent is done, the voice tells its answer («голос
  // один на всё приложение» — a new chat made by voice, a message to another chat, an answered question).
  const followed = useRef(new Map<ConvId, IFollowed>());
  const [followTick, setFollowTick] = useState(0);
  const follow = useCallback(
    (chat: ConvId, act: number) => {
      followed.current.set(chat, {
        act,
        started: false,
        quietAt: null,
        since: Date.now(),
        speak: chat !== conv,
        keep: followed.current.get(chat)?.keep,
      });
      setFollowTick((n) => n + 1);
    },
    [conv],
  );
  // The chats under the assistant's control are followed for good: each of their turns is told when it is over.
  const controlled = assistant?.chats.join(',') ?? '';
  useEffect(() => {
    const ids = new Set(controlled ? (controlled.split(',') as ConvId[]) : []);
    for (const [id, f] of followed.current) if (f.keep && !ids.has(id)) followed.current.delete(id);
    for (const id of ids) {
      const f = followed.current.get(id);
      if (f) f.keep = true;
      else
        followed.current.set(id, {
          act: 0,
          started: false,
          quietAt: null,
          since: Date.now(),
          speak: true,
          keep: true,
        });
    }
  }, [controlled]);
  useEffect(() => {
    if ((!live && !isAssistant) || followed.current.size === 0) return;
    const channels = new Map<ConvId, () => void>();
    const check = () => {
      const now = Date.now();
      for (const [id, f] of followed.current) {
        const c = conversationsStore.get(id);
        if (!c) continue;
        if (!channels.has(id)) channels.set(id, hub.openConversation(c.machineId, id));
        const k = c.state.k;
        // A question or a permission is told by the waiting watch above: the work is not over.
        if (k === 'working' || k === 'starting' || k === 'waiting-question' || k === 'waiting-permission') {
          f.started = true;
          f.quietAt = null;
          continue;
        }
        if (!f.started) {
          if (!f.keep && now - f.since > NEVER_MS) {
            followed.current.delete(id);
            updateAct(f.act, { state: ACT.done });
          }
          continue;
        }
        f.quietAt ??= now;
        if (now - f.quietAt < SETTLE_MS) continue;
        if (f.keep) followed.current.set(id, { ...f, act: 0, started: false, quietAt: null, since: now });
        else followed.current.delete(id);
        const failed = c.lastTurn?.status === 'failed' || k === 'launch-failed';
        updateAct(f.act, { state: failed ? ACT.failed : ACT.done });
        if (!f.speak) continue;
        const last = chatLines(new ItemsBuilder(id, c.machineId).snapshot(), 1)[0];
        const answer = last?.role === 'assistant' ? spokenResult(last.text).slice(0, 1200) : '';
        asst.current?.onChat({
          kind: failed ? 'failed' : 'done',
          chat: id,
          title: c.title || t('next.voice.cards.untitled'),
          detail: last?.role === 'assistant' ? last.text : '',
        });
        void controls.current?.say(
          answer
            ? `The chat «${c.title || 'untitled'}» is done. Its answer: «${answer}». Tell the person its gist in one or ` +
                'two short sentences, as news from that chat.'
            : `The chat «${c.title || 'untitled'}» ${failed ? 'failed' : 'is done, without an answer'}. Tell the ` +
                'person in a few words.',
        );
      }
    };
    const timer = window.setInterval(check, 1000);
    check();
    return () => {
      window.clearInterval(timer);
      for (const release of channels.values()) release();
    };
  }, [live, isAssistant, followTick, controlled, controls]);

  /** The agent chat on screen, if one is: the talk follows the person there; else the talk's own chat. */
  const focusChat = (): ConvId | null => {
    // The assistant works on its focus, wherever the person is.
    if (asst.current) return asst.current.focus();
    const r = parseRoute(Router.asPath);
    if (r.kind !== ROUTE.chat) return conv;
    const c = conversationsStore.get(r.id as ConvId);
    return c && !c.test ? c.id : conv;
  };

  /** Work for a chat that is not the talk's own: a message to it, followed. */
  const toChat = (id: ConvId, text: string, control?: TVoiceControl) => {
    const c = conversationsStore.get(id);
    if (!c || !text.trim()) return;
    const desktop = control?.(id, c.machineId);
    sendMessage(c.machineId, {
      conversationId: id,
      text,
      attachments: [],
      mode: sendModeNow(id),
      ...(desktop ? { desktop } : {}),
    });
    asst.current?.onChat({
      kind: 'sent',
      chat: id,
      title: c.title || t('next.voice.cards.untitled'),
      detail: text,
    });
    follow(
      id,
      addAct(
        t('next.voice.acts.send', { title: c.title || t('next.voice.cards.untitled') }),
        ACT.waiting,
        id,
      ),
    );
  };

  /** Says the next part of a long reading, or ends it. */
  const readOn = useCallback((say: IVoiceLiveControls['say']) => {
    const r = reading();
    if (!r || r.paused) return;
    const part = readingSent.current ? nextPart() : (r.parts[r.at] ?? null);
    const now = reading();
    if (part === null || !now) {
      readingSent.current = false;
      return;
    }
    readingSent.current = true;
    void say(readInstruction(part, now.at, now.parts.length));
  }, []);

  /** The text a read_aloud action asks for: given, or the chat's last answer. */
  const readSource = (a: IRouteAction): string => {
    if (a.text && a.source !== 'chat' && a.source !== 'answer') return a.text;
    const target = (a.chat && conversationsStore.get(a.chat as ConvId)) || null;
    const id = target?.id ?? conv;
    if (!id) return a.text ?? '';
    const m = target?.machineId ?? machine;
    const last = chatLines(new ItemsBuilder(id, m).snapshot(), 6)
      .filter((l) => l.role === 'assistant')
      .pop();
    return last?.text ?? a.text ?? '';
  };

  /** A task through the router (voice-router.ts): the plan done here; false when the old way should take it. */
  const routed = async (
    task: IVoiceTask & { control?: TVoiceControl },
    say: IVoiceLiveControls['say'],
    toAgent: (text?: string, allowControl?: boolean) => void,
  ): Promise<boolean> => {
    // The chat on screen is the current one: the voice works where the person is, not where the talk began.
    const control = task.control ?? captureVoiceControl(asst.current?.focus() ?? conv, machine);
    const direct = await desktopWords(
      task.said?.trim() || task.text,
      machine,
      asst.current?.setFocus,
      !!task.said?.trim(),
      control,
    ).catch(() => 'Команда не выполнена. Проверьте права и подключение.');
    if (direct !== null) {
      asst.current?.said?.(direct);
      void say(`Say only this status: «${direct}»`, task.id);
      return true;
    }
    const focus = focusChat();
    const away = focus !== null && focus !== conv;
    const here = away ? null : chatHere;
    const ctx = {
      machine,
      conv: isAssistant ? null : focus,
      screen: here
        ? `route: ChatGPT talk «${here}» (a plain talk: it answers and writes texts; it has no machine)`
        : '',
      history: history.current.length ? history.current : (asst.current?.seedHistory?.() ?? []),
      theme: resolvedTheme,
      sidebarFolded: railFolded,
      ...(voiceState?.ready ? { voices: voiceState.voices, voiceNow: voiceState.voice } : {}),
      ...(isAssistant ? { mode: 'assistant' as const, focus } : {}),
    };
    // A simple command (the theme, a page, a chat by name) is done at once, without the model (voice-quick.ts).
    const quickCtx = {
      chats: conversationsByActivity()
        .filter((c) => !c.test)
        .map((c) => ({ id: c.id, title: c.title || '' })),
      readingPaused: reading()?.paused === true,
      overBoard,
    };
    let plan =
      quickPlan(task.said?.trim() || task.text, quickCtx) ??
      (task.said ? quickPlan(task.text, quickCtx) : null);
    if (!plan) {
      try {
        plan = await routeVoice(machine, routeRequest(task.text, task.said, ctx));
      } catch {
        return false;
      }
    }
    // What the router looked at before it answered: the assistant's talk notes it, folded.
    const talk = asst.current;
    if (isAssistant && talk) {
      for (const id of plan.read ?? []) {
        const title = conversationsStore.get(id as ConvId)?.title || t('next.voice.cards.untitled');
        talk.onChat({ kind: 'note', chat: id as ConvId, title: t('next.voice.assistant.read', { title }) });
      }
      const found = (plan.recalled ?? []).filter((r) => !r.startsWith('(nothing found'));
      if (found.length)
        talk.onChat({
          kind: 'note',
          chat: null,
          title: t('next.voice.assistant.recalled', { count: found.length }),
          detail: found.join('\n\n'),
        });
    }
    // The assistant has no chat of its own: its «agent» is work for its focus or a new chat (work below).
    const toWork = (text: string) =>
      isAssistant ? void work(text) : away ? toChat(focus, text) : toAgent(text, false);
    const onlyAgent = plan.actions.length > 0 && plan.actions.every((a) => a.do === 'agent');
    if (onlyAgent) {
      const text = plan.actions.map((a) => a.text).join('\n');
      // The assistant's «agent» never means «this chat»: the focus, or a new chat.
      // Only a task for this chat may use its existing link. A plan with a
      // transition, a named recipient or a new chat never inherits it.
      const local = plan.actions.every((a) => !a.chat || a.chat === focus);
      if (isAssistant) return work(text, local ? control : undefined);
      if (away) toChat(focus, text);
      else toAgent(text, local);
      return true;
    }
    const ok = await runPlan(plan, {
      ...planHands(focus),
      chatHere: here,
      toAgent: toWork,
      show: (what, a) => {
        if (what === 'chats') {
          showOnVoiceStage(
            <ChatsCard
              chats={conversationsByActivity()
                .filter((c) => !c.test)
                .slice(0, 30)}
              onOpen={(c) => goTo({ kind: ROUTE.chat, id: c.id })}
            />,
            t('next.voice.cards.chats'),
          );
          return;
        }
        const text = what === 'chat' ? readSource({ ...a, source: 'chat' }) : (a.text ?? '');
        if (text) showOnVoiceStage(<TextCard text={text} />, t('next.voice.cards.text'));
      },
      readAloud: (a) => {
        if (a.source === 'resume') {
          // The plan's line («продолжаю») is said first; the part follows when it is over (onLine).
          resumeReading();
          readingSent.current = false;
          return;
        }
        const text = readSource(a);
        if (!text.trim() || !startReading(t('next.voice.cards.reading'), text)) return;
        addAct(t('next.voice.acts.reading'));
        readingSent.current = false;
        showOnVoiceStage(
          <ReadingCard
            onResume={() => {
              readingSent.current = false;
              readOn(say);
            }}
          />,
          t('next.voice.cards.reading'),
        );
        // The plan's line first («читаю»), then the text: the part goes when that line is over (onLine).
      },
      stop: () => {
        stopReading();
        // The goodbye is said first; then the call ends.
        window.setTimeout(() => controls.current?.end?.(), 3500);
      },
    });
    if (!ok) return false;
    void say(`Say just this to the person, in a few words: «${plan.say}»`, task.id);
    if (plan.say) asst.current?.said?.(plan.say);
    return true;
  };

  /** The hands a plan is done with, besides the cards and the reading (routed adds them). */
  const planHands = (focus: ConvId | null): IPlanHands => {
    const cur = focus ? conversationsStore.get(focus) : undefined;
    const a = asst.current;
    return {
      machine,
      conv: focus,
      chatHere: null,
      follow,
      folder: cur?.cwd ?? startFolder([...conversationsByActivity()], machine),
      setTheme,
      sidebarFolded: railFolded,
      toAgent: (text) => (text ? toChat(focus as ConvId, text) : undefined),
      show: () => undefined,
      readAloud: () => undefined,
      stop: () => window.setTimeout(() => controls.current?.end?.(), 3500),
      ...(a ? { assistant: true, onChat: a.onChat, focus: a.setFocus } : {}),
    };
  };

  /** The assistant's work with no plan: to the chat in focus, or a new chat when nothing is in focus. */
  const work = async (text: string, control?: TVoiceControl): Promise<boolean> => {
    if (!text.trim()) return false;
    const focus = asst.current?.focus() ?? null;
    if (focus && conversationsStore.get(focus)) {
      toChat(focus, text, control);
      return true;
    }
    return newChatWith(text, planHands(null));
  };

  const onLine = (line: IVoiceLine) => {
    if (!line.done || !line.text.trim()) return;
    history.current = [
      ...history.current,
      `${line.role === 'user' ? 'person' : 'voice'}: ${line.text}`,
    ].slice(-12);
    const r = reading();
    if (!r || !controls.current) return;
    // The person spoke: the reading waits for them («продолжи» goes on); the voice finished a part: the next one.
    if (line.role === 'user') {
      if (!r.paused) pauseReading();
      readingSent.current = false;
      return;
    }
    if (!r.paused) readOn(controls.current.say);
  };
  const onBegin = () => {
    setLive(true);
    if (history.current.length === 0) {
      history.current = asst.current?.seedHistory?.() ?? [];
    }
  };
  const onEnd = () => {
    setLive(false);
    stopReading();
    clearActs();
    followed.current.clear();
    showOnVoiceStage(null);
    history.current = [];
  };
  return { route: routed, work, onLine, onBegin, onEnd };
};
