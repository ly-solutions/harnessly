// Harnessly Desktop's browser of this computer goes with a prompt once it is linked for the machine: the hint under
// the prompt, its chat let in; not linked, the prompt goes as written and the person is told why.
import { describe, expect, it, vi } from 'vitest';

const native = vi.hoisted(() => ({
  call: vi.fn(),
  answer: null as unknown,
  toast: vi.fn(),
  listeners: new Map<string, (payload: unknown) => void>(),
}));

vi.mock('@/next/lib/native/native', () => {
  const shell = {
    has: () => true,
    on: (event: string, cb: (payload: unknown) => void) => {
      native.listeners.set(event, cb);
      return () => native.listeners.delete(event);
    },
    call: (method: string, params: unknown) => {
      native.call(method, params);
      return Promise.resolve(method === 'browser.local.prepare' ? native.answer : { ok: true });
    },
  };
  return { nativeShell: () => Promise.resolve(shell), nativeShellNow: () => shell };
});
vi.mock('@/next/ui/toast', () => ({ toast: native.toast }));

import { prepareLocalBrowser, withLocalBrowser } from './local-browser';

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('local browser', () => {
  it('says why a prompt went without it, then puts its hint under the prompt once linked', async () => {
    native.answer = { ok: false, error: 'Сервер не в сети.' };
    prepareLocalBrowser('m1');
    await settle();
    expect(withLocalBrowser('m1', 'c1', 'hello')).toBe('hello');
    expect(native.toast).toHaveBeenCalledTimes(1);

    native.answer = { ok: true, device: 'dv_1', hint: '[use dv_1]' };
    prepareLocalBrowser('m1');
    await settle();
    expect(withLocalBrowser('m1', null, 'open the dashboard')).toBe('open the dashboard\n\n[use dv_1]');
    expect(native.call).toHaveBeenCalledWith('browser.local.allow', { machine: 'm1', chat: null });
    // A command is the agent's own; another machine has no link.
    expect(withLocalBrowser('m1', 'c1', '/clear')).toBe('/clear');
    expect(withLocalBrowser('m2', 'c1', 'hi')).toBe('hi');

    // The link is gone: the hint is no longer good.
    native.listeners.get('browser.local.state')?.({ machine: null });
    expect(withLocalBrowser('m1', 'c1', 'again')).toBe('again');
  });
});
