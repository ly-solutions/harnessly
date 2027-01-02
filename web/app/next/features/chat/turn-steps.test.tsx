// @vitest-environment jsdom
// a folded turn unfolds to what the agent did and wrote, a stopped one stays in view.
import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import TurnView, { openByDefault, type ITurnHandlers } from '@/next/features/chat/turn';
import type { Entry, TurnItem } from '@/next/features/chat/types';

afterEach(cleanup);

const say = (id: string, md: string) => ({ id, t: 'say', md }) as unknown as Entry;

const handlers = (onLoadSteps: ITurnHandlers['onLoadSteps']): ITurnHandlers => ({
  onToggle: vi.fn(),
  onLoadSteps,
  onContinueTurn: vi.fn(),
  onRetryTurn: vi.fn(),
  onRetryMessage: vi.fn(),
  onDeleteMessage: vi.fn(),
});

const turnItem = (over: Partial<TurnItem>, stepCount: number, status = 'done'): TurnItem =>
  ({
    kind: 'turn',
    key: 'c:1#0',
    turn: {
      id: 'c:1#0',
      author: { provider: 'claude', role: null },
      startedAt: 1,
      endedAt: 2,
      durationMs: 1000,
      toolCount: 0,
      stepCount,
      status,
      failure: null,
      answerEntryId: null,
      files: [],
      outputs: [],
    },
    prompt: null,
    woke: null,
    peer: null,
    note: null,
    steps: [],
    answer: null,
    now: null,
    wait: null,
    endNote: null,
    ...over,
  }) as unknown as TurnItem;

describe('a folded turn', () => {
  it('keeps failure local, retries on demand and recovers on reconnect', async () => {
    const load = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(false).mockResolvedValue(true);
    const view = (version: string, open = true) => (
      <TurnView
        item={turnItem({ steps: null }, 3)}
        open={open}
        machineName="vm"
        handlers={{ ...handlers(load), stepsVersion: version }}
      />
    );
    const { container, rerender } = render(view('offline'));
    const retry = () => container.querySelector<HTMLButtonElement>('.hx-work__inner button');
    await waitFor(() => expect(retry()).not.toBeNull());
    rerender(view('offline', false));
    rerender(view('offline'));
    expect(load).toHaveBeenCalledTimes(1);
    fireEvent.click(retry()!);
    await waitFor(() => expect(retry()).not.toBeNull());
    expect(load).toHaveBeenCalledTimes(2);
    rerender(view('online'));
    await act(async () => {});
    expect(load).toHaveBeenCalledTimes(3);
    expect(retry()).toBeNull();
  });

  it('rechecks a partial live page on reconnect, not on each streaming step', async () => {
    const load = vi.fn(() => Promise.resolve(true));
    const view = (version: string, count: number, status = 'live') => (
      <TurnView
        item={turnItem({ steps: [say('c:3#0', 'tail')], partial: true }, count, status)}
        open
        machineName="vm"
        handlers={{ ...handlers(load), stepsVersion: version }}
      />
    );
    const { rerender } = render(view('offline', 3));
    await act(async () => {});
    rerender(view('offline', 4));
    expect(load).toHaveBeenCalledTimes(1);
    rerender(view('online', 4));
    await act(async () => {});
    rerender(view('online', 5));
    expect(load).toHaveBeenCalledTimes(2);
    rerender(view('online', 5, 'done'));
    await act(async () => {});
    expect(load).toHaveBeenCalledTimes(3);
  });

  it('ignores a completion from the previous branch of the same turn', async () => {
    let finish!: (ok: boolean) => void;
    const old = new Promise<boolean>((resolve) => (finish = resolve));
    const load = vi.fn(() => old);
    const view = (at: number) => {
      const item = turnItem({ steps: null }, 3);
      return (
        <TurnView
          item={{ ...item, turn: { ...item.turn, startedAt: at } }}
          open
          machineName="vm"
          handlers={handlers(load)}
        />
      );
    };
    const { rerender } = render(view(1));
    rerender(view(2));
    await act(async () => finish(true));
    expect(load).toHaveBeenCalledTimes(2);
  });

  it('that holds part of its steps loads the rest when it unfolds', async () => {
    const load = vi.fn(() => Promise.resolve(true));
    render(
      <TurnView
        item={turnItem({ steps: [say('c:3#0', 'the newest')], partial: true }, 3)}
        open
        machineName="vm"
        handlers={handlers(load)}
      />,
    );
    await waitFor(() => expect(load).toHaveBeenCalledWith('c:1#0'));
  });

  it('that holds them all asks for nothing', () => {
    const load = vi.fn(() => Promise.resolve(true));
    render(
      <TurnView
        item={turnItem({ steps: [say('c:3#0', 'all')] }, 1)}
        open
        machineName="vm"
        handlers={handlers(load)}
      />,
    );
    expect(load).not.toHaveBeenCalled();
  });

  it('whose only step is its answer has no work to unfold', () => {
    const { container } = render(
      <TurnView
        item={turnItem({ steps: null, answer: say('c:2#0', 'the answer') as TurnItem['answer'] }, 1)}
        open={false}
        machineName="vm"
        handlers={handlers(vi.fn(() => Promise.resolve(true)))}
      />,
    );
    expect(container.querySelector('.hx-work__head')).toBeNull();
    expect(container.textContent).toContain('the answer');
  });
});

describe('a stopped turn', () => {
  it('is unfolded in the compact feed, so its thoughts and words stay in view', () => {
    expect(openByDefault(turnItem({}, 2, 'interrupted'), 'compact')).toBe(true);
    expect(openByDefault(turnItem({}, 2, 'done'), 'compact')).toBe(false);
    expect(openByDefault(turnItem({}, 2, 'done'), 'full')).toBe(true);
  });
});

describe('text arriving in an existing turn', () => {
  it('animates each new reply once, never a restored reply, token update or folded history', () => {
    const animate = vi.fn();
    const previous = Object.getOwnPropertyDescriptor(Element.prototype, 'animate');
    Object.defineProperty(Element.prototype, 'animate', { configurable: true, value: animate });
    vi.stubGlobal('matchMedia', () => ({ matches: false }));
    const ui = (id: string, md: string, status = 'live') => (
      <TurnView
        item={turnItem({ answer: say(id, md) as TurnItem['answer'] }, 1, status)}
        open
        machineName="vm"
        handlers={handlers(undefined)}
      />
    );
    try {
      const view = render(ui('a', 'Restored'));
      expect(animate).not.toHaveBeenCalled();
      view.rerender(ui('b', 'First words'));
      expect(animate).toHaveBeenCalledTimes(1);
      expect(animate.mock.instances[0]).toBe(view.container.querySelector('.hx-answer .hx-md'));
      view.rerender(ui('b', 'First words and more'));
      view.rerender(ui('b', 'First words and more', 'done'));
      expect(animate).toHaveBeenCalledTimes(1);
      view.rerender(ui('c', 'Earlier history', 'done'));
      expect(animate).toHaveBeenCalledTimes(1);
      vi.stubGlobal('matchMedia', () => ({ matches: true }));
      view.rerender(ui('c', 'Earlier history'));
      view.rerender(ui('d', 'No motion'));
      expect(animate).toHaveBeenCalledTimes(1);
    } finally {
      if (previous) Object.defineProperty(Element.prototype, 'animate', previous);
      else Reflect.deleteProperty(Element.prototype, 'animate');
      vi.unstubAllGlobals();
    }
  });
});
