// @vitest-environment jsdom
// The sidebar's «Входящие» layout (folder-prefs.ts `layout`): one list across the projects, what waits for the person on
// top, the chats at work in «Работают», the project named on the row; the switch on the list's label goes back.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import { createRef, type ReactNode } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { PortalContext } from '@/next/ui/portal';
import InboxProject from '@/next/features/sidebar/inbox-project';
import Sidebar from '@/next/features/sidebar/sidebar';
import { FOLDER_DEFAULTS, setFolderPrefs } from '@/next/features/sidebar/folder-prefs';
import {
  CHAT_STATUS,
  NO_FAVORITES,
  SIDEBAR_VIEW,
  type ISidebarChat,
  type TChatStatus,
} from '@/next/features/sidebar/types';

afterEach(cleanup);

beforeAll(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
  Element.prototype.animate = vi.fn() as unknown as Element['animate'];
});

beforeEach(() => setFolderPrefs({ ...FOLDER_DEFAULTS, layout: 'inbox' }));

const NOW = 10 * 86_400_000;
const chat = (
  id: string,
  at: number,
  status: TChatStatus,
  projectId: string | null = null,
): ISidebarChat => ({
  id,
  title: id,
  status,
  pinned: false,
  projectId,
  createdAt: NOW - at,
  lastPromptAt: NOW - at,
  lastActivityAt: NOW - at,
  terminal: true,
  canStopTerminal: true,
});

const host = createRef<HTMLDivElement>();
const draw = (chats: readonly ISidebarChat[]): ReactNode => (
  <PortalContext value={host}>
    <div ref={host} />
    <Sidebar
      brand="harnessly"
      chats={chats}
      projects={[{ id: 'p1', name: 'harnessly' }]}
      favorites={NO_FAVORITES}
      loadError={null}
      currentId={null}
      view={SIDEBAR_VIEW.chat}
      now={NOW}
      person={null}
      machine={null}
      otherMachines={[]}
      unread={false}
      notificationsOpen={false}
      searchOpen={false}
      more={[]}
      profile={[]}
      actions={{ onNewProject: () => undefined }}
      onOpen={() => undefined}
      onNewChat={() => undefined}
      onSearch={() => undefined}
      onNotifications={() => undefined}
      onToggleRail={() => undefined}
      onCloseDrawer={() => undefined}
    />
  </PortalContext>
);

const rowsOf = (section: string): string =>
  [...document.querySelectorAll(`[data-inbox="${section}"] [data-chat]`)]
    .map((el) => (el as HTMLElement).dataset.chat)
    .join(' ');

const CHATS = [
  chat('quiet', 1000, CHAT_STATUS.none, 'p1'),
  chat('asks', 5000, CHAT_STATUS.question),
  chat('busy', 3000, CHAT_STATUS.thinking, 'p1'),
];

/** Opens the menu of the list's title and picks the project folders. */
const pickFolders = async () => {
  const trigger = document.querySelector<HTMLElement>('.hx-inbox .hx-layout-pick');
  if (!trigger) throw new Error('no layout picker');
  fireEvent.click(trigger);
  const item = await waitFor(() => {
    const found = document.querySelector<HTMLElement>('[role="menuitemradio"]');
    if (!found) throw new Error('no menu');
    return found;
  });
  fireEvent.click(item);
};

describe('the inbox layout of the sidebar', () => {
  it('lists the chats across the projects, what needs the person on top', () => {
    render(draw(CHATS));
    expect(rowsOf('attention')).toBe('asks');
    expect(rowsOf('working')).toBe('busy');
    expect(rowsOf('recent')).toBe('quiet');
    expect(document.querySelector('[aria-label="Projects"], [aria-label="Проекты"]')).toBeNull();
    expect(document.querySelector('[data-chat="quiet"] .hx-item__tag')?.textContent).toBe('harnessly');
  });

  it('keeps the chats at work among the recent without the Working section', () => {
    setFolderPrefs({ working: false });
    render(draw(CHATS));
    expect(rowsOf('working')).toBe('');
    expect(rowsOf('recent')).toBe('quiet busy');
  });

  it("goes back to the project folders from the menu of the list's title", async () => {
    render(draw(CHATS));
    expect(document.querySelector('.hx-inbox .hx-layout-pick')?.textContent).toMatch(/Inbox|Входящие/);
    await pickFolders();
    expect(document.querySelector('.hx-inbox')).toBeNull();
    expect(document.querySelector('.hx-layout-pick')?.textContent).toMatch(/Projects|Проекты/);
    expect(document.querySelector('[data-chat="quiet"] .hx-item__tag')).toBeNull();
    // In the folders the archive is an item of the row's «…», not a button of its own on the row.
    expect(document.querySelector('[data-chat="quiet"] [data-settle]')).toBeNull();
  });
});

it('settles a row, shows the same archive in folders and restores it', async () => {
  render(draw(CHATS));
  const click = (selector: string) => {
    const el = document.querySelector<HTMLElement>(selector);
    if (!el) throw new Error(selector);
    fireEvent.click(el);
  };
  expect(document.querySelector('[data-inbox="working"]')?.getAttribute('aria-expanded')).toBe('false');
  click('[data-chat="asks"] [data-settle]');
  expect(rowsOf('attention')).toBe('');
  await pickFolders();
  click('[data-inbox="archived"] button');
  expect(rowsOf('archived')).toBe('asks');
  click('[data-chat="asks"] [data-settle]');
  expect(document.querySelector('[data-inbox="archived"]')).toBeNull();
  expect(document.querySelector('[data-chat="asks"]')).toBeTruthy();
});

it('snoozes from the row and can bring it back early', async () => {
  const view = render(draw(CHATS));
  fireEvent.click(view.container.querySelector('[data-chat="quiet"] [data-snooze]')!);
  const option = await view.findByRole('dialog');
  fireEvent.click(option.querySelector('.hx-cmenu__item')!);
  expect(rowsOf('recent')).toBe('');
  fireEvent.click(view.container.querySelector('[data-inbox="later"] button')!);
  expect(rowsOf('later')).toBe('quiet');
  fireEvent.click(view.container.querySelector('[data-inbox="later"] [data-settle]')!);
  expect(rowsOf('recent')).toBe('quiet');
});

it('keeps the older chats folded between what is put off and what is done with', async () => {
  const quiet = (id: string, at: number) => chat(id, at, CHAT_STATUS.none);
  const view = render(
    draw([...CHATS, quiet('old', 8 * 86_400_000), quiet('done', 2000), quiet('put-off', 1500)]),
  );
  const at = (selector: string) => view.container.querySelector<HTMLElement>(selector)!;
  fireEvent.click(at('[data-chat="done"] [data-settle]'));
  fireEvent.click(at('[data-chat="put-off"] [data-snooze]'));
  fireEvent.click((await view.findByRole('dialog')).querySelector('.hx-cmenu__item')!);
  expect(
    [...view.container.querySelectorAll<HTMLElement>('[data-inbox]')].map((el) => el.dataset.inbox),
  ).toEqual(['attention', 'recent', 'working', 'later', 'older', 'archived']);
  expect(rowsOf('older')).toBe('old');
  expect(at('[data-inbox="older"]').getAttribute('aria-expanded')).toBe('false');
  fireEvent.click(at('[data-inbox="older"] button'));
  expect(at('[data-inbox="older"]').getAttribute('aria-expanded')).toBe('true');
});

it('puts a chat that cannot go on into the archive with the chats it delegated, and says why', () => {
  const gone = { ...chat('erased', 1000, CHAT_STATUS.none), gone: true };
  const kid = { ...chat('kid', 900, CHAT_STATUS.none), parentId: 'erased' };
  const view = render(draw([...CHATS, gone, kid]));
  const at = (selector: string) => view.container.querySelector<HTMLElement>(selector);
  expect(rowsOf('recent')).toBe('quiet');
  expect(at('[data-chat="erased"]')).toBeNull();
  expect(at('[data-inbox="archived"] .hx-group__count')?.textContent).toBe('1');
  fireEvent.click(at('[data-inbox="archived"] button')!);
  expect(at('[data-chat="erased"]')?.textContent).toMatch(/^.*(Нельзя продолжить|Can't continue)/);
  // Nothing brings it back, so nothing offers to.
  expect(at('[data-chat="erased"] [data-settle]')).toBeNull();
  expect(at('.hx-tree__kids [data-chat="kid"]')).toBeTruthy();
});

it('filters a long project list and picks the first match on Enter', async () => {
  const pick = vi.fn();
  const projects = Array.from({ length: 100 }, (_, i) => ({ id: String(i), name: 'Project ' + i }));
  const view = render(
    <PortalContext value={host}>
      <div ref={host} />
      <InboxProject selected={null} projects={projects} pick={pick} create={vi.fn()} />
    </PortalContext>,
  );
  fireEvent.click(view.getByRole('button'));
  const input = await view.findByRole('textbox');
  fireEvent.change(input, { target: { value: 'project 93' } });
  fireEvent.keyDown(input, { key: 'Enter' });
  expect(pick).toHaveBeenCalledWith('93');
});

it('names the project under the composer while the sidebar is folded to its rail', () => {
  // The rail fades the sidebar's titles (.hx-item__title under .hx-app[data-side=closed], shell.css). The picker lives
  // on the home page, not in the sidebar: with a title of that class its name faded too, and Harnessly Desktop, whose
  // page has no sidebar of its own beside the shared one, showed only the folder and the chevron.
  const style = document.createElement('style');
  style.textContent = readFileSync(resolve(__dirname, '../../styles/shell.css'), 'utf8');
  document.head.append(style);
  try {
    const view = render(
      <div className="hx-app" data-side="closed">
        <PortalContext value={host}>
          <div ref={host} />
          <InboxProject
            selected={{ id: 'p1', name: 'Касса' }}
            projects={[]}
            pick={vi.fn()}
            create={vi.fn()}
          />
        </PortalContext>
      </div>,
    );
    const name = view.getByText('Касса');
    expect(getComputedStyle(name).opacity).not.toBe('0');
  } finally {
    style.remove();
  }
});
