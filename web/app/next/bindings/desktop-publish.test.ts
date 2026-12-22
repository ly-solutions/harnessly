// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { HOME, ROUTE } from '@/next/routes/routes';
import { PREF_WRITE_EVENT } from '@/next/core/pref-write';
import { META } from '@/next/features/desktop-sidebar/wire';
import { routeOfDesktopPath, runSidebarCall } from './desktop-publish';

describe('routeOfDesktopPath', () => {
  it('reads the desktop path as a route of the app', () => {
    expect(routeOfDesktopPath('')).toEqual(HOME);
    expect(routeOfDesktopPath('c/abc')).toEqual({ kind: ROUTE.chat, id: 'abc' });
    expect(routeOfDesktopPath('/c/abc')).toEqual({ kind: ROUTE.chat, id: 'abc' });
    expect(routeOfDesktopPath('settings/desktop').kind).toBe(ROUTE.settings);
  });
});

describe('runSidebarCall', () => {
  it('calls the function of now at the path, an anchor as a point at the page’s left edge', () => {
    const onNotifications = vi.fn();
    const onPin = vi.fn().mockResolvedValue(undefined);
    const props = { onNotifications, actions: { onPin } };
    runSidebarCall(props, new Map(), 'onNotifications', [{ $el: { x: 8, y: 300, w: 32, h: 30 } }]);
    const anchor = onNotifications.mock.calls[0][0] as HTMLElement;
    expect(anchor).toBeInstanceOf(HTMLElement);
    expect(anchor.isConnected).toBe(true);
    expect(anchor.style.position).toBe('fixed');
    expect(anchor.style.left).toBe('0px');
    expect(anchor.style.top).toBe('300px');
    runSidebarCall(props, new Map(), 'actions.onPin', ['a1', true]);
    expect(onPin).toHaveBeenCalledWith('a1', true);
  });

  it('falls back to the functions of the last publish, and ignores an unknown path', () => {
    const old = vi.fn();
    runSidebarCall({}, new Map([['gone', old]]), 'gone', [1]);
    expect(old).toHaveBeenCalledWith(1);
    expect(() => runSidebarCall(null, new Map(), 'nothing', [])).not.toThrow();
  });

  it('keeps a mirrored choice and carries it to the settings, and no other key', () => {
    const heard: string[] = [];
    const onWrite = (event: Event) => heard.push((event as CustomEvent<string>).detail);
    window.addEventListener(PREF_WRITE_EVENT, onWrite);
    runSidebarCall(null, new Map(), META.pref, ['hx-folders', '{"layout":"inbox"}']);
    runSidebarCall(null, new Map(), META.pref, ['hl-secret', 'x']);
    window.removeEventListener(PREF_WRITE_EVENT, onWrite);
    expect(localStorage.getItem('hx-folders')).toBe('{"layout":"inbox"}');
    expect(localStorage.getItem('hl-secret')).toBeNull();
    expect(heard).toEqual(['hx-folders']);
  });
});
