/** Calls of the Disk tab other than the upload: roots, listing, new folder, download. */
import { appFetch } from '@/lib/app-path';
import { t } from '@/lib/i18n';

export interface IDiskRoot {
  id: string;
  label: string;
  path: string;
}

export interface IDiskLocation {
  root: string;
  /** Relative to the root, `a/b`; empty is the root itself. */
  path: string;
}

/** What the person is told, and whether asking again can help: only a network break or a server fault can. */
export class DiskFailure extends Error {
  constructor(
    message: string,
    readonly retryable: boolean,
  ) {
    super(message);
  }
}

const asRecord = (value: unknown): Record<string, unknown> =>
  typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : {};

export const diskFailureOf = (status: number, json: unknown): DiskFailure => {
  const { error, message } = asRecord(json);
  if (status === 404 && error === 'files-unavailable')
    return new DiskFailure(t('lib.hlDiskApi.unavailable'), false);
  if (typeof message === 'string' && message) return new DiskFailure(message, status >= 500);
  if (status === 403) return new DiskFailure(t('lib.hlDiskApi.forbidden'), false);
  if (status === 404) return new DiskFailure(t('lib.hlDiskApi.folderGone'), false);
  if (status >= 500) return new DiskFailure(t('lib.hlDiskApi.machineError', { status }), true);
  return new DiskFailure(t('lib.hlDiskApi.requestFailed', { status }), false);
};

const networkFailure = (): DiskFailure => new DiskFailure(t('lib.hlDiskApi.offline'), true);

const call = async (path: string, init: RequestInit): Promise<unknown> => {
  let response: Response;
  try {
    response = await appFetch(path, init);
  } catch (error) {
    if (error instanceof Error && error.name === 'AbortError') throw error;
    throw networkFailure();
  }
  const json: unknown = await response.json().catch(() => null);
  if (!response.ok) throw diskFailureOf(response.status, json);
  return json;
};

export const fetchDiskRoots = async (signal: AbortSignal): Promise<IDiskRoot[]> => {
  const { roots } = asRecord(await call('/api/fs/roots', { signal }));
  return Array.isArray(roots) ? (roots as IDiskRoot[]) : [];
};

export const createDiskFolder = async ({ root, path }: IDiskLocation, name: string): Promise<void> => {
  await call('/api/fs/mkdir', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ root, path, name }),
  });
};

const withoutTrailingSlash = (path: string): string => path.replace(/\/+$/, '');

/** A folder of the machine, as an absolute path, in terms of the roots: the longest root that contains it wins. */
export const locateDiskPlace = (
  absolute: string,
  roots: readonly IDiskRoot[],
): { root: IDiskRoot; path: string } | null => {
  const target = withoutTrailingSlash(absolute);
  let best: { root: IDiskRoot; base: string } | null = null;
  for (const root of roots) {
    const base = withoutTrailingSlash(root.path);
    const inside = target === base || target.startsWith(`${base}/`);
    if (inside && (best === null || base.length > best.base.length)) best = { root, base };
  }
  return best && { root: best.root, path: target.slice(best.base.length).replace(/^\//, '') };
};
