// @vitest-environment jsdom
import { act, cleanup, createEvent, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import DotPage from '@/next/features/dot/dot-page';
import * as dotApi from '@/next/features/dot/api';
import { flush } from '@/next/core/store';
import { netStore } from '@/next/offline/net';
import { connectionStore } from '@/next/stores/connection';
import { initialPrefsPending, meStore, readMe } from '@/next/stores/me';
import { feedStore } from '@/next/stores/conversation';
import * as routes from '@/next/routes/routes';

afterEach(() => {
  cleanup();
  connectionStore.delete('first');
  feedStore.delete('tab-run');
  netStore.set({ online: true, since: 0 });
  initialPrefsPending.set(false);
  meStore.set({ k: 'loading' });
  flush();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

vi.mock('@/next/features/dot/api', () => ({
  fetchDotState: vi.fn(),
  markDotRead: vi.fn().mockResolvedValue(undefined),
  fetchDigestSettings: vi.fn().mockResolvedValue([]),
  updateDotWatchChoice: vi.fn(),
  openDotThreadConversation: vi.fn(),
  sendDotMessage: vi.fn(),
  runDotAction: vi.fn(),
  setDotPaused: vi.fn(),
  createDotWatchItem: vi.fn(),
  deleteDotWatchItem: vi.fn(),
  // A hub without cases: the focus stays the old one, from the feed.
  fetchCaseFocus: vi.fn().mockRejectedValue(new Error('dot 404')),
  fetchDotRail: vi.fn().mockRejectedValue(new Error('dot 404')),
  fetchDotRoutines: vi.fn().mockResolvedValue({ routines: [], runs: [], runsFailed: false }),
  dismissCaseFocus: vi.fn(),
  snoozeCaseAlert: vi.fn(),
  markDotMessage: vi.fn(),
}));

describe('DotPage', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    // The composer is the product's own: it measures the field and asks the media queries.
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );
    window.matchMedia = ((query: string) => ({
      matches: false,
      media: query,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
    })) as unknown as typeof window.matchMedia;
  });

  const feedMessages: dotApi.IDotMessage[] = [
    { id: 'm1', userId: 'u1', role: 'dot', body: 'Ранее', sourceKind: 'own', createdAt: 100 },
    { id: 'm2', userId: 'u1', role: 'dot', body: 'Второе', sourceKind: 'own', createdAt: 200 },
    { id: 'm3', userId: 'u1', role: 'dot', body: 'Третье', sourceKind: 'own', createdAt: 300 },
  ];

  const mockFeed = (readThrough: dotApi.IDotReadCursor, messages = feedMessages) => {
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      activeSlots: 0,
      maxSlots: 2,
      paused: false,
      messages,
      watchItems: [],
      readThrough,
    });
  };

  const account = (email: string) => meStore.set({ k: 'ready', me: readMe({ email, rev: 1, settings: {} }) });

  it('keeps stale routines only on the same machine and ignores late history after a switch', async () => {
    account('first@example.com');
    mockFeed(feedMessages[2]);
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const snapshot: dotApi.IDotRoutines = {
      routines: [{ id: 'a', name: 'Проверка сводки', enabled: true }],
      runs: [{ id: 'r', ruleId: 'a', createdAt: '2026-12-10T08:30:00Z', status: 'failed' }],
      runsFailed: true,
    };
    let finish!: (value: dotApi.IDotRoutines) => void;
    const delayed = new Promise<dotApi.IDotRoutines>((resolve) => {
      finish = resolve;
    });
    const read = vi
      .mocked(dotApi.fetchDotRoutines)
      .mockResolvedValueOnce(snapshot)
      .mockRejectedValueOnce(new Error('offline'))
      .mockReturnValueOnce(delayed)
      .mockRejectedValueOnce(new Error('offline'));
    const { rerender } = render(<DotPage machine="first" />);
    expect(await screen.findByText('Не удалось загрузить всю историю запусков')).toBeTruthy();
    expect(screen.getAllByText('Ошибка запуска').length).toBeGreaterThan(0);
    expect(read).toHaveBeenCalledTimes(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    expect(screen.getByText(/Не удалось обновить задачи/)).toBeTruthy();
    expect(screen.getAllByText('Проверка сводки').length).toBeGreaterThan(0);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(read).toHaveBeenCalledTimes(3);
    rerender(<DotPage machine="second" />);
    expect(screen.queryByText('Проверка сводки')).toBeNull();
    expect(await screen.findByText('Не удалось загрузить регулярные задачи')).toBeTruthy();
    expect(read).toHaveBeenLastCalledWith('second', expect.objectContaining({ previous: null }));
    expect(read.mock.calls[2][1]?.signal?.aborted).toBe(true);
    await act(async () => finish(snapshot));
    expect(screen.queryByText('Проверка сводки')).toBeNull();
    expect(screen.queryByText('Регулярных задач пока нет')).toBeNull();
  });

  it('reloads routine statuses once when the machine or network reconnects without clearing the rail', async () => {
    account('first@example.com');
    mockFeed(feedMessages[2]);
    const initial = {
      routines: [{ id: 'a', name: 'Проверка', enabled: false }],
      runs: [],
      runsFailed: false,
    };
    let finish!: (value: dotApi.IDotRoutines) => void;
    const read = vi
      .mocked(dotApi.fetchDotRoutines)
      .mockResolvedValueOnce(initial)
      .mockReturnValueOnce(
        new Promise<dotApi.IDotRoutines>((resolve) => {
          finish = resolve;
        }),
      )
      .mockResolvedValueOnce({ ...initial, routines: [{ ...initial.routines[0], name: 'Свежие данные' }] });
    render(<DotPage machine="first" />);
    const original = await screen.findByText('Проверка');
    act(() => {
      connectionStore.set('first', { k: 'stale', since: 1 });
      flush();
    });
    expect(screen.getByText('Проверка')).toBe(original);
    act(() => {
      connectionStore.set('first', { k: 'connecting', attempt: 1 });
      flush();
    });
    expect(read).toHaveBeenCalledTimes(1);
    act(() => {
      connectionStore.set('first', { k: 'live', since: 2 });
      flush();
    });
    fireEvent(document, new Event('visibilitychange'));
    expect(read).toHaveBeenCalledTimes(2);
    expect(screen.getByText('Проверка')).toBe(original);
    act(() => {
      netStore.set({ online: false, since: 3 });
      flush();
    });
    expect(read.mock.calls[1][1]?.signal?.aborted).toBe(true);
    act(() => {
      netStore.set({ online: true, since: 3 });
      flush();
    });
    expect(await screen.findByText('Свежие данные')).toBe(original);
    await act(async () => finish(initial));
    expect(read).toHaveBeenCalledTimes(3);
    expect(screen.queryByText('Проверка')).toBeNull();
  });

  it('clears routine status and the selected history on an account change on the same machine', async () => {
    account('first@example.com');
    initialPrefsPending.set(true);
    mockFeed(feedMessages[2]);
    const read = vi
      .mocked(dotApi.fetchDotRoutines)
      .mockResolvedValueOnce({
        routines: [{ id: 'r', name: 'Предыдущая задача', enabled: true, next: ['2026-12-28T07:00:00Z'] }],
        runs: [],
        runsFailed: false,
      })
      .mockRejectedValueOnce(new Error('offline'));
    render(<DotPage machine="first" />);
    expect(read).not.toHaveBeenCalled();
    act(() => {
      initialPrefsPending.set(false);
      flush();
    });
    fireEvent.click(await screen.findByRole('button', { name: /В работе и ждут/ }));
    expect(screen.getAllByText('Предыдущая задача')).toHaveLength(2);
    act(() => {
      account('second@example.com');
      flush();
    });
    expect(screen.queryAllByText('Предыдущая задача')).toHaveLength(0);
    expect(await screen.findByText('Не удалось загрузить регулярные задачи')).toBeTruthy();
    expect(read.mock.calls[1][1]?.previous).toBeNull();
    act(() => {
      meStore.set({ k: 'signed-out' });
      flush();
    });
    expect(screen.queryByText('Регулярные задачи')).toBeNull();
    expect(read).toHaveBeenCalledTimes(2);
  });

  it('opens the exact routine run if the chat is registered to another machine', async () => {
    account('first@example.com');
    mockFeed(feedMessages[2]);
    const navigate = vi.spyOn(routes, 'goTo').mockImplementation(() => {});
    const open = vi.fn();
    window.addEventListener('hl:open-conversation', open);
    const feed = {
      convId: 'tab-run',
      machineId: 'other',
      loaded: true,
      source: 'live',
      rows: [],
      beforeTurnId: null,
      older: false,
      subscribedAt: null,
      error: null,
    } as const;
    try {
      feedStore.set('tab-run', { ...feed, rows: [] });
      vi.mocked(dotApi.fetchDotRoutines).mockResolvedValueOnce({
        routines: [{ id: 'r', name: 'Проверка перехода', enabled: true }],
        runs: [
          {
            id: 'run',
            ruleId: 'r',
            status: 'done',
            createdAt: '2026-12-10T08:30:00Z',
            machineId: 'target',
            conversationId: 'tab-run',
          },
        ],
        runsFailed: false,
      });
      render(<DotPage machine="first" />);
      const card = (await screen.findAllByText('Проверка перехода'))[0];
      fireEvent.click(card);
      expect(open).not.toHaveBeenCalled();
      expect(navigate).toHaveBeenCalledWith({ kind: routes.ROUTE.routines, id: 'r', run: 'run' });
      feedStore.set('tab-run', { ...feed, rows: [], machineId: 'target' });
      fireEvent.click(card);
      expect(open.mock.calls[0][0].detail).toBe('tab-run');
      expect(navigate).toHaveBeenCalledTimes(1);
    } finally {
      window.removeEventListener('hl:open-conversation', open);
      navigate.mockRestore();
    }
  });

  it.each(['message', 'digest', 'read'] as const)('positions the feed on open: %s', async (kind) => {
    const messages =
      kind === 'digest'
        ? [
            feedMessages[0],
            {
              ...feedMessages[1],
              body: 'Доброе утро',
              result: { kind: 'daily_digest' as const, sections: [{ title: 'Работа', points: [] }] },
            },
            feedMessages[2],
          ]
        : feedMessages;
    mockFeed(messages[kind === 'read' ? 2 : 0], messages);
    const height = vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(980);
    const geometry = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
      this: Element,
    ) {
      return { top: this.classList.contains('hx-dot__new') ? 360 : 0 } as DOMRect;
    });
    try {
      const { container } = render(<DotPage />);
      await screen.findByText('Третье');
      const feed = container.querySelector('.hx-dot__feed')!;
      expect(feed.scrollTop).toBe(kind === 'read' ? 980 : 360);
      const divider = screen.queryByText(/^Новое · 2(?:$| · )/);
      if (kind === 'read') {
        expect(divider).toBeNull();
      } else {
        expect(divider?.parentElement?.querySelector('[data-dot-read-id]')?.id).toBe('dot-message-m2');
        if (kind === 'digest') {
          expect(divider?.textContent).toMatch(/^Новое · 2 · /);
          expect(divider?.parentElement?.textContent).toContain('Доброе утро');
          expect(divider?.parentElement?.querySelector('.hx-dot__time')).toBeNull();
        }
      }
    } finally {
      height.mockRestore();
      geometry.mockRestore();
    }
  });

  it('leaves room to align a short unread tail with the top of the feed', async () => {
    mockFeed(feedMessages[1]);
    const height = vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(500);
    const client = vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(300);
    const geometry = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
      this: Element,
    ) {
      return { top: this.classList.contains('hx-dot__new') ? 400 : 0 } as DOMRect;
    });
    try {
      const { container } = render(<DotPage />);
      await screen.findByText('Новое · 1');
      expect(container.querySelector('.hx-dot__feed')?.scrollTop).toBe(400);
      expect(container.querySelector<HTMLElement>('.hx-dot__stream > div:last-child')?.style.height).toBe(
        '200px',
      );
    } finally {
      height.mockRestore();
      client.mockRestore();
      geometry.mockRestore();
    }
  });

  it('keeps the previous rows when the next unread window loads', async () => {
    const initial: dotApi.IDotState = {
      activeSlots: 0,
      maxSlots: 2,
      paused: false,
      messages: feedMessages.slice(0, 2),
      watchItems: [],
      windowStart: 'm1',
      unreadAfterWindow: 1,
    };
    vi.mocked(dotApi.fetchDotState)
      .mockResolvedValueOnce(initial)
      .mockResolvedValueOnce({
        ...initial,
        messages: feedMessages.slice(1),
        windowStart: 'm2',
        unreadAfterWindow: 0,
      });
    const { container } = render(<DotPage />);
    expect(await screen.findByText(/^Новое · 3/)).toBeTruthy();
    expect(screen.getByRole('button', { name: /Вниз · новых:/ })).toBeTruthy();
    fireEvent.scroll(container.querySelector('.hx-dot__feed')!);
    expect(await screen.findByText('Третье')).toBeTruthy();
    expect(screen.getByText('Ранее')).toBeTruthy();
    expect(screen.getAllByText('Второе')).toHaveLength(1);
    expect(dotApi.fetchDotState).toHaveBeenLastCalledWith({ from: 'm2' });
  });

  it('replaces an acted-on case card from the cached prefix with its live revision', async () => {
    const old = { ...feedMessages[0], watchItemId: 'case-1', caseVersion: 1 };
    const first = {
      activeSlots: 0,
      maxSlots: 2,
      paused: false,
      messages: [old, feedMessages[1]],
      watchItems: [],
      windowStart: old.id,
      unreadAfterWindow: 1,
    };
    vi.mocked(dotApi.fetchDotState)
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce({
        ...first,
        messages: [feedMessages[1], { ...feedMessages[2], watchItemId: old.watchItemId, caseVersion: 2 }],
        windowStart: 'm2',
        unreadAfterWindow: 0,
      });
    const { container } = render(<DotPage />);
    expect(await screen.findByText('Ранее')).toBeTruthy();
    fireEvent.scroll(container.querySelector('.hx-dot__feed')!);
    expect(await screen.findByText('Третье')).toBeTruthy();
    expect(screen.queryByText('Ранее')).toBeNull();
  });

  it('marks only intersecting rows and debounces the latest cursor', async () => {
    mockFeed(feedMessages[0]);
    let callback: IntersectionObserverCallback;
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        constructor(fn: IntersectionObserverCallback) {
          callback = fn;
        }
        observe() {}
        disconnect() {}
      },
    );
    const { container } = render(<DotPage />);
    await screen.findByText('Третье');
    expect(dotApi.markDotRead).not.toHaveBeenCalled();
    vi.useFakeTimers();
    const [first, second, third] = container.querySelectorAll('[data-dot-read-id]');
    const intersect = (target: Element, isIntersecting: boolean) => {
      callback([{ target, isIntersecting } as IntersectionObserverEntry], {} as IntersectionObserver);
    };
    act(() => {
      intersect(first, true);
      intersect(third, false);
      vi.advanceTimersByTime(600);
    });
    expect(dotApi.markDotRead).not.toHaveBeenCalled();
    act(() => {
      intersect(second, true);
      vi.advanceTimersByTime(300);
      intersect(third, true);
      vi.advanceTimersByTime(449);
    });
    expect(dotApi.markDotRead).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(dotApi.markDotRead).toHaveBeenCalledExactlyOnceWith('m3', 300);
  });

  it('renders Dot messages, sends a reply, starts a work action in a thread, and pauses via right pane', async () => {
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      messages: [
        {
          id: 'dm_1',
          userId: 'u1',
          role: 'dot',
          replyTo: 'older-user-message',
          body: 'Починил гонку в TestStoreSync, тесты зелёные.',
          stepNote: 'Проверил origin/main и прогнал тесты (3 мин)',
          sourceKind: 'own',
          createdAt: Date.UTC(2026, 11, 3, 17, 54),
          actions: [
            { id: 'merge', label: 'Влить !1184', primary: true, kind: 'merge', doneText: 'MR !1184 влит' },
          ],
        },
      ],
      watchItems: [
        {
          id: 'dw_1',
          kind: 'reminder',
          title: 'Теннис с Андреем',
          sourceKind: 'own',
          status: 'active',
          updatedAt: Date.UTC(2026, 11, 3, 17, 0),
        },
      ],
    });
    vi.mocked(dotApi.sendDotMessage).mockResolvedValue({
      runId: 'dr_1',
      message: {
        id: 'dm_2',
        userId: 'u1',
        role: 'user',
        body: 'Спасибо, вливай',
        sourceKind: 'own',
        createdAt: Date.UTC(2026, 11, 3, 17, 55),
      },
    });
    vi.mocked(dotApi.openDotThreadConversation).mockReturnValue(new Promise(() => {}));
    vi.mocked(dotApi.setDotPaused).mockResolvedValue({ paused: true });

    render(<DotPage />);

    expect(await screen.findByText('Починил гонку в TestStoreSync, тесты зелёные.')).toBeTruthy();

    const message = screen.getByText('Починил гонку в TestStoreSync, тесты зелёные.');
    fireEvent.click(message);
    expect(screen.queryByLabelText('Действия с сообщением')).toBeNull();
    const input = screen.getByPlaceholderText('Написать Метису…');
    const focus = vi.spyOn(input, 'focus');
    fireEvent.contextMenu(message);
    fireEvent.click(screen.getByLabelText('Действия с сообщением').querySelector('button')!);
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    focus.mockRestore();
    // Send user reply
    fireEvent.change(input, { target: { value: 'Спасибо, вливай' } });
    fireEvent.click(screen.getByLabelText('Отправить'));
    expect(await screen.findByText('Спасибо, вливай')).toBeTruthy();
    expect(dotApi.sendDotMessage).toHaveBeenCalledWith('Спасибо, вливай', 'dm_1');

    // Click inline action
    fireEvent.click(screen.getByRole('button', { name: 'Влить !1184' }));
    expect(await screen.findByRole('dialog', { name: 'Тред' })).toBeTruthy();
    expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('dm_1', undefined);
    expect(dotApi.runDotAction).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Назад к Метису' }));

    // Open Metis settings and toggle pause
    fireEvent.click(screen.getByLabelText('Настройки Метиса'));
    expect(await screen.findByRole('heading', { name: 'Настройки Метиса' })).toBeTruthy();
    expect(await screen.findByText('Теннис с Андреем')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Поставить Метис на паузу' }));
    await waitFor(() => expect(dotApi.setDotPaused).toHaveBeenCalledWith(true));
  });

  it('sends the visible draft from the feed without opening a thread', async () => {
    const message = {
      id: 'draft',
      role: 'dot',
      userId: 'owner',
      sourceKind: 'own',
      body: 'Черновик готов.',
      createdAt: Date.now(),
      result: { kind: 'message', recipient: 'Алекс', text: 'Предыдущий вариант' },
      attachment: { kind: 'draft', title: 'Алекс', preview: 'Подтверждённый текст' },
      actions: [{ id: 'send_tg', kind: 'send_tg', label: 'Отправить', primary: true }],
    } as const;
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      watchItems: [],
      messages: [{ ...message, actions: [...message.actions] }],
    });
    vi.mocked(dotApi.runDotAction).mockResolvedValue({
      message: {
        ...message,
        actions: [{ ...message.actions[0], done: true, doneText: 'Отправлено' }],
      },
    });
    render(<DotPage />);
    expect(
      ((await screen.findByRole('textbox', { name: 'Текст черновика' })) as HTMLTextAreaElement).value,
    ).toBe('Подтверждённый текст');
    expect(screen.queryByText('Предыдущий вариант')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Отправить — Алекс' }));
    expect(await screen.findByText('Отправил в Telegram · Алекс')).toBeTruthy();
    expect(dotApi.runDotAction).toHaveBeenCalledExactlyOnceWith('draft', 'send_tg', undefined);
    expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
  });

  it('edits drafts in the feed, resets changes and sends the current text', async () => {
    const message: dotApi.IDotMessage = {
      id: 'editor-draft',
      userId: 'owner',
      role: 'dot',
      sourceKind: 'own',
      replyTo: 'older-question',
      body: 'Черновик готов.',
      createdAt: Date.now(),
      result: { kind: 'message', recipient: 'Алекс', text: 'Первый текст.' },
      attachment: { kind: 'draft', title: 'Алекс', preview: 'Первый текст.' },
      actions: [
        { id: 'send', kind: 'send_tg', label: 'Отправить' },
        { id: 'edit', kind: 'edit', label: 'Изменить' },
      ],
    };
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      watchItems: [],
      messages: [message],
    });
    vi.mocked(dotApi.openDotThreadConversation).mockReturnValue(new Promise(() => {}));
    vi.mocked(dotApi.runDotAction).mockResolvedValue({
      message: {
        ...message,
        result: { ...message.result!, text: 'Моя финальная версия.' },
        attachment: { ...message.attachment!, preview: 'Моя финальная версия.' },
        actions: [{ id: 'send', kind: 'send_tg', label: 'Отправить', done: true }],
      },
    });
    render(<DotPage />);
    const field = (await screen.findByRole('textbox', { name: 'Текст черновика' })) as HTMLTextAreaElement;
    expect(field.value).toBe('Первый текст.');
    expect(screen.queryByRole('button', { name: 'Изменить' })).toBeNull();

    fireEvent.pointerDown(field);
    fireEvent.click(field);
    fireEvent.contextMenu(field);
    expect(screen.queryByLabelText('Действия с сообщением')).toBeNull();
    expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

    const writeText = vi.fn(async (_text: string) => {});
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    fireEvent.change(field, { target: { value: 'Моя правка.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Копировать' }));
    expect(await screen.findByRole('button', { name: 'Скопировано' })).toBeTruthy();
    expect(writeText).toHaveBeenCalledExactlyOnceWith('Моя правка.');
    fireEvent.click(screen.getByRole('button', { name: 'вернуть' }));
    expect(field.value).toBe('Первый текст.');
    expect(screen.queryByRole('button', { name: 'вернуть' })).toBeNull();

    fireEvent.change(field, { target: { value: 'Моя финальная версия.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Ответить' }));
    expect(await screen.findByRole('dialog', { name: 'Тред' })).toBeTruthy();
    expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('editor-draft', undefined);
    fireEvent.click(screen.getByRole('button', { name: 'Назад к Метису' }));

    expect((screen.getByRole('textbox', { name: 'Текст черновика' }) as HTMLTextAreaElement).value).toBe(
      'Моя финальная версия.',
    );
    fireEvent.click(screen.getByRole('button', { name: 'Отправить — Алекс' }));
    expect(await screen.findByText('Моя финальная версия.')).toBeTruthy();
    expect(screen.getByRole('button', { name: /Копировать|Скопировано/ })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /Копировать|Скопировано/ }));
    expect(writeText).toHaveBeenLastCalledWith('Моя финальная версия.');
    expect(screen.queryByRole('textbox', { name: 'Текст черновика' })).toBeNull();
    expect(dotApi.runDotAction).toHaveBeenCalledExactlyOnceWith(
      'editor-draft',
      'send',
      undefined,
      'Моя финальная версия.',
    );
  });

  it('shows a process without a fabricated preview and renders paragraphs and bullets', async () => {
    await import('@/next/features/chat/markdown');
    const base = { role: 'dot', userId: 'owner', sourceKind: 'own', createdAt: Date.now() } as const;
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      watchItems: [],
      messages: [
        {
          ...base,
          id: 'process',
          body: 'Идёт сборка.',
          result: {
            kind: 'process',
            title: 'CI',
            process: {
              stages: [
                { label: 'Сборка', progress: 100, weight: 1 },
                { label: 'Тесты', progress: 46, weight: 4 },
              ],
              now: 'Без ошибок',
              etaAt: base.createdAt + 120_000,
              meta: [{ kind: 'machine', text: 'worker-1' }],
            },
          },
        },
        {
          ...base,
          id: 'text',
          body: 'Новости. Первый абзац.\n\nВторой абзац.\n\n- Первый пункт\n- Второй пункт',
        },
      ],
    });
    render(<DotPage />);
    expect(await screen.findByText('Превью недоступно, пришлю в конце')).toBeTruthy();
    expect(screen.getByText('Ещё ≈ 2 мин')).toBeTruthy();
    expect(screen.getByTitle('Тесты').closest('li')?.style.flexGrow).toBe('4');
    expect(screen.getByRole('button', { name: 'Остановить' })).toBeTruthy();
    expect((await screen.findByText('Первый пункт')).closest('li')).toBeTruthy();
    expect(screen.getByText('Второй абзац.').tagName).toBe('P');
  });

  it('tracks multiple source choices and sends a custom item to Metis as a row of its own', async () => {
    const message: dotApi.IDotMessage = {
      id: 'scout',
      role: 'dot',
      userId: 'owner',
      sourceKind: 'external',
      body: 'Слежу за новым.',
      createdAt: Date.now(),
      result: {
        kind: 'watch',
        ask: [
          {
            name: 'Лейкхаус',
            question: 'За чем следить?',
            options: ['Продажи', 'Новые клиенты', 'Ни за чем'],
            selections: [],
          },
        ],
      },
    };
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      watchItems: [],
      messages: [message],
    });
    vi.mocked(dotApi.updateDotWatchChoice).mockImplementation(async (_id, choice) => {
      const current = message.result!.ask![0];
      const prior = current.selections?.find((item) => item.label === choice.label);
      const next = {
        id: choice.label,
        label: choice.label,
        custom: prior?.custom ?? choice.custom,
        enabled: choice.enabled,
        removed: choice.remove,
      };
      current.selections = [
        ...(current.selections ?? []).filter((item) => item.label !== choice.label),
        next,
      ];
      return { message: { ...message } };
    });
    const checkbox = (name: string | RegExp) => screen.getByRole('checkbox', { name }) as HTMLInputElement;
    render(<DotPage />);
    const sales = (await screen.findByRole('checkbox', { name: 'Продажи' })) as HTMLInputElement;
    expect(screen.queryByText('Ни за чем')).toBeNull();
    fireEvent.click(sales);
    await waitFor(() => expect(sales.disabled).toBe(false));
    fireEvent.click(checkbox('Новые клиенты'));
    await waitFor(() => expect(checkbox('Новые клиенты').disabled).toBe(false));
    expect(sales.checked).toBe(true);
    expect(checkbox('Новые клиенты').checked).toBe(true);

    fireEvent.click(sales);
    await waitFor(() => expect(sales.disabled).toBe(false));
    expect(sales.checked).toBe(false);
    expect(checkbox('Новые клиенты').checked).toBe(true);

    const field = screen.getByPlaceholderText('Добавить своё…');
    fireEvent.change(field, { target: { value: 'Баланс за неделю' } });
    // Shift+Enter is a line break: nothing is sent.
    fireEvent.keyDown(field, { key: 'Enter', shiftKey: true });
    expect(dotApi.updateDotWatchChoice).toHaveBeenCalledTimes(3);
    // A long text stays one item, in a row of its own that wraps, not a checkbox row.
    fireEvent.keyDown(field, { key: 'Enter' });
    await waitFor(() => expect(screen.getByText('Баланс за неделю')).toBeTruthy());
    await waitFor(() => expect((field as HTMLTextAreaElement).value).toBe(''));
    expect(screen.queryByRole('checkbox', { name: /Баланс за неделю/ })).toBeNull();
    expect(screen.getByText('Своё')).toBeTruthy();
    expect(dotApi.updateDotWatchChoice).toHaveBeenCalledWith('scout', {
      question: 0,
      label: 'Баланс за неделю',
      enabled: true,
      custom: true,
    });
    fireEvent.click(screen.getByRole('button', { name: 'Убрать: Баланс за неделю' }));
    await waitFor(() => expect(screen.queryByText('Баланс за неделю')).toBeNull());
    expect(dotApi.updateDotWatchChoice).toHaveBeenLastCalledWith('scout', {
      question: 0,
      label: 'Баланс за неделю',
      enabled: false,
      remove: true,
    });
  });

  it('holds wheel swipes until a release signal or sustained inertia', async () => {
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      watchItems: [],
      messages: [
        {
          id: 'morning',
          userId: 'owner',
          role: 'dot',
          sourceKind: 'own',
          body: 'Доброе утро',
          createdAt: Date.now(),
          result: { kind: 'digest', topics: [{ title: 'Поездка', lines: ['Появились билеты'] }] },
        },
      ],
    });
    vi.mocked(dotApi.openDotThreadConversation).mockReturnValue(new Promise(() => {}));

    render(<DotPage />);
    const section = await screen.findByRole('region', { name: 'Поездка' });
    const wheel = (deltaX: number, deltaY: number, stamp: number, target: HTMLElement = section) => {
      const event = createEvent.wheel(target, { deltaX, deltaY });
      Object.defineProperty(event, 'timeStamp', { value: stamp });
      fireEvent(target, event);
      return event.defaultPrevented;
    };

    const move = (stamp: number) => {
      const event = new Event('pointermove');
      Object.defineProperty(event, 'timeStamp', { value: stamp });
      fireEvent(window, event);
    };

    vi.useFakeTimers();
    try {
      expect(wheel(15, 80, 1000)).toBe(false);
      wheel(220, 0, 1300);
      wheel(220, 100, 1400);
      move(1600);
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      wheel(120, 0, 1650);
      move(1800);
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      expect(wheel(220, 0, 1950)).toBe(true);
      act(() => vi.advanceTimersToNextFrame());
      expect(
        document.querySelector('.hx-dot__swipe-icon[data-visible="true"][data-ready="true"]'),
      ).toBeTruthy();
      move(2070);
      await act(() => vi.advanceTimersByTimeAsync(600));
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      expect(
        document.querySelector('.hx-dot__swipe-icon[data-visible="true"][data-ready="true"]'),
      ).toBeTruthy();
      move(2550);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: 'Назад к Метису' }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      wheel(340, 0, 4000);
      [50, 50, 45, 45].forEach((dx, i) => wheel(dx, 0, 4040 + i * 40));
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      wheel(40, 0, 4200);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: 'Назад к Метису' }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      wheel(220, 0, 4500);
      move(4700);
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      wheel(220, 0, 5200);
      await act(() => vi.advanceTimersByTimeAsync(1099));
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      await act(() => vi.advanceTimersByTimeAsync(1));
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: 'Назад к Метису' }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      wheel(120, 0, 7000);
      await act(() => vi.advanceTimersByTimeAsync(2000));
      expect(
        document.querySelector('.hx-dot__swipe-icon[data-visible="true"][data-ready="false"]'),
      ).toBeTruthy();
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      wheel(3, 60, 9000);
      expect(document.querySelector('.hx-dot__swipe-icon[data-visible="true"]')).toBeNull();
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      expect(wheel(220, 0, 9500)).toBe(true);
      expect(wheel(3, 60, 9550)).toBe(true);
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      move(9680);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: 'Назад к Метису' }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      const header = screen.getByText('Доброе утро', { exact: true });
      wheel(160, 0, 14000, header);
      act(() => vi.advanceTimersToNextFrame());
      expect(document.querySelector('#dot-message-morning[data-swipe-live="true"]')).toBeTruthy();
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      wheel(8, 0, 14020, header);
      move(14150);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', undefined);
    } finally {
      vi.useRealTimers();
    }
  });

  it('marks a card from its menu and withdraws the mark (HRN-2053)', async () => {
    const card: dotApi.IDotMessage = {
      id: 'c1',
      userId: 'u1',
      role: 'dot',
      body: 'Скидка в чате соседей',
      actions: [{ id: 'not_mine', label: 'Не моё', kind: 'not_mine' }],
      sourceKind: 'external',
      createdAt: 100,
    };
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      watchItems: [],
      messages: [{ ...card }],
    });
    vi.mocked(dotApi.markDotMessage).mockResolvedValueOnce({ message: { ...card, feedback: 'known' } });
    render(<DotPage />);
    await screen.findByText('Скидка в чате соседей');
    expect(screen.queryByRole('button', { name: 'Не моё' })).toBeNull();
    fireEvent.contextMenu(await screen.findByText('Скидка в чате соседей'));
    fireEvent.click(await screen.findByRole('button', { name: 'Уже знаю' }));
    await waitFor(() => expect(dotApi.markDotMessage).toHaveBeenCalledExactlyOnceWith('c1', 'known'));
    vi.mocked(dotApi.markDotMessage).mockResolvedValueOnce({ message: { ...card } });
    fireEvent.contextMenu(screen.getByText('Скидка в чате соседей'));
    const marked = await screen.findByRole('button', { name: '✓ Уже знаю' });
    expect(marked.getAttribute('aria-pressed')).toBe('true');
    fireEvent.click(marked);
    await waitFor(() => expect(dotApi.markDotMessage).toHaveBeenLastCalledWith('c1', null));
  });

  it('edits and sends a daily digest point draft inline without duplicating bottom actions (HRN-2066)', async () => {
    const digestMsg: dotApi.IDotMessage = {
      id: 'dg1',
      userId: 'u1',
      role: 'dot',
      body: 'Доброе утро. Вот что важно на сегодня.',
      sourceKind: 'external',
      createdAt: 1765173840000,
      result: {
        kind: 'daily_digest',
        sections: [
          {
            title: 'Кому ответить',
            points: [
              {
                label: 'Тимофей ждёт ответ по статистике.',
                text: 'Процент 84% считается от 189 оплаченных гостей.',
                area: 'work',
                source: 'Организатор Тимофей',
                url: 'https://t.me/c/123/45',
                at: '2026-12-08T02:38:00+03:00',
                action: 'Открыть вопрос Тимофея',
                draft: {
                  recipient: 'Организатор Тимофей',
                  text: 'Привет! 84% считается от оплаченных гостей.',
                  chatId: '-100123456',
                  actionId: 'digest_send_0',
                },
              },
            ],
          },
        ],
      },
      actions: [
        {
          id: 'digest_send_0',
          kind: 'send_tg',
          label: 'Отправить в Telegram',
          primary: true,
          doneText: 'Отправлено в Telegram',
          payload: '-100123456',
        },
      ],
    };
    vi.mocked(dotApi.fetchDotState).mockResolvedValue({
      paused: false,
      activeSlots: 0,
      maxSlots: 2,
      watchItems: [],
      messages: [digestMsg],
    });
    vi.mocked(dotApi.runDotAction).mockResolvedValueOnce({
      message: {
        ...digestMsg,
        result: {
          ...digestMsg.result!,
          sections: [
            {
              ...digestMsg.result!.sections![0],
              points: [
                {
                  ...digestMsg.result!.sections![0].points[0],
                  draft: {
                    ...digestMsg.result!.sections![0].points[0].draft!,
                    text: 'Тимофей, привет! 84% от 189 оплаченных.',
                  },
                },
              ],
            },
          ],
        },
        actions: [{ ...digestMsg.actions![0], done: true }],
      },
    });
    render(<DotPage />);
    const textarea = (await screen.findByLabelText('Черновик — Организатор Тимофей')) as HTMLTextAreaElement;
    expect(textarea.value).toBe('Привет! 84% считается от оплаченных гостей.');
    // Bottom .hx-dot__draft-actions must not duplicate digest_send_0.
    expect(screen.getAllByRole('button', { name: 'Отправить — Организатор Тимофей' })).toHaveLength(1);
    fireEvent.change(textarea, { target: { value: 'Тимофей, привет! 84% от 189 оплаченных.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Отправить — Организатор Тимофей' }));
    await waitFor(() =>
      expect(dotApi.runDotAction).toHaveBeenCalledExactlyOnceWith(
        'dg1',
        'digest_send_0',
        'Отправлено в Telegram',
        'Тимофей, привет! 84% от 189 оплаченных.',
      ),
    );
    expect(await screen.findByText('Отправил в Telegram · Организатор Тимофей')).toBeTruthy();
  });

  describe('HRN-2040 and the states of the feed', () => {
    const state = (over: Partial<dotApi.IDotState> = {}): dotApi.IDotState => ({
      activeSlots: 0,
      maxSlots: 2,
      paused: false,
      messages: feedMessages,
      watchItems: [],
      readThrough: feedMessages[2],
      ...over,
    });

    it.each([
      [state({ watched: 3 }), 'Слежу за 3 источниками'],
      [state({ watched: 1 }), 'Слежу за 1 источником'],
      [state({ watched: 0 }), 'Источники не подключены'],
      [
        state({ sources: [{ id: 's', name: 'CRM', label: 'Сделки', enabled: true, broken: false }] }),
        'Слежу за 1 источником',
      ],
    ])('counts the sources the hub hears from: %#', async (next, text) => {
      vi.mocked(dotApi.fetchDotState).mockResolvedValue(next);
      render(<DotPage />);
      expect(await screen.findByText(text)).toBeTruthy();
    });

    it('says «quiet today» only of a day without events', async () => {
      vi.mocked(dotApi.fetchDotState).mockResolvedValue(state());
      const { unmount } = render(<DotPage />);
      expect(await screen.findByText('Сегодня тихо')).toBeTruthy();
      unmount();
      // The newer part of the feed is not loaded: nothing is known about today.
      vi.mocked(dotApi.fetchDotState).mockResolvedValue(state({ unreadAfterWindow: 4 }));
      const second = render(<DotPage />);
      await screen.findByText('Третье');
      expect(screen.queryByText('Сегодня тихо')).toBeNull();
      second.unmount();
      vi.mocked(dotApi.fetchDotState).mockResolvedValue(state());
      vi.mocked(dotApi.fetchDotRail).mockResolvedValueOnce({
        date: '2026-12-07',
        tz: 'Europe/Moscow',
        isToday: true,
        alerts: [],
        today: [{ id: 'e1', kind: 'ev', title: 'Созвон', sub: '' }],
        focus: { items: [] },
      } as unknown as dotApi.IDotRail);
      render(<DotPage />);
      await screen.findByText('Созвон');
      expect(screen.queryByText('Сегодня тихо')).toBeNull();
    });

    it('shows the step of a card once, as a button that opens the source, and its area', async () => {
      const opened = vi.fn();
      vi.stubGlobal('open', opened);
      const step = 'Оплати сервер до 16 декабря';
      vi.mocked(dotApi.fetchDotState).mockResolvedValue(
        state({
          messages: [
            {
              ...feedMessages[0],
              area: 'work',
              body: `Хостинг выставил счёт.\n\n${step}\n\n_Откуда: Почта · 16:06_`,
              actions: [
                { id: 'next_step', kind: 'next_step', label: step, payload: 'https://pay.example.com/1' },
              ],
            },
            { ...feedMessages[1], area: 'life', body: 'Билеты куплены.' },
          ],
        }),
      );
      render(<DotPage />);
      const button = await screen.findByRole('button', { name: step });
      expect(screen.getAllByText(step)).toHaveLength(1);
      expect(screen.getByText(/Откуда: Почта/)).toBeTruthy();
      expect(screen.getByText('Работа')).toBeTruthy();
      expect(screen.getByText('Жизнь')).toBeTruthy();
      fireEvent.click(button);
      expect(opened).toHaveBeenCalledWith('https://pay.example.com/1', '_blank', 'noopener,noreferrer');
    });

    it('offers to try again when the feed did not load', async () => {
      vi.mocked(dotApi.fetchDotState).mockRejectedValueOnce(new Error('502')).mockResolvedValue(state());
      render(<DotPage />);
      expect(await screen.findByText(/Не удалось загрузить Метис/)).toBeTruthy();
      expect(screen.queryByText('Пока тихо')).toBeNull();
      fireEvent.click(screen.getByRole('button', { name: 'Повторить' }));
      expect(await screen.findByText('Третье')).toBeTruthy();
      expect(screen.queryByText(/Не удалось загрузить Метис/)).toBeNull();
    });

    it('says that the feed is old when the hub does not answer, and heals by itself', async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      vi.mocked(dotApi.fetchDotState)
        .mockResolvedValueOnce(state({ watched: 2 }))
        .mockRejectedValue(new Error());
      render(<DotPage />);
      await screen.findByText('Слежу за 2 источниками');
      await act(() => vi.advanceTimersByTimeAsync(20_000));
      expect(screen.queryByText(/Нет связи/)).toBeNull();
      await act(() => vi.advanceTimersByTimeAsync(20_000));
      expect(screen.getByText('Нет связи, показываю последнее')).toBeTruthy();
      expect(screen.getByText('Третье')).toBeTruthy();
      vi.mocked(dotApi.fetchDotState).mockResolvedValue(state({ watched: 2 }));
      await act(() => vi.advanceTimersByTimeAsync(20_000));
      expect(screen.getByText('Слежу за 2 источниками')).toBeTruthy();
    });

    it('keeps the text and says so when a message was not sent', async () => {
      vi.mocked(dotApi.fetchDotState).mockResolvedValue(state());
      vi.mocked(dotApi.sendDotMessage).mockRejectedValue(new Error('offline'));
      render(<DotPage />);
      const field = await screen.findByPlaceholderText('Написать Метису…');
      fireEvent.change(field, { target: { value: 'Что с оплатой?' } });
      fireEvent.click(screen.getByRole('button', { name: 'Отправить' }));
      expect(await screen.findByText(/Не удалось отправить сообщение/)).toBeTruthy();
      expect((field as HTMLTextAreaElement).value).toBe('Что с оплатой?');
    });
  });
});
