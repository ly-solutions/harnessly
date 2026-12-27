import { describe, it, expect } from 'vitest';
import { partitionInbox, wakeTimes } from './inbox-state';
import type { ISidebarChat } from './types';

it('wakes a snoozed chat at the deadline and reopens an archive on new activity', () => {
  const chat = { id: 'a', lastPromptAt: 1, lastActivityAt: 10 } as ISidebarChat;
  const split = (value: number, now = 20) => partitionInbox([chat], new Map([['a', value]]), now);
  expect(split(21).later).toEqual([chat]);
  expect(split(21, 21).due.has('a')).toBe(true);
  expect(split(21, 21).active).toEqual([chat]);
  expect(split(-10).archived).toEqual([chat]);
  expect(split(-9).active).toEqual([chat]);
});
it('uses future local calendar times after 19:00 even on a Monday', () => {
  const now = new Date(2026, 11, 21, 20);
  const [hour, evening, morning, monday] = wakeTimes(now.getTime());
  expect(hour - now.getTime()).toBe(3600000);
  expect(new Date(evening)).toEqual(new Date(2026, 11, 22, 19));
  expect(new Date(morning)).toEqual(new Date(2026, 11, 22, 9));
  expect(new Date(monday)).toEqual(new Date(2026, 11, 28, 9));
});

describe('a chat that cannot go on', () => {
  const chat = (id: string, more: Partial<ISidebarChat> = {}) =>
    ({ id, status: 'none', createdAt: 1, lastPromptAt: 1, lastActivityAt: 10, ...more }) as ISidebarChat;
  const ids = (list: readonly ISidebarChat[] | undefined) => (list ?? []).map(({ id }) => id).join(' ');
  const split = (chats: ISidebarChat[], marks: [string, number][] = []) =>
    partitionInbox(chats, new Map(marks), 100);

  it('goes to the archive by itself, after what the person put there, the newest first', () => {
    const parts = split(
      [
        chat('alive'),
        chat('old', { gone: true, lastActivityAt: 5 }),
        chat('unread', { gone: true, status: 'done' }),
        chat('mine'),
      ],
      [['mine', -10]],
    );
    expect(ids(parts.active)).toBe('alive');
    expect(ids(parts.archived)).toBe('mine unread old');
  });

  it('stays where the person pinned it or put it off to', () => {
    const parts = split(
      [
        chat('pinned', { gone: true, pinned: true }),
        chat('put-off', { gone: true }),
        chat('due', { gone: true }),
      ],
      [
        ['put-off', 200],
        ['due', 50],
      ],
    );
    expect(ids(parts.active)).toBe('pinned due');
    expect(ids(parts.later)).toBe('put-off');
    expect(ids(parts.archived)).toBe('');
  });

  it('takes the chats it delegated along, except one that is busy', () => {
    const parts = split([
      chat('grandkid', { parentId: 'kid' }),
      chat('second', { parentId: 'top', createdAt: 3 }),
      chat('kid', { parentId: 'top', createdAt: 2 }),
      chat('asks', { parentId: 'top', status: 'question' }),
      chat('top', { gone: true }),
    ]);
    expect(ids(parts.active)).toBe('asks');
    expect(ids(parts.archived)).toBe('top');
    expect(ids(parts.kids.get('top'))).toBe('kid second');
    expect(ids(parts.kids.get('kid'))).toBe('grandkid');
  });

  it('stays under the chat that delegated it while that one goes on', () => {
    const parts = split([chat('top'), chat('kid', { parentId: 'top', gone: true })]);
    expect(ids(parts.active)).toBe('top kid');
    expect(parts.kids.size).toBe(0);
  });
});

it('keeps the delegated chats of an archived chat with it', () => {
  const top = {
    id: 'top',
    status: 'none',
    createdAt: 1,
    lastPromptAt: 1,
    lastActivityAt: 10,
  } as ISidebarChat;
  const parts = partitionInbox([top, { ...top, id: 'kid', parentId: 'top' }], new Map([['top', -10]]), 100);
  expect(parts.active).toEqual([]);
  expect(parts.archived).toEqual([top]);
  expect(parts.kids.get('top')?.map(({ id }) => id)).toEqual(['kid']);
});
