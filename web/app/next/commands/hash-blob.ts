import { sha256Blob } from './sha256';
import HashWorker from './sha256-worker?worker&inline';

const hashes = new WeakMap<Blob, string>();

// On a slow connection an external worker's script could stall all subsequent files before
// the first byte was sent. The worker now ships with the input. If workers are blocked or
// fail to start, use the same chunked reader locally and honour cancellation.
async function digest(blob: Blob, signal?: AbortSignal): Promise<string> {
  if (typeof Worker === 'undefined') return sha256Blob(blob, signal);
  try {
    return await new Promise<string>((resolve, reject) => {
      const worker = new HashWorker();
      const finish = () => {
        clearTimeout(timer);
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
      const timer = setTimeout(failed, 8000);
      worker.onmessage = ({ data }: MessageEvent<string | null>) => {
        if (data === null) return failed();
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
    });
  } catch {
    signal?.throwIfAborted();
    return sha256Blob(blob, signal);
  }
}

/** Blob contents are immutable. Reuse a completed digest for upload, mirror and retry. */
export async function hashBlob(blob: Blob, signal?: AbortSignal): Promise<string> {
  signal?.throwIfAborted();
  const cached = hashes.get(blob);
  if (cached !== undefined) return cached;
  const sha = await digest(blob, signal);
  signal?.throwIfAborted();
  hashes.set(blob, sha);
  return sha;
}
