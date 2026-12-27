// @vitest-environment jsdom
import { act, cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Feed, { type IFeedProps } from '@/next/features/chat/feed';
import { CATCHING_UP_DELAY_MS, CATCHING_UP_EXIT_MS } from '@/next/features/chat/feed-status';
import type { FeedItem, ModelSwitchItem } from '@/next/features/chat/types';
import { t } from '@/next/i18n';
import { PLACE, forgetPlaces, rememberPlace, placeOf } from './feed-place';

beforeEach(() => vi.useFakeTimers());
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const row = (n: number): ModelSwitchItem => ({
  kind: 'switch',
  key: `switch:${n}`,
  at: n,
  from: { id: 'opus', effort: null },
  to: { id: 'sonnet', effort: null },
});

const done = () => Promise.resolve();

const props = (over: Partial<IFeedProps> = {}): IFeedProps => ({
  items: [row(1), row(2)] as FeedItem[],
  hasOlder: false,
  loadingOlder: false,
  onLoadOlder: () => {},
  density: 'compact',
  offline: false,
  enterAfter: Number.MAX_SAFE_INTEGER,
  machineName: 'm',
  onContinueTurn: done,
  onRetryTurn: done,
  onRetryMessage: done,
  onDeleteMessage: done,
  ...over,
});

const wait = (ms: number) =>
  act(() => {
    vi.advanceTimersByTime(ms);
  });

describe('what the feed says about how much of the conversation it holds', () => {
  it('waits for the conversation with a ring and a line in the middle, from the first render', () => {
    const view = render(<Feed {...props({ items: null })} />);
    const loading = view.container.querySelector('.hx-feed__loading');
    expect(loading?.getAttribute('role')).toBe('status');
    expect(loading?.textContent).toBe(t('next.feed.loading'));
    expect(loading?.querySelector('.hx-spin')).not.toBeNull();
    expect(view.container.querySelector('.hx-sk')).toBeNull();
    expect(view.container.querySelector('.hx-feed__start')).toBeNull();
    expect(view.container.querySelector('.hx-feed__progress')).toBeNull();
  });

  it('replaces loading with a retry or the conversation and leaves a new chat empty', () => {
    const view = render(<Feed {...props({ items: null })} />);
    const loading = () => view.queryByText(t('next.feed.loading'));
    expect(loading()).not.toBeNull();
    view.rerender(<Feed {...props({ items: null, failed: true, onRetryLoad: () => {} })} />);
    expect(loading()).toBeNull();
    expect(view.getByText(t('next.load.feed'))).toBeTruthy();
    view.rerender(<Feed {...props({ items: null })} />);
    expect(loading()).not.toBeNull();
    view.rerender(<Feed {...props()} />);
    expect(loading()).toBeNull();
    view.rerender(<Feed {...props({ items: [] })} />);
    expect(loading()).toBeNull();
  });

  it('shows a small ring at the top while older turns come, and no start of the conversation', () => {
    const view = render(<Feed {...props({ hasOlder: true, loadingOlder: true })} />);
    expect(view.getByText(t('next.feed.olderLoading'))).toBeTruthy();
    expect(view.container.querySelector('.hx-feed__older .hx-feed__olderspin .hx-spin')).not.toBeNull();
    expect(view.container.querySelector('.hx-sk')).toBeNull();
    expect(view.container.querySelector('.hx-feed__start')).toBeNull();
  });

  it('marks the start of the conversation quietly once nothing is older', () => {
    const view = render(<Feed {...props()} />);
    expect(view.container.querySelector('.hx-feed__start')?.textContent).toBe(t('next.feed.start'));
    expect(view.container.querySelector('.hx-feed__older')).toBeNull();
  });

  it('marks no start in an empty conversation', () => {
    const view = render(<Feed {...props({ items: [] })} />);
    expect(view.container.querySelector('.hx-feed__start')).toBeNull();
  });

  it('asks for older turns without a scroll when the newest ones do not fill the feed', () => {
    const onLoadOlder = vi.fn();
    render(<Feed {...props({ hasOlder: true, onLoadOlder })} />);
    expect(onLoadOlder).toHaveBeenCalledTimes(1);
  });

  it('does not ask again while a page is on its way or after it failed', () => {
    const onLoadOlder = vi.fn();
    const view = render(<Feed {...props({ hasOlder: true, loadingOlder: true, onLoadOlder })} />);
    view.rerender(<Feed {...props({ hasOlder: true, olderFailed: 'нет связи', onLoadOlder })} />);
    expect(onLoadOlder).not.toHaveBeenCalled();
  });

  it('runs a thin bar over a feed that is still catching up, and lets it fade when it has', () => {
    const view = render(<Feed {...props({ catchingUp: true })} />);
    expect(view.container.querySelector('.hx-feed__progress')).toBeNull();
    wait(CATCHING_UP_DELAY_MS);
    const bar = view.container.querySelector('.hx-feed__progress');
    expect(bar?.getAttribute('role')).toBe('progressbar');
    expect(bar?.getAttribute('data-state')).toBe('open');

    view.rerender(<Feed {...props({ catchingUp: false })} />);
    expect(view.container.querySelector('.hx-feed__progress')?.getAttribute('data-state')).toBe('closing');
    wait(CATCHING_UP_EXIT_MS);
    expect(view.container.querySelector('.hx-feed__progress')).toBeNull();
  });

  it('does not flash the bar when the catch-up ends at once', () => {
    const view = render(<Feed {...props({ catchingUp: true })} />);
    wait(CATCHING_UP_DELAY_MS / 2);
    view.rerender(<Feed {...props({ catchingUp: false })} />);
    wait(CATCHING_UP_DELAY_MS);
    expect(view.container.querySelector('.hx-feed__progress')).toBeNull();
  });

  it('runs no bar while the conversation itself is still on its way', () => {
    const view = render(<Feed {...props({ items: null, catchingUp: true })} />);
    wait(CATCHING_UP_DELAY_MS);
    expect(view.container.querySelector('.hx-feed__progress')).toBeNull();
  });
});

it('shows compaction even before the turn reaches the feed', () => {
  const view = render(<Feed {...props({ workingSince: 1, compacting: true })} />);
  expect(view.getByText(t('next.compaction.live'))).toBeTruthy();
  view.rerender(<Feed {...props({ workingSince: 1 })} />);
  expect(view.getByText(t('next.now.starting'))).toBeTruthy();
});

it('requests only one older page for a missing search result and a short viewport', () => {
  const onLoadOlder = vi.fn();
  const reveal = { turnId: null, entryId: 'switch:0', nonce: 1 };
  const page = props({ hasOlder: true, reveal, onLoadOlder });
  const view = render(<Feed {...page} />);
  expect(onLoadOlder).toHaveBeenCalledTimes(1);
  view.rerender(<Feed {...page} items={[row(1), row(2)]} />);
  expect(onLoadOlder).toHaveBeenCalledTimes(1);
  view.rerender(<Feed {...page} loadingOlder />);
  view.rerender(<Feed {...page} />);
  expect(onLoadOlder).toHaveBeenCalledTimes(2);
});

it('centres each search once, replaces its highlight and clears the final timer', () => {
  const onRevealed = vi.fn();
  const show = (nonce: number) => (
    <Feed {...props({ onRevealed, reveal: { entryId: 'switch:' + nonce, turnId: null, nonce } })} />
  );
  const view = render(show(1));
  const highlighted = () => view.container.querySelectorAll('[data-reveal]');
  expect(highlighted()[0]?.getAttribute('data-key')).toBe('switch:1');
  view.rerender(show(1));
  expect(onRevealed).toHaveBeenCalledTimes(1);
  view.rerender(show(2));
  expect(onRevealed).toHaveBeenCalledTimes(2);
  expect(highlighted()).toHaveLength(1);
  expect(highlighted()[0]?.getAttribute('data-key')).toBe('switch:2');
  wait(1801);
  expect(highlighted()).toHaveLength(0);
});

it('does not drop the same search nonce in a different chat or keep its old highlight', () => {
  const onRevealed = vi.fn();
  const show = (placeKey: string, search = true) => (
    <Feed
      {...props({
        placeKey,
        onRevealed,
        reveal: search ? { turnId: null, entryId: 'switch:1', nonce: 1 } : null,
      })}
    />
  );
  const view = render(show('chat-one'));
  view.rerender(show('chat-two'));
  expect(onRevealed).toHaveBeenCalledTimes(2);
  expect(view.container.querySelector('[data-reveal]')).not.toBeNull();
  view.rerender(show('chat-three', false));
  expect(view.container.querySelector('[data-reveal]')).toBeNull();
});

it('never saves a previous chat scroll frame under the next chat key', () => {
  const saved = { k: PLACE.at, key: 'switch:2', offset: -20 } as const;
  rememberPlace('reader-b', saved);
  try {
    const view = render(<Feed {...props({ placeKey: 'reader-a' })} />);
    fireEvent.scroll(view.container.querySelector('.hx-feed')!);
    view.rerender(<Feed {...props({ placeKey: 'reader-b' })} />);
    wait(50);
    expect(placeOf('reader-b')).toEqual(saved);
  } finally {
    forgetPlaces();
  }
});
