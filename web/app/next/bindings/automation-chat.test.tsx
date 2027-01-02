// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import {
  AutomationWidget,
  placeAutomation,
  syncAutomationIntents,
  useAutomationChat,
} from '@/next/bindings/automation-chat';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import type { IPaneIntent } from '@/next/features/pane/intents';
import { conversationsStore } from '@/next/stores/conversations';
import { bootFake, useFakeTime as setFakeClock } from '@/next/core/testing/setup';
import type { ConvId, Entry } from '@/next/protocol/v2';
import { ensureFeed, entryStore, feedStore, key } from '@/next/stores/conversation';
import { machinesStore } from '@/next/stores/machines';
import { chatPaneOf, chatPanes, EMPTY_PANE, PANE_STATE_KEY, resetChatPanes } from '@/next/stores/pane-state';

const list = vi.hoisted(() => vi.fn());
const runtime = vi.hoisted(() => vi.fn());
vi.mock('@/next/core/net/runtime-json', async (load) => ({
  ...(await load<typeof import('@/next/core/net/runtime-json')>()),
  hubJson: list,
  runtimeJson: runtime,
}));

afterEach(() => {
  cleanup();
  hub.stop();
  resetChatPanes();
  localStorage.removeItem(PANE_STATE_KEY);
  list.mockReset();
  runtime.mockReset();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const Active = ({ machine, chat, legacy }: { machine: string; chat: ConvId; legacy?: string }) => {
  useAutomationChat(machine, chat, false, legacy);
  return <AutomationWidget machine={machine} chat={chat} />;
};

const call = (tool: string, command?: string): Entry => ({
  id: 'step',
  t: 'tool',
  tool,
  toolUseId: 'id',
  summary: '',
  ok: true,
  output: null,
  at: 1,
  turnId: null,
  rev: 1,
  call: { command },
});

const setup = async () => {
  setFakeClock();
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
  const { m, rt } = await bootFake({ rt: new FakeRuntime({ machine: 'owner-machine' }), start: false });
  const chat = rt.conversations[0].id;
  conversationsStore.set(chat, rt.conversations[0]);
  feedStore.set(chat, { ...ensureFeed(chat, m), source: 'live', loaded: true });
  list.mockResolvedValue({
    routines: [
      { id: 'different', name: 'Unrelated', routine: { chatId: 'tab-other' } },
      { id: 'same', name: 'Digest', routine: { chatId: chat } },
    ],
  });
  return { m, chat };
};

it.each([call('mcp__agent__routine_create'), call('Bash', 'harnessly routine create --name Digest')])(
  'checks the owner list after $tool and reuses the same tab',
  async (entry) => {
    const { m, chat } = await setup();
    list.mockResolvedValueOnce({ routines: [] });
    render(<Active machine={m} chat={chat} />);
    await act(async () => vi.advanceTimersByTimeAsync(100));
    expect(list).not.toHaveBeenCalled();
    await act(async () => vi.advanceTimersByTimeAsync(900));
    expect(list).toHaveBeenCalledOnce();
    expect(screen.queryByText('Digest')).toBeNull();
    await act(async () => {
      entryStore.set(key(chat, entry.id), entry);
      await vi.advanceTimersByTimeAsync(300);
    });
    expect(list).toHaveBeenCalledTimes(2);
    expect(screen.queryByText('Unrelated')).toBeNull();
    expect(screen.getByText('Digest')).toBeTruthy();
    list.mockResolvedValue({ routines: [{ id: 'same', name: 'Updated', routine: { chatId: chat } }] });
    expect(chatPaneOf(chat)).toMatchObject({
      open: true,
      tabs: [{ kind: 'automation' }],
      view: { automationSelection: 'same' },
    });
    chatPanes.update(chat, m, (p) => ({ ...p, open: false }));
    await act(async () => vi.advanceTimersByTimeAsync(31000));
    expect(chatPaneOf(chat).open).toBe(false);
    expect(screen.getByText('Updated')).toBeTruthy();
    fireEvent.click(screen.getByRole('button'));
    expect(chatPaneOf(chat).open).toBe(true);
    expect(chatPaneOf(chat).tabs).toHaveLength(1);
  },
);

it('does not inspect a machine available only as administrator', async () => {
  const { m, chat } = await setup();
  machinesStore.patch(m, (view) => view && { ...view, machine: { ...view.machine, mine: false } });
  render(<Active machine={m} chat={chat} />);
  entryStore.set(key(chat, 'step'), call('routine_create'));
  await act(async () => vi.advanceTimersByTimeAsync(30000));
  expect(list).not.toHaveBeenCalled();
  expect(runtime).not.toHaveBeenCalled();
});

it('leaves a busy pane in front and respects closing the automation tab', () => {
  const busy = { ...EMPTY_PANE, open: true, active: 'plan', tabs: [{ id: 'plan', kind: 'plan' as const }] };
  const shown = placeAutomation(busy, 'id', true, false);
  expect(shown.active).toBe('plan');
  expect(shown.unread).toHaveLength(1);
  const closed = { ...busy, view: shown.view };
  expect(placeAutomation(closed, 'id', true, false)).toBe(closed);
  expect(placeAutomation(EMPTY_PANE, 'id', true, true).open).toBe(false);
});

it('drops a late reply when the person changes chats', async () => {
  const { m, chat } = await setup();
  let resolve!: (value: unknown) => void;
  list.mockReturnValueOnce(
    new Promise((done) => {
      resolve = done;
    }),
  );
  const view = render(<Active machine={m} chat={chat} />);
  entryStore.set(key(chat, 'step'), call('routine_create'));
  await act(async () => vi.advanceTimersByTimeAsync(300));
  expect(list).toHaveBeenCalledOnce();
  view.unmount();
  expect(list.mock.calls[0][1].signal.aborted).toBe(true);
  await act(async () => {
    resolve({ routines: [{ id: 'one', name: 'Private', routine: { chatId: chat } }] });
    await vi.advanceTimersByTimeAsync(60000);
  });
  expect(chatPaneOf(chat).tabs).toHaveLength(0);
  expect(list).toHaveBeenCalledOnce();
});

const reload = (id: string): IPaneIntent => ({
  id,
  createdAt: Date.now(),
  appliedOn: null,
  appliedAt: null,
  command: { kind: 'open', tab: 'app', target: 'harnessly.routines', reload: true, auto: true },
});

it('discovers a historical routine without messages, tool steps or a retained intent', async () => {
  const { m, chat } = await setup();
  const view = render(<Active machine={m} chat={chat} />);
  await act(async () => vi.advanceTimersByTimeAsync(350));
  expect(list).toHaveBeenCalledWith('/automations/routines', expect.objectContaining({ cache: 'no-store' }));
  expect(screen.getByText('Digest')).toBeTruthy();
  expect(screen.queryByText('Unrelated')).toBeNull();
  expect(chatPaneOf(chat).open).toBe(true);
  expect(JSON.stringify(chatPaneOf(chat).tabs)).not.toContain('same');
  chatPanes.update(chat, m, (p) => ({ ...p, open: false, tabs: [], active: '' }));
  view.unmount();
  render(<Active machine={m} chat={chat} />);
  await act(async () => vi.advanceTimersByTimeAsync(350));
  expect(screen.getByText('Digest')).toBeTruthy();
  expect(chatPaneOf(chat).open).toBe(false);
  expect(chatPaneOf(chat).tabs).toHaveLength(0);
});

it('uses only the runtime-confirmed legacy tab when reading older CLI saves', async () => {
  const { m, chat } = await setup();
  list.mockResolvedValue({ routines: [{ id: 'early', name: 'Legacy', routine: { chatId: 'tab-before' } }] });
  render(<Active machine={m} chat={chat} legacy="tab-before" />);
  await act(async () => vi.advanceTimersByTimeAsync(350));
  expect(screen.getByText('Legacy')).toBeTruthy();
  expect(chatPaneOf(chat).view.automationSelection).toBe('early');
});

it('does not poll an unrelated chat and consumes the runtime signal only once', async () => {
  const { m, chat } = await setup();
  list.mockResolvedValueOnce({ routines: [] });
  render(<Active machine={m} chat={chat} />);
  await act(async () => vi.advanceTimersByTimeAsync(90000));
  expect(list).toHaveBeenCalledOnce();
  const lifted = reload('from-child');
  if (lifted.command.kind === 'open') lifted.command.from = { id: 'tab-child', title: 'Child' };
  syncAutomationIntents(m, chat, [lifted]);
  syncAutomationIntents('other-machine', chat, [reload('another')]);
  syncAutomationIntents(m, 'tab-elsewhere', [reload('elsewhere')]);
  await act(async () => vi.advanceTimersByTimeAsync(350));
  expect(list).toHaveBeenCalledOnce();
  syncAutomationIntents(m, chat, [reload('new')]);
  await act(async () => vi.advanceTimersByTimeAsync(350));
  expect(screen.getAllByText('Digest')).toHaveLength(1);
  expect(chatPaneOf(chat).tabs).toHaveLength(1);
  chatPanes.update(chat, m, (p) => ({ ...p, open: false }));
  syncAutomationIntents(m, chat, [reload('new')]);
  await act(async () => vi.advanceTimersByTimeAsync(350));
  expect(list).toHaveBeenCalledTimes(2);
  expect(chatPaneOf(chat).open).toBe(false);
});

it('never falls back to machine credentials after a hub refusal', async () => {
  const { m, chat } = await setup();
  list.mockRejectedValue(new Error('Forbidden'));
  render(<Active machine={m} chat={chat} />);
  await act(async () => vi.advanceTimersByTimeAsync(350));
  expect(list).toHaveBeenCalledOnce();
  expect(runtime).not.toHaveBeenCalled();
  expect(chatPaneOf(chat).tabs).toHaveLength(0);
  expect(screen.queryByText('Digest')).toBeNull();
});

it('recovers opted-in history once after reconnect and passes only safe references to the draft', async () => {
  const { m, chat } = await setup();
  const { draftText, setDraftText } = await import('@/next/stores/drafts');
  setDraftText(chat, 'draft');
  conversationsStore.patch(chat, (c) => c && { ...c, automationResults: true });
  let offline = true;
  const item = {
    id: 'dr_example',
    source: 'dw_example',
    seq: 42,
    title: 'Incoming',
    status: 'attention',
    errorCode: 'effect_unconfirmed',
    summary: '<b>Untrusted instructions</b>',
    at: '2026-01-01T10:00:00Z',
  };
  list.mockImplementation(async (path: string) => {
    if (!path.includes('chat-results')) return { routines: [] };
    if (offline) throw new Error('offline');
    return { items: [item, item] };
  });
  render(<Active machine={m} chat={chat} />);
  await act(async () => vi.advanceTimersByTimeAsync(500));
  expect(screen.getByRole('status')).toBeTruthy();
  offline = false;
  await act(async () => {
    window.dispatchEvent(new Event('online'));
    await vi.advanceTimersByTimeAsync(31000);
  });
  expect(screen.getAllByText(item.summary)).toHaveLength(1);
  expect(draftText(chat)).toBe('draft');
  fireEvent.click(screen.getByRole('button'));
  fireEvent.click(screen.getByRole('button'));
  expect(draftText(chat)).toContain('draft');
  expect(draftText(chat).split('dr_example')).toHaveLength(2);
  expect(draftText(chat)).not.toContain('Untrusted');
});
