const hashes = new WeakMap<Blob, string>();

/** Blob contents are immutable. Reuse a completed digest for upload, mirror and retry. */
export async function hashBlob(blob: Blob, signal?: AbortSignal): Promise<string> {
  signal?.throwIfAborted();
  const cached = hashes.get(blob);
  if (cached !== undefined) return cached;
  const sha = await (typeof Worker === 'undefined'
    ? import('./sha256').then(({ sha256Blob }) => sha256Blob(blob, signal))
    : new Promise<string>((resolve, reject) => {
        const worker = new Worker(new URL('./sha256-worker.ts', import.meta.url), { type: 'module' });
        const finish = () => {
          worker.terminate();
          signal?.removeEventListener('abort', abort);
        };
        const abort = () => {
          finish();
          reject(signal?.reason);
        };
        const failed = () => {
          finish();
          reject(new Error('Could not hash attachment'));
        };
        worker.onmessage = ({ data }: MessageEvent<string | null>) => {
          if (data === null) {
            failed();
            return;
          }
          finish();
          resolve(data);
        };
        worker.onerror = failed;
        worker.onmessageerror = failed;
        signal?.addEventListener('abort', abort, { once: true });
        try {
          worker.postMessage(blob);
        } catch {
          failed();
        }
      }));
  hashes.set(blob, sha);
  signal?.throwIfAborted();
  return sha;
}
