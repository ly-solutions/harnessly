// Harnessly Desktop's browser of this computer goes with a prompt once it is linked for the machine, its chat let in:
// aside (send.desktop) to a machine with desktop-origin, the hint under the prompt to an older one; not linked, the
// prompt goes as written and the person is told why.
import { describe, expect, it, vi } from 'vitest';

const native = vi.hoisted(() => ({
  call: vi.fn(),
  answer: null as unknown,
  toast: vi.fn(),
  listeners: new Map<string, (payload: unknown) => void>(),
  features: new Map<string, string[]>(),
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
vi.mock('@/next/stores/machines', () => ({
  hasFeature: (m: string, f: string) => native.features.get(m)?.includes(f) ?? false,
}));

import { prepareLocalBrowser, withLocalBrowser } from './local-browser';

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

const HINT = '[Harnessly Desktop · Local browser. Use mac_browser_* only with device="dv_example1"]';

describe('local browser', () => {
  it('says why a prompt went without it, then puts its hint under the prompt of an older machine', async () => {
    native.answer = { ok: false, error: 'Сервер не в сети.' };
    prepareLocalBrowser('m1');
    await settle();
    expect(withLocalBrowser('m1', 'c1', 'hello')).toEqual({ text: 'hello' });
    expect(native.toast).toHaveBeenCalledTimes(1);

    native.answer = { ok: true, device: 'dv_example1', hint: HINT };
    prepareLocalBrowser('m1');
    await settle();
    expect(withLocalBrowser('m1', null, 'open the dashboard')).toEqual({
      text: `open the dashboard\n\n${HINT}`,
    });
    expect(native.call).toHaveBeenCalledWith('browser.local.allow', { machine: 'm1', chat: null });
    // A command is the agent's own; another machine has no link.
    expect(withLocalBrowser('m1', 'c1', '/clear')).toEqual({ text: '/clear' });
    expect(withLocalBrowser('m2', 'c1', 'hi')).toEqual({ text: 'hi' });

    // The link is gone: the hint is no longer good.
    native.listeners.get('browser.local.state')?.({ machine: null });
    expect(withLocalBrowser('m1', 'c1', 'again')).toEqual({ text: 'again' });
  });

  it('gives a machine with desktop-origin the device aside and the words as written', async () => {
    native.features.set('m3', ['desktop-origin']);
    native.answer = { ok: true, device: 'dv_example1', hint: HINT };
    prepareLocalBrowser('m3');
    await settle();
    expect(withLocalBrowser('m3', 'c3', 'open the dashboard')).toEqual({
      text: 'open the dashboard',
      desktop: { device: 'dv_example1' },
    });
    expect(native.call).toHaveBeenCalledWith('browser.local.allow', { machine: 'm3', chat: 'c3' });
  });

  it('says the computer may be controlled when the hint does', async () => {
    native.features.set('m4', ['desktop-origin']);
    native.answer = {
      ok: true,
      device: 'dv_example2',
      hint: '[… computer_task with device="dv_example2" …]',
    };
    prepareLocalBrowser('m4');
    await settle();
    expect(withLocalBrowser('m4', 'c4', 'go')).toEqual({
      text: 'go',
      desktop: { device: 'dv_example2', computer: true },
    });
  });

  it('keeps the hint under the text when the desktop names no device', async () => {
    native.features.set('m5', ['desktop-origin']);
    native.answer = { ok: true, hint: HINT };
    prepareLocalBrowser('m5');
    await settle();
    expect(withLocalBrowser('m5', 'c5', 'go')).toEqual({ text: `go\n\n${HINT}` });
  });
});
