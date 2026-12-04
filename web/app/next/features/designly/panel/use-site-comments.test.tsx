// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { MachineId } from '@/next/protocol/v2';
import type { ISiteComment } from '@/next/features/designly/panel/api';
import type { IGuestCommentOwned } from '@/next/features/designly/access/api';

const toast = vi.fn();
vi.mock('@/next/features/designly/sdk/toast', () => ({ toast }));
const fetchSiteComments = vi.fn<() => Promise<ISiteComment[]>>();
const resolveGuestSiteComment = vi.fn<() => Promise<boolean>>();
const guestList = vi.fn<() => readonly IGuestCommentOwned[] | null>(() => null);
vi.mock('@/next/features/designly/panel/api', async (orig) => ({
  ...(await orig<typeof import('@/next/features/designly/panel/api')>()),
  readSiteComments: async () => ({ list: await fetchSiteComments(), guestResolved: [], sig: '' }),
  resolveGuestSiteComment: (...args: unknown[]) => resolveGuestSiteComment(...(args as [])),
}));
vi.mock('@/next/features/designly/deck/guest-comments', () => ({
  useGuestComments: () => guestList(),
}));

const { guestToSiteComment, useSiteComments } =
  await import('@/next/features/designly/panel/use-site-comments');

const comment = (id: string, name: string, parent = ''): ISiteComment => ({
  id,
  board: 'b.html',
  parent,
  x: 1,
  y: 1,
  block: '',
  label: '',
  text: 'почему так',
  by: { name, email: `${name}@example.com` },
  byAgent: false,
  at: '2026-12-03T10:27:03Z',
  resolved: false,
  mentions: [],
  agent: false,
  reactions: [],
  drawing: null,
});

describe('useSiteComments', () => {
  beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }));
  afterEach(() => {
    vi.useRealTimers();
    toast.mockReset();
  });

  it('tells a comment a later read brings, not the ones the page opened with', async () => {
    fetchSiteComments.mockResolvedValueOnce([comment('c1', 'owner')]);
    renderHook(() => useSiteComments('m1' as MachineId, 'plan', null));
    await waitFor(() => expect(fetchSiteComments).toHaveBeenCalledTimes(1));
    expect(toast).not.toHaveBeenCalled();

    fetchSiteComments.mockResolvedValueOnce([comment('c1', 'owner'), comment('c2', 'roman')]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(8000);
    });
    await waitFor(() => expect(toast).toHaveBeenCalledTimes(1));
    expect(String(toast.mock.calls[0]?.[0])).toContain('roman');

    // Nothing new: no second toast.
    fetchSiteComments.mockResolvedValueOnce([comment('c1', 'owner'), comment('c2', 'roman')]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(8000);
    });
    expect(toast).toHaveBeenCalledTimes(1);
  });

  it('merges guest comments with their component selector and resolves them via site comments', async () => {
    fetchSiteComments.mockResolvedValue([comment('c1', 'owner')]);
    guestList.mockReturnValue([
      {
        id: 7,
        linkId: 'l1',
        linkTitle: 'Клиенту',
        board: 'b.html',
        x: 0.4,
        y: 0.25,
        text: 'Кнопка слишком узкая',
        name: 'Ольга',
        at: '2026-12-03T11:00:00Z',
        label: 'Купить билет',
        selector: 'section.hero > button.cta',
        tag: 'button',
        rect: { x: 120, y: 240, width: 180, height: 48 },
      },
    ]);
    resolveGuestSiteComment.mockResolvedValueOnce(true);

    const { result } = renderHook(() => useSiteComments('m1' as MachineId, 'plan', null));
    await waitFor(() => expect(result.current.threads).toHaveLength(2));
    const guestThread = result.current.threads.find((th) => th.root.id === 'g-7');
    expect(guestThread?.root).toMatchObject({
      guest: true,
      board: 'b.html',
      block: 'section.hero > button.cta',
      label: 'Купить билет',
      x: 40,
      y: 240,
      resolved: false,
    });

    await act(async () => {
      result.current.resolve('g-7', true);
    });
    await waitFor(() =>
      expect(result.current.threads.find((th) => th.root.id === 'g-7')?.root.resolved).toBe(true),
    );
    guestList.mockReturnValue(null);
  });

  it('converts a site guest comment without x/y point using its component rect and selector', () => {
    const converted = guestToSiteComment(
      {
        id: 9,
        linkId: 'l1',
        linkTitle: '',
        board: 'index.html',
        x: null,
        y: null,
        text: 'Поменять иконку',
        name: 'Иван',
        at: '2026-12-03T12:00:00Z',
        label: '',
        selector: 'header > svg.logo',
        tag: 'svg',
        rect: { x: 20, y: 16, width: 32, height: 32 },
      },
      false,
    );
    expect(converted).toMatchObject({
      id: 'g-9',
      guest: true,
      block: 'header > svg.logo',
      label: 'svg',
      y: 16,
    });
  });
});
