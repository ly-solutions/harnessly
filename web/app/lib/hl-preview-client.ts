import { t } from '@/lib/i18n';
import { appHost } from '@/lib/site';
import { appFetch, scopedAppPath } from '@/lib/app-path';
import { stampSlot } from '@/next/core/net/preview-stamp';

/** The runtime answers 404 to opening a preview: an old runtime without its own slots, or a gateway without the preview. */
export class PreviewUnavailableError extends Error {
  constructor() {
    super(t('lib.hlPreviewClient.gatewayOnly'));
  }
}

export interface IOpenedPreview {
  slot: number;
  origin: string;
  enterUrl: string;
  /** Neighbour ports (MFE remotes) served under `/__tk/p/<port>` of this slot: a reload opens them again. */
  neighbours: number[];
  /** The machine the preview was opened on when it is not the page's own (a board of another machine's library). */
  machineId?: string;
}

export interface IPreviewTarget {
  port: number;
  path: string;
}

export interface IPortTarget extends IPreviewTarget {
  kind: 'port';
}

export interface IUrlTarget {
  kind: 'url';
  /** `https://host[:port]`, as `URL.origin` writes it. */
  origin: string;
  path: string;
}

/** What the preview opens: a dev server of the machine or an external site. */
export type TPreviewTarget = IPortTarget | IUrlTarget;

/** The slot lease key of a target, without the path. */
export type TSlotTarget = { kind: 'port'; port: number } | { kind: 'url'; origin: string };

export const PATH_ERROR = t('lib.hlPreviewClient.invalidPath');

/** The path leaves as ASCII: the gateway refuses anything else, and an unencoded Cyrillic Location would be invalid. */
export const encodePath = (path: string): string => {
  try {
    return encodeURI(decodeURI(path));
  } catch {
    throw new Error(PATH_ERROR);
  }
};

const GATEWAY_ERRORS: Record<string, string> = {
  'invalid neighbours': t('lib.hlPreviewClient.invalidNeighbours'),
  'invalid target': t('lib.hlPreviewClient.invalidTarget'),
  'invalid slot': t('lib.hlPreviewClient.invalidSlot'),
  'invalid path': PATH_ERROR,
  'preview slots unavailable': t('lib.hlPreviewClient.slotsUnavailable'),
  'preview slots need https origins': t('lib.hlPreviewClient.slotsNeedHttps'),
};

const failureText = async (response: Response): Promise<string> => {
  const body = (await response.json().catch(() => null)) as { error?: unknown } | null;
  const known = typeof body?.error === 'string' ? GATEWAY_ERRORS[body.error] : undefined;
  return known ?? t('lib.hlPreviewClient.openFailed', { status: response.status });
};

export const openRequestBody = (
  target: TPreviewTarget,
  slot: number,
  neighbours: readonly number[] = [],
) => ({
  target:
    target.kind === 'port' ? { kind: 'port', port: target.port } : { kind: 'url', origin: target.origin },
  slot,
  path: target.path,
  ...(target.kind === 'port' && neighbours.length > 0 ? { neighbours: [...neighbours] } : {}),
});

export const openPreview = async (
  target: TPreviewTarget,
  slot = 1,
  neighbours: readonly number[] = [],
  machineId?: string,
): Promise<IOpenedPreview> => {
  let response: Response;
  try {
    response = await appFetch(scopedAppPath('/api/preview/open', machineId), {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(openRequestBody(target, slot, neighbours)),
    });
  } catch (error) {
    // A lapsed Teleport session answers with a cross-origin redirect, which fetch reports as a TypeError.
    if (error instanceof TypeError)
      throw new Error(t('lib.hlPreviewClient.sessionExpired', { host: appHost() }), { cause: error });
    throw error;
  }
  if (response.status === 404) throw new PreviewUnavailableError();
  if (!response.ok) throw new Error(await failureText(response));
  const opened = (await response.json()) as Omit<IOpenedPreview, 'neighbours'>;
  stampSlot(slot);
  return {
    ...opened,
    neighbours: target.kind === 'port' ? [...neighbours] : [],
    ...(machineId ? { machineId } : {}),
  };
};
