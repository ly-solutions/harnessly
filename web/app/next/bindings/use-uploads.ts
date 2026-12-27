// The files of a draft: pick, upload ahead of sending (spec §3), show the progress, keep the uploaded ones in the
// draft. A failed one stays with its reason and a retry until it is removed; nothing uploads for ever (the upload ends
// on silence).
import { useCallback, useEffect, useEffectEvent, useMemo } from 'react';
import { savingData } from '@/next/core/net/data-saver';
import { createKeyedStore, flush, useKey } from '@/next/core/store';
import { onReadsForgotten } from '@/next/stores/kept-reads';
import {
  newUploadSession,
  UPLOAD_FAILURE,
  HUB_ATTACH_MAX_BYTES,
  keepInHub,
  uploadFile,
  type IUploadSession,
  type UploadOutcome,
} from '@/next/commands/uploads';
import { formatBytes } from '@/next/ui/transfer';
import { useTakeMarked } from '@/next/features/image-edit/to-composer';
import { fitPicture, isHeic, isSqueezable, limitFor, megabytes } from '@/next/commands/photo';
import type { ComposerAttachment } from '@/next/features/composer/types';
import type { AttachmentRef, MachineId } from '@/next/protocol/v2';
import { draftsStore, setDraft, type DraftKey } from '@/next/stores/drafts';
import { limitsOf } from '@/next/stores/machines';
import { connectionStore } from '@/next/stores/connection';
import { netStore } from '@/next/offline/net';
import { appConfig } from '@/platform/config';
import { t } from '@/next/i18n';
import { contentKey } from '@/next/features/composer/distinct-files';
import { toast } from '@/next/ui/toast';

interface ILocal {
  id: string;
  name: string;
  kind: 'image' | 'file';
  status: 'uploading' | 'error';
  error: string | null;
  /** The link failed it, not the file: it goes again by itself once the device is online. */
  broken?: boolean;
  /** The picked file, kept for a retry. */
  file: File;
  preview?: string;
  abort: AbortController;
  session: IUploadSession;
  size: number;
  sent: number;
  speed: number;
}

/** The speed is smoothed over the last seconds so the time left does not jump. */
const SPEED_SMOOTHING = 0.7;
const SHOW_EVERY_MS = 150;

/** Why a file did not go, in words the person can act on. */
const failureText = (outcome: Extract<UploadOutcome, { ok: false }>): string => {
  const { code } = outcome;
  if (code === UPLOAD_FAILURE.noSpace)
    return outcome.need !== undefined && outcome.free !== undefined
      ? t('next.upload.noSpaceNumbers', { need: formatBytes(outcome.need), free: formatBytes(outcome.free) })
      : t('next.upload.noSpace');
  if (code === UPLOAD_FAILURE.network) return t('next.upload.network');
  if (code === UPLOAD_FAILURE.refused || code === UPLOAD_FAILURE.tooLarge)
    return outcome.message ?? t('next.refuse.attachment-too-large');
  if (code === UPLOAD_FAILURE.http || code === 'timeout') return t(`next.failure.${code}`);
  return t(`next.refuse.${code}`);
};

let seq = 0;

/** A row still uploading is named so; anything else is an uploaded file's ref. */
const LOCAL_PREFIX = 'up-';

/**
 * What each file of a draft holds (contentKey: SHA-256 of its bytes), by its row's or its ref's id. Kept
 * outside the hook: two fields of one draft (Sinopia's folded field and its open chat) see the same files.
 */
const contentsOf = new Map<DraftKey, Map<string, string>>();
const contentsFor = (key: DraftKey): Map<string, string> => {
  const have = contentsOf.get(key);
  if (have) return have;
  const made = new Map<string, string>();
  contentsOf.set(key, made);
  return made;
};

// Two visible fields of a draft share the pending rows as well as its uploaded refs.
const localRows = createKeyedStore<DraftKey, ILocal[]>();
const NO_ROWS: readonly ILocal[] = [];
const hashQueues = new Map<DraftKey, Promise<void>>();
const fittedImages = new WeakMap<File, { limit: number; file: File }>();

onReadsForgotten(() => {
  for (const key of [...localRows.keys()])
    for (const row of localRows.get(key) ?? NO_ROWS) removeLocal(key, row.id);
  hashQueues.clear();
  contentsOf.clear();
});

function removeLocal(key: DraftKey, id: string): void {
  const rows = localRows.get(key);
  const row = rows?.find((r) => r.id === id);
  if (row && rows) {
    row.abort.abort();
    if (row.preview !== undefined) URL.revokeObjectURL(row.preview);
    const remaining = rows.filter((r) => r.id !== id);
    if (remaining.length) localRows.set(key, remaining);
    else localRows.delete(key);
  }
  contentsFor(key).delete(id);
}

/** The contents attached to the draft now: rows uploading and refs still in it. */
const heldBy = (key: DraftKey): Set<string> => {
  const inDraft = new Set((draftsStore.get(key)?.attachments ?? []).map((a) => a.id));
  const held = new Set<string>();
  for (const [id, content] of contentsFor(key)) {
    if (id.startsWith(LOCAL_PREFIX) || inDraft.has(id)) held.add(content);
  }
  return held;
};

/** The draft's files with the same one twice left out (by id, or by what it holds): a message sends each once. */
export const distinctRefs = (
  files: readonly AttachmentRef[],
  contents: ReadonlyMap<string, string>,
): AttachmentRef[] => {
  const ids = new Set<string>();
  const held = new Set<string>();
  return files.filter((file) => {
    const content = contents.get(file.id);
    if (ids.has(file.id) || (content !== undefined && held.has(content))) return false;
    ids.add(file.id);
    if (content !== undefined) held.add(content);
    return true;
  });
};

export interface IUploads {
  attachments: ComposerAttachment[];
  /** The uploaded files, for the message. */
  ready: AttachmentRef[];
  uploading: boolean;
  /** Files picked with «+», dropped on the field or pasted into it. */
  onFiles: (files: File[]) => void;
  onRemove: (id: string) => void;
  /** Uploads a failed file again. */
  onRetry: (id: string) => void;
  /** Forgets the local rows (after the message went). */
  reset: () => void;
}

/**
 * `toHub`: the field belongs to a chat, whose machine is the hub's to choose and may not be the one the page is on:
 * under a hub a file goes into the hub's store, and the machine that runs the chat takes it from there. Without a hub,
 * and for a file the store does not take, it goes to the machine.
 */
export function useUploads(
  machine: MachineId | null,
  key: DraftKey,
  draftFiles: AttachmentRef[],
  toHub = false,
): IUploads {
  const local = useKey(localRows, key) ?? NO_ROWS;
  const fail = useCallback(
    (id: string, error: string, broken = false) => {
      localRows.patch(key, (rows) =>
        rows?.map((row) => (row.id === id ? { ...row, status: 'error', error, broken } : row)),
      );
    },
    [key],
  );

  const progressOf = useCallback(
    (id: string, sent: number, size: number, mark: { at: number; sent: number; speed: number }) => {
      const now = performance.now();
      if (now - mark.at < SHOW_EVERY_MS) return;
      const instant = ((sent - mark.sent) / (now - mark.at)) * 1000;
      const speed = mark.speed > 0 ? mark.speed * SPEED_SMOOTHING + instant * (1 - SPEED_SMOOTHING) : instant;
      mark.at = now;
      mark.sent = sent;
      mark.speed = Math.max(0, speed);
      localRows.patch(key, (rows) =>
        rows?.map((r) => (r.id === id ? { ...r, sent, size, speed: mark.speed } : r)),
      );
    },
    [key],
  );

  const send = useCallback(
    async ({ id, abort, session }: ILocal, file: File) => {
      if (!machine) {
        fail(id, t('next.upload.noMachine'));
        return;
      }
      const limits = limitsOf(machine);
      const { bytes } = limitFor(file, limits);
      // A limit of 0 is none: a file is held back only by the free space of the machine's disk.
      if (bytes > 0 && file.size > bytes) {
        fail(id, t('next.upload.tooLarge', { limit: megabytes(bytes) }));
        return;
      }
      const mark = { at: performance.now(), sent: 0, speed: 0 };
      // a machine that is off gets the file later: it goes into the hub now, and the machine takes it from
      // there when the message reaches it. A chat's file goes the same way whenever there is a hub.
      const central = appConfig().centralUploads;
      const intoHub =
        central &&
        session.id === null &&
        (connectionStore.get(machine)?.k !== 'live' || (toHub && file.size <= HUB_ATTACH_MAX_BYTES));
      const toMachine = () =>
        uploadFile(machine, file, (sent, total) => progressOf(id, sent, total, mark), abort.signal, session);
      // The hub's store can fail on its own (its S3 key revoked): a machine that is on then takes the file
      // itself, as before HRN-1718, instead of the person seeing every picture refused.
      const outcome = await (intoHub
        ? keepInHub(machine, file, (sent, total) => progressOf(id, sent, total, mark), abort.signal).then(
            (kept) =>
              !kept.ok &&
              !abort.signal.aborted &&
              kept.code !== UPLOAD_FAILURE.aborted &&
              kept.code !== UPLOAD_FAILURE.tooLarge &&
              connectionStore.get(machine)?.k === 'live'
                ? toMachine()
                : kept,
          )
        : toMachine());
      if (abort.signal.aborted) return;
      if (!outcome.ok) {
        fail(id, failureText(outcome), outcome.code === UPLOAD_FAILURE.network);
        return;
      }
      const contents = contentsFor(key);
      const content = contents.get(id);
      removeLocal(key, id);
      if (content !== undefined) contents.set(outcome.ref.id, content);
      const have = draftsStore.get(key) ?? { text: '', attachments: [] };
      setDraft(key, { ...have, attachments: [...have.attachments, outcome.ref] });
    },
    [machine, key, toHub, fail, progressOf],
  );

  const start = useCallback(
    async (row: ILocal) => {
      const { id, file, abort } = row;
      if (!machine) {
        fail(id, t('next.upload.noMachine'));
        return;
      }
      const bytes = limitsOf(machine).maxImageBytes;
      const previous = fittedImages.get(file);
      const fitted = !isSqueezable(file)
        ? file
        : previous?.limit === bytes
          ? previous.file
          : await fitPicture(file, bytes);
      if (abort.signal.aborted) return;
      if (!fitted) {
        fail(
          id,
          isHeic(file) ? t('next.upload.heic') : t('next.upload.tooLarge', { limit: megabytes(bytes) }),
        );
        return;
      }
      if (fitted !== file) {
        fittedImages.set(file, { limit: bytes, file: fitted });
        localRows.patch(key, (rows) => rows?.map((r) => (r.id === id ? { ...r, size: fitted.size } : r)));
      }
      await send(row, fitted);
    },
    [machine, key, send, fail],
  );

  const prepare = useCallback(
    (row: ILocal) => {
      // Claim content in selection order, including when two fields share the draft. Uploads run independently.
      const queued = (hashQueues.get(key) ?? Promise.resolve()).then(async () => {
        const { id, file, abort } = row;
        if (abort.signal.aborted) return;
        try {
          const content = await contentKey(file, abort.signal);
          if (abort.signal.aborted) return;
          const contents = contentsFor(key);
          if (contents.get(id) !== content && heldBy(key).has(content)) {
            removeLocal(key, id);
            toast(t('next.upload.already'));
            return;
          }
          contents.set(id, content);
          const transfer = start(row).catch(() => {
            if (!abort.signal.aborted) fail(id, t('next.upload.network'), true);
          });
          // The rows and local previews already exist. On a constrained uplink, let
          // this photo finish before decoding and uploading the next one.
          if (savingData() && row.kind === 'image') await transfer;
        } catch {
          if (!abort.signal.aborted) fail(id, t('next.upload.network'), true);
        }
      });
      hashQueues.set(key, queued);
      void queued.finally(() => {
        if (hashQueues.get(key) === queued) hashQueues.delete(key);
      });
    },
    [key, start, fail],
  );

  const onFiles = useCallback(
    (files: File[]) => {
      const rows = files.map((file): ILocal => {
        const kind = isHeic(file) || file.type.startsWith('image/') ? 'image' : 'file';
        return {
          id: `${LOCAL_PREFIX}${(seq += 1)}`,
          name: file.name,
          kind,
          status: 'uploading',
          error: null,
          file,
          preview:
            kind === 'image' && typeof URL.createObjectURL === 'function'
              ? URL.createObjectURL(file)
              : undefined,
          abort: new AbortController(),
          session: newUploadSession(),
          size: file.size,
          sent: 0,
          speed: 0,
        };
      });
      localRows.patch(key, (prev) => [...(prev ?? NO_ROWS), ...rows]);
      flush();
      for (const row of rows) prepare(row);
    },
    [key, prepare],
  );

  const onRetry = useCallback(
    (id: string) => {
      const row = localRows.get(key)?.find((r) => r.id === id && r.status === 'error');
      if (!row) return;
      const retry: ILocal = {
        ...row,
        status: 'uploading',
        error: null,
        sent: 0,
        speed: 0,
        abort: new AbortController(),
      };
      localRows.patch(key, (rows) => rows?.map((r) => (r.id === id ? retry : r)));
      flush();
      prepare(retry);
    },
    [key, prepare],
  );

  const resume = useEffectEvent(() => {
    for (const row of localRows.get(key) ?? NO_ROWS)
      if (row.status === 'error' && row.broken) onRetry(row.id);
  });
  useEffect(() => {
    let was = netStore.get().online;
    return netStore.subscribe(() => {
      const { online } = netStore.get();
      const back = online && !was;
      was = online;
      if (back) resume();
    });
  }, []);

  const onRemove = useCallback(
    (id: string) => {
      removeLocal(key, id);
      const have = draftsStore.get(key);
      if (have?.attachments.some((a) => a.id === id)) {
        setDraft(key, { ...have, attachments: have.attachments.filter((a) => a.id !== id) });
      }
    },
    [key],
  );

  const reset = useCallback(() => {
    // The creation acknowledgement belongs to the field that submitted,
    // never to files picked later in another tab or retried in the meantime.
    for (const row of local) if (localRows.get(key)?.includes(row)) removeLocal(key, row.id);
  }, [key, local]);

  // A picture marked in the editor (features/image-edit) comes as a file picked with «+»; one marked from an
  // attachment of this field takes its place.
  useTakeMarked(key, {
    onFiles,
    onRemove,
    owns: (id) => draftFiles.some((a) => a.id === id) || local.some((r) => r.id === id),
  });

  const files = useMemo(() => distinctRefs(draftFiles, contentsFor(key)), [draftFiles, key]);
  const attachments: ComposerAttachment[] = [
    ...files.map((a): ComposerAttachment => ({
      id: a.id,
      name: a.name,
      kind: a.kind,
      mime: a.mime,
      status: 'ready',
      error: null,
    })),
    ...local.map((r): ComposerAttachment => ({
      id: r.id,
      name: r.name,
      kind: r.kind,
      status: r.status,
      error: r.error,
      size: r.file.size,
      preview: r.preview,
      progress: r.status === 'uploading' ? { sent: r.sent, size: r.size, speed: r.speed } : undefined,
    })),
  ];
  return {
    attachments,
    ready: files,
    uploading: local.some((r) => r.status === 'uploading'),
    onFiles,
    onRemove,
    onRetry,
    reset,
  };
}
