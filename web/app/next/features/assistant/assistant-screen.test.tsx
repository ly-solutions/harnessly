// @vitest-environment jsdom
// the feed (an event folded, opened on a click, its chip leads to the chat), the bar of the chats (states,
// focus, actions) and the pinned row of the sidebar.
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import Feed from '@/next/features/assistant/assistant-feed';
import ChatsBar from '@/next/features/assistant/assistant-chats';
import AssistantComposer from '@/next/features/assistant/assistant-composer';
import { chatStateOf } from '@/next/features/assistant/chat-state';
import { AssistantRow } from '@/next/features/sidebar/sidebar';
import {
  resetAssistantStore,
  setAssistantLive,
  setAssistantTextHandler,
} from '@/next/features/assistant/store';
import { conversationsStore } from '@/next/stores/conversations';
import type { Conversation, ConvId } from '@/next/protocol/v2';
import { ROUTE } from '@/next/routes/routes';

const goTo = vi.hoisted(() => vi.fn());
vi.mock('@/next/routes/routes', async (orig) => ({
  ...(await orig<typeof import('@/next/routes/routes')>()),
  goTo,
}));

afterEach(() => {
  cleanup();
  resetAssistantStore();
});

const lines = [
  { id: '1', at: 1, role: 'user' as const, text: 'Сделай лендинг' },
  { id: '2', at: 2, role: 'assistant' as const, text: 'Завожу чат' },
  {
    id: '3',
    at: 3,
    role: 'event' as const,
    kind: 'sent' as const,
    text: 'Отправлено в чат',
    chat: 'c1' as ConvId,
    detail: 'ПОЛНЫЙ ПРОМПТ',
  },
];

describe('feed', () => {
  const draw = (onOpenChat = vi.fn()) =>
    render(
      <Feed
        lines={lines}
        live={{ role: 'user', text: 'говорю…' }}
        titles={{ c1: 'Лендинг' }}
        complete
        onOpenChat={onOpenChat}
        onNeedOlder={() => undefined}
      />,
    );

  it('puts people on the right, the assistant on the left, and shows the live line', () => {
    draw();
    expect(screen.getByText('Сделай лендинг').closest('.hx-asst-msg')?.getAttribute('data-role')).toBe(
      'user',
    );
    expect(screen.getByText('Завожу чат').closest('.hx-asst-msg')?.getAttribute('data-role')).toBe(
      'assistant',
    );
    expect(screen.getByText('говорю…').closest('.hx-asst-msg')?.getAttribute('data-live')).toBe('true');
  });

  it('keeps an event folded and opens its detail on a click', () => {
    draw();
    expect(screen.queryByText('ПОЛНЫЙ ПРОМПТ')).toBeNull();
    fireEvent.click(screen.getByText('Отправлено в чат'));
    expect(screen.getByText('ПОЛНЫЙ ПРОМПТ')).toBeTruthy();
    fireEvent.click(screen.getByText('Отправлено в чат'));
    expect(screen.queryByText('ПОЛНЫЙ ПРОМПТ')).toBeNull();
  });

  it('leads to the chat from the chip', () => {
    const open = vi.fn();
    draw(open);
    fireEvent.click(screen.getByText('Лендинг'));
    expect(open).toHaveBeenCalledWith('c1');
  });
});

const conv = (id: string, state: Conversation['state'], title = id) =>
  conversationsStore.set(id as ConvId, { id, title, state, lastTurn: null } as unknown as Conversation);

describe('chat state', () => {
  it('maps the agent state', () => {
    const s = (k: string) => chatStateOf({ state: { k } as Conversation['state'], lastTurn: null });
    expect(s('working')).toBe('working');
    expect(s('waiting-question')).toBe('asks');
    expect(s('waiting-permission')).toBe('permission');
    expect(s('ready')).toBe('ready');
    expect(s('launch-failed')).toBe('failed');
    expect(s('stopped')).toBe('stopped');
  });
});

describe('bar of the chats', () => {
  const handlers = () => ({
    onOpen: vi.fn(),
    onFocus: vi.fn(),
    onStop: vi.fn(),
    onLetGo: vi.fn(),
    onNew: vi.fn(),
  });

  it('shows the state, marks the focus and runs the actions', () => {
    conv('c1', { k: 'working', since: 1, turnId: null, compacting: false });
    conv('c2', { k: 'waiting-question', since: 1, questionId: 'q' }, 'Второй');
    const h = handlers();
    render(
      <ChatsBar
        chats={[
          { conv: 'c1' as ConvId, title: 'c1', since: 1 },
          { conv: 'c2' as ConvId, title: 'c2', since: 1 },
        ]}
        focus={'c1' as ConvId}
        busy={false}
        {...h}
      />,
    );
    expect(screen.getByText('working')).toBeTruthy();
    expect(screen.getByText('waiting for an answer')).toBeTruthy();
    expect(screen.getAllByText('in focus')).toHaveLength(1);
    fireEvent.click(screen.getByLabelText('Stop: c1'));
    expect(h.onStop).toHaveBeenCalledWith('c1');
    expect(screen.queryByLabelText('Make current: c1')).toBeNull();
    fireEvent.click(screen.getByLabelText('Make current: Второй'));
    expect(h.onFocus).toHaveBeenCalledWith('c2');
    fireEvent.click(screen.getByLabelText('Stop managing: Второй'));
    expect(h.onLetGo).toHaveBeenCalledWith('c2');
    fireEvent.click(screen.getByText('Второй'));
    expect(h.onOpen).toHaveBeenCalledWith('c2');
    fireEvent.click(screen.getByRole('button', { name: 'New chat' }));
    expect(h.onNew).toHaveBeenCalled();
  });
});

describe('composer', () => {
  it('sends typed text to the registered handler and shows the voice slot', () => {
    const handler = vi.fn();
    setAssistantTextHandler(handler);
    render(<AssistantComposer voice={<button type="button">голос</button>} />);
    expect(screen.getByText('голос')).toBeTruthy();
    fireEvent.change(screen.getByLabelText('Message the assistant'), { target: { value: ' сделай ' } });
    fireEvent.click(screen.getByLabelText('Send'));
    expect(handler).toHaveBeenCalledWith('сделай');
  });
});

describe('sidebar row', () => {
  it('is current on the assistant screen, shows a dot during a call and opens the screen', () => {
    const open = vi.fn();
    const view = render(<AssistantRow current onOpen={open} />);
    const btn = screen.getByText('Assistant').closest('button') as HTMLElement;
    expect(btn.getAttribute('aria-current')).toBe('page');
    expect(view.container.querySelector('.hx-nav__dot')).toBeNull();
    fireEvent.click(btn);
    expect(open).toHaveBeenCalled();
    cleanup();
    setAssistantLive(true);
    const live = render(<AssistantRow current={false} onOpen={open} />);
    expect(live.container.querySelector('.hx-nav__dot')).not.toBeNull();
  });
});

it('the route constant exists', () => expect(ROUTE.assistant).toBe('assistant'));
