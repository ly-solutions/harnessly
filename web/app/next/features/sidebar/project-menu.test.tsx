// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest';
import Sidebar from '@/next/features/sidebar/sidebar';
import {
  chatProjectOf,
  EMPTY_PROFILE,
  profileProjectOf,
  withoutProject,
} from '@/next/features/sidebar/profile-layout';
import { CHAT_STATUS, SIDEBAR_VIEW, type ISidebarChat } from '@/next/features/sidebar/types';
import { pinLocale, t } from '@/next/i18n';
import type { ProfileSidebar } from '@/next/protocol/v2';

beforeAll(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
});
beforeEach(() => localStorage.clear());
afterEach(() => {
  cleanup();
  pinLocale(null);
});

const doc: ProfileSidebar = {
  ...EMPTY_PROFILE,
  projects: [
    { id: 'pp-work', name: 'Work', createdAt: 1, members: [{ machineId: 'old', projectId: 'prj-work' }] },
    { id: 'pp-stay', name: 'Stay', createdAt: 1, members: [] },
  ],
};
const noop = () => undefined;
const Harness = ({
  write,
  onMove,
  onDelete,
}: {
  write?: (id: string) => Promise<void>;
  onMove?: () => Promise<void>;
  onDelete?: () => Promise<void>;
}) => {
  const [layout, setLayout] = useState(doc);
  const chat: ISidebarChat = {
    id: 'tab-a',
    title: 'Saved chat',
    status: CHAT_STATUS.none,
    pinned: false,
    projectId: chatProjectOf(profileProjectOf(layout), 'old', 'prj-work'),
    createdAt: 1,
    lastPromptAt: 1,
    lastActivityAt: 1,
    terminal: false,
    canStopTerminal: false,
  };
  return (
    <Sidebar
      brand="harnessly"
      chats={[chat]}
      projects={[...layout.projects, { id: 'remote-project', name: 'Remote', elsewhere: true }]}
      loadError={null}
      currentId={null}
      view={SIDEBAR_VIEW.chat}
      now={10_000}
      person={null}
      machine={null}
      otherMachines={[]}
      unread={false}
      notificationsOpen={false}
      searchOpen={false}
      more={[]}
      profile={[]}
      actions={{
        onMove,
        onDelete,
        onDeleteProject: write
          ? async (id) => {
              await write(id.id);
              setLayout((current) => withoutProject(current, id.id));
            }
          : undefined,
      }}
      onOpen={noop}
      onNewChat={noop}
      onSearch={noop}
      onNotifications={noop}
      onToggleRail={noop}
      onCloseDrawer={noop}
    />
  );
};

const openProject = () => {
  const project = screen.getByRole('button', { name: 'Work' }).closest('.hx-project')! as HTMLElement;
  fireEvent.click(within(project).getByRole('button', { name: t('next.rowMenu.label') }));
};
const askDelete = async () => {
  openProject();
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete project…' }));
};
const confirm = () => screen.getByRole('menuitem', { name: 'Delete project' });

it('cancels without removing the project', async () => {
  pinLocale('en');
  const write = vi.fn(async () => undefined);
  render(<Harness write={write} />);
  await askDelete();
  expect(screen.getByText(/chats.*remain/i)).toBeTruthy();
  fireEvent.click(screen.getByRole('menuitem', { name: t('next.rowMenu.cancel') }));
  expect(write).not.toHaveBeenCalled();
  expect(screen.getByRole('button', { name: 'Work' })).toBeTruthy();
});

it('removes only the group and its move option after the write', async () => {
  pinLocale('en');
  let finish!: () => void;
  const write = vi.fn(
    () =>
      new Promise<void>((resolve) => {
        finish = resolve;
      }),
  );
  const onMove = vi.fn(async () => undefined);
  const onDelete = vi.fn(async () => undefined);
  render(<Harness write={write} onMove={onMove} onDelete={onDelete} />);
  await askDelete();
  fireEvent.click(confirm());
  fireEvent.click(confirm());
  expect(write).toHaveBeenCalledExactlyOnceWith('pp-work');
  expect(screen.getByRole('button', { name: 'Work' })).toBeTruthy();
  finish();
  const recent = document.querySelector('.hx-recent')! as HTMLElement;
  const row = (await within(recent).findByText('Saved chat')).closest('[data-chat]')! as HTMLElement;
  expect(row.getAttribute('data-chat')).toBe('tab-a');
  expect(screen.queryByRole('button', { name: 'Work' })).toBeNull();
  fireEvent.click(within(row).getByRole('button', { name: t('next.rowMenu.label') }));
  fireEvent.click(await screen.findByRole('menuitem', { name: t('next.rowMenu.move') }));
  expect(screen.getByRole('menuitemradio', { name: 'Stay' })).toBeTruthy();
  expect(screen.queryByRole('menuitemradio', { name: 'Work' })).toBeNull();
  const remote = screen.getByRole('menuitemradio', { name: /Remote.*No linked project/ });
  expect(remote.getAttribute('aria-disabled')).toBe('true');
  fireEvent.click(remote);
  expect(onMove).not.toHaveBeenCalled();
  expect(onDelete).not.toHaveBeenCalled();
});

it('keeps the project and reports a failed write', async () => {
  pinLocale('en');
  render(
    <Harness
      write={async () => {
        throw new Error('Could not save');
      }}
    />,
  );
  await askDelete();
  fireEvent.click(confirm());
  expect((await screen.findByRole('alert')).textContent).toBe('Could not save');
  expect(confirm()).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Work' })).toBeTruthy();
});

it('does not offer deletion when the sidebar has no delete action', async () => {
  pinLocale('en');
  render(<Harness />);
  openProject();
  expect(await screen.findByRole('menu')).toBeTruthy();
  expect(screen.queryByRole('menuitem', { name: 'Delete project…' })).toBeNull();
});
