// @vitest-environment jsdom
import { act, cleanup, fireEvent, render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { nativeShell, resetNativeShell } from '@/next/lib/native/native';
import { t } from '@/next/i18n';
import { chatPanes } from '@/next/stores/pane-state';
import { BROWSER_LOCATION_VIEW } from '@/next/features/browser/open-in-agent-browser';
import DesktopBrowserView from './desktop-browser-view';

vi.mock('./agent-browser-view', () => ({ default: () => <div data-testid="remote-agent-browser" /> }));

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

it('keeps an explicit machine choice when browser capability is unavailable', async () => {
  const conv = 'tab-server-only';
  chatPanes.update(conv, 'ci', (pane) => ({
    ...pane,
    view: { ...pane.view, [BROWSER_LOCATION_VIEW]: 'machine' },
  }));
  try {
    const view = render(
      <DesktopBrowserView url="ws://example.invalid" machine="ci" conv={conv} machineBrowser={false} />,
    );
    expect(view.getByRole('status').textContent).toContain(t('next.agentBrowser.down'));
    expect(view.queryByLabelText(t('next.agentBrowser.screen'))).toBeNull();
  } finally {
    cleanup();
    chatPanes.update(conv, 'ci', (pane) => ({
      ...pane,
      view: { ...pane.view, [BROWSER_LOCATION_VIEW]: null },
    }));
  }
});

it('defaults to the local built-in Desktop browser even when the machine browser is available', async () => {
  const conv = 'tab-desktop-default';
  const call = vi.fn(async () => undefined);
  let resolveReady!: (value: unknown) => void;
  const readyPromise = new Promise((resolve) => {
    resolveReady = resolve;
  });
  vi.stubGlobal('harnessly', {
    ready: () => readyPromise,
    call,
    on: () => () => undefined,
  });
  vi.stubGlobal('requestAnimationFrame', () => 1);
  vi.stubGlobal('cancelAnimationFrame', () => undefined);
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  try {
    const view = render(
      <DesktopBrowserView url="ws://example.invalid" machine="ci" conv={conv} machineBrowser={true} />,
    );
    // While nativeShell() is settling inside Desktop, never flash the remote browser.
    expect(view.queryByTestId('remote-agent-browser')).toBeNull();

    await act(async () => {
      resolveReady({
        protocol: 2,
        shell: { kind: 'electron', version: '2.0.0-beta.1', os: 'linux', arch: 'x64' },
        methods: ['browser.pane.open.v2', 'browser.pane.bounds', 'browser.pane.go', 'browser.pane.history'],
        events: ['browser.pane'],
      });
      await readyPromise;
    });

    // Opens the local built-in browser by default with no Mac-specific label on Linux.
    expect(view.queryByTestId('remote-agent-browser')).toBeNull();
    expect(view.getByLabelText(t('next.agentBrowser.screen'))).toBeTruthy();
    const localBtn = view.getByRole('button', { name: t('next.settings.desktop.thisComputer') });
    const machineBtn = view.getByRole('button', { name: t('next.agentBrowser.onMachine') });
    expect(localBtn.getAttribute('aria-pressed')).toBe('true');
    expect(machineBtn.getAttribute('aria-pressed')).toBe('false');

    // Submitting a URL opens it directly in the local built-in browser via native IPC.
    const address = view.getByLabelText(t('next.pane.addressLabel'));
    fireEvent.change(address, { target: { value: 'example.org' } });
    await act(async () => {
      fireEvent.submit(address.closest('form')!);
    });
    expect(call).toHaveBeenCalledWith(
      'browser.pane.open.v2',
      expect.objectContaining({ tab: conv, url: 'https://example.org/' }),
    );

    // Explicit switch to the machine browser still works.
    fireEvent.click(machineBtn);
    expect(view.getByTestId('remote-agent-browser')).toBeTruthy();
    fireEvent.click(localBtn);
    expect(view.queryByTestId('remote-agent-browser')).toBeNull();
  } finally {
    cleanup();
    resetNativeShell();
    chatPanes.update(conv, 'ci', (pane) => ({
      ...pane,
      view: { ...pane.view, [BROWSER_LOCATION_VIEW]: null },
    }));
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});

it('hides native browser under notification center, closing pane and restores remembered URL on remount', async () => {
  const listeners = new Set<(payload: unknown) => void>();
  const call = vi.fn(async () => undefined);
  vi.stubGlobal('harnessly', {
    ready: async () => ({
      protocol: 2,
      shell: { kind: 'electron', version: '2.0.0-beta.2', os: 'macos', arch: 'arm64' },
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
  const paneWrap = document.createElement('aside');
  paneWrap.className = 'hx-pane';
  document.body.append(paneWrap);
  const notif = document.createElement('div');
  notif.className = 'hx-notif__pane';
  try {
    await nativeShell();
    const first = render(
      <DesktopBrowserView
        url="https://example.com"
        machine="ci"
        conv="tab-keep-url"
        machineBrowser={false}
      />,
      { container: paneWrap },
    );
    const slot = first.getByLabelText(t('next.agentBrowser.screen'));
    vi.spyOn(slot, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 20, 300, 200));
    vi.spyOn(notif, 'getClientRects').mockReturnValue([
      new DOMRect(50, 50, 120, 120),
    ] as unknown as DOMRectList);
    Object.defineProperty(document, 'elementFromPoint', {
      configurable: true,
      value: (x: number, y: number) =>
        notif.isConnected && x >= 50 && x <= 170 && y >= 50 && y <= 170 ? notif : slot,
    });
    const paint = () => act(() => frames.splice(0).forEach((frame) => frame(0)));
    paint();
    expect(call).toHaveBeenLastCalledWith('browser.pane.bounds', {
      tab: 'tab-keep-url',
      bounds: { x: 10, y: 20, width: 300, height: 200 },
      visible: true,
    });

    // Notification center opening over the right pane hides the native view.
    document.body.append(notif);
    window.dispatchEvent(new Event('resize'));
    paint();
    expect(call).toHaveBeenLastCalledWith('browser.pane.bounds', {
      tab: 'tab-keep-url',
      bounds: { x: 10, y: 20, width: 300, height: 200 },
      visible: false,
    });
    notif.remove();
    window.dispatchEvent(new Event('resize'));
    paint();
    expect(call).toHaveBeenLastCalledWith('browser.pane.bounds', {
      tab: 'tab-keep-url',
      bounds: { x: 10, y: 20, width: 300, height: 200 },
      visible: true,
    });

    // Closing pane animation immediately hides native view.
    paneWrap.setAttribute('data-state', 'closing');
    window.dispatchEvent(new Event('resize'));
    paint();
    expect(call).toHaveBeenLastCalledWith('browser.pane.bounds', {
      tab: 'tab-keep-url',
      bounds: { x: 0, y: 0, width: 0, height: 0 },
      visible: false,
    });
    paneWrap.removeAttribute('data-state');

    // Remembered URL survives unmount (switching away to another chat) and remount (returning).
    act(() =>
      listeners.forEach((fn) => fn({ tab: 'tab-keep-url', url: 'https://instagram.com/', loading: false })),
    );
    cleanup();
    const second = render(
      <DesktopBrowserView
        url="https://example.com"
        machine="ci"
        conv="tab-keep-url"
        machineBrowser={false}
      />,
    );
    expect((second.getByLabelText(t('next.pane.addressLabel')) as HTMLInputElement).value).toBe(
      'https://instagram.com/',
    );
  } finally {
    notif.remove();
    paneWrap.remove();
    cleanup();
    resetNativeShell();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    if (point) Object.defineProperty(document, 'elementFromPoint', point);
    else Reflect.deleteProperty(document, 'elementFromPoint');
  }
});
