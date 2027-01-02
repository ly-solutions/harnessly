import { afterEach, describe, expect, it, vi } from 'vitest';
import { forgetReads } from '@/next/stores/kept-reads';
import { hubJson, runtimeJson, RuntimeError } from '@/next/core/net/runtime-json';

vi.mock('@/next/core/net/machine', () => ({
  runtimePath: (path: string) => path,
  gatewayPath: (path: string) => path,
}));

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('runtime JSON request lifetime', () => {
  it('detaches from a long-lived caller on every completion and skips an already cancelled request', async () => {
    const caller = new AbortController();
    const add = vi.spyOn(caller.signal, 'addEventListener');
    const remove = vi.spyOn(caller.signal, 'removeEventListener');
    const fetch = vi.fn(async () => new Response('{"ok":true}'));
    vi.stubGlobal('fetch', fetch);
    for (let i = 0; i < 12; i++) {
      expect(await hubJson('/read', { signal: caller.signal })).toEqual({ ok: true });
    }
    expect(remove.mock.calls.map((c) => c[1])).toEqual(add.mock.calls.map((c) => c[1]));
    caller.abort();
    await expect(runtimeJson('m', '/write', { method: 'POST', signal: caller.signal })).rejects.toMatchObject(
      {
        name: 'AbortError',
      },
    );
    expect(fetch).toHaveBeenCalledTimes(12);
  });

  it.each(['timeout', 'abort', 'logout'])('rejects a response body that crosses %s', async (cause) => {
    vi.useFakeTimers();
    const caller = new AbortController();
    let finish!: () => void;
    let reading!: () => void;
    const began = new Promise<void>((resolve) => (reading = resolve));
    let signal!: AbortSignal;
    vi.stubGlobal('fetch', async (_: string, init: RequestInit) => {
      signal = init.signal!;
      return {
        status: 200,
        ok: true,
        json: () =>
          new Promise((resolve) => {
            finish = () => resolve({ id: 1 });
            reading();
          }),
      };
    });
    const result = runtimeJson('m', '/read', { signal: caller.signal }, 500);
    await began;
    if (cause === 'logout') forgetReads();
    else if (cause === 'abort') caller.abort();
    else vi.advanceTimersByTime(501);
    finish();
    if (cause === 'timeout') await expect(result).rejects.toBeInstanceOf(RuntimeError);
    else await expect(result).rejects.toMatchObject({ name: 'AbortError' });
    expect(signal.aborted).toBe(cause !== 'logout');
  });
});
