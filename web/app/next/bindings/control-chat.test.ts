// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ConvId, Conversation, MachineId } from '@/next/protocol/v2';
import { conversationsStore } from '@/next/stores/conversations';
import { machinesStore, type MachineView } from '@/next/stores/machines';
import { CONTROL_CHAT_KEY, CONTROL_CHAT_TITLE, findControlChat, sendToControlChat } from './control-chat';

const mocks = vi.hoisted(() => ({
  createConversation: vi.fn(),
  renameConversation: vi.fn(),
  sendControlText: vi.fn(),
}));

vi.mock('@/next/commands', () => ({
  createConversation: mocks.createConversation,
  renameConversation: mocks.renameConversation,
}));

vi.mock('@/next/bindings/desktop-commands', () => ({
  sendControlText: mocks.sendControlText,
}));

const makeChat = (id: string, title: string, machineId = 'm1' as MachineId): Conversation => ({
  id: id as ConvId,
  machineId,
  title,
  titleSource: 'user',
  cwd: '/work',
  projectId: null,
  provider: 'codex',
  model: null,
  state: { k: 'idle', since: 100 },
  pinned: false,
  test: false,
  createdAt: 100,
  lastActivityAt: 200,
  lastPromptAt: 200,
  seenAt: 200,
  lastTurn: null,
  queue: { count: 0, paused: null },
  gate: null,
  rev: 1,
});

const makeMachine = (id = 'm1' as MachineId): MachineView => ({
  machine: {
    id,
    name: 'dev',
    host: 'dev.local',
    reach: 'online',
    lastSeenAt: 100,
    runtime: null,
    mine: true,
    agents: [
      {
        provider: 'codex',
        version: '1.0.0',
        status: 'ready',
        canSwitchModel: true,
        models: [{ id: 'gpt-5', label: 'GPT-5', hint: '', efforts: ['medium'], defaultEffort: 'medium' }],
      },
    ],
  },
  runtime: 'v2',
  epoch: '1',
  features: [],
  limits: null,
});

describe('control-chat', () => {
  beforeEach(() => {
    localStorage.clear();
    for (const k of [...conversationsStore.keys()]) conversationsStore.delete(k);
    for (const k of [...machinesStore.keys()]) machinesStore.delete(k);
    mocks.sendControlText.mockReset().mockReturnValue(true);
    mocks.createConversation.mockReset();
    mocks.renameConversation.mockReset();
  });

  afterEach(() => {
    vi.clearAllMocks();
  });

  it('reuses an existing chat titled «Управление» without creating a new one', async () => {
    const existing = makeChat('tab-ctrl', CONTROL_CHAT_TITLE);
    conversationsStore.set(existing.id, existing);

    const result = await sendToControlChat('Проверь статус', 'm1' as MachineId);
    expect(result).toEqual({ chat: 'tab-ctrl', turn: undefined, created: false });
    expect(mocks.sendControlText).toHaveBeenCalledWith('tab-ctrl', 'm1', 'Проверь статус');
    expect(mocks.createConversation).not.toHaveBeenCalled();
    expect(localStorage.getItem(CONTROL_CHAT_KEY)).toBe('tab-ctrl');
  });

  it('creates and renames «Управление» on first command when no control chat exists', async () => {
    machinesStore.set('m1' as MachineId, makeMachine());
    mocks.createConversation.mockReturnValue({
      opId: 'op-1',
      done: Promise.resolve({ k: 'done', result: { id: 'tab-new' } }),
      firstClientId: 'cli-1',
      conversation: Promise.resolve('tab-new' as ConvId),
    });

    const result = await sendToControlChat('Сделай сводку', 'm1' as MachineId);
    expect(result).toEqual({ chat: 'tab-new', created: true });
    expect(mocks.createConversation).toHaveBeenCalledWith(
      'm1',
      expect.objectContaining({
        provider: 'codex',
        first: { text: 'Сделай сводку' },
      }),
    );
    expect(mocks.renameConversation).toHaveBeenCalledWith('m1', 'tab-new', CONTROL_CHAT_TITLE);
    expect(localStorage.getItem(CONTROL_CHAT_KEY)).toBe('tab-new');
  });

  it('prefers the remembered control chat id when present in the store', () => {
    const remembered = makeChat('tab-saved', 'Переименованный');
    const named = makeChat('tab-named', CONTROL_CHAT_TITLE);
    conversationsStore.set(remembered.id, remembered);
    conversationsStore.set(named.id, named);
    localStorage.setItem(CONTROL_CHAT_KEY, remembered.id);

    expect(findControlChat('m1' as MachineId)?.id).toBe('tab-saved');
  });
});
