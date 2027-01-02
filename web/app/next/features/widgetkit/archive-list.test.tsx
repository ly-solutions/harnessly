// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { setScheduler } from '@/next/core/store';
import { markChats } from '@/next/features/sidebar/inbox-state';
import { pinLocale } from '@/next/i18n';
import type { Conversation, MachineId } from '@/next/protocol/v2';
import { conversationsStore, convsLoadedStore } from '@/next/stores/conversations';
import { WidgetTree, type TWidgetNode } from './widget-tree';

const AT = '2027-01-02T09:30:00Z';
const READ = Date.parse(AT);
const put = (id: string, over: Partial<Conversation> = {}) =>
  conversationsStore.set(
    id as Conversation['id'],
    {
      id,
      title: `Chat ${id}`,
      pinned: false,
      lastActivityAt: READ - 5000,
      lastPromptAt: READ - 9000,
      ...over,
    } as unknown as Conversation,
  );
const marks = () => new Map(JSON.parse(localStorage.getItem('hx-inbox') ?? '[]') as [string, number][]);
const node = (...ids: string[]): TWidgetNode => ({
  type: 'card',
  children: [
    { type: 'archive', props: { at: AT, items: ids.map((chat) => ({ chat, note: `Done ${chat}` })) } },
  ],
});
const box = (id: string) => screen.getByRole('checkbox', { name: new RegExp(`Chat ${id}`) });

beforeEach(() => {
  pinLocale('en');
  setScheduler('sync');
  convsLoadedStore.set('m1' as MachineId, true);
});
afterEach(() => {
  cleanup();
  markChats(new Map([...marks().keys()].map((id) => [id, 0])));
  for (const id of [...conversationsStore.keys()]) conversationsStore.delete(id);
  convsLoadedStore.delete('m1' as MachineId);
  setScheduler('frame');
});

describe('the archive card', () => {
  it('puts away the ticked chats with one press and brings back just those', () => {
    for (const id of ['tab-a', 'tab-b', 'tab-c', 'tab-old']) put(id);
    markChats(new Map([['tab-old', -READ]])); // the person had archived this one before
    render(<WidgetTree node={node('tab-a', 'tab-b', 'tab-c', 'tab-old')} />);
    fireEvent.click(box('tab-b'));
    fireEvent.click(screen.getByRole('button', { name: 'Archive 2 chats' }));
    expect(marks()).toEqual(
      new Map([
        ['tab-old', -READ],
        ['tab-a', -(READ - 5000)],
        ['tab-c', -(READ - 5000)],
      ]),
    );
    expect(screen.getByRole('status').textContent).toContain('3 chats archived');
    expect(box('tab-b')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Restore' }));
    expect([...marks().keys()]).toEqual(['tab-old']);
  });

  it('does not tick a pinned chat or one written in since the agent read it', () => {
    put('tab-a');
    put('tab-pin', { pinned: true });
    put('tab-new', { lastActivityAt: READ + 1 });
    render(<WidgetTree node={node('tab-pin', 'tab-new', 'tab-a')} />);
    expect(box('tab-a').getAttribute('aria-checked')).toBe('true');
    expect(box('tab-pin').getAttribute('aria-checked')).toBe('false');
    expect(box('tab-new').textContent).toContain('New messages');
    act(() => put('tab-a', { lastActivityAt: READ + 2 }));
    expect(box('tab-a').getAttribute('aria-checked')).toBe('false');
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Archive' }).disabled).toBe(true);
  });

  it('leaves out what is not in the list or went to the archive by itself', () => {
    put('tab-a');
    put('tab-gone', { historyGone: true });
    render(<WidgetTree node={node('tab-a', 'tab-gone', 'tab-nowhere')} />);
    expect(screen.getAllByRole('checkbox')).toHaveLength(1);
    expect(screen.getByText('1 more chat is not in your list')).toBeTruthy();
  });

  it('folds a long list and changes nothing in a read-only card', () => {
    const ids = Array.from({ length: 12 }, (_, i) => `tab-x${i}`);
    for (const id of ids) put(id);
    render(<WidgetTree readOnly node={node(...ids)} />);
    expect(screen.getAllByRole('checkbox')).toHaveLength(5);
    fireEvent.click(screen.getByRole('button', { name: 'Show all 12 chats' }));
    expect(screen.getAllByRole('checkbox')).toHaveLength(12);
    fireEvent.click(screen.getByRole('button', { name: 'Archive 12 chats' }));
    expect(marks().size).toBe(0);
  });
});
