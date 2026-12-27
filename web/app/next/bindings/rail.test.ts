// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const KEY = 'hx-sidebar-collapsed';
const FULL_KEY = 'hx-sidebar-collapsed-full';
type Rail = typeof import('@/next/bindings/rail');

// The rail's state lives in its module: each case starts from a fresh one over the stored choice.
const load = async (kept: '0' | '1' | null, full: '0' | '1' | null = null) => {
  if (kept !== null) localStorage.setItem(KEY, kept);
  if (full !== null) localStorage.setItem(FULL_KEY, full);
  vi.resetModules();
  const rail: Rail = await import('@/next/bindings/rail');
  const hook = renderHook(() => rail.useRail());
  return { ...rail, shown: () => hook.result.current };
};

describe('one pinned sidebar across chats and full-screen views', () => {
  beforeEach(() => localStorage.clear());
  afterEach(cleanup);

  it.each([
    [null, null, false],
    ['0', '1', false],
    ['1', '0', true],
    [null, '1', true],
  ] as const)('uses the chat choice %s or the former design choice %s', async (normal, design, expected) => {
    const rail = await load(normal, design);
    expect(rail.shown()).toBe(expected);
    act(() => rail.toggleRail());
    expect(rail.shown()).toBe(!expected);
    expect(localStorage.getItem(KEY)).toBe(expected ? '0' : '1');
    expect(localStorage.getItem(FULL_KEY)).toBe(design);
    expect((await load(null)).shown()).toBe(!expected);
  });

  it('follows changes in another window', async () => {
    const rail = await load('0');
    localStorage.setItem(KEY, '1');
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: KEY }));
    });
    expect(rail.shown()).toBe(true);
    localStorage.clear();
    act(() => {
      window.dispatchEvent(new StorageEvent('storage'));
    });
    expect(rail.shown()).toBe(false);
  });
});
