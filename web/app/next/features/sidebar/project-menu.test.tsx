// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { useRef, useState } from 'react';
import { PortalContext } from '@/next/ui/portal';
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest';
import Sidebar from '@/next/features/sidebar/sidebar';
import NewProjectDialog from '@/next/features/sidebar/new-project-dialog';
import {
  chatProjectOf,
  EMPTY_PROFILE,
  profileProjectOf,
  withoutProject,
  withProjectName,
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
  allowRename = false,
}: {
  write?: (id: string) => Promise<void>;
  onMove?: () => Promise<void>;
  onDelete?: () => Promise<void>;
  allowRename?: boolean;
}) => {
  const [layout, setLayout] = useState(doc);
  const portal = useRef<HTMLDivElement>(null);
  const [renameId, setRenameId] = useState<string | null>(null);
  const target = layout.projects.find((p) => p.id === renameId);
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
    <>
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
          onRenameProject: allowRename ? (project) => setRenameId(project.id) : undefined,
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
      <PortalContext value={portal}>
        <div ref={portal} />
        {target && (
          <NewProjectDialog
            open
            initialName={target.name}
            onClose={() => setRenameId(null)}
            onCreate={async (name) => {
              const next = withProjectName(layout, target.id, name);
              if (next) setLayout(next);
            }}
          />
        )}
      </PortalContext>
    </>
  );
};

const openProject = (name = 'Work') => {
  const project = screen.getByRole('button', { name }).closest('.hx-project')! as HTMLElement;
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

it('renames a profile project without losing its chat and leaves registry-only rows alone', async () => {
  pinLocale('en');
  render(<Harness allowRename />);
  openProject('Remote');
  expect(await screen.findByRole('menu')).toBeTruthy();
  expect(screen.queryByRole('menuitem', { name: 'Rename project…' })).toBeNull();
  cleanup();
  render(<Harness allowRename />);
  openProject();
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename project…' }));
  const field = (await screen.findByRole('textbox')) as HTMLInputElement;
  expect(field.value).toBe('Work');
  fireEvent.change(field, { target: { value: 'Stay' } });
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  expect(await screen.findByRole('alert')).toBeTruthy();
  fireEvent.change(field, { target: { value: 'Renamed' } });
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  await screen.findByRole('button', { name: 'Renamed' });
  expect(
    document.querySelector('[data-drop-id="pp-work"]')?.parentElement?.querySelector('[data-chat="tab-a"]'),
  ).toBeTruthy();
});

it('drags a project with its chats and keeps the new order when the sidebar is reopened', async () => {
  pinLocale('en');
  const order = () =>
    within(screen.getByRole('region', { name: 'Projects' }))
      .getAllByRole('button', { name: /^(Work|Stay|Remote)$/ })
      .map((button) => button.querySelector('.hx-item__title')?.textContent);

  render(<Harness />);
  expect(order()).toEqual(['Work', 'Stay', 'Remote']);
  const work = screen.getByRole('button', { name: 'Work' });
  fireEvent.click(work);
  expect(work.getAttribute('aria-expanded')).toBe('true');
  const list = work.closest('.hx-sidebar__list')!;
  const folders = [...list.querySelectorAll('.hx-project[data-drop="project"]')].map(
    (header) => header.parentElement!,
  );
  // jsdom has no layout. The open folder is taller because it contains a chat.
  const layout = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: Element,
  ) {
    const index = folders.indexOf(this as HTMLElement);
    return new DOMRect(0, [0, 80, 120][index] ?? 0, 200, [80, 40, 40][index] ?? 250);
  });
  const pointer = (type: string, y: number) =>
    new PointerEvent(type, {
      bubbles: true,
      cancelable: true,
      pointerId: 1,
      pointerType: 'mouse',
      clientX: 40,
      clientY: y,
      button: 0,
      buttons: type === 'pointerup' ? 0 : 1,
    });
  try {
    fireEvent(work, pointer('pointerdown', 20));
    fireEvent(window, pointer('pointermove', 140));
    await act(() => new Promise(requestAnimationFrame));
    fireEvent(window, pointer('pointerup', 140));
    await vi.waitFor(() => expect(order()).toEqual(['Stay', 'Remote', 'Work']));
    expect(work.getAttribute('aria-expanded')).toBe('true');
    expect(folders[0]?.querySelector('[data-chat="tab-a"]')).toBeTruthy();
    cleanup();
    render(<Harness />);
    expect(order()).toEqual(['Stay', 'Remote', 'Work']);
  } finally {
    layout.mockRestore();
  }
});
