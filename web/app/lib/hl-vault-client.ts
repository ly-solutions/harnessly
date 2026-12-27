import { appFetch } from '@/lib/app-path';
import type { IVaultAuditEvent, IVaultEntry, TVaultStatus } from '@/types/vault';
import { t } from '@/lib/i18n';

/** Calls of the page to the safe; the gateway answers them itself, with the person's Teleport identity. */

const BASE = '/api/platform/vault';
/** Window event after the person changed the safe: «Sign in as …» buttons reload their entries. */
export const VAULT_CHANGED_EVENT = 'hl:vault-changed' as const;

export class VaultError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly needsApproval = false,
  ) {
    super(message);
  }
}

const call = async <T>(path: string, init: { method?: string; body?: unknown } = {}): Promise<T> => {
  const response = await appFetch(`${BASE}${path}`, {
    method: init.method ?? 'GET',
    cache: 'no-store',
    credentials: 'same-origin',
    headers: {
      'x-hl-vault': '1',
      ...(init.body === undefined ? {} : { 'content-type': 'application/json' }),
    },
    body: init.body === undefined ? undefined : JSON.stringify(init.body),
  });
  if (response.status === 204) return undefined as T;
  const body = (await response.json().catch(() => null)) as
    (T & { error?: unknown; needsApproval?: unknown }) | null;
  if (!response.ok) {
    const said =
      typeof body?.error === 'string' && body.error
        ? body.error
        : t('lib.hlVaultClient.error', { status: response.status });
    throw new VaultError(said, response.status, body?.needsApproval === true);
  }
  if (!body || typeof body !== 'object')
    throw new VaultError(t('lib.hlVaultClient.badReply'), response.status);
  return body as T;
};

export const vaultChanged = (): void => {
  window.dispatchEvent(new Event(VAULT_CHANGED_EVENT));
};

export const fetchVaultStatus = async (): Promise<TVaultStatus> => {
  try {
    const status = await call<TVaultStatus>('/status');
    if (status.enabled === true || (status.enabled === false && typeof status.reason === 'string'))
      return status;
    return { enabled: false, reason: t('lib.hlVaultClient.badReply') };
  } catch (error) {
    return {
      enabled: false,
      reason: error instanceof Error ? error.message : t('lib.hlVaultClient.unavailable'),
    };
  }
};

export const fetchVaultEntries = async (): Promise<IVaultEntry[]> => {
  const { entries } = await call<{ entries?: unknown }>('/entries');
  if (!Array.isArray(entries)) throw new VaultError(t('lib.hlVaultClient.badReply'), 200);
  return entries as IVaultEntry[];
};

export const fetchVaultAudit = async (): Promise<IVaultAuditEvent[]> =>
  (await call<{ events: IVaultAuditEvent[] }>('/audit')).events;

export interface IVaultDraft {
  origin: string;
  login: string;
  password: string;
  label: string;
  shared: boolean;
}

export const createVaultEntry = async (draft: IVaultDraft): Promise<IVaultEntry> =>
  (
    await call<{ entry: IVaultEntry }>('/entries', {
      method: 'POST',
      body: { ...draft, label: draft.label.trim() || null },
    })
  ).entry;

export const updateVaultEntry = async (
  id: string,
  change: { login?: string; password?: string; label?: string | null },
): Promise<IVaultEntry> =>
  (
    await call<{ entry: IVaultEntry }>(`/entries/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: change,
    })
  ).entry;

export const deleteVaultEntry = (id: string): Promise<void> =>
  call(`/entries/${encodeURIComponent(id)}`, { method: 'DELETE' });

export const revokeVaultGrants = (id: string): Promise<void> =>
  call(`/entries/${encodeURIComponent(id)}/grants`, { method: 'DELETE' });
