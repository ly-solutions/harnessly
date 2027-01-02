// One voice call: WebRTC for OpenAI or a PCM socket for Gemini, the machine's events for transcripts
// and tasks, and the loudness of whoever speaks for the orb.
import { journal } from '@/next/core/journal';
import { callStyle, styleFromWords } from '@/next/features/voice-live/style';
import { useCallback, useEffect, useRef, useState } from 'react';
import { refusalCode } from '@/next/features/chatgpt/api';
import {
  callAudioSocket,
  followCall,
  hangCall,
  loadVoiceState,
  sayInCall,
  startCall,
  VOICE_ROUTE,
  type IVoiceEvent,
  type IVoiceState,
  type TVoiceMode,
} from '@/next/features/voice-live/api';
import { BARGE_START, bargeBar, bargeStep } from '@/next/features/voice-live/barge';
import { dropEcho } from '@/next/features/voice-live/echo';
import { createWakeAudio, type IWakeClip } from '@/next/features/voice-live/wake-audio';
import {
  joinMachineSound,
  MACHINE_STATE,
  machineSoundWorks,
  preferMachine,
  prefersMachine,
  type IMachineSound,
} from '@/next/features/voice-live/machine-sound';
import type { MachineId } from '@/next/protocol/v2';
import { voicePrefs } from '@/next/stores/voice';

export const CALL = {
  idle: 'idle',
  connecting: 'connecting',
  live: 'live',
  ended: 'ended',
  failed: 'failed',
} as const;
export type TCall = (typeof CALL)[keyof typeof CALL];

/** Who has the floor now. */
export const FLOOR = { listening: 'listening', thinking: 'thinking', speaking: 'speaking' } as const;
export type TFloor = (typeof FLOOR)[keyof typeof FLOOR];

/** Why a call did not start or broke. */
export const VOICE_FAIL = {
  off: 'off',
  noLogin: 'noLogin',
  geminiKey: 'geminiKey',
  geminiQuota: 'geminiQuota',
  geminiFailed: 'geminiFailed',
  geminiGoAway: 'geminiGoAway',
  providerChanged: 'providerChanged',
  mic: 'mic',
  refused: 'refused',
  broken: 'broken',
  /** The sound did not come through in time: the device tried the voice server's addresses and none answered. */
  silent: 'silent',
  /** The voice server's answer named no address the device could try. */
  noRoute: 'noRoute',
} as const;
export type TVoiceFail = (typeof VOICE_FAIL)[keyof typeof VOICE_FAIL];

export interface IVoiceLine {
  role: 'user' | 'assistant';
  text: string;
  done: boolean;
}

export interface IVoiceTask {
  id: string;
  /** The voice's instruction for the task (its own words). */
  text: string;
  /** What the person said for it, word for word, as heard: the agent gets these, the voice's words only as a note. */
  said?: string;
}

/** The voice's words that promise work: «смотрю», «сделаю», «передаю», «сейчас поправлю». */
const PROMISE_RE =
  /(^|[^а-яё])(смотрю|посмотрю|гляну|передаю|передам|передал|сделаю|делаю|поправлю|исправлю|займусь|запускаю|проверю|сейчас покажу)([^а-яё]|$)/i;
/** Whether a line of the voice promises work. */
export const promises = (text: string): boolean => PROMISE_RE.test(text.toLowerCase());
/** How long a promise waits for the voice's own hand-over before the page hands the words over itself. */
export const PROMISE_WAIT_MS = 2000;

/** How many of the voice's last lines its echo is looked for in. */
const ECHO_LINES = 6;

/**
 * The person's words since the line `from`: what they said for the task the voice hands over now, without the voice's
 * own words the microphone heard back (echo.ts).
 */
export const saidSince = (lines: readonly { role: string; text: string }[], from: number): string => {
  const voice = lines
    .filter((l) => l.role === 'assistant')
    .slice(-ECHO_LINES)
    .map((l) => l.text);
  return lines
    .slice(from)
    .filter((l) => l.role === 'user')
    .map((l) => dropEcho(l.text, voice))
    .filter(Boolean)
    .join(' ');
};

interface IOptions {
  machine: MachineId;
  mode: TVoiceMode;
  voice: string;
  /** The model to call with; '' leaves it to the machine's settings. */
  model: string;
  /** A few lines about where the voice was opened. */
  context: () => string;
  /** What the call starts knowing beside the context: the chat it was opened from and the screen (voice-screen.ts). */
  primer?: () => { conv?: string; screen?: string };
  /** Speaking over the voice stops it (barge.ts); off in Settings, the voice talks on. */
  barge?: boolean;
  onTask?: (
    task: IVoiceTask,
    say: (text: string, task?: string, speak?: boolean) => Promise<boolean>,
  ) => void;
  /** The call is over: what was said, in order. */
  onEnd?: (lines: IVoiceLine[]) => void;
  /** The call is ready: in place of the greeting (the digest's reader starts reading). */
  onReady?: () => void;
  /** A line is over: who said it and what. */
  onTurn?: (role: IVoiceLine['role'], text: string) => void;
}

/** A provider may refuse at setup (HTTP) or during a live call (a final error event). */
const providerFail = (code?: string): TVoiceFail | undefined => {
  if (code === 'voice_gemini_key') return VOICE_FAIL.geminiKey;
  if (code === 'voice_gemini_quota') return VOICE_FAIL.geminiQuota;
  if (code === 'voice_gemini_failed') return VOICE_FAIL.geminiFailed;
  if (code === 'voice_gemini_go_away') return VOICE_FAIL.geminiGoAway;
  if (code === 'voice_provider_changed') return VOICE_FAIL.providerChanged;
};

const failOf = (error: unknown): TVoiceFail => {
  if (error instanceof DOMException && (error.name === 'NotAllowedError' || error.name === 'NotFoundError'))
    return VOICE_FAIL.mic;
  const code = refusalCode(error);
  if (code === 'voice_off') return VOICE_FAIL.off;
  if (code === 'voice_no_login') return VOICE_FAIL.noLogin;
  if (code === 'voice_refused' || code === 'voice_unreached') return VOICE_FAIL.refused;
  return providerFail(code) ?? VOICE_FAIL.broken;
};

/** How long a call may connect before the person is told it did not. */
const CONNECT_MS = 15_000;
/** How long a direct call may connect before it is made again over the machine: the direct way connects in a second
 *  where it works at all. */
const DIRECT_MS = 8_000;
/** The audio socket and the last SSE (possibly a provider refusal) can finish in either order. */
const END_EVENT_MS = 500;

/** The candidates of an SDP as kinds only, «udp host ×2, tcp host» — no address leaves the page. */
export const candidateKinds = (sdp: string | undefined): string => {
  const kinds = new Map<string, number>();
  for (const m of (sdp ?? '').matchAll(/^a=candidate:\S+ \d+ (\S+) \d+ \S+ \d+ typ (\S+)/gm)) {
    const k = `${m[1].toLowerCase()} ${m[2]}`;
    kinds.set(k, (kinds.get(k) ?? 0) + 1);
  }
  return [...kinds].map(([k, n]) => (n > 1 ? `${k} ×${n}` : k)).join(', ') || 'none';
};

/** Why a call that did not connect in time did not: the voice server named no address, or none of them answered. */
export const silentFail = (remoteSdp: string | undefined): TVoiceFail =>
  candidateKinds(remoteSdp) === 'none' ? VOICE_FAIL.noRoute : VOICE_FAIL.silent;

/** What the voice is asked to say first: it proves the sound goes both ways. */
const GREETING =
  'Greet the person in one short sentence in Russian and say you are listening. Do not ask anything else.';

const gathered = (pc: RTCPeerConnection) =>
  new Promise<void>((resolve) => {
    if (pc.iceGatheringState === 'complete') return resolve();
    const timer = setTimeout(resolve, 2500);
    pc.addEventListener('icegatheringstatechange', () => {
      if (pc.iceGatheringState !== 'complete') return;
      clearTimeout(timer);
      resolve();
    });
  });

/** The loudness (0…1) of a stream, read on demand. */
const meter = (ctx: AudioContext, stream: MediaStream) => {
  const analyser = ctx.createAnalyser();
  analyser.fftSize = 1024;
  ctx.createMediaStreamSource(stream).connect(analyser);
  const buf = new Float32Array(analyser.fftSize);
  return () => {
    analyser.getFloatTimeDomainData(buf);
    let sum = 0;
    for (const v of buf) sum += v * v;
    return Math.min(1, Math.sqrt(sum / buf.length) * 4);
  };
};

/** The lines with a transcript piece added: to the speaker's open line, else as a new one. */
export const addPiece = (
  all: readonly IVoiceLine[],
  role: IVoiceLine['role'],
  text: string,
  done: boolean,
): IVoiceLine[] => {
  const at = all.findLastIndex((l) => l.role === role && !l.done);
  if (at >= 0) {
    const was = all[at];
    const merged = done ? text || was.text : was.text + text;
    return [...all.slice(0, at), { role, text: merged, done }, ...all.slice(at + 1)];
  }
  return text.trim() ? [...all, { role, text, done }] : [...all];
};

/** How a call's sound goes: straight between the page and the voice, or over the machine (machine-sound.ts). */
export const VIA = { direct: 'direct', machine: 'machine' } as const;
export type TVia = (typeof VIA)[keyof typeof VIA];
type TCallState = Pick<IVoiceState, 'route' | 'relay' | 'barge'>;
type TStart = (
  model?: string,
  via?: TVia,
  voice?: string,
  state?: TCallState,
  clip?: IWakeClip,
) => Promise<void>;

// Reserve before permission prompts. Even a failed attempt must never migrate to another call.
const claimed = new WeakSet<IWakeClip>();

interface ILive {
  id: string | null;
  /** The page's own peer connection; null when the sound goes over the machine. */
  pc: RTCPeerConnection | null;
  /** The sound over the machine; null on the direct way. */
  sound: IMachineSound | null;
  mic: MediaStream | null;
  wake?: ReturnType<typeof createWakeAudio>;
  ctx: AudioContext;
  audio: HTMLAudioElement;
  unfollow: () => void;
  timer: ReturnType<typeof setTimeout> | undefined;
  frame: number;
  /** The route the call took: the key route takes cancels on its data channel. */
  route: IVoiceState['route'];
  via: TVia;
}

export const useVoiceCall = ({
  machine,
  mode,
  voice,
  model,
  context,
  primer,
  barge: bargeOn,
  onTask,
  onEnd,
  onReady,
  onTurn,
}: IOptions) => {
  const [call, setCall] = useState<TCall>(CALL.idle);
  const [floor, setFloor] = useState<TFloor>(FLOOR.listening);
  const [fail, setFail] = useState<TVoiceFail | null>(null);
  // What the voice's side said when it refused mid-call.
  const [failText, setFailText] = useState('');
  // The browser held the sound back: one click on the page lets it play.
  const [soundHeld, setSoundHeld] = useState(false);
  // How loud whoever speaks is now, 0…1: the field's wave reads it every frame.
  const loudness = useRef(0);
  const [lines, setLines] = useState<IVoiceLine[]>([]);
  const [muted, setMuted] = useState(false);
  // The person spoke over the voice and it is silenced (barge.ts) until its cut answer is over.
  const [interrupted, setInterrupted] = useState(false);
  const live = useRef<ILive | null>(null);
  // Cuts the voice's answer on the routes that can (the key route): set when a call starts.
  const cut = useRef<() => void>(() => undefined);
  const linesRef = useRef<IVoiceLine[]>([]);
  // The first line not yet handed over with a task.
  const taskFrom = useRef(0);
  // The wait after the voice promised something, for its hand-over (promises()).
  const promiseTimer = useRef(0);
  const orb = useRef<HTMLSpanElement | null>(null);
  const handlers = useRef({ onTask, onEnd, onReady, onTurn, context, primer, bargeOn });
  useEffect(() => {
    handlers.current = { onTask, onEnd, onReady, onTurn, context, primer, bargeOn };
  });
  // The voice's sound held back by the page (the digest paused): muted whatever barge-in says.
  const held = useRef(false);

  const putLines = (next: IVoiceLine[]) => {
    linesRef.current = next;
    setLines(next);
  };

  /** Adds a transcript piece: to the open line of that speaker (the voice may start answering before the person's
   * line is final), or as a new line. */
  const piece = (role: IVoiceLine['role'], text: string, done: boolean) => {
    putLines(addPiece(linesRef.current, role, text, done));
  };

  const teardown = useCallback(
    (ended: boolean) => {
      const l = live.current;
      live.current = null;
      cut.current = () => undefined;
      window.clearTimeout(promiseTimer.current);
      if (!l) return;
      l.wake?.close();
      cancelAnimationFrame(l.frame);
      clearTimeout(l.timer);
      l.unfollow();
      l.pc?.close();
      l.sound?.close();
      for (const track of l.mic?.getTracks() ?? []) track.stop();
      l.audio.srcObject = null;
      void l.ctx.close();
      if (l.id) void hangCall(machine, l.id).catch(() => undefined);
      if (ended) handlers.current.onEnd?.(linesRef.current.filter((x) => x.text.trim()));
    },
    [machine],
  );

  /** Gives the voice a task's result or a note; speak false keeps it quiet. */
  const say = useCallback(
    (text: string, task?: string, speak = true) => {
      const id = live.current?.id;
      if (!id) return Promise.resolve(false);
      return sayInCall(machine, id, { text, task, speak }).then(
        () => true,
        () => false,
      );
    },
    [machine],
  );

  const onEvent = (e: IVoiceEvent) => {
    switch (e.type) {
      case 'user':
        // The person speaks again: the voice will hand over the whole of it, the earlier promise's wait is off.
        window.clearTimeout(promiseTimer.current);
        setFloor(FLOOR.listening);
        piece('user', e.text ?? '', false);
        break;
      case 'assistant':
        piece('assistant', e.text ?? '', false);
        break;
      case 'turn':
        setFailText('');
        if (e.role) piece(e.role, e.text ?? '', true);
        if (e.role) handlers.current.onTurn?.(e.role, e.text ?? '');
        // The voice said it does something («смотрю», «сделаю») but handed nothing over: after PROMISE_WAIT_MS the
        // person's own words go to the agent from here, so a promise is never left empty (15.11, «обещает и не делает»).
        // Gemini hands tasks over explicitly. A delayed tool call must never duplicate a guessed task.
        if (live.current?.route !== VOICE_ROUTE.gemini && e.role === 'assistant' && promises(e.text ?? '')) {
          const from = taskFrom.current;
          window.clearTimeout(promiseTimer.current);
          promiseTimer.current = window.setTimeout(() => {
            if (taskFrom.current !== from || !live.current) return;
            const said = saidSince(linesRef.current, from);
            if (!said) return;
            taskFrom.current = linesRef.current.length;
            handlers.current.onTask?.({ id: '', text: said, said }, say);
          }, PROMISE_WAIT_MS);
        }
        if (e.role === 'user') {
          setFloor(FLOOR.thinking);
          // «Помолчи, скажи просто результат», «думай лучше»: the call's style switches, and the voice is told quietly.
          const change = styleFromWords(e.text ?? '', callStyle.get());
          if (change) {
            callStyle.set(change.style);
            void say(change.note, undefined, false);
          }
        }
        break;
      case 'task':
        if (e.id) {
          const said = saidSince(linesRef.current, taskFrom.current);
          taskFrom.current = linesRef.current.length;
          handlers.current.onTask?.({ id: e.id, text: e.text ?? '', said }, say);
        }
        break;
      case 'error': {
        const why = providerFail(e.code) ?? providerFail(e.message);
        if (why || live.current?.wake?.pending) {
          teardown(true);
          setFail(why ?? VOICE_FAIL.broken);
          setCall(CALL.failed);
          break;
        }
        // Not every refusal ends the call: its words stand under the status until the next turn.
        setFailText(e.message ?? '');
        break;
      }
      case 'ready':
        if (live.current?.wake) live.current.wake.ready();
        else if (handlers.current.onReady) handlers.current.onReady();
        else void say(GREETING, undefined, true);
        break;
      case 'ended':
        if (live.current) {
          teardown(true);
          setCall(CALL.ended);
        }
        break;
      default:
        break;
    }
  };

  // The call made again another way (start's own fallback): the start of the moment.
  const startRef = useRef<TStart>(async () => undefined);
  /** Starts a call; `withModel` / `withVoice` override the options of the moment (a setting just loaded or picked). `via` is how its
   * sound goes: straight between the page and the voice, or over the machine (machine-sound.ts) for a network that
   * carries no UDP there; left out, the device's last need decides. A direct call that never connects is made again
   * over the machine unless it carries a single-use wake clip. Gemini always uses the PCM socket. */
  const start = useCallback<TStart>(
    async (withModel, via, withVoice, fromState, clip) => {
      if (clip) {
        if (claimed.has(clip)) return;
        claimed.add(clip);
      }
      if (live.current || clip?.signal.aborted) {
        clip?.cancel();
        return;
      }
      held.current = false;
      setFail(null);
      setFailText('');
      setSoundHeld(false);
      setMuted(false);
      setInterrupted(false);
      putLines([]);
      taskFrom.current = 0;
      setFloor(FLOOR.listening);
      setCall(CALL.connecting);
      let contextForCall: AudioContext | undefined;
      let audio: HTMLAudioElement;
      try {
        contextForCall = new AudioContext();
        audio = new Audio();
      } catch (error) {
        void contextForCall?.close();
        if (!clip) throw error;
        clip.cancel();
        setFail(VOICE_FAIL.broken);
        setCall(CALL.failed);
        return;
      }
      const ctx = contextForCall;
      audio.autoplay = true;
      // Own the attempt before asking for permission. A stop while permission is pending must still win.
      const l: ILive = {
        id: null,
        pc: null,
        sound: null,
        mic: null,
        ctx,
        audio,
        unfollow: () => undefined,
        frame: 0,
        timer: undefined,
        route: '',
        via: VIA.direct,
      };
      live.current = l;
      const cancelWake = (withdrawn = false) => {
        if (live.current !== l) return;
        teardown(true);
        if (withdrawn) {
          setCall(CALL.ended);
          return;
        }
        setFail(VOICE_FAIL.broken);
        setCall(CALL.failed);
      };
      try {
        if (clip) l.wake = createWakeAudio(ctx, clip, cancelWake);
        const st = fromState ?? (await loadVoiceState(machine));
        if (live.current !== l) return;
        if (clip && !st.route) return cancelWake();
        l.route = st.route;
        const pcm = st.route === VOICE_ROUTE.gemini;
        l.via = pcm
          ? VIA.machine
          : (via ?? (prefersMachine() && machineSoundWorks() ? VIA.machine : VIA.direct));
        const pc = l.via === VIA.direct ? new RTCPeerConnection() : null;
        l.pc = pc;
        const canBarge = () => handlers.current.bargeOn ?? st.barge ?? true;
        // The microphone picked in the quick settings or the section (stores/voice); a device gone falls back to the system's.
        const sound = { echoCancellation: true, noiseSuppression: true, autoGainControl: true };
        const { deviceId } = voicePrefs();
        const mic = await navigator.mediaDevices
          .getUserMedia({ audio: deviceId ? { ...sound, deviceId: { exact: deviceId } } : sound })
          .catch((failure: unknown) => {
            if (clip || !deviceId || live.current !== l) throw failure;
            return navigator.mediaDevices.getUserMedia({ audio: sound });
          });
        if (live.current !== l) {
          for (const track of mic.getTracks()) track.stop();
          return;
        }
        l.mic = mic;
        l.wake?.attach(mic);
        if (live.current !== l) return;
        const input = l.wake?.stream ?? mic;
        let events: { open: () => boolean; send: (s: string) => void } = {
          open: () => false,
          send: () => undefined,
        };
        if (pc) {
          for (const track of input.getTracks()) pc.addTrack(track, input);
          const dc = pc.createDataChannel('oai-events', { ordered: true });
          dc.addEventListener('message', (m: MessageEvent<string>) => onServer(m.data));
          events = { open: () => dc.readyState === 'open', send: (s) => dc.send(s) };
        }
        const own = meter(ctx, input);
        let theirs: (() => number) | null = null;
        let loudAt = -Infinity;
        const hear = (stream: MediaStream) => {
          if (live.current !== l) return;
          audio.srcObject = stream;
          audio.play().then(
            () => live.current === l && setSoundHeld(false),
            () => live.current === l && setSoundHeld(true),
          );
          theirs = meter(ctx, stream);
        };
        let up = false;
        const connected = () => {
          if (live.current !== l) return;
          up = true;
          clearTimeout(l.timer);
          setCall(CALL.live);
          if (pc) l.wake?.connected();
        };
        /** The sound never came through: a direct call is made again over the machine, where it can be. */
        const broke = (ev: string, text: string, why: TVoiceFail) => {
          if (live.current !== l) return;
          const again = !clip && l.via === VIA.direct && machineSoundWorks() && st.relay;
          journal(
            { level: 'warn', src: 'web', ev, text: `${text}${again ? ' → over the machine' : ''}` },
            machine,
          );
          if (again) {
            teardown(false);
            preferMachine(true);
            void startRef.current(withModel, VIA.machine, withVoice, st);
            return;
          }
          // Over the machine failed too: the next call tries the direct way first again.
          if (!pcm && l.via === VIA.machine) preferMachine(false);
          teardown(true);
          setFail(why);
          setCall(CALL.failed);
        };
        const diag = () =>
          pc
            ? `ice=${pc.iceConnectionState} conn=${pc.connectionState} gather=${pc.iceGatheringState} route=${l.route} local=[${candidateKinds(pc.localDescription?.sdp)}] remote=[${candidateKinds(pc.remoteDescription?.sdp)}]`
            : `via=machine route=${l.route} socket=${l.sound ? `${l.sound.open() ? 'open' : 'shut'} ${l.sound.seen()}` : 'joining'}`;
        if (pc) {
          pc.addEventListener('track', (e) => {
            const [stream] = e.streams;
            if (stream) hear(stream);
          });
          if (l.wake) {
            pc.addEventListener('iceconnectionstatechange', () => {
              if (l.wake?.pending && ['closed', 'disconnected', 'failed'].includes(pc.iceConnectionState))
                cancelWake();
            });
          }
          pc.addEventListener('connectionstatechange', () => {
            if (l.wake?.pending && ['closed', 'disconnected', 'failed'].includes(pc.connectionState))
              return cancelWake();
            if (pc.connectionState === 'connected') connected();
            if (pc.connectionState === 'failed') broke('voice.connect-failed', diag(), VOICE_FAIL.broken);
          });
        }
        let shown = 0;
        // Barge-in (barge.ts): the person speaking over the voice silences its sound on the next frame; the key route
        // also cancels the answer and drops what the server still has to send.
        let barge = BARGE_START;
        cut.current = () => cutAnswer();
        const cutAnswer = () => {
          if (live.current !== l || l.route !== VOICE_ROUTE.key || !events.open()) return;
          events.send(JSON.stringify({ type: 'response.cancel' }));
          events.send(JSON.stringify({ type: 'output_audio_buffer.clear' }));
        };
        const onInterrupted = (cut: boolean) => {
          if (live.current !== l) return;
          // The relay already stopped the old PCM. A quick next reply must not stay under the local duck.
          const now = performance.now();
          loudAt = -Infinity;
          barge = { ...barge, over: null, ducked: cut ? now : null, loudAt: cut ? now : -Infinity };
          audio.muted = cut || held.current;
          setInterrupted(cut);
        };
        function onServer(data: string) {
          // The server's own turn detection, when it is quicker than the page's.
          if (pcm || live.current !== l || barge.ducked !== null || performance.now() - loudAt >= 350) return;
          const type = (() => {
            try {
              return (JSON.parse(data) as { type?: string }).type;
            } catch {
              return undefined;
            }
          })();
          if (type !== 'input_audio_buffer.speech_started' || !canBarge()) return;
          // The server hears speech in a noise too: the page's own bar for this room has the last word (barge.ts).
          if (own() < bargeBar(barge) * 0.8) return;
          barge = { ...barge, over: null, ducked: performance.now(), loudAt };
          audio.muted = true;
          setInterrupted(true);
          cutAnswer();
        }
        const tick = () => {
          const them = theirs ? theirs() : 0;
          const me = own();
          const now = performance.now();
          if (them > 0.04) loudAt = now;
          const speaking = now - loudAt < 350;
          const [next, cut] = bargeStep(barge, me, them, now, speaking && canBarge());
          barge = next;
          audio.muted = barge.ducked !== null || held.current;
          setInterrupted(barge.ducked !== null);
          if (cut) cutAnswer();
          setFloor((f) => {
            if (speaking) return FLOOR.speaking;
            return f === FLOOR.speaking ? FLOOR.listening : f;
          });
          const level = speaking ? them : me;
          shown += (level - shown) * 0.25;
          loudness.current = shown;
          orb.current?.style.setProperty('--hx-voice-level', shown.toFixed(3));
          l.frame = requestAnimationFrame(tick);
        };
        l.frame = requestAnimationFrame(tick);
        if (pc) {
          await pc.setLocalDescription();
          await gathered(pc);
          if (live.current !== l) return;
        }
        const answer = await startCall(machine, {
          provider: st.route,
          sdp: pc?.localDescription?.sdp ?? '',
          mode,
          voice: withVoice ?? voice,
          model: withModel ?? model,
          context: handlers.current.context(),
          ...handlers.current.primer?.(),
          ...callStyle.get(),
          ...(pc ? {} : { relay: true }),
        });
        if (live.current !== l) {
          void hangCall(machine, answer.id).catch(() => undefined);
          return;
        }
        l.id = answer.id;
        if (
          (clip && (answer.route !== st.route || !!answer.relay !== (l.via === VIA.machine))) ||
          pcm !== (answer.route === VOICE_ROUTE.gemini) ||
          (pcm && !answer.relay)
        ) {
          // An older or switched machine must never get microphone audio in the wrong format.
          teardown(false);
          setFail(VOICE_FAIL.providerChanged);
          setCall(CALL.failed);
          return;
        }
        l.route = answer.route;
        if (pc) {
          await pc.setRemoteDescription({ type: 'answer', sdp: answer.sdp });
          if (live.current !== l) return;
        } else {
          let ending = false;
          const sound = joinMachineSound(
            callAudioSocket(machine, answer.id),
            input,
            {
              state: (s) => {
                if (live.current !== l || ending) return;
                if (s === MACHINE_STATE.connected) return connected();
                if (l.wake?.pending && (up || s !== MACHINE_STATE.connecting)) return cancelWake();
                if (s !== MACHINE_STATE.failed && s !== MACHINE_STATE.closed) return;
                ending = true;
                const finish = () => {
                  if (live.current !== l) return;
                  // The machine closes the sound of a call that ended: an end, not a break.
                  if (s === MACHINE_STATE.closed && up) {
                    teardown(true);
                    setCall(CALL.ended);
                    return;
                  }
                  broke(
                    'voice.machine-sound',
                    `${diag()} state=${s}`,
                    pcm ? VOICE_FAIL.geminiFailed : VOICE_FAIL.broken,
                  );
                };
                if (!pcm || !up) return finish();
                clearTimeout(l.timer);
                l.timer = setTimeout(finish, END_EVENT_MS);
              },
              event: onServer,
              interrupted: onInterrupted,
              inputReady: l.wake
                ? () => {
                    if (live.current === l && up) l.wake?.connected();
                  }
                : undefined,
            },
            pcm ? 'pcm' : 'opus',
          );
          l.sound = sound;
          events = sound;
          sound.hold?.(held.current);
          hear(sound.stream);
        }
        l.unfollow = followCall(machine, answer.id, (event) => {
          if (live.current === l) onEvent(event);
        });
        // Live only when the sound flows; a call that never connects says so instead of listening to nothing.
        if (pc?.connectionState === 'connected') {
          if (l.wake) connected();
          else setCall(CALL.live);
        }
        if (up) return;
        l.timer = setTimeout(
          () => {
            // Over the machine the sound may have come before this timer was set: the machine says connected as soon
            // as the page's socket joins a call it has already connected.
            if (live.current !== l || up || pc?.connectionState === 'connected') return;
            // What the machine's journal needs to tell a blocked network from a server that named nowhere to go.
            broke(
              'voice.connect-timeout',
              diag(),
              pc ? silentFail(pc.remoteDescription?.sdp) : VOICE_FAIL.silent,
            );
          },
          pc && machineSoundWorks() ? DIRECT_MS : CONNECT_MS,
        );
      } catch (error) {
        if (live.current !== l) return;
        if (clip && !l.wake) clip.cancel();
        teardown(false);
        // A machine that can not carry the sound yet: the device goes the direct way again.
        if (
          !clip &&
          l.route !== VOICE_ROUTE.gemini &&
          l.via === VIA.machine &&
          refusalCode(error) === 'voice_bad_request'
        ) {
          preferMachine(false);
          if (via === undefined) {
            void startRef.current(withModel, VIA.direct, withVoice, fromState);
            return;
          }
        }
        setFail(failOf(error));
        setCall(CALL.failed);
      }
    },
    // onEvent reads refs only; the call is made with the options of the moment it starts.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [machine, mode, voice, model, teardown],
  );
  useEffect(() => {
    startRef.current = start;
  });

  const stop = useCallback(() => {
    if (!live.current) return;
    teardown(true);
    setCall(CALL.ended);
  }, [teardown]);

  const toggleMute = useCallback(() => {
    const l = live.current;
    if (l?.wake?.pending) return stop();
    if (!l?.mic) return;
    const tracks = l.mic.getAudioTracks();
    const mute = tracks.some((track) => track.enabled);
    for (const track of tracks) track.enabled = !mute;
    for (const track of l.wake?.stream.getAudioTracks() ?? []) track.enabled = !mute;
    setMuted(mute);
  }, [stop]);

  useEffect(() => () => teardown(false), [teardown]);

  /** Words the person typed in place of saying them: the voice answers out loud. */
  const type = useCallback(
    (text: string) => {
      const id = live.current?.id;
      if (!id) return;
      putLines([...linesRef.current, { role: 'user', text, done: true }]);
      setFloor(FLOOR.thinking);
      void sayInCall(machine, id, { text, typed: true }).catch(() => undefined);
    },
    [machine],
  );
  const level = useCallback(() => loudness.current, []);

  /** Holds the voice's sound back (on) or lets it go again; holding also cuts the answer where the route can. */
  const hold = useCallback(
    (on: boolean) => {
      held.current = on;
      const l = live.current;
      if (on && l?.wake?.pending) return stop();
      if (l) {
        l.audio.muted = on;
        l.sound?.hold?.(on);
      }
      if (on) cut.current();
    },
    [stop],
  );

  const playSound = useCallback(() => {
    live.current?.sound?.resume();
    const audio = live.current?.audio;
    if (audio)
      audio.play().then(
        () => setSoundHeld(false),
        () => undefined,
      );
  }, []);

  return {
    call,
    floor,
    fail,
    failText,
    soundHeld,
    playSound,
    lines,
    muted,
    interrupted,
    start,
    stop,
    toggleMute,
    say,
    type,
    level,
    hold,
    orb,
  };
};
