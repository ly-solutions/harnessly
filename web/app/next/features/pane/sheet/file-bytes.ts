// A file on the machine as the pane's views need it: its revision, which says it changed, the whole file written back over
// the revision it was read at (a file changed since is refused, not overwritten), and its kept earlier states.
import { downloadHref } from '@/next/features/pane/download';
import { askFile, FAULT, FileFault, faultOfStatus } from '@/next/features/pane/file-fault';
import { runtimePath } from '@/next/core/net/machine';
import type { ConvId, MachineId } from '@/next/protocol/v2';

type TPath = Parameters<typeof runtimePath>[0];

const route = (m: MachineId, query: string) => runtimePath(`/api/v2/file-bytes?${query}` as TPath, m);
const enc = encodeURIComponent;

export class FileConflict extends Error {}

const readDoc = async (res: Response) => {
  const doc = (await res.json().catch(() => null)) as Record<string, unknown> | null;
  if (!res.ok) throw new Error(String(doc?.error ?? `HTTP ${res.status}`));
  return doc;
};

const revisionOf = (doc: Record<string, unknown> | null): string => {
  if (typeof doc?.revision !== 'string') throw new Error('bad answer');
  return doc.revision;
};

const revisionIn = async (res: Response): Promise<string> =>
  revisionOf((await res.json().catch(() => null)) as Record<string, unknown> | null);

/** The file's state by the viewer's own route. One of a chat's folder outside the viewer's places is refused there and
 *  asked through the chat, under the rule the file itself is read by. */
export const fileRevision = async (
  m: MachineId,
  path: string,
  signal?: AbortSignal,
  conv?: ConvId,
): Promise<string> => {
  try {
    return await revisionIn(await askFile(route(m, `path=${enc(path)}`), { signal }));
  } catch (failure) {
    if (!conv || !(failure instanceof FileFault) || failure.fault !== FAULT.denied) throw failure;
    const res = await askFile(`${downloadHref(m, conv, [path])}&revision=1`, { signal });
    // A runtime that does not know the question answers with the file.
    if (!res.headers.get('content-type')?.startsWith('application/json')) {
      void res.body?.cancel().catch(() => undefined);
      throw failure;
    }
    return revisionIn(res);
  }
};

/** Saves over the revision that was read; `revision` null writes whatever is there now. Answers the new revision. */
export const saveFileBytes = async (
  m: MachineId,
  path: string,
  bytes: Uint8Array,
  revision: string | null,
): Promise<string> => {
  const query = `path=${enc(path)}${revision === null ? '' : `&revision=${enc(revision)}`}`;
  const res = await fetch(route(m, query), {
    method: 'PUT',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/octet-stream' },
    body: bytes as BodyInit,
  }).catch(() => {
    throw new FileFault(FAULT.link);
  });
  if (res.status === 409) throw new FileConflict('conflict');
  if (!res.ok) throw new FileFault(faultOfStatus(res.status));
  return revisionIn(res);
};

export interface IFileVersion {
  id: string;
  /** ms */
  at: number;
  size: number;
}

export const fileVersions = async (m: MachineId, path: string): Promise<IFileVersion[]> => {
  const doc = await readDoc(
    await fetch(route(m, `path=${enc(path)}&versions=1`), { credentials: 'same-origin' }),
  );
  return (doc?.versions ?? []) as IFileVersion[];
};

export const restoreFileVersion = async (m: MachineId, path: string, id: string): Promise<string> =>
  revisionOf(
    await readDoc(
      await fetch(route(m, `path=${enc(path)}&restore=${enc(id)}`), {
        method: 'POST',
        credentials: 'same-origin',
      }),
    ),
  );
