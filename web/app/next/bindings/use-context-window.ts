// How full the chat's agent window is, for the composer's ring: read when the chat opens and again whenever its agent
// stops working (a turn's answer, a compaction). Nothing until the first answer says.
import { useEffect, useState } from 'react';
import { loadContext } from '@/next/commands/pages';
import { useLinkRestored } from '@/next/stores/connection';
import type { ConvContext, ConvId, MachineId } from '@/next/protocol/v2';

const RETRY_MS = [1500, 4000] as const;
const WORKING_POLL_MS = 10000;

export const useContextWindow = (
  machine: MachineId | null,
  conv: ConvId,
  working: boolean,
  reportedZero = false,
): ConvContext | null => {
  // The answer keeps the chat it is of: another chat shows nothing until its own comes.
  const [value, setValue] = useState<{ conv: ConvId; window: ConvContext } | null>(null);
  // The ring shows nothing while the machine is away; when the link returns it is read again, quietly.
  const restored = useLinkRestored(machine);
  useEffect(() => {
    if (!machine) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | null = null;
    const read = (attempt: number) => {
      void loadContext(machine, conv).then((outcome) => {
        if (!live) return;
        if ('ok' in outcome) {
          setValue({ conv, window: outcome.value });
          if (working) timer = setTimeout(() => read(0), WORKING_POLL_MS);
          return;
        }
        // Antigravity's ACP bridge may report usage_update slightly after a turn ends or on session attach:
        // retry briefly before giving up so the ring appears without needing a manual reload.
        if (!working && attempt < RETRY_MS.length) {
          timer = setTimeout(() => read(attempt + 1), RETRY_MS[attempt]);
        } else if (working) {
          timer = setTimeout(() => read(0), WORKING_POLL_MS);
        }
      });
    };
    if (working) {
      timer = setTimeout(() => read(0), WORKING_POLL_MS);
    } else {
      read(0);
    }
    return () => {
      live = false;
      if (timer !== null) clearTimeout(timer);
    };
  }, [machine, conv, working, restored]);
  // Some runtimes estimate a positive window before an answer. Antigravity only sends a measured window.
  return value?.conv === conv && value.window.limitTokens > 0 && (reportedZero || value.window.usedTokens > 0)
    ? value.window
    : null;
};
