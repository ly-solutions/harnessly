// @vitest-environment jsdom
import { act, cleanup, createEvent, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import DotPage from '@/next/features/dot/dot-page';
import * as dotApi from '@/next/features/dot/api';

afterEach(cleanup);

vi.mock('@/next/features/dot/api', () => ({
  fetchDotState: vi.fn(),
  openDotThreadConversation: vi.fn(),
  sendDotMessage: vi.fn(),
  runDotAction: vi.fn(),
  setDotPaused: vi.fn(),
  createDotWatchItem: vi.fn(),
  deleteDotWatchItem: vi.fn(),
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
    fireEvent.contextMenu(message);
    fireEvent.click(screen.getByLabelText('Действия с сообщением').querySelector('button')!);
    // Send user reply
    const input = screen.getByPlaceholderText('Написать Метису…');
    fireEvent.change(input, { target: { value: 'Спасибо, вливай' } });
    fireEvent.click(screen.getByLabelText('Отправить'));
    expect(await screen.findByText('Спасибо, вливай')).toBeTruthy();
    expect(dotApi.sendDotMessage).toHaveBeenCalledWith('Спасибо, вливай', 'dm_1');

    // Click inline action
    fireEvent.click(screen.getByRole('button', { name: 'Влить !1184' }));
    expect(await screen.findByRole('dialog', { name: 'Тред' })).toBeTruthy();
    expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('dm_1', undefined);
    expect(dotApi.runDotAction).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: /^Закрыть тред$/ }));

    // Open Watch right pane and toggle pause
    fireEvent.click(screen.getByLabelText('На контроле'));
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
    expect(await screen.findByText('Подтверждённый текст')).toBeTruthy();
    expect(screen.queryByText('Предыдущий вариант')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Отправить — Алекс' }));
    expect(await screen.findByText('Отправил в Telegram · Алекс')).toBeTruthy();
    expect(dotApi.runDotAction).toHaveBeenCalledExactlyOnceWith('draft', 'send_tg', undefined);
    expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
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
    };

    const move = (stamp: number) => {
      const event = new Event('pointermove');
      Object.defineProperty(event, 'timeStamp', { value: stamp });
      fireEvent(window, event);
    };

    vi.useFakeTimers();
    try {
      wheel(15, 80, 1000);
      wheel(220, 0, 1300);
      wheel(220, 100, 1400);
      move(1600);
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      wheel(120, 0, 1650);
      move(1800);
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      wheel(220, 0, 1950);
      expect(document.querySelector('.hx-dot__swipe-icon[data-ready="true"]')).toBeTruthy();
      move(2070);
      await act(() => vi.advanceTimersByTimeAsync(600));
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      expect(document.querySelector('.hx-dot__swipe-icon[data-ready="true"]')).toBeTruthy();
      move(2550);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: /^Закрыть тред$/ }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      wheel(340, 0, 4000);
      [50, 50, 45, 45].forEach((dx, i) => wheel(dx, 0, 4040 + i * 40));
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      wheel(40, 0, 4200);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: /^Закрыть тред$/ }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      wheel(220, 0, 4500);
      move(4700);
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      wheel(220, 0, 5200);
      await act(() => vi.advanceTimersByTimeAsync(1099));
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      await act(() => vi.advanceTimersByTimeAsync(1));
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: /^Закрыть тред$/ }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      wheel(120, 0, 7000);
      await act(() => vi.advanceTimersByTimeAsync(2000));
      expect(document.querySelector('.hx-dot__swipe-icon[data-ready="false"]')).toBeTruthy();
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      wheel(3, 60, 9000);
      expect(document.querySelector('.hx-dot__swipe-icon')).toBeNull();
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();

      wheel(220, 0, 9500);
      wheel(3, 60, 9550);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', 0);
      fireEvent.click(screen.getByRole('button', { name: /^Закрыть тред$/ }));
      vi.mocked(dotApi.openDotThreadConversation).mockClear();

      const header = screen.getByText('Доброе утро', { exact: true });
      wheel(160, 0, 14000, header);
      expect(document.querySelector('#dot-message-morning[data-swipe-whole="true"]')).toBeTruthy();
      expect(dotApi.openDotThreadConversation).not.toHaveBeenCalled();
      wheel(8, 0, 14020, header);
      move(14150);
      expect(dotApi.openDotThreadConversation).toHaveBeenCalledExactlyOnceWith('morning', undefined);
    } finally {
      vi.useRealTimers();
    }
  });
});
