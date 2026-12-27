import { afterEach, expect, it, vi } from 'vitest';
const worker = vi.hoisted(() => ({ post: vi.fn(), stop: vi.fn() }));
vi.mock('./sha256-worker?worker&inline', () => ({
  default: class {
    postMessage = worker.post;
    terminate = worker.stop;
  },
}));
import { hashBlob } from './hash-blob';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.clearAllMocks();
});

it('a silent worker cannot block the prompt or the next photo in a batch', async () => {
  vi.stubGlobal('Worker', class {});
  vi.useFakeTimers();
  const file = new Blob(['abc']);
  const result = hashBlob(file);
  await vi.advanceTimersByTimeAsync(8100);
  expect(await result).toBe('ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad');
  expect(worker.stop).toHaveBeenCalledTimes(1);
  expect(await hashBlob(file)).toEqual(await result);
  expect(worker.post).toHaveBeenCalledTimes(1);
});

it('removal while preparing the file does not start the fallback reader', async () => {
  vi.stubGlobal('Worker', class {});
  const file = new Blob(['abc']);
  const read = vi.spyOn(file, 'slice');
  const stop = new AbortController();
  const result = hashBlob(file, stop.signal);
  stop.abort();
  await expect(result).rejects.toMatchObject({ name: 'AbortError' });
  expect(read).not.toHaveBeenCalled();
});
