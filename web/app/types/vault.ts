/** What the gateway's safe API answers; none of it ever carries a password. */

export type TVaultActor = 'person' | 'agent';

export interface IVaultEntry {
  id: string;
  origin: string;
  login: string;
  label: string | null;
  shared: boolean;
  /** The person may change or delete it: their own entry, or a shared one they edit. */
  mine: boolean;
  createdAt: string;
  updatedAt: string;
  lastUsedAt: string | null;
}

export type TVaultStatus =
  { enabled: true; canShare: boolean; grantHours: number } | { enabled: false; reason: string };

export interface IVaultAuditEvent {
  at: string;
  entryId: string | null;
  origin: string | null;
  action: string;
  actor: TVaultActor;
  agentKey: string | null;
  outcome: string;
}

export const VAULT_MAX_LOGIN = 256;
export const VAULT_MAX_PASSWORD = 1024;
export const VAULT_MAX_LABEL = 120;
