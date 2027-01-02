// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useAgentTerminal } from '@/next/bindings/agent-terminal';
import { openPaneShell } from '@/next/bindings/pane-shell';
import * as pages from '@/next/commands/pages';
import { flush } from '@/next/core/store';
import Feed, { type IFeedProps } from '@/next/features/chat/feed';
import type { TurnItem } from '@/next/features/chat/types';
import ChatHeader from '@/next/features/header/chat-header';
import { pinLocale, t } from '@/next/i18n';
import { clock } from '@/next/i18n/format';
import { netStore } from '@/next/offline/net';
import {
  parsePage,
  parseServerFrame,
  type AgentState,
  type Conversation,
  type TurnFailure,
} from '@/next/protocol/v2';
import { connectionStore } from '@/next/stores/connection';
import { machinesStore } from '@/next/stores/machines';
import { chatPaneOf, chatPanes, resetChatPanes } from '@/next/stores/pane-state';
import * as notices from '@/next/ui/toast';

const machine = 'local';
const id = 'tab-a';
const stopped: AgentState = { k: 'stopped', since: 2, resumable: true };
const gone: AgentState = { k: 'gone', since: 2, reason: 'tmux-lost' };
const ready: AgentState = { k: 'ready', since: 3 };
const conv = (state: AgentState): Conversation => ({
  id,
  machineId: machine,
  projectId: null,
  cwd: '/work/project',
  provider: 'codex',
  model: null,
  title: 'Chat',
  titleSource: 'user',
  pinned: false,
  createdAt: 1,
  lastActivityAt: 2,
  lastPromptAt: 1,
  state,
  seenAt: 0,
  lastTurn: null,
  queue: { count: 0, paused: null },
  gate: null,
  rev: 1,
});
const shell = { id: 'shell123', createdAt: 3 };
const failure: TurnFailure = { code: 'agent-exited', detail: 'exit 137', retryAt: null };
const end = 1730000000000;
const failed = (why: TurnFailure): TurnItem => {
  const turn = {
    id: 'x:1#0',
    author: { provider: 'codex', role: null },
    startedAt: end - 1000,
    endedAt: end,
    durationMs: 1000,
    toolCount: 0,
    stepCount: 0,
    status: 'failed',
    failure: why,
    answerEntryId: null,
    files: [],
  };
  return {
    kind: 'turn',
    key: turn.id,
    turn: parsePage.turns({ turns: [turn], entries: [], beforeTurnId: null }).turns[0],
    prompt: null,
    woke: null,
    peer: null,
    note: null,
    steps: [],
    answer: null,
    now: null,
    wait: null,
    endNote: null,
  };
};

const done = () => Promise.resolve();
const feed: IFeedProps = {
  items: [failed({ ...failure, exitCause: 'memory-pressure' })],
  hasOlder: false,
  loadingOlder: false,
  onLoadOlder: vi.fn(),
  density: 'compact',
  offline: false,
  enterAfter: Number.MAX_SAFE_INTEGER,
  machineName: machine,
  onContinueTurn: vi.fn(done),
  onRetryTurn: vi.fn(done),
  onRetryMessage: done,
  onDeleteMessage: done,
};
const button = (key: string) => screen.getByRole('button', { name: t(key) });
const shortcut = () => fireEvent.keyDown(document, { key: '`', ctrlKey: true });

beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn(() => {
      throw new Error('Unexpected request');
    }),
  );
  vi.spyOn(pages, 'loadTerminals').mockResolvedValue({ ok: true, value: [] });
  vi.spyOn(pages, 'openTerminal').mockResolvedValue({ ok: true, value: shell });
  vi.spyOn(notices, 'toast').mockReturnValue(() => {});
  machinesStore.set(machine, {
    machine: {
      id: machine,
      name: machine,
      host: '',
      reach: 'online',
      lastSeenAt: null,
      runtime: null,
      agents: [],
    },
    features: ['terminal'],
    runtime: 'v2',
    epoch: null,
    limits: null,
  });
  connectionStore.set(machine, { k: 'live', since: 1 });
  flush();
});

afterEach(() => {
  cleanup();
  pinLocale(null);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
  machinesStore.delete(machine);
  connectionStore.delete(machine);
  netStore.set({ online: true, since: 0 });
  resetChatPanes();
  localStorage.clear();
  flush();
});

it('preserves the cause in both turn history and a live failure event', () => {
  const turn = failed({ ...failure, exitCause: 'memory-pressure' }).turn;
  const event = parseServerFrame({
    f: 'ev',
    ch: `conv:${id}`,
    seq: 1,
    e: { type: 'turn_failed', turn },
  });
  expect(event).toMatchObject({ e: { turn: { failure: { ...failure, exitCause: 'memory-pressure' } } } });
});

it('routes the same historical failure to the current terminal and never resumes the chat', async () => {
  pinLocale('ru');
  const hook = renderHook<ReturnType<typeof useAgentTerminal>, AgentState>(
    (state) => useAgentTerminal(conv(state), true),
    { initialProps: ready },
  );
  const view = () => <Feed {...feed} turnTerminal={hook.result.current.target} />;
  const { rerender, container } = render(view());
  expect(container.textContent).toContain(t('next.turnEnd.memoryPressure'));
  expect(container.textContent).toContain(t('next.turnEnd.checkMemory'));
  expect(container.textContent).toContain(clock(end));
  expect(container.textContent).toContain(failure.detail);
  expect(button('next.turnEnd.continue')).toBeTruthy();
  expect(button('next.turnEnd.retry')).toBeTruthy();
  fireEvent.click(button('next.term.label'));
  expect(hook.result.current.header?.open).toBe(true);
  expect(hook.result.current.panel).toBeTruthy();

  hook.rerender(gone);
  rerender(view());
  expect(hook.result.current.panel).toBeFalsy();
  expect(hook.result.current.reveal).toBeNull();
  expect(container.textContent).toContain(t('next.term.projectHint'));
  expect(pages.loadTerminals).not.toHaveBeenCalled();
  expect(pages.openTerminal).not.toHaveBeenCalled();
  await act(async () => {
    fireEvent.click(button('next.term.project'));
    fireEvent.click(button('next.term.project'));
  });
  expect(pages.openTerminal).toHaveBeenCalledExactlyOnceWith(machine, id);
  const pane = chatPaneOf(id);
  expect(pane.open).toBe(true);
  expect(pane.tabs).toEqual([{ id: pane.active, kind: 'shell', terminal: shell.id }]);
  expect(feed.onContinueTurn).not.toHaveBeenCalled();
  expect(feed.onRetryTurn).not.toHaveBeenCalled();

  hook.rerender(ready);
  rerender(view());
  expect(hook.result.current.header?.open).toBe(false);
  expect(button('next.term.label')).toBeTruthy();
  expect(screen.queryByText(t('next.term.projectHint'))).toBeNull();
});

it('keeps older failures neutral and suppresses the controls for automatic continuation and limits', () => {
  const target = { kind: 'project', open: vi.fn() } as const;
  const view = (item: TurnItem) => <Feed {...feed} items={[item]} turnTerminal={target} />;
  const { container, rerender } = render(view(failed(failure)));
  expect(container.textContent).toContain(t('next.turnEnd.agentExited'));
  expect(container.textContent).not.toContain(t('next.turnEnd.memoryPressure'));
  expect(container.textContent).not.toContain(t('next.turnEnd.terminalLost'));
  const lost = failed({ ...failure, exitCause: 'terminal-lost' });
  rerender(view(lost));
  expect(container.textContent).toContain(t('next.turnEnd.terminalLost'));
  expect(container.textContent).not.toContain(t('next.turnEnd.checkMemory'));
  rerender(view({ ...lost, wentOn: true }));
  expect(container.querySelector('.hx-turnend')).toBeNull();
  rerender(view(failed({ ...failure, code: 'rate-limit' })));
  expect(container.textContent).toContain(t('next.turnEnd.limitHit'));
  expect(container.querySelector('.hx-turnend__acts')).toBeNull();
});

it('reuses an existing shell with the shortcut and folds it without closing it', async () => {
  chatPanes.update(id, machine, (pane) => ({
    ...pane,
    tabs: [{ kind: 'shell', id: 'kept', terminal: shell.id }],
  }));
  vi.mocked(pages.loadTerminals).mockResolvedValue({ ok: true, value: [shell] });
  const { result } = renderHook(() => useAgentTerminal(conv(stopped), true));
  expect(pages.loadTerminals).not.toHaveBeenCalled();
  await act(async () => {
    shortcut();
  });
  expect(chatPaneOf(id)).toMatchObject({ open: true, active: 'kept' });
  expect(result.current.header?.open).toBe(true);
  shortcut();
  expect(chatPaneOf(id).open).toBe(false);
  expect(pages.openTerminal).not.toHaveBeenCalled();
});

it('opens a separate terminal from the phone menu after a stop, ignoring a stale tab', async () => {
  vi.stubGlobal('matchMedia', (media: string) => ({
    matches: media.includes('max-width'),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }));
  chatPanes.update(id, machine, (pane) => ({
    ...pane,
    tabs: [{ kind: 'shell', id: 'old', terminal: 'expired' }],
  }));
  const { result } = renderHook(() => useAgentTerminal(conv(stopped), true));
  render(
    <ChatHeader
      chat={{
        id,
        title: 'Chat',
        status: 'stopped',
        pinned: false,
        projectId: null,
        createdAt: 1,
        lastPromptAt: 1,
        lastActivityAt: 2,
        terminal: false,
        canStopTerminal: false,
      }}
      projects={[]}
      actions={{}}
      machine={{ card: null, others: [] }}
      drawerOpen={false}
      onOpenDrawer={vi.fn()}
      pane={{ open: false, onToggle: vi.fn() }}
      terminal={result.current.header}
      background={null}
      bell={{ unread: false, open: false, onToggle: vi.fn() }}
    />,
  );
  fireEvent.click(button('next.rowMenu.label'));
  const item = screen.getByRole('menuitem', { name: t('next.term.project') });
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Home' });
  expect(document.activeElement).toBe(item);
  expect(pages.openTerminal).not.toHaveBeenCalled();
  await act(async () => {
    fireEvent.click(item);
  });
  const pane = chatPaneOf(id);
  expect(pane.open).toBe(true);
  expect(pane.tabs).toHaveLength(1);
  expect(pane.tabs.find((tab) => tab.id === pane.active)).toMatchObject({
    kind: 'shell',
    terminal: shell.id,
  });
});

it('does not open a shell without support, offline, or when listing is forbidden', async () => {
  machinesStore.set(machine, { ...machinesStore.get(machine)!, features: [] });
  const hook = renderHook(() => useAgentTerminal(conv(stopped), true));
  expect(hook.result.current.header).toBeNull();
  expect(hook.result.current.target).toBeUndefined();
  hook.unmount();
  machinesStore.set(machine, { ...machinesStore.get(machine)!, features: ['terminal'] });
  netStore.set({ online: false, since: 1 });
  await openPaneShell(machine, id, 'reuse');
  expect(pages.loadTerminals).not.toHaveBeenCalled();
  netStore.set({ online: true, since: 0 });
  vi.mocked(pages.loadTerminals).mockResolvedValue({ r: 'refused', code: 'forbidden' });
  await openPaneShell(machine, id, 'reuse');
  expect(notices.toast).toHaveBeenCalledWith(
    t('next.load.terminals'),
    expect.objectContaining({ tone: 'error', description: t('next.refuse.forbidden') }),
  );
  expect(pages.openTerminal).not.toHaveBeenCalled();
});

it('does not start a shell in a previously selected voice chat after a slow inventory', async () => {
  let selected = true;
  const pending = openPaneShell(machine, id, 'reuse', id, () => selected);
  selected = false;
  expect(await pending).toBeUndefined();
  expect(pages.openTerminal).not.toHaveBeenCalled();
  expect(chatPaneOf(id).open).toBe(false);
});

it('does not create a shell if the machine disconnects during the check', async () => {
  const request = openPaneShell(machine, id, 'reuse');
  connectionStore.set(machine, { k: 'stale', since: 2 });
  await request;
  expect(pages.openTerminal).not.toHaveBeenCalled();
  expect(notices.toast).toHaveBeenCalledWith(t('next.failure.network'), { tone: 'error' });
});

it('shows the limit and allows another explicit attempt', async () => {
  vi.mocked(pages.openTerminal).mockResolvedValueOnce({ r: 'refused', code: 'conflict' });
  await openPaneShell(machine, id, 'reuse');
  expect(notices.toast).toHaveBeenCalledWith(
    t('next.pane.shellLimit'),
    expect.objectContaining({ tone: 'error' }),
  );
  expect(chatPaneOf(id).open).toBe(false);
  await openPaneShell(machine, id, 'reuse');
  expect(chatPaneOf(id).open).toBe(true);
});

it('skips the xterm mount until asked and keeps the open choice only for a transient disconnect', () => {
  const hook = renderHook((state: AgentState) => useAgentTerminal(conv(state), true), {
    initialProps: ready as AgentState,
  });
  expect(hook.result.current.panel).toBeFalsy();
  act(() => hook.result.current.header?.onToggle());
  expect(hook.result.current.header?.open).toBe(true);
  act(() => {
    connectionStore.set(machine, { k: 'stale', since: 2 });
    flush();
  });
  expect(hook.result.current.header?.open).toBe(false);
  act(() => {
    connectionStore.set(machine, { k: 'live', since: 3 });
    flush();
  });
  expect(hook.result.current.header?.open).toBe(true);
  hook.rerender(gone);
  hook.rerender(ready);
  expect(hook.result.current.panel).toBeFalsy();
  expect(pages.openTerminal).not.toHaveBeenCalled();
});
