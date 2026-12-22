// @vitest-environment jsdom
// Writing to a chat readies its live session, once a minute, and only when this computer may be controlled.
import { renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ConvId, MachineId } from '@/next/protocol/v2';

const link = vi.hoisted(() => ({ computer: false }));
vi.mock('@/next/lib/native/local-browser', () => ({ localComputerLinked: () => link.computer }));

import { AHEAD_EVERY_MS, useLiveSessionAhead, warmLiveSession } from './live-session-ahead';

const machine = 'm1' as MachineId;

describe('live session ahead', () => {
  const fetched = vi.fn();
  beforeEach(() => {
    fetched.mockReset().mockResolvedValue(new Response(null, { status: 204 }));
    vi.stubGlobal('fetch', fetched);
  });
  afterEach(() => vi.unstubAllGlobals());

  it('asks nothing without a computer to control, then once a minute', () => {
    link.computer = false;
    warmLiveSession(machine, 'c1' as ConvId, 0);
    expect(fetched).not.toHaveBeenCalled();
    link.computer = true;
    warmLiveSession(machine, 'c1' as ConvId, 0);
    warmLiveSession(machine, 'c1' as ConvId, AHEAD_EVERY_MS - 1);
    expect(fetched).toHaveBeenCalledTimes(1);
    const [url, init] = fetched.mock.calls[0] as [string, RequestInit];
    expect(String(url)).toContain('/conversations/c1/computer/live');
    expect(init.method).toBe('POST');
    expect(init.body).toBe('{"action":"warm"}');
    warmLiveSession(machine, 'c1' as ConvId, AHEAD_EVERY_MS);
    expect(fetched).toHaveBeenCalledTimes(2);
  });

  it('asks again on the next key when the machine did not hear it', async () => {
    link.computer = true;
    fetched.mockRejectedValueOnce(new Error('offline'));
    warmLiveSession(machine, 'c2' as ConvId, 0);
    await new Promise((r) => setTimeout(r, 0));
    warmLiveSession(machine, 'c2' as ConvId, 1);
    expect(fetched).toHaveBeenCalledTimes(2);
  });

  it('hears the composer and no other field', () => {
    link.computer = true;
    document.body.innerHTML = '<div class="hx-composer"><textarea></textarea></div><input id="search">';
    const { unmount } = renderHook(() => useLiveSessionAhead(machine, 'c3' as ConvId));
    document.getElementById('search')?.dispatchEvent(new Event('input', { bubbles: true }));
    expect(fetched).not.toHaveBeenCalled();
    document.querySelector('textarea')?.dispatchEvent(new Event('input', { bubbles: true }));
    expect(fetched).toHaveBeenCalledTimes(1);
    unmount();
  });
});
