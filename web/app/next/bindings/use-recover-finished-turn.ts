import { useEffect } from 'react';
import { hub } from '@/next/core/realtime/hub';
import type { ConvId, MachineId, TurnSummary } from '@/next/protocol/v2';
import { useEntry, useTurn } from '@/next/stores/conversation';

// The list and the transcript arrive independently. Give the terminal frame time to arrive
// before requesting a fresh snapshot of this chat on its existing connection.
export function useRecoverFinishedTurn(
  machine: MachineId,
  conv: ConvId,
  online: boolean,
  summary?: TurnSummary | null,
) {
  const turn = useTurn(conv, summary?.id ?? '')?.turn;
  const answer = useEntry(conv, turn?.answerEntryId ?? '');
  const incomplete = turn?.status === 'live' || (!!turn?.answerEntryId && !answer);
  const staleId =
    online && summary && summary.status !== 'live' && incomplete && turn?.startedAt === summary.startedAt
      ? summary.id
      : null;
  useEffect(() => {
    if (!staleId) return;
    const timer = window.setTimeout(() => hub.client(machine)?.resnapshot(`conv:${conv}`), 1500);
    return () => window.clearTimeout(timer);
  }, [machine, conv, staleId]);
}
