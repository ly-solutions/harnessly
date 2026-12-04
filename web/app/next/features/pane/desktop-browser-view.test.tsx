// @vitest-environment jsdom
import { act, cleanup, render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { nativeShell, resetNativeShell } from '@/next/lib/native/native';
import { t } from '@/next/i18n';
import DesktopBrowserView from './desktop-browser-view';

vi.mock('./agent-browser-view', () => ({ default: () => null }));

it('resends native pane bounds, retrying busy calls and hiding when an overlay intersects', async () => {
  vi.useFakeTimers();
  const listeners = new Set<(payload: unknown) => void>();
  const call = vi.fn(async () => undefined);
  vi.stubGlobal('harnessly', {
    ready: async () => ({
      protocol: 2,
      shell: { kind: 'tauri', version: '0.3.0', os: 'macos', arch: 'arm64' },
      methods: ['browser.pane.open.v2', 'browser.pane.bounds', 'browser.pane.go', 'browser.pane.history'],
      events: ['browser.pane'],
    }),
    call,
    on: (_name: string, listener: (event: unknown) => void) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  });
  const frames: FrameRequestCallback[] = [];
  vi.stubGlobal('requestAnimationFrame', (frame: FrameRequestCallback) => frames.push(frame));
  vi.stubGlobal('cancelAnimationFrame', () => undefined);
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
  const point = Object.getOwnPropertyDescriptor(document, 'elementFromPoint');
  const decoration = document.createElement('span');
  try {
    await nativeShell();
    const { getByLabelText } = render(
      <DesktopBrowserView url="https://example.com" machine="ci" conv="tab-a" machineBrowser={false} />,
    );
    const slot = getByLabelText(t('next.agentBrowser.screen'));
    vi.spyOn(slot, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 20, 300, 200));
    const menu = document.createElement('div');
    menu.setAttribute('role', 'menu');
    const menuRect = vi.spyOn(menu, 'getClientRects');
    Object.defineProperty(document, 'elementFromPoint', {
      configurable: true,
      value: (x: number, y: number) => {
        if (menu.isConnected && x === 90 && y === 75) return menu;
        if (x === 18 && y === 28) return decoration;
        return slot;
      },
    });
    document.body.append(decoration);
    const paint = () => act(() => frames.splice(0).forEach((frame) => frame(0)));
    const loaded = (tab: string) => {
      act(() => listeners.forEach((listen) => listen({ tab, url: 'https://example.com/', loading: false })));
      paint();
    };
    paint();
    const bounds = { tab: 'tab-a', bounds: { x: 10, y: 20, width: 300, height: 200 }, visible: true };
    expect(call.mock.calls).toEqual([['browser.pane.bounds', bounds]]);
    loaded('tab-other');
    expect(call).toHaveBeenCalledTimes(1);
    call.mockRejectedValueOnce(new Error('ui_unavailable: the browser pane is busy'));
    loaded('tab-a');
    expect(call).toHaveBeenCalledTimes(2);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    paint();
    expect(call.mock.calls).toEqual([
      ['browser.pane.bounds', bounds],
      ['browser.pane.bounds', bounds],
      ['browser.pane.bounds', bounds],
    ]);
    document.body.append(menu);
    menuRect.mockReturnValue([new DOMRect(400, 60, 30, 30)] as unknown as DOMRectList);
    window.dispatchEvent(new Event('resize'));
    paint();
    expect(call).toHaveBeenCalledTimes(3);

    menuRect.mockReturnValue([new DOMRect(75, 60, 30, 30)] as unknown as DOMRectList);
    window.dispatchEvent(new Event('resize'));
    paint();
    expect(call).toHaveBeenLastCalledWith('browser.pane.bounds', { ...bounds, visible: false });

    menu.remove();
    window.dispatchEvent(new Event('resize'));
    paint();
    expect(call).toHaveBeenLastCalledWith('browser.pane.bounds', bounds);

    slot.style.visibility = 'hidden';
    window.dispatchEvent(new Event('resize'));
    paint();
    expect(call).toHaveBeenLastCalledWith('browser.pane.bounds', { ...bounds, visible: false });
  } finally {
    decoration.remove();
    cleanup();
    resetNativeShell();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.useRealTimers();
    if (point) Object.defineProperty(document, 'elementFromPoint', point);
    else Reflect.deleteProperty(document, 'elementFromPoint');
  }
});
