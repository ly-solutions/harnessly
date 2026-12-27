// The voice mode's state of a machine (provider, readiness and preferences), kept fresh:
// a read that failed (the machine was briefly off the hub) is asked again, and a setting saved later comes in.
import { useEffect, useState, type Dispatch, type SetStateAction } from 'react';
import {
  loadVoiceState,
  onVoiceState,
  voiceStateRetryDelay,
  type IVoiceState,
} from '@/next/features/voice-live/api';
import type { MachineId } from '@/next/protocol/v2';

export const useVoiceState = (
  machine: MachineId | null,
): [IVoiceState | null, Dispatch<SetStateAction<IVoiceState | null>>] => {
  const [state, setState] = useState<IVoiceState | null>(null);
  useEffect(() => {
    if (!machine) return;
    let pending = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const load = (tries: number) => {
      loadVoiceState(machine).then(
        (st) => {
          if (pending) setState(st);
        },
        () => {
          if (pending) timer = setTimeout(() => load(tries + 1), voiceStateRetryDelay(tries));
        },
      );
    };
    load(0);
    const off = onVoiceState(machine, (st) => {
      // A save is newer than the initial read, even if that read takes longer.
      pending = false;
      clearTimeout(timer);
      setState(st);
    });
    return () => {
      pending = false;
      clearTimeout(timer);
      off();
    };
  }, [machine]);
  return [state, setState];
};

/** Keep a selected provider reachable even when its key or sign-in is missing. */
export const voiceOffered = (state: IVoiceState | null): boolean =>
  !!(state?.ready || state?.provider || state?.subscription);
