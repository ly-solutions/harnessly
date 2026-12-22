import { describe, expect, it } from 'vitest';
import {
  DAY_GROUP,
  INBOX,
  childrenOf,
  dayGroupOf,
  folderRows,
  holdInbox,
  inboxLayout,
  inboxOf,
  sectionsOf,
} from '@/next/features/sidebar/group';
import { CHAT_STATUS, type ISidebarChat } from '@/next/features/sidebar/types';

const NOW = new Date(2026, 9, 22, 15, 0).getTime();
const HOUR = 3_600_000;

const chat = (id: string, hoursAgo: number, extra: Partial<ISidebarChat> = {}): ISidebarChat => ({
  id,
  title: id,
  status: CHAT_STATUS.none,
  pinned: false,
  projectId: null,
  createdAt: NOW - hoursAgo * HOUR,
  lastPromptAt: NOW - hoursAgo * HOUR,
  lastActivityAt: NOW - hoursAgo * HOUR,
  terminal: true,
  canStopTerminal: true,
  ...extra,
});

describe('dayGroupOf', () => {
  it('splits by the local midnight, not by 24 hours', () => {
    expect(dayGroupOf(NOW - 14 * HOUR, NOW)).toBe(DAY_GROUP.today);
    expect(dayGroupOf(NOW - 16 * HOUR, NOW)).toBe(DAY_GROUP.yesterday);
    expect(dayGroupOf(NOW - 4 * 24 * HOUR, NOW)).toBe(DAY_GROUP.week);
    expect(dayGroupOf(NOW - 9 * 24 * HOUR, NOW)).toBe(DAY_GROUP.older);
  });
});

describe('sectionsOf', () => {
  const projects = [
    { id: 'p1', name: 'harnessly' },
    { id: 'p2', name: 'empty' },
  ];

  it('puts the chats an app started into its folder until the person takes them', () => {
    const inbox = { app: 'inbox', label: 'Inbox' };
    const chats = [
      chat('mine', 1),
      chat('task-a', 2, { from: inbox }),
      chat('task-b', 3, { from: inbox }),
      chat('cron', 4, { from: { app: 'cron', label: 'Cron' } }),
      chat('pinned-task', 5, { from: inbox, pinned: true }),
      chat('project-task', 6, { from: inbox, projectId: 'p1' }),
    ];
    const s = sectionsOf(chats, projects, NOW);
    expect(s.apps.map((a) => [a.app, a.label, a.chats.map((c) => c.id)])).toEqual([
      ['inbox', 'Inbox', ['task-a', 'task-b']],
      ['cron', 'Cron', ['cron']],
    ]);
    expect(s.days.flatMap((d) => d.chats.map((c) => c.id))).toEqual(['mine']);
    expect(s.pinned.map((c) => c.id)).toEqual(['pinned-task']);
    expect(s.projects[0]?.chats.map((c) => c.id)).toEqual(['project-task']);
  });

  it('shows a delegated chat under its parent, not in the day groups', () => {
    const chats = [
      chat('parent', 3),
      chat('kid-b', 1, { parentId: 'parent' }),
      chat('kid-a', 2, { parentId: 'parent' }),
      chat('orphan', 1.5, { parentId: 'deleted' }),
    ];
    const sections = sectionsOf(chats, projects, NOW);
    expect(sections.days.flatMap((d) => d.chats.map((c) => c.id))).toEqual(['orphan', 'parent']);
    expect(childrenOf(sections, 'parent').map((c) => c.id)).toEqual(['kid-a', 'kid-b']);
    expect(childrenOf(sections, 'orphan')).toEqual([]);
  });
  it('puts a chat in exactly one section, newest first', () => {
    const chats = [
      chat('old', 30),
      chat('pin', 50, { pinned: true, projectId: 'p1' }),
      chat('proj', 2, { projectId: 'p1' }),
      chat('lost', 1, { projectId: 'gone' }),
      chat('new', 0.5),
    ];
    const { pinned, projects: inProjects, days } = sectionsOf(chats, projects, NOW);
    expect(pinned.map((c) => c.id)).toEqual(['pin']);
    expect(inProjects.map((p) => [p.project.id, p.chats.map((c) => c.id)])).toEqual([
      ['p1', ['proj']],
      ['p2', []],
    ]);
    expect(days.map((d) => [d.group, d.chats.map((c) => c.id)])).toEqual([
      [DAY_GROUP.today, ['new', 'lost']],
      [DAY_GROUP.yesterday, ['old']],
    ]);
  });
  it('keeps the order and the day group when an agent replies (lastActivityAt moves, lastPromptAt does not)', () => {
    const before = [chat('a', 30), chat('b', 20), chat('c', 2)];
    const after = before.map((c) => (c.id === 'a' ? { ...c, lastActivityAt: NOW } : c));
    const order = (list: readonly ISidebarChat[]) =>
      sectionsOf(list, projects, NOW).days.map((d) => [d.group, d.chats.map((c) => c.id)]);
    expect(order(after)).toEqual(order(before));
    expect(order(after)).toEqual([
      [DAY_GROUP.today, ['c']],
      [DAY_GROUP.yesterday, ['b', 'a']],
    ]);
  });

  it('puts a chat the person just wrote to above a newer one, and in the day of that message', () => {
    const oldButWritten = chat('old', 30, { lastPromptAt: NOW - HOUR / 2 });
    const { days } = sectionsOf([chat('new', 1), oldButWritten, chat('older', 20)], projects, NOW);
    expect(days.map((d) => [d.group, d.chats.map((c) => c.id)])).toEqual([
      [DAY_GROUP.today, ['old', 'new']],
      [DAY_GROUP.yesterday, ['older']],
    ]);
  });

  it('breaks a tie of messages by the creation, and does not depend on the status', () => {
    const at = NOW - HOUR;
    const chats = [
      chat('a', 30, { lastPromptAt: at, status: CHAT_STATUS.done }),
      chat('b', 20, { lastPromptAt: at, status: CHAT_STATUS.thinking }),
      chat('c', 40, { lastPromptAt: at, status: CHAT_STATUS.question }),
    ];
    const { days } = sectionsOf(chats, projects, NOW);
    expect(days[0]?.chats.map((c) => c.id)).toEqual(['b', 'a', 'c']);
  });

  it('groups by the day of the last message, not by the last activity or the creation', () => {
    const old = chat('old', 30, { lastActivityAt: NOW });
    const { days } = sectionsOf([old, chat('new', 1)], projects, NOW);
    expect(days.map((d) => [d.group, d.chats.map((c) => c.id)])).toEqual([
      [DAY_GROUP.today, ['new']],
      [DAY_GROUP.yesterday, ['old']],
    ]);
  });

  it('orders a project and the pinned by the last message too', () => {
    const chats = [
      chat('p-old', 40, { projectId: 'p1', lastActivityAt: NOW }),
      chat('p-new', 3, { projectId: 'p1' }),
      chat('f-old', 50, { pinned: true, lastActivityAt: NOW }),
      chat('f-new', 5, { pinned: true }),
    ];
    const { pinned, projects: inProjects } = sectionsOf(chats, projects, NOW);
    expect(inProjects[0]?.chats.map((c) => c.id)).toEqual(['p-new', 'p-old']);
    expect(pinned.map((c) => c.id)).toEqual(['f-new', 'f-old']);
  });
});

describe('folderRows', () => {
  const rows = ['a', 'b', 'c', 'd', 'e', 'f', 'g'].map((id) => ({ id }));

  it('keeps a short folder whole', () => {
    expect(folderRows(rows.slice(0, 5), null)).toEqual({ shown: rows.slice(0, 5), hidden: 0 });
  });

  it('shows five and counts the rest behind «Дальше»', () => {
    const { shown, hidden } = folderRows(rows, null);
    expect(shown.map((r) => r.id)).toEqual(['a', 'b', 'c', 'd', 'e']);
    expect(hidden).toBe(2);
  });

  it('never hides the open chat', () => {
    const { shown, hidden } = folderRows(rows, 'g');
    expect(shown.map((r) => r.id)).toEqual(['a', 'b', 'c', 'd', 'e', 'g']);
    expect(hidden).toBe(1);
  });
});

describe('inboxOf', () => {
  const projects = [{ id: 'p1', name: 'harnessly' }];
  const chats = [
    chat('quiet', 1, { projectId: 'p1' }),
    chat('asks', 5, { status: CHAT_STATUS.question }),
    chat('read-me', 2, { status: CHAT_STATUS.done, projectId: 'p1' }),
    chat('busy', 3, { status: CHAT_STATUS.thinking }),
    chat('app', 4, { from: { app: 'routines', label: 'Routines' } }),
    chat('old', 24 * 10),
    chat('pin', 1, { pinned: true }),
    chat('kid', 1, { parentId: 'quiet', status: CHAT_STATUS.question }),
  ];
  const sections = sectionsOf(chats, projects, NOW);
  const ids = (inbox: ReturnType<typeof inboxOf>) =>
    Object.fromEntries(inbox.map((s) => [s.id, s.chats.map((c) => c.id)]));

  it('puts what waits for the person on top across projects and folds the work', () => {
    expect(ids(inboxOf(sections, NOW, { working: true }))).toEqual({
      [INBOX.attention]: ['read-me', 'asks'],
      [INBOX.working]: ['busy'],
      [INBOX.recent]: ['quiet', 'app'],
      [INBOX.older]: ['old'],
    });
  });

  it('keeps the chats at work among the recent without the Working section', () => {
    expect(ids(inboxOf(sections, NOW, { working: false }))[INBOX.recent]).toEqual(['quiet', 'busy', 'app']);
  });

  it('holds the rows shown while the person is in the list', () => {
    const before = inboxOf(sections, NOW, { working: true });
    const layout = inboxLayout(before);
    const later = sectionsOf(
      chats.map((c) => (c.id === 'quiet' ? { ...c, status: CHAT_STATUS.question } : c)),
      projects,
      NOW,
    );
    const held = holdInbox(inboxOf(later, NOW, { working: true }), layout);
    expect(ids(held)[INBOX.recent]).toEqual(['quiet', 'app']);
  });
});
