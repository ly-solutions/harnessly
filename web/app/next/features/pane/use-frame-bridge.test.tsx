// @vitest-environment jsdom
// The browser tab hears a page's ask to be loaded again (`tk:reload`): a Sinopia board in a slot by path, on an opaque
// origin, cannot reload itself past the proxy in front of the platform, so the tab reloads its frame.
import { act, renderHook } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { asksReload, useFrameBridge } from '@/next/features/pane/use-frame-bridge';

const ORIGIN = 'https://hub.example.com/m/abc/__pv/4-0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a';

const setup = (byPath = true) => {
  const win = { postMessage: vi.fn() } as unknown as Window;
  const iframe = { contentWindow: win } as HTMLIFrameElement;
  const onOpen = vi.fn();
  const onRedirect = vi.fn(() => true);
  const onFailed = vi.fn();
  const onReload = vi.fn();
  renderHook(() =>
    useFrameBridge({
      frame: { current: iframe },
      origin: ORIGIN,
      byPath,
      onOpen,
      onRedirect,
      onFailed,
      onPicked: () => undefined,
      onReload,
    }),
  );
  const say = (data: unknown, origin: string, source: unknown = win) =>
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', { data, origin, source: source as MessageEventSource }),
      );
    });
  return { say, onReload, onRedirect, onOpen, onFailed };
};

describe('the browser tab and a page that asks to reload', () => {
  it('reads the ask and nothing else', () => {
    expect(asksReload({ type: 'tk:reload' })).toBe(true);
    expect(asksReload({ type: 'tk:hello' })).toBe(false);
    expect(asksReload('tk:reload')).toBe(false);
    expect(asksReload(null)).toBe(false);
  });

  it('reloads for its frame on an opaque origin (a slot by path)', () => {
    const { say, onReload } = setup();
    say({ type: 'tk:reload' }, 'null');
    expect(onReload).toHaveBeenCalledTimes(1);
  });

  it('does not reload for another window', () => {
    const { say, onReload } = setup();
    say({ type: 'tk:reload' }, 'null', {});
    expect(onReload).not.toHaveBeenCalled();
  });
});

describe('a redirect offer from a path slot', () => {
  const url = 'https://tl.example.org/web/launch/app.tl.example.org?path=%2Fa';
  const offer = { type: 'tk:redirect', slot: ORIGIN, url };

  it('hears the automatic offer and the click from its opaque frame', () => {
    const { say, onRedirect, onOpen } = setup();
    say(offer, 'null');
    say({ ...offer, type: 'tk:open' }, 'null');
    expect(onRedirect).toHaveBeenCalledWith(url);
    expect(onOpen).toHaveBeenCalledWith(url);
  });

  it('rejects stale or foreign offers and grants no other bridge access', () => {
    const { say, onRedirect, onFailed } = setup();
    say(offer, 'null', {});
    say(offer, 'https://other.example.org');
    say({ ...offer, slot: undefined }, 'null');
    say({ ...offer, slot: ORIGIN + '0' }, 'null');
    say({ ...offer, url: 'javascript:alert(1)' }, 'null');
    say({ ...offer, type: 'tk:failed', status: 502, text: 'failed' }, 'null');
    expect(onRedirect).not.toHaveBeenCalled();
    expect(onFailed).not.toHaveBeenCalled();
    const normal = setup(false);
    normal.say(offer, 'null');
    expect(normal.onRedirect).not.toHaveBeenCalled();
  });
});
