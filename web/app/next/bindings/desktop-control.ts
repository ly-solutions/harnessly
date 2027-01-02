import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { nativeShell, nativeShellNow } from '@/next/lib/native/native';
import type { NativeEvents } from '@/next/lib/native/schema.gen';
import {
  observeVoiceControl,
  voiceNow,
  setVoiceExpanded,
  markWakeStart,
} from '@/next/features/voice-live/field';
import { askAssistant, type IAssistantClip } from '@/next/features/voice-live/assistant-call';
import type { IWakeSpeech } from '@/next/features/voice-live/wake';
import { assistantClip, phraseAccess, type PhraseAccess } from './desktop-phrase';
import type { ConvId, MachineId, Conversation } from '@/next/protocol/v2';
import type { IVoiceState } from '@/next/features/voice-live/api';
import { conversationsStore } from '@/next/stores/conversations';
import { linkControl, needChat, desktopWords, controlOrigin, sendControlText } from './desktop-commands';
import { controlCommand } from './control-words';
import { sendToControlChat } from './control-chat';
import { commandGrant, runCommandSession } from './command-session';
import {
  abortDirectPoll,
  runDirectComputer,
  stopDirectComputer,
  warmDirectComputer,
} from './direct-computer';
import { desktopDictation, isDictationAction } from './desktop-dictation';

interface Context {
  onConsent?: (id?: string) => void;
  onPanel?: (shown: boolean) => void;
  onHandsFree?: (supported: boolean) => void;
  home: MachineId | null;
  chat: Pick<Conversation, 'id' | 'title' | 'machineId' | 'lastTurn'> | null;
}

let wake: ((speech?: IWakeSpeech) => void) | null = null;
export function wakeDesktop(speech?: IWakeSpeech) {
  if (!wake) return false;
  wake(speech);
  return true;
}

/** Never send key fragments, voice context or credentials through the desktop bridge. */
export const voiceChoices = (s: IVoiceState) => ({
  route: s.provider || s.route,
  key: s.hasKey && s.hasGeminiKey !== undefined,
  gemini: !!s.hasGeminiKey,
  subscription: s.signedIn && s.hasGeminiKey !== undefined,
});

// Only the primary, active page owns wake detection. A detached chat may still use its voice button.
export function useDesktopControl(ctx: Context): boolean {
  const ref = useRef(ctx);
  const clip = useRef<IAssistantClip | null>(null);
  const dictation = useRef<ReturnType<typeof desktopDictation> | null>(null);
  const dictationBoundToChat = useRef(false);
  const [recording, setRecording] = useState<string | null>(null);
  const [session, setSession] = useState<ReturnType<typeof commandGrant>>(null);
  const firstCommand = useRef<IAssistantClip | undefined>(undefined);
  const [active, setActive] = useState(false);
  const [system, setSystem] = useState(false);
  const [enabled, setEnabled] = useState(false);
  const id = ctx.chat?.id ?? null,
    title = ctx.chat?.title ?? '',
    machine = ctx.chat?.machineId ?? null;
  const waiting = useRef<{ chat: ConvId; turn?: string; unsub?: () => void } | null>(null);
  useLayoutEffect(() => {
    const before = ref.current;
    const chatChanged = before.chat?.id !== ctx.chat?.id || before.chat?.machineId !== ctx.chat?.machineId;
    if (chatChanged) linkControl(null);
    if (chatChanged || before.home !== ctx.home) {
      clip.current?.cancel();
      if (before.home !== ctx.home || dictationBoundToChat.current) dictation.current?.cancel();
    }
    ref.current = ctx;
  });
  const commandMachine = session?.machine ?? ctx.home ?? ctx.chat?.machineId ?? null;
  useEffect(() => {
    if (!session) return;
    const native = nativeShellNow();
    if (!native) return;
    const first = firstCommand.current;
    firstCommand.current = undefined;
    warmDirectComputer(commandMachine);
    const cancel = runCommandSession(
      session,
      commandMachine,
      (op, args) => native.call('desktop.call', { op, args }),
      first,
    );
    window.addEventListener('pagehide', cancel);
    window.addEventListener('offline', cancel);
    return () => {
      window.removeEventListener('pagehide', cancel);
      window.removeEventListener('offline', cancel);
      cancel();
    };
  }, [session, commandMachine]);
  // React runs the unmounted WakeWord's passive cleanup before this effect opens the microphone.
  useEffect(() => {
    if (recording && dictation.current?.requestId === recording) void dictation.current.start();
  }, [recording]);
  useEffect(() => {
    let gone = false;
    const stops: Array<() => void> = [];
    void nativeShell().then(async (native) => {
      if (gone) return;
      if (native?.has('desktop.detached')) return;
      if (!native?.has('desktop.control')) {
        setActive(true);
        return;
      }
      const call = (op: string, args: Record<string, unknown> = {}) =>
        native.call('desktop.call', { op, args });
      const notify = (notice: string) => call('control.context', { notice }).catch(() => undefined);
      const clearWaiting = () => {
        waiting.current?.unsub?.();
        waiting.current = null;
      };
      const watchReply = (targetChat: ConvId, prevTurn?: string) => {
        clearWaiting();
        const deliver = (conv: Conversation | undefined) => {
          const t = conv?.lastTurn;
          if (!t || !waiting.current || waiting.current.chat !== targetChat) return;
          if (waiting.current.turn === t.id || t.status === 'live') return;
          clearWaiting();
          const reply = t.snippet.trim() || (t.status === 'done' ? 'Готово' : 'Проверьте ответ в чате.');
          void call('control.context', { reply: reply.slice(0, 180), chat: targetChat }).catch(
            () => undefined,
          );
        };
        const unsub = conversationsStore.subscribeKey(targetChat, () => {
          if (!gone) deliver(conversationsStore.get(targetChat));
        });
        waiting.current = { chat: targetChat, turn: prevTurn, unsub };
        deliver(conversationsStore.get(targetChat));
      };
      let version = 0;
      let frontmost = false;
      let eligible = false;
      let continuous = false;
      let access: PhraseAccess | null = null;
      let sequence = 0;
      const syncCommands = (state: { handsFree?: unknown; commandSession?: unknown }, allowed: boolean) => {
        if (typeof state.handsFree !== 'boolean') return;
        if (!continuous) ref.current.onHandsFree?.(true);
        continuous = true;
        const next = allowed ? commandGrant(state.commandSession) : null;
        setSession((old) =>
          old?.id === next?.id &&
          old?.generation === next?.generation &&
          old?.chat === next?.chat &&
          old?.machine === next?.machine
            ? old
            : next,
        );
      };
      const receive = (raw: unknown) => {
        const next = eligible ? phraseAccess(raw) : null;
        if (
          next?.id === access?.id &&
          next?.chat === access?.chat &&
          next?.machine === access?.machine &&
          next?.route === access?.route &&
          eligible
        )
          return;
        sequence++;
        clip.current?.cancel();
        access = next;
        ref.current.onConsent?.(next?.id);
      };
      stops.push(
        native.on('desktop.state', (s) => {
          if (s.controlActive === false) linkControl(null);
          if (s.controlActive === false || s.controlPanel === false) dictation.current?.cancel();
          if (typeof s.controlActive === 'boolean') {
            version++;
            frontmost = s.controlActive;
            eligible = s.controlActive && !s.systemWake;
            receive(s.phrase);
            const panelOpen = s.controlActive && s.controlPanel === true;
            ref.current.onPanel?.(panelOpen);
            setActive(s.controlActive);
            setSystem(s.systemWake === true);
            syncCommands(s, panelOpen);
            if (panelOpen) warmDirectComputer(ref.current.home ?? ref.current.chat?.machineId ?? null);
          } else {
            syncCommands(s, frontmost && s.controlPanel !== false);
          }
        }),
      );
      const front = (await call('control.active').catch(() => null)) as {
        active: boolean;
        systemWake: boolean;
        phrase?: unknown;
        controlPanel?: boolean;
        handsFree?: unknown;
        commandSession?: unknown;
      } | null;
      if (gone) return;
      if (!version) {
        frontmost = front?.active === true;
        eligible = front?.active === true && !front.systemWake;
        receive(front?.phrase);
        const panelOpen = front?.active === true && front.controlPanel === true;
        ref.current.onPanel?.(panelOpen);
        setActive(front?.active === true);
        setSystem(front?.systemWake === true);
        if (front) syncCommands(front, panelOpen);
        if (panelOpen) warmDirectComputer(ref.current.home ?? ref.current.chat?.machineId ?? null);
      }
      setEnabled(true);
      let compact = false,
        saving = false;
      const start = (byWake: boolean, audio?: IAssistantClip) => {
        const { chat, home } = ref.current;
        const target = chat?.machineId ?? home;
        if (!target || voiceNow() || audio?.signal.aborted) {
          audio?.cancel();
          return;
        }
        if (byWake) markWakeStart();
        compact = true;
        if (audio) askAssistant(target, chat?.id ?? null, audio);
        else askAssistant(target, chat?.id ?? null);
      };
      wake = (speech) => {
        if (
          !eligible ||
          gone ||
          dictation.current ||
          voiceNow() ||
          (clip.current && !clip.current.signal.aborted)
        ) {
          speech?.samples.fill(0);
          return;
        }
        const now = ref.current;
        const grant = access;
        const ticket = ++sequence;
        const current = () =>
          !gone &&
          eligible &&
          sequence === ticket &&
          access === grant &&
          ref.current.home === now.home &&
          ref.current.chat?.id === now.chat?.id &&
          ref.current.chat?.machineId === now.chat?.machineId;
        if (
          speech &&
          (!grant ||
            grant.id !== speech.consent ||
            grant.chat !== now.chat?.id ||
            grant.machine !== now.chat.machineId)
        ) {
          speech.samples.fill(0);
          return;
        }
        const target =
          speech && grant
            ? { phrase: grant.id, chat: grant.chat, machine: grant.machine, route: grant.route }
            : {};
        const audio =
          speech && grant
            ? assistantClip(
                grant,
                speech,
                current,
                async () => (await call('control.phrase', target)) === true,
              )
            : undefined;
        if (audio) clip.current = audio;
        void call('control.woke', target)
          .then((allowed) => {
            if (current() && (audio ? allowed === true : allowed !== false)) start(true, audio);
            else audio?.cancel();
          })
          .catch(() => audio?.cancel());
      };
      stops.push(
        observeVoiceControl(({ floor }) => {
          if (floor) dictation.current?.cancel();
          if (compact && floor) {
            compact = false;
            setVoiceExpanded(false);
          }
        }),
      );
      const seen = new Set<string>();
      const cancel = () => dictation.current?.cancel();
      window.addEventListener('pagehide', cancel);
      window.addEventListener('offline', cancel);
      stops.push(() => {
        window.removeEventListener('pagehide', cancel);
        window.removeEventListener('offline', cancel);
      });
      const dictate = ({ phase, requestId, chat, machine }: NativeEvents['desktop.dictation']) => {
        const pending = dictation.current;
        const home = ref.current.home;
        const target = machine ?? home ?? ref.current.chat?.machineId;
        const current = () =>
          !gone &&
          frontmost &&
          !voiceNow() &&
          ref.current.home === home &&
          (chat === null
            ? machine === null || machine === home
            : ref.current.chat?.id === chat && ref.current.chat.machineId === machine);
        if (phase !== 'start') {
          if (pending?.requestId !== requestId) return;
          if (phase === 'cancel') pending.discard();
          else if (current()) pending.finish();
          else pending.cancel();
          return;
        }
        if (seen.has(requestId)) return;
        seen.add(requestId);
        if (!target || pending || !current()) {
          void call('control.dictation', { requestId, phase: 'error' }).catch(() => undefined);
          return;
        }
        sequence++;
        clip.current?.cancel();
        dictationBoundToChat.current = chat !== null;
        dictation.current = desktopDictation(requestId, target, current, call, () => {
          dictation.current = null;
          dictationBoundToChat.current = false;
          if (!gone) setRecording(null);
        });
        setRecording(requestId);
      };
      if (native.has('desktop.dictation')) {
        stops.push(
          native.on('desktop.dictation', (event) => {
            if (!gone && isDictationAction(event)) dictate(event);
          }),
        );
      }
      stops.push(
        native.on('desktop.control', (event) => {
          if (gone) return;
          const { chat, home } = ref.current;
          const target = chat?.machineId ?? home;
          const handle = async () => {
            switch (event.action) {
              case 'disarm':
                linkControl(null);
                return;
              case 'guest': {
                if (
                  !chat ||
                  chat.id !== event.chat ||
                  chat.machineId !== event.machine ||
                  voiceNow() ||
                  controlOrigin(chat.id, chat.machineId)
                )
                  return notify('Проверьте чат и связь с компьютером.');
                const { queueGuestBrowser } = await import('./control-guest-browser');
                if (gone || ref.current.chat?.id !== chat.id || ref.current.chat.machineId !== chat.machineId)
                  return;
                const accepted = await queueGuestBrowser(chat.id, chat.machineId, event);
                if (gone || ref.current.chat?.id !== chat.id) return;
                if (accepted) watchReply(chat.id, chat.lastTurn?.id);
                return notify(
                  accepted
                    ? 'Задача для чистого браузера в очереди'
                    : 'Отправка не подтверждена. Проверьте чат.',
                );
              }
              case 'stop':
                cancel();
                sequence++;
                clip.current?.cancel();
                linkControl(null);
                voiceNow()?.end();
                void stopDirectComputer(target);
                return;
              case 'arm': {
                if (
                  !chat ||
                  chat.id !== event.chat ||
                  chat.machineId !== event.machine ||
                  !event.device ||
                  !/^dv_[a-zA-Z0-9]{6,64}$/.test(event.device)
                )
                  return;
                linkControl({ chat: chat.id, machine: chat.machineId, device: event.device });
                const { warmLiveSession } = await import('@/next/features/chat/live-session-ahead');
                if (controlOrigin(chat.id, chat.machineId))
                  warmLiveSession(chat.machineId, chat.id, Date.now(), true);
                return;
              }
              case 'shortcut':
              case 'voice': {
                cancel();
                sequence++;
                clip.current?.cancel();
                const talk = voiceNow();
                if (talk) talk.end();
                else start(event.action === 'shortcut');
                return;
              }
              case 'voiceSettings': {
                const { goTo, ROUTE } = await import('@/next/routes/routes');
                goTo({ kind: ROUTE.settings, section: 'voice' });
                await call('control.reveal');
                return;
              }
              case 'inspect':
              case 'provider': {
                if (!target || saving) return;
                const { loadVoiceState, saveVoiceSettings, settingsOf } =
                  await import('@/next/features/voice-live/api');
                if (saving) return;
                const provider = event.provider;
                if (
                  event.action === 'provider' &&
                  (!provider || voiceNow() || (chat?.id ?? null) !== event.chat)
                )
                  return;
                saving = true;
                try {
                  let state = await loadVoiceState(target);
                  if (gone || (ref.current.chat?.machineId ?? ref.current.home) !== target) return;
                  if (provider && event.action === 'provider') {
                    if (!voiceChoices(state)[provider])
                      return notify('Сначала подключите голосовой сервис в настройках.');
                    state = await saveVoiceSettings(target, {
                      ...settingsOf(state),
                      provider,
                      subscription: provider === 'subscription',
                    });
                    if (state.provider !== provider) return notify('Сервис не подтвердил переключение.');
                  }
                  if (!gone && (ref.current.chat?.machineId ?? ref.current.home) === target)
                    await call('control.context', { provider: voiceChoices(state) });
                } finally {
                  saving = false;
                }
                return;
              }
              case 'wake': {
                if (!home) return notify('Выберите машину в Harnessly.');
                const { loadVoiceState, saveVoiceWake } = await import('@/next/features/voice-live/api');
                const state = await loadVoiceState(home);
                if (!state.ready || !state.wake) return notify('Сначала настройте голос в приложении.');
                await saveVoiceWake(home, { ...state.wake, on: !state.wake.on });
                return;
              }
              case 'text': {
                if (!event.text) return;
                const parsed = !event.chat ? controlCommand(event.text) : null;
                const response = parsed?.kind === 'computer' ? null : await desktopWords(event.text, home);
                const talk = voiceNow();
                if (response && response !== needChat) return notify(response);
                if (talk) {
                  talk.typed(event.text);
                  return;
                }
                if (!event.chat) {
                  const directText = parsed?.kind === 'computer' && parsed.words ? parsed.words : event.text;
                  const directMachine =
                    (event.machine as MachineId | null) ?? home ?? chat?.machineId ?? null;
                  if (directMachine) {
                    const extra = event as { app?: string };
                    const direct = await runDirectComputer(directMachine, {
                      text: directText,
                      ...(event.device ? { device: event.device } : {}),
                      ...(typeof extra.app === 'string' && extra.app ? { app: extra.app } : {}),
                      onStatus: (st) => {
                        if (gone) return;
                        void call('control.context', {
                          directRunning: st.running,
                          ...(st.running
                            ? { notice: st.text.slice(0, 180) }
                            : { reply: st.text.slice(0, 180) }),
                        }).catch(() => undefined);
                      },
                    });
                    if (gone) return;
                    if (direct.ok) return;
                    if (!direct.unsupported) {
                      await notify(direct.message);
                      return;
                    }
                  }
                  const sent = await sendToControlChat(directText, home ?? chat?.machineId ?? null);
                  if (gone) return;
                  if (sent) {
                    watchReply(sent.chat, sent.turn);
                    await notify('Отправлено в «Управление»');
                  } else {
                    await notify('Не удалось отправить команду. Проверьте подключение машины.');
                  }
                  return;
                }
                const explicit =
                  conversationsStore.get(event.chat as ConvId) ??
                  (chat && chat.id === event.chat ? chat : null);
                if (
                  explicit &&
                  (!('test' in explicit) || !explicit.test) &&
                  (!event.machine || explicit.machineId === event.machine) &&
                  sendControlText(explicit.id, explicit.machineId, event.text)
                ) {
                  watchReply(explicit.id, explicit.lastTurn?.id);
                  await notify('Отправлено в чат');
                } else return notify('Чат недоступен. Команда не отправлена.');
              }
            }
          };
          void handle().catch(() => notify('Не удалось выполнить команду. Проверьте подключение и доступы.'));
        }),
      );
    });
    return () => {
      gone = true;
      abortDirectPoll();
      waiting.current?.unsub?.();
      waiting.current = null;
      dictation.current?.discard();
      clip.current?.cancel();
      stops.forEach((stop) => stop());
      linkControl(null);
      wake = null;
    };
  }, []);
  useEffect(() => {
    if (!enabled || !active) return;
    return observeVoiceControl(({ floor, wake, reply }) => {
      void nativeShellNow()
        ?.call('desktop.call', {
          op: 'control.context',
          args: { context: { chat: id, title, machine, floor, wake, guest: true }, reply, chat: id },
        })
        .catch(() => undefined);
    });
  }, [enabled, active, id, title, machine]);
  const turn = ctx.chat?.lastTurn;
  useEffect(() => {
    if (
      !enabled ||
      !active ||
      !turn ||
      !waiting.current ||
      waiting.current.chat !== id ||
      waiting.current.turn === turn.id ||
      turn.status === 'live'
    )
      return;
    waiting.current.unsub?.();
    waiting.current = null;
    const reply = turn.snippet.trim() || (turn.status === 'done' ? 'Готово' : 'Проверьте ответ в чате.');
    void nativeShellNow()
      ?.call('desktop.call', { op: 'control.context', args: { reply: reply.slice(0, 180), chat: id } })
      .catch(() => undefined);
  }, [enabled, active, turn, id]);
  return active && !system && !recording && !session;
}
