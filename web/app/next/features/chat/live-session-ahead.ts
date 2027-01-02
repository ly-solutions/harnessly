// The chat's live session is readied as the person writes to a chat whose agents may control this computer (ARKLUAL-18):
// a warm session saves the model's start when the agent hands it a goal. The desktop links the computer the same way
// (useLocalBrowserAhead), and only once it is linked is there a device to act on. The runtime keeps the session warm for
// ten minutes and makes none when all of its sessions are busy, so asking again while the person writes costs nothing.
import { useEffect } from 'react';
import { deviceId } from '@/next/core/device';
import { machineApi } from '@/next/core/net/machine';
import { localComputerLinked } from '@/next/lib/native/local-browser';
import { DEVICE_HEADER, type ConvId, type MachineId } from '@/next/protocol/v2';

/** How often a chat's session is asked for while the person writes. */
export const AHEAD_EVERY_MS = 60_000;

const asked = new Map<string, number>();

/** Readies the chat's live session, unless there is no computer to control or it was asked for a moment ago. */
export const warmLiveSession = (
  machine: MachineId,
  conv: ConvId,
  now = Date.now(),
  panelLinked = false,
): void => {
  if (!panelLinked && !localComputerLinked(machine)) return;
  const key = `${machine}/${conv}`;
  if (now - (asked.get(key) ?? -Infinity) < AHEAD_EVERY_MS) return;
  asked.set(key, now);
  fetch(machineApi(machine).http(`/conversations/${encodeURIComponent(conv)}/computer/live`), {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', [DEVICE_HEADER]: deviceId() },
    body: JSON.stringify({ action: 'warm' }),
    signal: AbortSignal.timeout(15_000),
  }).catch(() => asked.delete(key)); // the machine did not hear it: the next key asks again
};

/** The composer of this chat: writing in it readies the live session. */
export const useLiveSessionAhead = (machine: MachineId | null, conv: ConvId | null): void => {
  useEffect(() => {
    if (!machine || !conv) return;
    const onInput = (event: Event) => {
      const target = event.target;
      if (target instanceof HTMLElement && target.closest('.hx-composer')) warmLiveSession(machine, conv);
    };
    document.addEventListener('input', onInput, true);
    return () => document.removeEventListener('input', onInput, true);
  }, [machine, conv]);
};
