// Dictation into a composer: the microphone records in the browser and every chunk goes to the machine's socket as it
// is recorded, so what was said appears in the field while it is being said (the machine's partial text, replaced by
// each next one; `dictated` is where it stands, for the field to draw it as provisional) and is fixed by the final one
// at the stop. Where the machine cannot recognize on the fly, or the socket does not open or drops, the whole recording
// goes to it after the stop (POST /api/v2/voice). Nothing is sent as a message. Cancel drops the recording and the
// recognition and leaves the field as it was; Esc stops.
// Without the voice feature or a recorder in the browser the microphone is not offered.
//
// A dictation goes in where the caret was when it began. The person may edit the field while it listens: what
// was recognized so far becomes their text at that moment and is never written over again, the words heard after it
// are added at the end. Every recording is kept in the browser (voice-takes.ts) while it is made: one that could not be
// recognized stays over the field it was recorded in (`scope`: the chat, or the start page) as a failed take, recognized
// again by hand or by itself when the link is back (voice-retry.ts). A field without a scope shows no failed takes.
//
// The microphone is the browser's: stop and cancel never wait for the machine. Without a link no socket is
// opened, and a stop while the link is down keeps the recording at once («распознаю, когда машина вернётся»).
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import {
  join,
  place,
  placeAgain,
  spanOf,
  unheard,
  type IDictated,
} from '@/next/features/composer/dictated-text';
import { transcribe } from '@/next/features/composer/voice-api';
import { NOTICE_HERE, openDictation, type IDictation } from '@/next/features/composer/voice-socket';
import {
  dropTake,
  failTake,
  finishTake,
  loadTakes,
  recordTake,
  startTake,
  syncTakes,
  useFailedTakes,
  type VoiceTake,
} from '@/next/features/composer/voice-takes';
import { forgetRetry, OUTCOME, recognizeTake, RETRY, retryStore } from '@/next/features/composer/voice-retry';
import { useKey } from '@/next/core/store';
import { NEW_CHAT } from '@/next/stores/drafts';
import type { DockNotice, Recording } from '@/next/features/composer/types';
import { connectionStore, useConnection, useLinkRestored } from '@/next/stores/connection';
import { WordedError } from '@/next/core/net/worded';
import {
  noteVoiceRefusal,
  useVoiceLoginWatch,
  WATCH_TAKE_MS,
} from '@/next/features/accounts/voice-login-watch';
import { hasFeature, useMachine } from '@/next/stores/machines';
import type { MachineId, VoiceReason } from '@/next/protocol/v2';
import { t } from '@/next/i18n';
import { voiceSettings } from '@/next/stores/me';
import { dictationLang, voicePrefs } from '@/next/stores/voice';
import { loginFor, openVoiceLogin, useVoiceLogins, voiceLogins } from '@/next/stores/voice-login';
import { toast } from '@/next/ui/toast';

/** How often the recorder hands over a chunk: the sooner, the sooner the first words are on the screen. */
const SLICE_MS = 250;
/** From the stop to the final text; the machine answers in about a second, the rest is slack for a slow tunnel. */
const FINAL_MS = 15_000;
/** The ChatGPT plan's model hears the recording, or the last stretch of it, after the stop: its request gives up at 60 s. */
const FINAL_WHOLE_MS = 65_000;
/** The machine's own model takes some seconds for each quarter of a minute of a recording the plan gave up on. */
const FINAL_HERE_MS = 310_000;
/** Why the words stopped coming is read while speaking: it stays longer than another notice. */
const NOTICE_MS = 8000;
/** How often the recording so far is written to the browser's storage. */
const KEEP_MS = 1000;

const MIME_TYPES = ['audio/webm;codecs=opus', 'audio/webm', 'audio/mp4', 'audio/aac'];

interface IMeter {
  level: () => number;
  close: () => void;
}

interface ISession {
  machine: MachineId;
  stream: MediaStream;
  rec: MediaRecorder;
  meter: IMeter | null;
  /** Everything recorded, in order: the socket takes it as it comes, the whole-recording route takes all of it. */
  chunks: Blob[];
  /** How many of the chunks the socket has. */
  sent: number;
  /** null: no socket (the machine cannot, or it dropped), the whole recording goes after the stop. */
  dictation: IDictation | null;
  /** Why the ChatGPT plan will not recognize this recording, known while the person still speaks; `logins`: the
   *  sign-ins this page had seen then, for one made meanwhile changes that. */
  hopeless: { reason: VoiceReason; message: string; logins: number } | null;
  /** The machine's own model recognizes it in place of the plan. */
  here: boolean;
  /** The person asked to stop. */
  stopped: boolean;
  /** The recorder handed over its last chunk. */
  recorded: boolean;
  /** Over: cancelled, finished or failed; nothing else is taken from it. */
  closed: boolean;
  abort: AbortController;
  finalTimer: ReturnType<typeof setTimeout> | null;
  /** Watches the link from the stop on: a link that drops while the final is awaited keeps the recording. */
  unwatch: (() => void) | null;
  /** The field before the dictation, and what the dictation put there last. */
  original: string;
  written: string;
  /** The field's text around the dictated words: before the caret and after it (or the person's whole text once edited). */
  before: string;
  after: string;
  /** What has been recognized so far (the last partial), and the part of it the person took over by editing the field. */
  spoken: string;
  taken: string;
  /** The recognized text whose words are in the field now. */
  shown: string;
  /** The recording as kept in the browser, and when it was written last. */
  take: string;
  keptAt: number;
}

/** Why the ChatGPT plan did not recognize, in the page's language; a reason it has no words for is told by the machine. */
const reasonText = (reason: VoiceReason) => t(`next.voice.why.${reason}`);

const failureText = (failure: unknown) => {
  if (failure instanceof WordedError && failure.reason) return reasonText(failure.reason);
  if (failure instanceof WordedError && failure.code === 'unsupported') return t('next.voice.unsupported');
  if (failure instanceof WordedError) return failure.message;
  return t('next.failure.http');
};

/** The button of a notice whose way on is a sign-in; none for another reason. */
const signInAction = (m: MachineId, reason: VoiceReason | null | undefined, first?: () => void) => {
  const why = loginFor(reason);
  return why === null
    ? undefined
    : {
        label: t('next.voice.signIn'),
        onClick: () => {
          first?.();
          openVoiceLogin(m, why);
        },
      };
};

/** The plan refused just now: the sign-in the machine holds is remembered, so that one made elsewhere is told from it. */
const noteReason = (m: MachineId, reason: VoiceReason | null | undefined) => {
  if (loginFor(reason) !== null) void noteVoiceRefusal(m);
};

/** One quiet line: the text is the machine's own model's, and why. */
const sayHere = (m: MachineId, reason: VoiceReason | null) => {
  noteReason(m, reason);
  toast(t(reason ? `next.voice.here.${reason}` : 'next.voice.here'), { action: signInAction(m, reason) });
};

const isLive = (m: MachineId) => connectionStore.get(m)?.k === 'live';

const canRecord = () => typeof MediaRecorder !== 'undefined' && !!navigator.mediaDevices?.getUserMedia;

/** The microphone's loudness as a number read on demand; null where the browser has no audio graph. */
const openMeter = (stream: MediaStream): IMeter | null => {
  try {
    const ctx = new AudioContext();
    void ctx.resume().catch(() => {});
    const analyser = ctx.createAnalyser();
    analyser.fftSize = 512;
    ctx.createMediaStreamSource(stream).connect(analyser);
    const data = new Uint8Array(analyser.fftSize);
    return {
      level: () => {
        analyser.getByteTimeDomainData(data);
        let sum = 0;
        for (const value of data) sum += ((value - 128) / 128) ** 2;
        return Math.min(1, Math.sqrt(sum / data.length) * 4);
      },
      close: () => void ctx.close().catch(() => {}),
    };
  } catch {
    return null;
  }
};

/**
 * `current` reads the field's text where it is kept (a draft in its store): a dictation that outlives its field (the
 * person went to another chat while speaking) still lands in that field's draft, after what was typed there meanwhile.
 * `scope` names the field (its draft's key): the takes recorded in it that failed wait over it and nowhere else.
 */
export const useVoice = (
  machine: MachineId | null,
  text: string,
  setText: (value: string) => void,
  current?: () => string,
  scope: string | null = null,
  /** A recording is over, with its words in the field or without them; also after the field is gone. */
  onEnd?: (failed: boolean) => void,
) => {
  const view = useMachine(machine);
  const [recording, setRecording] = useState<Recording | null>(null);
  const [recognized, setRecognized] = useState(0);
  /** Where the caret goes after the dictated words; the field puts it there while it listens. */
  const [caret, setCaret] = useState<number | null>(null);
  /** The words the recognizer may still change; none once they are final. */
  const [dictated, setDictated] = useState<IDictated | null>(null);
  const live = useRef<ISession | null>(null);
  /** The takes that are not asked about again by themselves: they were, or it is known to be of no use. */
  const tried = useRef(new Set<string>());
  const opening = useRef(false);
  const gone = useRef(false);
  const latest = useRef({ text, setText, current, scope, onEnd });
  /** Asked to run once the words are in the field (a field that went before its recording was recognized). */
  const then = useRef<(() => void) | null>(null);
  useLayoutEffect(() => {
    latest.current = { text, setText, current, scope, onEnd };
  });

  const fieldNow = () => (latest.current.current ? latest.current.current() : latest.current.text);

  /** The person typed in the field while it was dictating: what is recognized is added to their text, never over it. */
  const edited = (session: ISession) => fieldNow() !== session.written;

  /** The person edited the field: everything in it is theirs now, and the next words go after it. */
  const adopt = (session: ISession) => {
    if (!edited(session)) return;
    session.before = fieldNow();
    session.after = '';
    session.taken = session.shown;
  };

  const put = (session: ISession, spoken: string) => {
    const said = unheard(spoken, session.taken);
    const value = place(session.before, said, session.after);
    session.shown = spoken;
    session.written = value;
    latest.current.setText(value);
    setCaret(join(session.before, said).length);
    const span = spanOf(session.before, said);
    setDictated(span && { ...span, text: value });
  };

  /** What the field has of a dictation that breaks off: its recording, recognized later, takes the place of that. */
  const heardOf = (session: ISession) => {
    adopt(session);
    return { shown: session.shown, taken: session.taken };
  };

  const close = (session: ISession, how: 'said' | 'nothing' | 'failed' = 'nothing') => {
    if (session.closed) return;
    session.closed = true;
    if (session.finalTimer) clearTimeout(session.finalTimer);
    session.finalTimer = null;
    session.unwatch?.();
    session.unwatch = null;
    session.abort.abort();
    session.rec.onstop = null;
    if (session.rec.state !== 'inactive') session.rec.stop();
    session.stream.getTracks().forEach((track) => track.stop());
    session.meter?.close();
    if (live.current === session) {
      live.current = null;
      setRecording(null);
      setDictated(null);
    }
    const next = then.current;
    then.current = null;
    latest.current.onEnd?.(how === 'failed');
    if (how === 'said') next?.();
  };

  const show = (session: ISession, spoken: string) => {
    session.spoken = spoken;
    adopt(session);
    put(session, spoken);
  };

  const commit = (session: ISession, said: string) => {
    if (session.closed) return;
    const whole = said.trim() || session.spoken.trim();
    if (!whole) {
      toast(t('next.voice.silence'));
      dropTake(session.take);
    } else {
      adopt(session);
      put(session, whole);
      finishTake(session.take, whole);
      setRecognized((n) => n + 1);
    }
    close(session, whole ? 'said' : 'nothing');
  };

  const fail = (session: ISession, message: string, reason: VoiceReason | null = null) => {
    if (session.closed) return;
    recordTake(session.take, session.chunks);
    // Another try by itself would end as this one did: the bar over the field says why and what to do at once.
    if (reason && reason !== 'lost') {
      tried.current.add(session.take);
      retryStore.set(session.take, { k: RETRY.failed, reason: reasonText(reason), why: reason });
    }
    failTake(session.take, heardOf(session));
    close(session, 'failed');
    // What was heard stays in the field, the recording stays over it to be recognized again; the words of the machine
    // say what went wrong.
    toast(t('next.voice.kept'), {
      tone: 'error',
      description: (reason ? reasonText(reason) : message) || undefined,
      action: signInAction(session.machine, reason),
    });
  };

  /** No link to the machine: the recording waits in the browser and is recognized by itself when the link is back. */
  const keep = (session: ISession) => {
    if (session.closed) return;
    recordTake(session.take, session.chunks);
    failTake(session.take, heardOf(session));
    close(session, 'failed');
    toast(t('next.voice.keptOffline'));
  };

  const recognizeWhole = async (m: MachineId, session: ISession) => {
    // No link to the machine: the recording is kept at once instead of waiting for a request that cannot go.
    if (!isLive(m)) {
      keep(session);
      return;
    }
    // The link drops while it waits: the same, without waiting for the request's two minutes.
    const watch = connectionStore.subscribeKey(m, () => {
      if (connectionStore.get(m)?.k === 'offline') keep(session);
    });
    try {
      const blob = new Blob(session.chunks, { type: session.rec.mimeType });
      const said = await transcribe(m, blob, dictationLang(), session.abort.signal);
      if (session.closed) return;
      if (said.here) sayHere(m, said.here);
      commit(session, said.text);
    } catch (failure) {
      if (session.closed) return;
      const reason = failure instanceof WordedError ? failure.reason : null;
      noteReason(session.machine, reason);
      fail(session, failureText(failure), reason);
    } finally {
      watch();
    }
  };

  const flush = (session: ISession) => {
    if (!session.dictation?.ready) return;
    while (session.sent < session.chunks.length) session.dictation.send(session.chunks[session.sent++]);
  };

  /**
   * The socket is no use any more (it went, the link did, or it is silent) and its final text will not come: the last words may not have
   * been heard, so the whole recording is recognized, now or when the link is back. What was heard stays meanwhile.
   */
  const dropSocket = (session: ISession) => {
    session.dictation?.abort();
    session.dictation = null;
    if (session.finalTimer) clearTimeout(session.finalTimer);
    session.finalTimer = null;
    void recognizeWhole(session.machine, session);
  };

  const awaitFinal = (session: ISession) => {
    if (session.finalTimer) clearTimeout(session.finalTimer);
    session.finalTimer = setTimeout(
      () => {
        if (!session.closed) dropSocket(session);
      },
      session.here ? FINAL_HERE_MS : voiceSettings().engine === 'chatgpt' ? FINAL_WHOLE_MS : FINAL_MS,
    );
  };

  /** The recording is complete and the socket is ready: the last chunks, then the stop, and the final is awaited. */
  const askFinal = (session: ISession) => {
    flush(session);
    session.dictation?.stop();
    awaitFinal(session);
  };

  /** The recording is complete and there is no socket: the machine takes it whole, unless it is known to refuse it and
   *  nobody has signed in since. */
  const askWhole = (session: ISession) => {
    const { hopeless } = session;
    if (hopeless && hopeless.logins === voiceLogins(session.machine))
      fail(session, hopeless.message, hopeless.reason);
    else void recognizeWhole(session.machine, session);
  };

  const finish = () => {
    const session = live.current;
    if (!session || session.stopped || session.rec.state === 'inactive') return;
    session.stopped = true;
    setRecording((now) => now && { ...now, busy: true });
    // The machine goes away while its final is awaited (a restart): the recording is kept, not held for it.
    session.unwatch = connectionStore.subscribeKey(session.machine, () => {
      if (session.closed || !session.recorded || !session.dictation) return;
      if (connectionStore.get(session.machine)?.k === 'offline') dropSocket(session);
    });
    session.rec.stop();
  };

  /** `at`: where the caret stands in the field; the dictated words go there (at the end without it). */
  const start = async (m: MachineId, at?: number) => {
    if (live.current || opening.current) return;
    opening.current = true;
    let stream: MediaStream;
    const audio = { channelCount: 1, echoCancellation: true, noiseSuppression: true };
    const { deviceId } = voicePrefs();
    try {
      // The microphone chosen in Settings; one that is gone (unplugged) gives way to the system's.
      stream = await navigator.mediaDevices
        .getUserMedia({ audio: deviceId ? { ...audio, deviceId: { exact: deviceId } } : audio })
        .catch((failure: unknown) => {
          if (!deviceId) throw failure;
          return navigator.mediaDevices.getUserMedia({ audio });
        });
    } catch {
      toast(t('next.voice.denied'), { tone: 'error' });
      return;
    } finally {
      opening.current = false;
    }
    // The field went while the browser was asking for the microphone: nothing is recorded for it.
    if (gone.current) {
      stream.getTracks().forEach((track) => track.stop());
      return;
    }
    const mimeType = MIME_TYPES.find((type) => MediaRecorder.isTypeSupported(type));
    const meter = openMeter(stream);
    const rec = new MediaRecorder(stream, mimeType ? { mimeType } : undefined);
    const text = fieldNow();
    // A host may hand the click's event over as `at`: anything but a number means the end.
    const caretAt =
      typeof at === 'number' && Number.isFinite(at) ? Math.min(Math.max(at, 0), text.length) : text.length;
    const session: ISession = {
      machine: m,
      stream,
      rec,
      meter,
      chunks: [],
      sent: 0,
      dictation: null,
      hopeless: null,
      here: false,
      stopped: false,
      recorded: false,
      closed: false,
      abort: new AbortController(),
      finalTimer: null,
      unwatch: null,
      original: text,
      written: text,
      before: text.slice(0, caretAt),
      after: text.slice(caretAt),
      spoken: '',
      taken: '',
      shown: '',
      take: startTake(m, rec.mimeType || mimeType || 'audio/webm', latest.current.scope).id,
      keptAt: Date.now(),
    };
    // Without a link the socket is not even tried: the recording goes on in the browser and is kept at the stop.
    session.dictation = !isLive(m)
      ? null
      : openDictation(m, dictationLang(), voiceSettings(), {
          onPreparing: () => {
            if (session.closed || live.current !== session) return;
            setRecording((now) => (now && !now.preparing ? { ...now, preparing: true } : now));
          },
          onReady: () => {
            if (session.closed) return;
            setRecording((now) => (now?.preparing ? { ...now, preparing: false } : now));
            flush(session);
            if (session.recorded) askFinal(session);
          },
          onPartial: (said) => {
            if (!session.closed) show(session, said);
          },
          onNotice: (code, message, reason) => {
            if (session.closed) return;
            if (code === NOTICE_HERE) {
              session.here = true;
              if (session.finalTimer) awaitFinal(session);
              sayHere(m, reason);
              return;
            }
            if (!session.stopped && message)
              toast(message, { tone: code === 'lost' ? 'warning' : 'error', ms: NOTICE_MS });
          },
          onFinal: (said) => commit(session, said),
          onFailure: (failure) => {
            if (session.closed) return;
            const reason = failure.reason ?? null;
            noteReason(m, reason);
            if (!failure.unavailable && (!reason || session.stopped)) {
              fail(session, failure.message, reason);
              return;
            }
            session.dictation = null;
            if (reason) {
              // The person is speaking: the recording goes on, and they are told now what it will wait for.
              session.hopeless = { reason, message: failure.message, logins: voiceLogins(m) };
              toast(reasonText(reason), {
                tone: 'warning',
                description: t('next.voice.goesOn'),
                action: signInAction(m, reason, () => finish()),
              });
            }
            if (session.recorded) askWhole(session);
          },
          onLost: () => {
            if (session.closed) return;
            session.dictation = null;
            if (session.finalTimer) clearTimeout(session.finalTimer);
            session.finalTimer = null;
            if (session.recorded) dropSocket(session);
            else if (!session.stopped) toast(t('next.voice.wordsLater'), { tone: 'warning', ms: NOTICE_MS });
          },
        });
    session.rec.ondataavailable = (event) => {
      if (event.data.size === 0 || session.closed) return;
      session.chunks.push(event.data);
      flush(session);
      if (Date.now() - session.keptAt < KEEP_MS) return;
      session.keptAt = Date.now();
      recordTake(session.take, session.chunks);
    };
    session.rec.onstop = () => {
      session.stream.getTracks().forEach((track) => track.stop());
      session.meter?.close();
      session.recorded = true;
      if (!session.closed) recordTake(session.take, session.chunks);
      if (session.closed || !session.stopped) return;
      // A socket still on its way while the link is down will not come: the recording is not held for it.
      if (session.dictation && !session.dictation.ready && !isLive(m)) dropSocket(session);
      else if (!session.dictation) askWhole(session);
      else if (session.dictation.ready) askFinal(session);
    };
    live.current = session;
    session.rec.start(SLICE_MS);
    setRecording({ startedAt: Date.now(), busy: false, level: meter?.level ?? null });
  };

  const cancel = () => {
    const session = live.current;
    if (!session) return;
    session.dictation?.abort();
    session.dictation = null;
    // The field is as it was before the dictation, unless the person has been typing in it meanwhile.
    if (!edited(session) && session.written !== session.original) latest.current.setText(session.original);
    dropTake(session.take);
    close(session);
  };

  const listening = recording !== null && !recording.busy;
  useEffect(() => {
    if (!listening) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      event.preventDefault();
      event.stopPropagation();
      finish();
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
    // finish reads the live session through refs: the listener only has to come and go with the recording.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [listening]);

  // Leaving the field (another chat, another screen) ends the recording as «stop» does, not as «cancel»: the microphone
  // goes off at once and what was said is recognized into the field's draft, which outlives the field.
  const leave = useRef(finish);
  useLayoutEffect(() => {
    leave.current = finish;
  });
  useEffect(() => {
    gone.current = false;
    return () => {
      gone.current = true;
      leave.current();
    };
  }, []);

  // The takes the machine could not recognize: one at a time over the field, recognized again by hand or by themselves
  // once the link is live again (each once per return of the link, once more after a sign-in, and not while a dictation is going on).
  useEffect(() => {
    void loadTakes();
  }, []);
  const failed = useFailedTakes(machine, scope, NEW_CHAT);
  const linkLive = useConnection(machine)?.k === 'live';
  const restored = useLinkRestored(machine);
  const logins = useVoiceLogins(machine);

  // One request per take: the person's press while the field is already recognizing it by itself joins that request
  // (it used to return at once, and the button did nothing). The bar shows it busy, then the text is in the
  // field, or the bar says why not.
  const retry = async (take: VoiceTake, quiet: boolean) => {
    const outcome = await recognizeTake(
      take.id,
      async () => {
        const said = await transcribe(
          take.machine,
          take.audio,
          dictationLang(),
          new AbortController().signal,
        );
        if (said.here && !quiet) sayHere(take.machine, said.here);
        return said.text;
      },
      (said) => latest.current.setText(placeAgain(fieldNow(), said, take.heard)),
      (failure) => {
        if (failure instanceof WordedError) noteReason(take.machine, failure.reason);
        return failureText(failure);
      },
    );
    if (!quiet && outcome.k === OUTCOME.silence) toast(t('next.voice.silence'));
  };

  useEffect(() => {
    tried.current.clear();
    syncTakes();
  }, [restored, logins]);
  useEffect(() => {
    if (!machine || !linkLive || !hasFeature(machine, 'voice') || live.current) return;
    for (const take of failed) {
      if (tried.current.has(take.id)) continue;
      tried.current.add(take.id);
      void retry(take, true);
    }
  });

  const first = failed[0];
  const status = useKey(retryStore, first?.id ?? null);
  const signIn = status?.k === RETRY.failed ? loginFor(status.why) : null;
  // It may be signed in on another device meanwhile: what waits here goes on by itself then.
  useVoiceLoginWatch(first?.machine ?? null, signIn, WATCH_TAKE_MS);
  const notice: DockNotice | null = first
    ? {
        kind: 'voice',
        ms: first.ms,
        more: failed.length - 1,
        waiting: !linkLive,
        busy: status?.k === RETRY.busy,
        failure: status?.k === RETRY.failed ? status.reason : null,
        onSignIn: signIn ? () => openVoiceLogin(first.machine, signIn) : null,
        onRetry: () => void retry(first, false),
        onDrop: async () => {
          forgetRetry(first.id);
          dropTake(first.id);
        },
      }
    : null;

  return {
    recording,
    recognized,
    caret,
    dictated,
    notice,
    onMic:
      machine && hasFeature(machine, 'voice') && canRecord()
        ? (at?: number) => void start(machine, at)
        : undefined,
    /** Why the machine has no dictation, when it says so; the composer shows it where the mic would be (GitHub #122). */
    micOff:
      machine && view && !hasFeature(machine, 'voice') && canRecord() && view.machine.runtime?.voiceOff
        ? `${t('next.voice.off.title', { name: view.machine.name })}. ${t(`next.voice.off.${view.machine.runtime.voiceOff}`)}`
        : undefined,
    onCancelRecording: cancel,
    onFinishRecording: finish,
    /** A recording is on or is being recognized, also after the field is gone. */
    isOn: () => live.current !== null,
    /** Runs `next` once the words are in the field; for a field that goes before they are. */
    onceSaid: (next: () => void) => {
      if (live.current) then.current = next;
    },
    /** Puts a text after what is in the field (a take's text from «Записи»). */
    insert: (said: string) => latest.current.setText(join(fieldNow(), said)),
  };
};
