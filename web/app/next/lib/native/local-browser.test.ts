// @vitest-environment jsdom
import { renderHook, cleanup } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ConvId } from '@/next/protocol/v2';
import { clearDraft, NEW_CHAT, setDraftText } from '@/next/stores/drafts';
import { retireRequests } from '@/next/stores/kept-reads';

const mock = vi.hoisted(() => ({
  listeners: new Map<string, (p: unknown) => void>(),
  toast: vi.fn(),
  enabled: true,
  feature: true,
  modern: true,
  desktop: vi.fn(),
  prepare: vi.fn(),
  allow: vi.fn(),
}));
vi.mock('@/next/lib/native/native', () => {
  const shell = {
    has: () => mock.enabled,
    on: (e: string, cb: (p: unknown) => void) => mock.listeners.set(e, cb),
    call: (m: string, p: unknown) =>
      m === 'desktop.call'
        ? Promise.resolve(mock.desktop(p) ?? { localAllowReady: mock.modern })
        : m === 'browser.local.prepare'
          ? Promise.resolve(mock.prepare(p))
          : Promise.resolve(mock.allow(p)),
  };
  return { nativeShellNow: () => shell, nativeShell: async () => shell };
});
vi.mock('@/next/ui/toast', () => ({ toast: mock.toast }));
vi.mock('@/next/stores/machines', () => ({ hasFeature: () => mock.feature }));
vi.mock('@/next/i18n', () => ({ t: (k: string) => k }));
import { localComputerLinked, useLocalBrowserAhead } from './local-browser';

const chat = 'tab-test' as ConvId;
const grant = { ok: true, device: 'dv_test987', hint: '[computer_task with device="dv_test987"]' };
const deferredGrant = () => {
  let resolve!: (value: typeof grant) => void;
  const promise = new Promise<typeof grant>((done) => {
    resolve = done;
  });
  return { resolve, promise };
};
const field = async (id: ConvId | null = chat) => {
  const hook = renderHook((conv: ConvId | null) => useLocalBrowserAhead('m', conv, 'scope'), {
    initialProps: id,
  });
  await vi.advanceTimersByTimeAsync(0);
  mock.listeners.get('desktop.state')?.({ localAllowReady: mock.modern, browser: 'local' });
  mock.prepare.mockClear();
  return hook;
};
const fallback = () => mock.toast.mock.calls.at(-1)?.[1]?.action?.onClick as () => void;
beforeEach(() => {
  vi.useFakeTimers();
  mock.enabled = mock.modern = mock.feature = true;
  mock.toast.mockReset();
  mock.desktop.mockReset();
  mock.prepare.mockReset().mockReturnValue(grant);
  mock.allow.mockReset().mockReturnValue({ ...grant, computer: true });
});
afterEach(() => {
  cleanup();
  clearDraft(chat);
  clearDraft(NEW_CHAT);
  vi.useRealTimers();
});

describe('browser on submit', () => {
  it('starts prepare then allow in the same gesture, including the first message; duplicate Enter cannot race it', async () => {
    const held = deferredGrant();
    mock.prepare.mockReturnValue(held.promise);
    const { result } = await field(null);
    const pending = result.current('hello');
    expect(await result.current('hello')).toBeNull();
    expect(mock.prepare).toHaveBeenCalledExactlyOnceWith({ machine: 'm' });
    expect(mock.allow).toHaveBeenCalledExactlyOnceWith({ machine: 'm', chat: null });
    expect(mock.prepare.mock.invocationCallOrder[0]).toBeLessThan(mock.allow.mock.invocationCallOrder[0]);
    await vi.advanceTimersByTimeAsync(710);
    expect(mock.toast.mock.calls[0][0]).toBe('next.localBrowser.pending');
    held.resolve(grant);
    expect((await pending)?.('hello')).toEqual({
      text: 'hello',
      desktop: { device: grant.device, computer: true },
    });
  });
  it('requires allow even when preparation is cached and trusts current computer capability over stale hint text', async () => {
    const { result } = await field();
    expect((await result.current('foo'))?.('foo').desktop?.computer).toBe(true);
    mock.listeners.get('browser.local.state')?.({ machine: 'm' });
    expect(localComputerLinked('m')).toBe(false);
    mock.allow.mockReturnValue({ ...grant, device: 'dv_other32', computer: false });
    expect((await result.current('bar'))?.('bar')).toEqual({
      text: 'bar',
      desktop: { device: 'dv_other32' },
    });
    expect(mock.allow).toHaveBeenLastCalledWith({ machine: 'm', chat });
    expect(localComputerLinked('m')).toBe(false);
  });
  it('keeps the draft on refusal and sends without browser only after the explicit choice', async () => {
    setDraftText(chat, 'hold');
    const { result } = await field();
    mock.allow.mockReturnValue({ ok: false });
    const sent = vi.fn();
    const p = result.current('hold')!.then((v) => v && sent(v('hold')));
    await vi.advanceTimersByTimeAsync(0);
    expect(sent).not.toHaveBeenCalled();
    const choose = fallback();
    choose();
    choose();
    await p;
    expect(sent).toHaveBeenCalledExactlyOnceWith({ text: 'hold' });
  });
  it.each(['edit', 'account', 'chat', 'unmount'])('discards a late grant after %s', async (reason) => {
    const deferred = deferredGrant();
    mock.allow.mockReturnValue(deferred.promise);
    const hook = await field();
    const promise = hook.result.current('open');
    if (reason === 'edit') setDraftText(chat, 'different');
    if (reason === 'account') retireRequests();
    if (reason === 'chat') hook.rerender('other' as ConvId);
    if (reason === 'unmount') hook.unmount();
    deferred.resolve(grant);
    expect(await promise).toBeNull();
  });
  it('does not send after timeout or through a stale fallback button', async () => {
    const held = deferredGrant();
    mock.allow.mockReturnValue(held.promise);
    const { result } = await field();
    const request = result.current('open');
    await vi.advanceTimersByTimeAsync(17000);
    const choose = fallback();
    setDraftText(chat, 'new');
    choose();
    held.resolve(grant);
    expect(await request).toBeNull();
  });
  it('an old desktop waits for prepare, then sends a hint to an old runtime', async () => {
    mock.modern = mock.feature = false;
    mock.allow.mockReturnValue({ ok: true });
    const { result } = await field();
    const promise = result.current('old');
    expect(mock.allow).not.toHaveBeenCalled();
    expect((await promise)?.('old')).toEqual({ text: 'old\n\n' + grant.hint });
    expect(mock.allow).toHaveBeenCalledExactlyOnceWith({ machine: 'm', chat });
  });
  it('never sends a late allow on the legacy path', async () => {
    mock.modern = false;
    const { result } = await field();
    const held = deferredGrant();
    mock.prepare.mockReturnValue(held.promise);
    const promise = result.current('old');
    await vi.advanceTimersByTimeAsync(2501);
    held.resolve(grant);
    await vi.advanceTimersByTimeAsync(10000);
    expect(await promise).toBeNull();
    expect(mock.allow).not.toHaveBeenCalled();
  });
  it('keeps plain web, remote mode and commands synchronous; never fans out a local grant', async () => {
    const { result } = await field();
    expect(result.current('/clear')).toBeNull();
    const multiple = result.current('do it', true);
    fallback()();
    expect((await multiple)?.('do it')).toEqual({ text: 'do it' });
    mock.listeners.get('desktop.state')?.({ browser: 'remote' });
    expect(result.current('hello')).toBeNull();
    mock.enabled = false;
    expect(result.current('hi')).toBeNull();
    expect(mock.allow).not.toHaveBeenCalled();
  });
});

it.each(['partial', 'offline', 'remote'])(
  'explicit computer request stays in the field on %s and offers local setup only',
  async (reason) => {
    const { result } = await field();
    if (reason === 'remote') mock.listeners.get('desktop.state')?.({ browser: 'remote' });
    mock.allow.mockReturnValue({ ...grant, computer: false });
    const sent = vi.fn();
    const promise = result
      .current('На моём Маке открой музыку', false, reason === 'offline')!
      .then((v) => v && sent());
    await vi.advanceTimersByTimeAsync(0);
    expect(mock.toast.mock.calls.at(-1)?.[1]?.action?.label).toBe('next.localBrowser.setup');
    expect(mock.desktop).not.toHaveBeenCalledWith({ op: 'control.options', args: { page: 'device' } });
    fallback()();
    await promise;
    expect(mock.desktop).toHaveBeenCalledWith({ op: 'control.options', args: { page: 'device' } });
    expect(sent).not.toHaveBeenCalled();
  },
);

it('asks for an explicit computer grant before letting the new chat in', async () => {
  const { result } = await field(null);
  expect((await result.current('На компьютере открой музыку'))?.('task').desktop?.computer).toBe(true);
  expect(mock.allow).toHaveBeenCalledExactlyOnceWith({ machine: 'm', chat: null, requireComputer: true });
});
it('does not open a legacy browser-only grant for a computer command', async () => {
  mock.modern = false;
  mock.prepare.mockReturnValue({ ok: true, hint: 'browser only' });
  const { result } = await field(null);
  const response = result.current('На маке открой музыку');
  await vi.advanceTimersByTimeAsync(0);
  fallback()();
  expect(await response).toBeNull();
  expect(mock.allow).not.toHaveBeenCalled();
});
