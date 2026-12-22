import { afterEach, describe, expect, it, vi } from 'vitest';
import { FrameRig, NONCE, settle } from '@/next/features/app-views/frame-rig';
import {
  queueViewConsole,
  VIEW_CONSOLE_BATCH,
  VIEW_CONSOLE_FLUSH_MS,
  viewConsoleOf,
} from '@/next/features/app-views/view-console-report';
import type { MachineId } from '@/next/protocol/v2';

const m = 'local' as MachineId;
const line = (text: string) => ({ kind: 'console', level: 'log', source: 'console', at: 1, text });

afterEach(() => vi.useRealTimers());

describe('the console of a view for the preview tools', () => {
  it('is told by the shim to the host, and never without end', async () => {
    const r = new FrameRig();
    r.bridge = { onMessage: () => undefined } as unknown as FrameRig['bridge'];
    const dom = r.load('<html><head></head><body></body></html>', NONCE);
    dom.window.eval(`
      console.log('rows', { n: 3 });
      const loop = {}; loop.me = loop; console.warn(loop);
      const chatty = { toJSON() { console.log('again'); return 1; } }; console.info(chatty);
      for (let i = 0; i < 80; i++) console.error('e' + i);`);
    await settle(1200);
    const lines = r.onWindow.flatMap((d) => viewConsoleOf(d) ?? []) as { level: string; text: string }[];
    expect(lines.slice(0, 3).map((l) => [l.level, l.text])).toEqual([
      ['log', 'rows {"n":3}'],
      ['warn', '[object Object]'],
      ['info', '1'],
    ]);
    expect(lines).toHaveLength(51);
    expect(lines.at(-1)?.text).toBe('33 more lines');
    dom.window.close();
  });

  it('goes to the machine under its slot once a second, only the fields of a line and never more than a batch', () => {
    vi.useFakeTimers();
    const send = vi.fn(() => Promise.resolve({}));
    for (let i = 0; i < 30; i++)
      queueViewConsole(
        m,
        'slot-a',
        Array.from({ length: 10 }, (_, n) => line(`${i}.${n}`)),
        send,
      );
    queueViewConsole(m, 'slot-b', [{ ...line('x'.repeat(9000)), extra: 'y' }, { text: 'no level' }], send);
    expect(send).not.toHaveBeenCalled();
    vi.advanceTimersByTime(VIEW_CONSOLE_FLUSH_MS);
    const calls = send.mock.calls as unknown as [MachineId, string, Record<string, unknown>[]][];
    expect(calls.map((c) => [c[1], c[2].length])).toEqual([
      ['slot-a', VIEW_CONSOLE_BATCH],
      ['slot-b', 1],
    ]);
    expect(String(calls[1][2][0].text)).toHaveLength(4000);
    expect(calls[1][2][0]).not.toHaveProperty('extra');
    expect(viewConsoleOf({ hlViewError: {} })).toBeNull();
    expect(viewConsoleOf('x')).toBeNull();
  });
});
