// The shell's ear for «Привет, harnessly» (wake.ts): while the setting is on and no voice is on, the page listens for
// the phrase; heard, a quiet chime plays and the voice starts the way ⌥ Space starts it. The microphone is let go while
// a voice is on and when the setting is turned off; the chime plays again when the conversation the phrase began ends.
import { useEffect, useRef, useState } from 'react';
import { loadVoiceState, onVoiceState, type IVoiceState } from '@/next/features/voice-live/api';
import { setWakeListening, useVoiceOn } from '@/next/features/voice-live/field';
import { chime, dropModel, listenForWake, type IWakeSpeech } from '@/next/features/voice-live/wake';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';

interface IWakeWordProps {
  machine: MachineId;
  /** Starts the voice: in the chat on screen, else over the screen for the last chat. */
  onWake: (speech?: IWakeSpeech) => void;
  consent?: string;
  dictation?: boolean;
}

const WakeWord = ({ machine, onWake, consent, dictation }: IWakeWordProps) => {
  const [authorized, setAuthorized] = useState<MachineId | null>(null);
  const on = authorized === machine;
  const voiceOn = useVoiceOn();
  const woke = useRef(false);
  const wakeRef = useRef(onWake);
  useEffect(() => {
    wakeRef.current = onWake;
  }, [onWake]);

  useEffect(() => {
    let live = true;
    const take = (st: IVoiceState) =>
      live && setAuthorized((dictation || st.ready) && st.wake?.on ? machine : null);
    void loadVoiceState(machine)
      .then(take)
      .catch(() => undefined);
    const stop = onVoiceState(machine, take);
    return () => {
      live = false;
      stop();
      dropModel();
    };
  }, [machine, dictation]);

  useEffect(() => {
    if (!on) dropModel();
  }, [on]);

  // The conversation the phrase began is over: the falling chime.
  useEffect(() => {
    if (voiceOn || !woke.current) return;
    woke.current = false;
    chime('end');
  }, [voiceOn]);

  useEffect(() => {
    if (!on || voiceOn) return;
    const controller = new AbortController();
    let live = true;
    const failed = (e: unknown) => {
      if (!live || controller.signal.aborted) return;
      setWakeListening(false);
      const mic = e instanceof DOMException && (e.name === 'NotAllowedError' || e.name === 'NotFoundError');
      toast(t(mic ? 'next.chatgpt.voice.wakeMic' : 'next.chatgpt.voice.wakeModel'), { tone: 'warning' });
    };
    listenForWake(
      machine,
      (speech) => {
        if (!live) {
          speech?.samples.fill(0);
          return;
        }
        woke.current = true;
        chime('start');
        wakeRef.current(speech);
      },
      controller.signal,
      failed,
      consent,
    ).then((s) => {
      if (live) setWakeListening(true);
      else s();
    }, failed);
    return () => {
      live = false;
      controller.abort();
      setWakeListening(false);
    };
  }, [on, voiceOn, machine, consent]);

  return null;
};

export default WakeWord;
