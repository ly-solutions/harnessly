import { isObject } from './contract';
import type { IAppConfig } from '@/platform/config';

export type Problem = 'unavailable' | 'empty' | 'offline';
export interface PendingMachine {
  id: string;
  name: string;
  state: 'needs_trust' | 'blocked';
  requestedAt?: string;
  retryAt?: string;
}
export interface Access {
  state: 'no_machine' | 'ready' | PendingMachine['state'];
  machines: PendingMachine[];
  workspaceExtension?: unknown;
}

export function endpoint(
  config: Pick<IAppConfig, 'workspaceAccess' | 'hubUrl'>,
  origin: string,
): string | null {
  try {
    const url = new URL(
      config.workspaceAccess || (config.hubUrl ? config.hubUrl + '/api/me/workspace-access' : ''),
      origin,
    );
    if (
      url.origin !== origin ||
      !url.pathname.endsWith('/api/me/workspace-access') ||
      url.username ||
      url.password ||
      url.search ||
      url.hash
    )
      return null;
    return url.href;
  } catch {
    return null;
  }
}

export function parseAccess(value: unknown): Access | null {
  if (!isObject(value) || !Array.isArray(value.machines)) return null;
  const { state, machines, workspaceExtension } = value;
  if (state !== 'ready' && state !== 'no_machine' && state !== 'needs_trust' && state !== 'blocked')
    return null;
  const valid = machines.filter(
    (v): v is PendingMachine =>
      isObject(v) &&
      typeof v.id === 'string' &&
      v.id !== '' &&
      typeof v.name === 'string' &&
      (v.state === 'needs_trust' || v.state === 'blocked') &&
      (v.requestedAt === undefined || typeof v.requestedAt === 'string') &&
      (v.retryAt === undefined || typeof v.retryAt === 'string'),
  );
  return { state, machines: valid, workspaceExtension };
}

export async function fetchAccess(url: string, signal: AbortSignal, machineId?: string) {
  const res = await fetch(url, {
    signal,
    cache: 'no-store',
    credentials: 'same-origin',
    redirect: 'error',
    headers: { Accept: 'application/json', ...(machineId ? { 'Content-Type': 'application/json' } : {}) },
    ...(machineId ? { method: 'POST', body: JSON.stringify({ machineId }) } : {}),
  });
  if (!res.ok) return { status: res.status, data: null, retry: Number(res.headers.get('Retry-After')) || 0 };
  return { status: res.status, data: parseAccess(await res.json()), retry: 0 };
}
