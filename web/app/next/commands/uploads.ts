// A file to the machine ahead of send (spec §3), any size: the runtime opens a session (POST /api/v2/uploads), takes
// the file in chunks (PATCH with Upload-Offset), and closes it (POST …/complete). Nothing is held in memory: a chunk is
// a slice of the file, the runtime writes it to a temporary file and renames it into place at the end. After a break
// the page asks the machine where it is (HEAD) and goes on from there; a try that gives up keeps its session in
// `IUploadSession`, so «Повторить» goes on from the bytes the machine has. XHR, because only it reports how much of a
// chunk has left.
import { hashBlob } from '@/next/commands/hash-blob';
import { savingData } from '@/next/core/net/data-saver';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import { deviceId } from '@/next/core/device';
import { gatewayPath, machineApi } from '@/next/core/net/machine';
import { previewUrl } from '@/next/features/pane/delivered';
import { appConfig } from '@/platform/config';
import {
  DEVICE_HEADER,
  parsePage,
  type AttachmentRef,
  type MachineId,
  type RefuseCode,
} from '@/next/protocol/v2';

// An upload's id, or the file of one an agent was given (<uploads>/<id>.<ext>): what GET /api/v2/uploads/{id} serves.
const UPLOAD_ID = /(?:^|\/)(up_[A-Z2-7]+)(?:\.[a-z0-9]{1,8})?$/;

/**
 * A picture this page has just put on the machine, shown from the page's own copy: the composer and the
 * message draw it at once, while its copy is still on the way to the hub (hashing and the PUTs take seconds, minutes
 * for a big file). Read from the hub then, it is not there yet and comes from the machine. Kept for the page's life,
 * the last LOCAL_COPIES_MAX of them.
 */
const localCopies = new Map<string, { url: string; bytes: number }>();
const LOCAL_COPIES_MAX = 100;
const LOCAL_BYTES_MAX = 64 * 1024 * 1024;
let localBytes = 0;
const copyKey = (m: MachineId, id: string) => JSON.stringify([m, id]);
const keepLocalCopy = (m: MachineId, id: string, file: Blob) => {
  const key = copyKey(m, id);
  if (localCopies.has(key) || typeof URL === 'undefined' || typeof URL.createObjectURL !== 'function') return;
  let url: string;
  try {
    url = URL.createObjectURL(file);
  } catch {
    return;
  }
  localCopies.set(key, { url, bytes: file.size });
  localBytes += file.size;
  while (localCopies.size > LOCAL_COPIES_MAX || localBytes > LOCAL_BYTES_MAX) {
    const [oldest, old] = localCopies.entries().next().value!;
    localCopies.delete(oldest);
    localBytes -= old.bytes;
    URL.revokeObjectURL(old.url);
  }
};

onReadsForgotten(() => {
  for (const { url } of localCopies.values()) URL.revokeObjectURL(url);
  localCopies.clear();
  localBytes = 0;
});

/** Where the picture of an attachment is on its machine; null for one the runtime did not take as an upload. */
export const uploadSrc = (m: MachineId, item: { id: string; mime?: string }): string | null => {
  // A picture pasted into the agent's own terminal lives in the transcript itself.
  if (item.id.startsWith('data:image/')) return item.id;
  const kept = keptSha(item.id);
  if (kept) {
    const local = localCopies.get(copyKey(m, item.id));
    if (local) return local.url;
    const type = item.mime ? `&type=${encodeURIComponent(item.mime)}` : '';
    return `${gatewayPath(`/uploads/blobs/${kept}`)}?machine=${encodeURIComponent(m)}${type}`;
  }
  const id = UPLOAD_ID.exec(item.id)?.[1];
  if (!id) {
    // A picture stored on the machine (e.g. Antigravity's .user_uploaded/uploaded_media_*) opens through file-preview.
    if (item.id.startsWith('/')) return previewUrl(m, item.id);
    return null;
  }
  // under a hub the upload is read from the hub's store (it sends the machine's copy on for older ones).
  if (appConfig().centralUploads)
    return (
      localCopies.get(copyKey(m, id))?.url ??
      `${gatewayPath(`/uploads/files/${id}`)}?machine=${encodeURIComponent(m)}`
    );
  return machineApi(m).http(`/uploads/${id}`);
};

/** The largest file of a chat the hub's store takes: the store's own limit for a file. */
export const HUB_ATTACH_MAX_BYTES = 50 * 1024 * 1024;

/**
 * Puts what the machine took into the hub's store as well: the bytes under their sha256, then which upload of
 * the machine they are. The chat then reads it from the hub, with the machine off too. Best effort: a failure leaves the
 * upload on the machine only, as before, and is not the person's to see.
 */
export async function mirrorUpload(m: MachineId, file: Blob, ref: AttachmentRef): Promise<boolean> {
  const id = UPLOAD_ID.exec(ref.id)?.[1];
  if (
    !appConfig().centralUploads ||
    !id ||
    file.size > HUB_ATTACH_MAX_BYTES ||
    typeof crypto === 'undefined' ||
    !crypto.subtle
  )
    return false;
  if (ref.kind === 'image') keepLocalCopy(m, id, file);
  try {
    const sha = await hashBlob(file);
    const q = `?machine=${encodeURIComponent(m)}`;
    const put = await fetch(`${gatewayPath(`/uploads/blobs/${sha}`)}${q}`, {
      method: 'PUT',
      body: file,
      credentials: 'same-origin',
    });
    if (!put.ok) return false;
    const named = await fetch(`${gatewayPath(`/uploads/refs/${id}`)}${q}`, {
      method: 'PUT',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sha256: sha, mime: ref.mime, name: ref.name, size: file.size }),
    });
    return named.ok;
  } catch {
    return false;
  }
}

/**
 * An attachment put into the hub's store, not on a machine: `hub:<sha256>` (HRN-879 for a machine that is off; GitHub
 * #112 for every chat under a hub). The message names it (attachmentWireId) and the machine that runs the chat takes
 * its copy from the hub before the message is read.
 */
const KEPT = /^hub:([0-9a-f]{64})$/;
export const keptSha = (id: string): string | null => KEPT.exec(id)?.[1] ?? null;

const IMAGE_MIMES: ReadonlySet<string> = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp']);

/** Puts a file into the hub's store for a machine that is off; the attachment names it by its hash. */
export async function keepInHub(
  m: MachineId,
  file: Blob & { name?: string },
  onProgress: (done: number, total: number) => void,
  signal?: AbortSignal,
): Promise<UploadOutcome> {
  const generation = readGeneration();
  const stop = signal ?? new AbortController().signal;
  if (stop.aborted) return { ok: false, code: UPLOAD_FAILURE.aborted };
  if (file.size > HUB_ATTACH_MAX_BYTES) return { ok: false, code: UPLOAD_FAILURE.tooLarge };
  if (typeof crypto === 'undefined' || !crypto.subtle) return { ok: false, code: UPLOAD_FAILURE.network };
  const name = file.name || `paste-${Date.now()}.${file.type.split('/')[1] || 'bin'}`;
  const mime = file.type || 'application/octet-stream';
  try {
    const sha = await hashBlob(file, stop);
    const url = `${gatewayPath(`/uploads/blobs/${sha}`)}?machine=${encodeURIComponent(m)}`;
    let sent = 0;
    const put = await exchangeAt(url, 'PUT', {
      body: file,
      signal: stop,
      onSent: (done) => {
        sent = done;
        onProgress(done, file.size);
      },
    });
    if (put === 'aborted' || stop.aborted || generation !== readGeneration())
      return { ok: false, code: UPLOAD_FAILURE.aborted };
    if (put === null || put.status < 200 || put.status >= 300) {
      // Only a lost acknowledgement is ambiguous. Verify the owner's copy before
      // falling back to the machine and sending a complete photo over the uplink again.
      const uncertain = sent === file.size && (!put || isServerFault(put.status));
      const found = uncertain ? await exchangeAt(url, 'HEAD', { signal: stop }) : null;
      if (found === 'aborted' || stop.aborted || generation !== readGeneration())
        return { ok: false, code: UPLOAD_FAILURE.aborted };
      if (found?.status !== 200 || found.header('ETag') !== `"${sha}"`)
        return { ok: false, code: put === null ? UPLOAD_FAILURE.network : UPLOAD_FAILURE.http };
    }
    if (IMAGE_MIMES.has(mime)) keepLocalCopy(m, `hub:${sha}`, file);
    onProgress(file.size, file.size);
    return {
      ok: true,
      ref: { id: `hub:${sha}`, name, kind: IMAGE_MIMES.has(mime) ? 'image' : 'file', mime },
    };
  } catch {
    return { ok: false, code: stop.aborted ? UPLOAD_FAILURE.aborted : UPLOAD_FAILURE.network };
  }
}

/**
 * The attachment of a message that was sent, as a new message may name it: the upload's id out of the path the agent was
 * given, a file of the hub's store as it is. Null for one that is neither (a picture inside the transcript, a file of the
 * machine's own): it cannot be sent again.
 */
export const resendable = (a: AttachmentRef): AttachmentRef | null => {
  if (keptSha(a.id)) return a;
  const id = UPLOAD_ID.exec(a.id)?.[1];
  return id ? { ...a, id } : null;
};

/**
 * What a message names an attachment by. One kept in the hub goes as `hub:<sha256>?n=<name>&t=<type>`: the message
 * carries only ids, and the machine that runs the chat takes the file from the hub's store (it may be another machine
 * than the one the page is on) and needs the name and the type to make a file of it. Any other id goes as it is.
 */
export function attachmentWireId(a: Pick<AttachmentRef, 'id' | 'name' | 'mime'>): string {
  const sha = keptSha(a.id);
  if (!sha) return a.id;
  const q = new URLSearchParams();
  if (a.name) q.set('n', a.name);
  if (a.mime) q.set('t', a.mime);
  const query = q.toString();
  return query ? `${a.id}?${query}` : a.id;
}

export const UPLOAD_FAILURE = {
  network: 'network',
  http: 'http',
  aborted: 'aborted',
  noSpace: 'no-space',
  tooLarge: 'too-large',
  /** The runtime said why in its own words (`message`). */
  refused: 'refused',
} as const;
type TUploadFailure = (typeof UPLOAD_FAILURE)[keyof typeof UPLOAD_FAILURE];

export type UploadOutcome =
  | { ok: true; ref: AttachmentRef }
  | {
      ok: false;
      code: RefuseCode | TUploadFailure | 'timeout';
      /** The runtime's own words, in Russian, for `refused`. */
      message?: string;
      /** For `no-space`: what the file needs and what the disk has. */
      need?: number;
      free?: number;
    };

/** The session a try keeps for the next one: where the machine holds the bytes already sent. */
export interface IUploadSession {
  id: string | null;
  chunk: number;
}

export const newUploadSession = (): IUploadSession => ({ id: null, chunk: 0 });

/** A link silent for this long is a broken one; a chunk goes again from the offset the machine has. */
const IDLE_MS = 60_000;
const RETRY_FIRST_MS = 1000;
const RETRY_MAX_MS = 15_000;
/** Breaks in a row before the try gives up and offers «Повторить» (about a minute and a half of trying). */
const RETRY_LIMIT = 8;
const DEFAULT_RETRY_AFTER_S = 2;

interface IAnswer {
  status: number;
  body: Record<string, unknown>;
  header: (name: string) => string | null;
}

const record = (v: unknown): Record<string, unknown> =>
  typeof v === 'object' && v !== null ? (v as Record<string, unknown>) : {};

const num = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);

interface UploadRequest {
  headers?: Record<string, string>;
  json?: unknown;
  body?: Blob;
  signal: AbortSignal;
  onSent?: (n: number) => void;
}

/** One request; null when there was no answer (a break, or silence for IDLE_MS) and `aborted` when the signal ended it. */
const exchangeAt = (
  url: string,
  method: 'POST' | 'PATCH' | 'HEAD' | 'PUT',
  init: UploadRequest,
): Promise<IAnswer | null | 'aborted'> =>
  new Promise((resolve) => {
    if (init.signal.aborted) {
      resolve('aborted');
      return;
    }
    const xhr = new XMLHttpRequest();
    xhr.open(method, url);
    xhr.setRequestHeader(DEVICE_HEADER, deviceId());
    if (init.json !== undefined) xhr.setRequestHeader('Content-Type', 'application/json');
    for (const [name, value] of Object.entries(init.headers ?? {})) xhr.setRequestHeader(name, value);
    xhr.timeout = 0;
    let idle: ReturnType<typeof setTimeout> | undefined;
    let silent = false;
    const arm = () => {
      clearTimeout(idle);
      idle = setTimeout(() => {
        silent = true;
        xhr.abort();
      }, IDLE_MS);
    };
    const done = (value: IAnswer | null | 'aborted') => {
      clearTimeout(idle);
      init.signal.removeEventListener('abort', onAbort);
      resolve(value);
    };
    const onAbort = () => xhr.abort();
    init.signal.addEventListener('abort', onAbort, { once: true });
    xhr.upload.onprogress = (e) => {
      arm();
      init.onSent?.(e.loaded);
    };
    xhr.onload = () => {
      let body: Record<string, unknown> = {};
      try {
        body = record(JSON.parse(xhr.responseText));
      } catch {
        // an answer without a body (HEAD, 204)
      }
      done({ status: xhr.status, body, header: (name) => xhr.getResponseHeader(name) });
    };
    xhr.onerror = () => done(null);
    xhr.onabort = () => done(silent || !init.signal.aborted ? null : 'aborted');
    arm();
    xhr.send(init.json === undefined ? (init.body ?? null) : JSON.stringify(init.json));
  });

const exchange = (m: MachineId, method: 'POST' | 'PATCH' | 'HEAD', path: `/${string}`, init: UploadRequest) =>
  exchangeAt(machineApi(m).http(path), method, init);

const pause = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    const timer = setTimeout(done, ms);
    function done() {
      clearTimeout(timer);
      signal.removeEventListener('abort', done);
      resolve();
    }
    signal.addEventListener('abort', done, { once: true });
  });

const retryDelay = (attempt: number) => Math.min(RETRY_MAX_MS, RETRY_FIRST_MS * 2 ** (attempt - 1));

const failureOf = (a: IAnswer): UploadOutcome => {
  const message = typeof a.body.message === 'string' && a.body.message ? a.body.message : undefined;
  if (a.status === 507 || a.body.error === 'no-space')
    return {
      ok: false,
      code: UPLOAD_FAILURE.noSpace,
      message,
      need: num(a.body.need) ?? undefined,
      free: num(a.body.free) ?? undefined,
    };
  if (a.status === 413) return { ok: false, code: UPLOAD_FAILURE.tooLarge, message };
  if (message) return { ok: false, code: UPLOAD_FAILURE.refused, message };
  return { ok: false, code: UPLOAD_FAILURE.http };
};

const isServerFault = (status: number) => status >= 500 && status !== 507;

export async function uploadFile(
  m: MachineId,
  file: Blob & { name?: string },
  onProgress: (done: number, total: number) => void,
  signal?: AbortSignal,
  session: IUploadSession = newUploadSession(),
): Promise<UploadOutcome> {
  const own = new AbortController();
  if (signal?.aborted) own.abort();
  signal?.addEventListener('abort', () => own.abort(), { once: true });
  const stop = own.signal;
  // A pasted screenshot comes without a name; the runtime refuses a file without one.
  const name = file.name || `paste-${Date.now()}.${file.type.split('/')[1] || 'bin'}`;
  const total = file.size;
  let offset = 0;
  let attempt = 0;
  let resync = session.id !== null;

  // A break: wait, then ask the machine where it is. After RETRY_LIMIT in a row the try ends; the session stays.
  const brokeOff = async (): Promise<UploadOutcome | null> => {
    attempt += 1;
    if (attempt > RETRY_LIMIT) return { ok: false, code: UPLOAD_FAILURE.network };
    await pause(retryDelay(attempt), stop);
    resync = true;
    return null;
  };
  const aborted = async (): Promise<UploadOutcome> => {
    // Cancelled: the temporary file on the machine goes too.
    if (session.id) {
      const id = session.id;
      session.id = null;
      const cleanup = new XMLHttpRequest();
      cleanup.open('DELETE', machineApi(m).http(`/uploads/${id}`));
      cleanup.setRequestHeader(DEVICE_HEADER, deviceId());
      cleanup.send();
    }
    return { ok: false, code: UPLOAD_FAILURE.aborted };
  };

  for (;;) {
    if (stop.aborted) return aborted();
    if (session.id === null) {
      const made = await exchange(m, 'POST', '/uploads', {
        json: { name, size: total, type: file.type || 'application/octet-stream' },
        signal: stop,
      });
      if (made === 'aborted') return aborted();
      if (made === null || isServerFault(made.status)) {
        const gave = await brokeOff();
        if (gave) return gave;
        continue;
      }
      const id = made.body.id;
      const chunk = num(made.body.chunkSize);
      if (made.status !== 201 || typeof id !== 'string' || !chunk) return failureOf(made);
      session.id = id;
      session.chunk = chunk;
      offset = 0;
      attempt = 0;
      resync = false;
    }
    const base: `/${string}` = `/uploads/${session.id}`;
    if (resync) {
      const head = await exchange(m, 'HEAD', base, { signal: stop });
      if (head === 'aborted') return aborted();
      if (head === null || isServerFault(head.status)) {
        const gave = await brokeOff();
        if (gave) return gave;
        continue;
      }
      if (head.status === 404) {
        // The machine lost the session (a day passed): the file goes again from the start.
        session.id = null;
        continue;
      }
      const known = Number(head.header('Upload-Offset'));
      if (head.status !== 200 || !Number.isFinite(known)) return { ok: false, code: UPLOAD_FAILURE.http };
      offset = known;
      resync = false;
    }
    onProgress(offset, total);
    if (offset >= total) {
      const closed = await exchange(m, 'POST', `${base}/complete`, { signal: stop });
      if (closed === 'aborted') return aborted();
      if (closed === null || isServerFault(closed.status)) {
        const gave = await brokeOff();
        if (gave) return gave;
        continue;
      }
      if (closed.status === 409 && num(closed.body.offset) !== null) {
        offset = num(closed.body.offset) as number;
        continue;
      }
      if (closed.status === 404) {
        session.id = null;
        continue;
      }
      if (closed.status !== 200) return failureOf(closed);
      try {
        const ref = parsePage.upload(closed.body);
        session.id = null;
        void mirrorUpload(m, file, ref);
        return { ok: true, ref };
      } catch {
        return { ok: false, code: UPLOAD_FAILURE.http };
      }
    }
    // A mobile uplink can lose an entire 8 MiB request at the proxy. Use smaller
    // checkpoints in data saver, including after a fallback from the hub.
    const chunk = savingData() ? Math.min(session.chunk, 512 * 1024) : session.chunk;
    const end = Math.min(total, offset + chunk);
    const sent = await exchange(m, 'PATCH', base, {
      headers: { 'Upload-Offset': String(offset) },
      body: file.slice(offset, end),
      signal: stop,
      onSent: (n) => onProgress(offset + n, total),
    });
    if (sent === 'aborted') return aborted();
    if (sent === null || isServerFault(sent.status) || sent.body.error === 'interrupted') {
      const gave = await brokeOff();
      if (gave) return gave;
      continue;
    }
    if (sent.status === 200 && num(sent.body.offset) !== null) {
      offset = num(sent.body.offset) as number;
      attempt = 0;
    } else if (
      sent.status === 409 &&
      sent.body.error === 'offset-mismatch' &&
      num(sent.body.offset) !== null
    ) {
      offset = num(sent.body.offset) as number;
    } else if (sent.status === 429) {
      const seconds = Number(sent.header('Retry-After'));
      await pause((Number.isFinite(seconds) && seconds > 0 ? seconds : DEFAULT_RETRY_AFTER_S) * 1000, stop);
      resync = true;
    } else if (sent.status === 404) {
      session.id = null;
    } else {
      return failureOf(sent);
    }
  }
}
