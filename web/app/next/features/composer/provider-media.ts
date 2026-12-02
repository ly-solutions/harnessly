import { useEffect, useState } from 'react';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import type { MachineId } from '@/next/protocol/v2';
import { t } from '@/next/i18n';

const operations = ['video', 'image', 'speech', 'transcribe', 'realtime'] as const;
type Operation = (typeof operations)[number];

export interface ProviderMedia {
  provider: string;
  profileId: string;
  chatModel: string;
  model: string;
  operation: Operation;
  unavailable?: 'native-route' | 'cost-cap' | 'credentials';
}

const valid = (row: unknown): row is ProviderMedia =>
  typeof row === 'object' &&
  row !== null &&
  'provider' in row &&
  typeof row.provider === 'string' &&
  'profileId' in row &&
  typeof row.profileId === 'string' &&
  'chatModel' in row &&
  typeof row.chatModel === 'string' &&
  'model' in row &&
  typeof row.model === 'string' &&
  'operation' in row &&
  operations.some((op) => op === row.operation) &&
  (!('unavailable' in row) ||
    ['native-route', 'cost-cap', 'credentials'].some((reason) => row.unavailable === reason));

/** A gateway alias in the text-model list is meaningful only on the connection that advertised it. */
export function useProviderMedia(machine?: MachineId | null) {
  const [catalog, setCatalog] = useState<{ machine: MachineId; rows: ProviderMedia[] } | null>(null);
  useEffect(() => {
    if (!machine) return;
    const abort = new AbortController();
    const load = async () => {
      const response = await fetch(runtimePath(platformPath('/media?catalog=1'), machine), {
        signal: AbortSignal.any([abort.signal, AbortSignal.timeout(8000)]),
        credentials: 'same-origin',
      });
      if (!response.ok) return [];
      const data = await response.json();
      return Array.isArray(data?.models) ? (data.models.filter(valid) as ProviderMedia[]) : [];
    };
    void load()
      .catch(() => [])
      .then((rows) => {
        if (!abort.signal.aborted) setCatalog({ machine, rows });
      });
    return () => abort.abort();
  }, [machine]);
  return machine && catalog?.machine === machine ? catalog.rows : null;
}

/** Visible and editable before submission. The current agent receives the exact tool, model and provider. */
export function mediaBrief(row: ProviderMedia) {
  const args = JSON.stringify({ provider: row.provider, model: row.model, operation: row.operation });
  const audio = row.operation === 'realtime' || row.operation === 'transcribe';
  return t(audio ? 'next.providerMedia.audioBrief' : 'next.providerMedia.promptBrief', { args });
}
