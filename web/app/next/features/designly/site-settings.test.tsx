// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { t } from '@/next/i18n';
import { PHONE_QUERY } from '@/next/ui/use-media';
import SiteView, { type ISiteViewProps } from './site-view';
import SettingsTab from './panel/settings-tab';
import * as settingsApi from './panel/api';
import { useSiteProps } from './panel/use-site-props';
import type { ITweak } from './page-bridge';

const theme: ITweak = {
  name: 'theme',
  label: 'Theme',
  section: '',
  editor: 'enum',
  value: 'dark',
  def: 'light',
  options: [
    { text: 'Dark', value: 'dark' },
    { text: 'Light', value: 'light' },
  ],
  min: null,
  max: null,
  step: null,
};
const noop = () => undefined;
let phone = false;
const observers = new Map<Element, () => void>();

beforeEach(() => {
  phone = false;
  vi.stubGlobal('matchMedia', (media: string) => ({
    media,
    matches: phone && media === PHONE_QUERY,
    addEventListener: noop,
    removeEventListener: noop,
  }));
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(private callback: () => void) {}
      observe(element: Element) {
        observers.set(element, this.callback);
      }
      disconnect() {}
    },
  );
});
afterEach(() => {
  cleanup();
  observers.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('switches between a segment and a list using the measured room, keeping selection and option values', () => {
  const change = vi.fn();
  const { container } = render(<SettingsTab controls={[theme]} onChange={change} onReset={noop} />);
  const room = container.querySelector<HTMLElement>('.hx-ds-options')!;
  const strip = screen.getByRole('group', { name: 'Theme' });
  let width = 90;
  vi.spyOn(room, 'getBoundingClientRect').mockImplementation(() => new DOMRect(0, 0, width, 26));
  vi.spyOn(strip, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 96, 26));
  act(() => observers.get(room)!());
  expect(strip.hasAttribute('inert')).toBe(true);
  fireEvent.click(screen.getByRole('button', { name: 'Theme' }));
  expect(screen.getByRole('option', { name: 'Dark' }).getAttribute('aria-selected')).toBe('true');
  fireEvent.click(screen.getByRole('option', { name: 'Light' }));
  expect(change).toHaveBeenCalledExactlyOnceWith('theme', 'light');
  width = 97;
  act(() => observers.get(room)!());
  expect(strip.hasAttribute('inert')).toBe(false);
  expect(screen.queryByRole('button', { name: 'Theme' })).toBeNull();
  expect(within(strip).getByRole('button', { name: 'Dark', pressed: true })).toBeTruthy();
});

it.each([false, true])(
  'opens page settings over the board and preserves the active sidebar tab (phone %s)',
  (mobile) => {
    phone = mobile;
    const port = { onOffer: vi.fn(), onSend: vi.fn(), change: vi.fn(), reset: vi.fn() };
    const sidebar = { tab: 'versions' as const, open: vi.fn() };
    const props: ISiteViewProps = {
      title: 'Board',
      pages: [{ name: 'Page', path: 'page' }],
      tabs: [{ id: 'tab', hist: ['page'], hi: 0 }],
      tab: 'tab',
      src: '/page',
      error: null,
      reloadKey: 1,
      onNavigate: noop,
      onHistory: noop,
      onReload: noop,
      onCopyLink: noop,
      onRetry: noop,
      onOpenDrawer: noop,
      designPanel: sidebar,
      tweaksPort: port,
    };
    const { container } = render(<SiteView {...props} />);
    const frame = container.querySelector<HTMLIFrameElement>('.hx-site__iframe')!;
    fireEvent.load(frame);
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          source: frame.contentWindow,
          origin: location.origin,
          data: { type: 'tk:tweaks', controls: [theme] },
        }),
      );
    });
    const title = t('next.site.tweaks.title');
    if (mobile) fireEvent.click(screen.getByRole('button', { name: t('next.site.more') }));
    fireEvent.click(screen.getByRole(mobile ? 'menuitemcheckbox' : 'button', { name: title }));
    const dialog = screen.getByRole('dialog', { name: title });
    expect(dialog.closest('.hx-browser__page')).toBeTruthy();
    expect(sidebar.open).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Light' }));
    expect(port.change).toHaveBeenCalledExactlyOnceWith('theme', 'light');
    fireEvent.click(within(dialog).getByRole('button', { name: t('next.ds.settings.reset') }));
    expect(port.reset).toHaveBeenCalledOnce();
    fireEvent.keyDown(within(dialog).getByRole('button', { name: t('next.site.tweaks.close') }), {
      key: 'Escape',
    });
    expect(dialog.dataset.state).toBe('closing');
    expect(sidebar.open).not.toHaveBeenCalled();
  },
);

it('keeps state changes personal to the viewer and the page, never written for everybody', async () => {
  window.localStorage.clear();
  const read = vi.spyOn(settingsApi, 'fetchSiteProps').mockResolvedValue({ page: {} });
  const send = vi.fn();
  const view = renderHook(
    ({ board }) => useSiteProps('m', 'project', board, [{ ...theme, value: 'light' }], send),
    { initialProps: { board: 'page' } },
  );
  await act(async () => {
    await read.mock.results[0].value;
  });
  act(() => view.result.current.change('theme', 'dark'));
  expect(send).toHaveBeenLastCalledWith('theme', 'dark');
  const kept = Object.keys(window.localStorage).filter((k) => k.startsWith('hx-design-state:'));
  expect(kept).toHaveLength(1);
  expect(JSON.parse(window.localStorage.getItem(kept[0])!)).toEqual({ theme: 'dark' });
  // Another page with a control of the same name starts from its own values.
  send.mockClear();
  view.rerender({ board: 'other' });
  expect(send).not.toHaveBeenCalled();
  // Coming back puts this viewer's choice on the page again.
  view.rerender({ board: 'page' });
  expect(send).toHaveBeenLastCalledWith('theme', 'dark');
  act(() => view.result.current.reset());
  expect(Object.keys(window.localStorage).filter((k) => k.startsWith('hx-design-state:'))).toHaveLength(0);
});

const renderPageWithOpeningDevice = (mode?: ISiteViewProps['mode'], defaultDevice = 'fill') => {
  const sidebar = { tab: 'versions' as const, open: vi.fn() };
  const ui = render(
    <SiteView
      title="Board"
      mode={mode}
      pages={[{ name: 'Page', path: 'page', defaultDevice }]}
      tabs={[{ id: 'tab', hist: ['page'], hi: 0 }]}
      tab="tab"
      src="/page"
      error={null}
      reloadKey={1}
      onNavigate={noop}
      onHistory={noop}
      onReload={noop}
      onCopyLink={noop}
      onRetry={noop}
      onOpenDrawer={noop}
      designPanel={sidebar}
      tweaksPort={{ onOffer: noop, onSend: noop, change: noop, reset: noop }}
    />,
  );
  return { ...ui, sidebar };
};

it('hides zoom and guards history until the new board draws', () => {
  const back = vi.fn();
  const { container } = renderPageWithOpeningDevice({
    editing: true,
    state: 'Edit',
    action: null,
    undo: { back, busy: false },
  });
  const frame = container.querySelector<HTMLIFrameElement>('.hx-site__iframe')!;
  const tell = (type: string) =>
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          source: frame.contentWindow,
          origin: location.origin,
          data: { type },
        }),
      );
    });
  fireEvent.load(frame);
  tell('tk:board-building');
  const undo = screen.getByRole('button', { name: t('next.undo.back') });
  for (const name of [t('next.undo.back'), t('next.site.device'), t('next.site.tweaks.title')]) {
    const button = screen.getByRole('button', { name });
    expect(button.getAttribute('aria-disabled')).toBe('true');
    expect(button.querySelector('.hx-tip')?.textContent).toContain(t('next.site.loadUnavailable'));
    fireEvent.click(button);
  }
  expect(back).not.toHaveBeenCalled();
  expect(container.querySelector('.hx-vpzoom')).toBeNull();
  tell('tk:drawn');
  expect(container.querySelector('.hx-vpzoom')).not.toBeNull();
  expect(undo.textContent).toContain(t('next.undo.backTip'));
  fireEvent.click(undo);
  expect(back).toHaveBeenCalledOnce();
});

it('removes phone controls and their open menu while the 440 × 956 board loads or rebuilds', () => {
  const { container } = renderPageWithOpeningDevice({ editing: true, state: 'Edit', action: null }, 'ip16');
  const frame = container.querySelector<HTMLIFrameElement>('.hx-site__iframe')!;
  const tell = (type: string) =>
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', { source: frame.contentWindow, origin: location.origin, data: { type } }),
      );
    });
  const pill = () => container.querySelector('.hx-phonepill');
  expect(container.querySelector('.hx-site-load')).toBeTruthy();
  expect(pill()).toBeNull();
  tell('tk:lib-ready');
  fireEvent.load(frame);
  expect(pill()).toBeNull();
  tell('tk:drawn');
  expect(screen.getByRole('button', { name: t('next.site.rotate') })).toBeTruthy();
  fireEvent.click(pill()!.querySelector('[data-item="browser"]')!);
  expect(pill()?.getAttribute('data-browsers')).toBe('true');
  tell('tk:board-building');
  expect(pill()).toBeNull();
  expect(document.querySelector('.hx-brpop')).toBeNull();
  tell('tk:drawn');
  expect(pill()?.getAttribute('data-browsers')).toBe('false');
});

it('keeps the saved opening device when the frame reports a different viewport', () => {
  const { container } = renderPageWithOpeningDevice();
  const frame = container.querySelector<HTMLIFrameElement>('.hx-site__iframe')!;
  fireEvent.load(frame);
  act(() => {
    window.dispatchEvent(
      new MessageEvent('message', {
        source: frame.contentWindow,
        origin: location.origin,
        data: { type: 'tk:frame', w: 390, h: 844 },
      }),
    );
  });
  const deviceMenu = screen.getByRole('button', { name: t('next.site.device') });
  fireEvent.click(deviceMenu);
  expect(
    screen.getByRole('menuitemradio', { name: t('next.site.devices.fill') }).getAttribute('aria-checked'),
  ).toBe('true');
});

it('keeps state controls unavailable on a board without states even when it has an opening device', () => {
  vi.useFakeTimers();
  const { sidebar } = renderPageWithOpeningDevice();
  const states = screen.getByRole('button', { name: t('next.site.tweaks.title') });
  expect(states.getAttribute('aria-disabled')).toBe('true');
  expect(states.textContent).toContain(t('next.site.loadUnavailable'));
  fireEvent.click(states);
  expect(screen.queryByRole('dialog')).toBeNull();
  act(() => document.querySelectorAll('iframe').forEach((frame) => fireEvent.load(frame)));
  act(() => vi.advanceTimersByTime(60_000));
  vi.useRealTimers();
  expect(states.getAttribute('aria-disabled')).toBe('true');
  fireEvent.click(states);
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(sidebar.open).not.toHaveBeenCalled();
});

it('slows the animations of every board from the state settings, also on a board without states', () => {
  vi.useFakeTimers();
  window.localStorage.clear();
  const { container } = renderPageWithOpeningDevice();
  const frame = container.querySelector<HTMLIFrameElement>('.hx-site__iframe')!;
  const post = vi.spyOn(frame.contentWindow!, 'postMessage');
  fireEvent.load(frame);
  act(() => {
    window.dispatchEvent(
      new MessageEvent('message', {
        source: frame.contentWindow,
        origin: location.origin,
        data: { type: 'tk:lib-ready' },
      }),
    );
  });
  expect(post).toHaveBeenCalledWith({ type: 'tk:anim-speed', rate: 1 }, location.origin);
  act(() => {
    window.dispatchEvent(
      new MessageEvent('message', {
        source: frame.contentWindow,
        origin: location.origin,
        data: { type: 'tk:tweaks', controls: [] },
      }),
    );
  });
  act(() => {
    window.dispatchEvent(
      new MessageEvent('message', {
        source: frame.contentWindow,
        origin: location.origin,
        data: { type: 'tk:drawn' },
      }),
    );
  });
  act(() => vi.advanceTimersByTime(60_000));
  vi.useRealTimers();
  fireEvent.click(screen.getByRole('button', { name: t('next.site.tweaks.title') }));
  const group = within(screen.getByRole('dialog')).getByRole('group', {
    name: t('next.ds.settings.animSpeed'),
  });
  fireEvent.click(within(group).getAllByRole('button')[3]);
  expect(post).toHaveBeenLastCalledWith({ type: 'tk:anim-speed', rate: 0.1 }, location.origin);
  expect(window.localStorage.getItem('hx-design-anim-speed')).toBe('0.1');
});

it('holds a silent board after load, accepts a cached reply and reports a failure only on click', () => {
  vi.useFakeTimers();
  try {
    const report = vi.fn();
    const retry = vi.fn();
    const board = (key: number) => (
      <SiteView
        title="Board"
        pages={[{ name: 'Page', path: 'a.dc.html' }]}
        tabs={[{ id: 'tab', hist: ['a.dc.html'], hi: 0 }]}
        tab="tab"
        src="/__pv/private/a.dc.html"
        error={null}
        reloadKey={key}
        onNavigate={noop}
        onHistory={noop}
        onReload={noop}
        onCopyLink={noop}
        onRetry={retry}
        onOpenDrawer={noop}
        onBoardError={report}
      />
    );
    const { container, rerender } = render(board(0));
    const load = () => {
      const frame = container.querySelector<HTMLIFrameElement>('.hx-site__iframe')!;
      fireEvent.load(frame);
      expect(container.querySelector('.hx-site__held')?.getAttribute('data-held')).toBe('true');
      return frame;
    };
    const frame = load();
    act(() => vi.advanceTimersByTime(600));
    expect(
      container.querySelector('.hx-vparea > .hx-site__loading-layer .hx-site-load__summary'),
    ).toBeTruthy();
    expect(container.querySelector('.hx-vpbox .hx-site-load')).toBeNull();
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          source: frame.contentWindow,
          origin: 'null',
          data: { type: 'tk:alive', blank: false },
        }),
      );
    });
    expect(container.querySelector('.hx-site__held')?.getAttribute('data-held')).toBe('false');
    for (let i = 1; i <= 3; i++) {
      rerender(board(i));
      load();
      act(() => vi.advanceTimersByTime(15000));
    }
    expect(retry).toHaveBeenCalledTimes(2);
    expect(report).not.toHaveBeenCalled();
    const card = within(screen.getByRole('alert'));
    fireEvent.click(card.getByText(t('next.site.dev.sendToChat')));
    expect(report).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('a.dc.html'));
    expect(report.mock.calls[0][0]).not.toContain('private');
    expect(card.queryByText(t('next.site.dev.sendToChat'))).toBeNull();
    fireEvent.click(card.getByText(t('next.load.retry')));
    expect(retry).toHaveBeenCalledTimes(3);
  } finally {
    vi.useRealTimers();
  }
});

it('keeps a drawn prototype interactive and shares a code issue only on explicit request', () => {
  const report = vi.fn();
  const { container } = render(
    <SiteView
      title="Demo"
      pages={[{ name: 'Store', path: 'store' }]}
      tabs={[{ id: 'tab', hist: ['store'], hi: 0 }]}
      tab="tab"
      src="/store"
      error={null}
      reloadKey={1}
      onNavigate={noop}
      onHistory={noop}
      onReload={noop}
      onCopyLink={noop}
      onRetry={noop}
      onOpenDrawer={noop}
      onBoardError={report}
    />,
  );
  const frame = container.querySelector<HTMLIFrameElement>('.hx-site__iframe')!;
  fireEvent.load(frame);
  const post = (data: unknown) =>
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', { source: frame.contentWindow, origin: location.origin, data }),
      );
    });
  const issue = {
    type: 'tk:board-issue',
    blank: true,
    message: 'Missing price',
    stack: 'at Cart (https://slot.example/private/cart.js:37:2)',
  };
  post(issue);
  expect(container.querySelector('.hx-site-load__failure')).toBeTruthy();
  expect(report).not.toHaveBeenCalled();
  post({ ...issue, blank: false });
  expect(container.querySelector('.hx-site__iframe')).toBe(frame);
  expect(container.querySelector('.hx-site-issue')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: t('next.site.loadIssue.more') }));
  expect(container.querySelector('pre')?.textContent).toContain('cart.js:37:2');
  expect(report).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: t('next.site.dev.sendToChat') }));
  expect(report).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('Missing price'));
  expect(report.mock.calls[0][0]).toContain('cart.js:37:2');
  expect(report.mock.calls[0][0]).not.toContain('private');
  post({ type: 'tk:board-issue', clear: true });
  expect(container.querySelector('.hx-site-issue')).toBeNull();
});
