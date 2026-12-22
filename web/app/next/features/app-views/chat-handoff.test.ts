// @vitest-environment jsdom
// pane.open of a chat beside the view and of the chats a view manages: which commands go, and where the chat opens.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { conversationsStore } from '@/next/stores/conversations';
import type { ConvId, Conversation, MachineId } from '@/next/protocol/v2';

const commands = vi.hoisted(() => ({
  createConversation: vi.fn(),
  deleteConversation: vi.fn(),
  resumeConversation: vi.fn(),
  stopTerminal: vi.fn(),
}));
const go = vi.hoisted(() => vi.fn());
vi.mock('@/next/commands', async (original) => ({ ...(await original<object>()), ...commands }));
vi.mock('@/next/routes/routes', async (original) => ({ ...(await original<object>()), goTo: go }));

const { openWork, switchedByView } = await import('./chat-handoff');

const M = 'm1' as MachineId;
const OTHER = 'm2' as MachineId;
const chat = (id: string, machineId = M, lastTurn: unknown = { id: 't1' }) =>
  conversationsStore.set(id as ConvId, { id, machineId, lastTurn } as unknown as Conversation);
const done = (state: object) => ({ done: Promise.resolve(state) });
const refusal = (code: string) => done({ k: 'failed', failure: { r: 'refused', code } });

beforeEach(() => {
  vi.clearAllMocks();
  window.history.replaceState(null, '', '/');
  chat('tab-a');
  chat('tab-far', OTHER);
  chat('tab-new', M, null);
});

describe('openWork', () => {
  it("changes the chat beside the view on the app's own page", async () => {
    const { appBasePath } = await import('@/platform/config');
    window.history.replaceState(null, '', `${appBasePath().replace(/\/+$/, '')}/apps/acme.desk?chat=tab-far`);
    await expect(openWork('beside:tab-a', 'acme.desk', M)).resolves.toBe(true);
    expect(go).toHaveBeenCalledWith({ kind: 'app', id: 'acme.desk', chat: 'tab-a' });
    expect(switchedByView('acme.desk', 'tab-a')).toBe(true);
    expect(switchedByView('acme.desk', 'tab-far')).toBe(false);
  });

  it('stops a chat on the machine that holds it, and only with force when asked', async () => {
    commands.stopTerminal.mockReturnValue(done({ k: 'done' }));
    await openWork('stop:tab-far', 'acme.desk', M);
    expect(commands.stopTerminal).toHaveBeenCalledWith(OTHER, 'tab-far', false);
    await openWork('stop!:tab-a', 'acme.desk', M);
    expect(commands.stopTerminal).toHaveBeenLastCalledWith(M, 'tab-a', true);
    expect(commands.deleteConversation).not.toHaveBeenCalled();
  });

  it('deletes a chat that cannot be stopped only when nobody wrote to it', async () => {
    commands.stopTerminal.mockReturnValue(refusal('unsupported'));
    commands.deleteConversation.mockReturnValue(done({ k: 'done' }));
    await expect(openWork('stop:tab-a', 'acme.desk', M)).rejects.toMatchObject({ code: 'policy_blocked' });
    expect(commands.deleteConversation).not.toHaveBeenCalled();
    await openWork('stop:tab-new', 'acme.desk', M);
    expect(commands.deleteConversation).toHaveBeenCalledWith(M, 'tab-new', true);
  });

  it('refuses a chat the page does not hold and leaves other targets alone', async () => {
    await expect(openWork('resume:tab-gone', 'acme.desk', M)).rejects.toMatchObject({
      code: 'invalid_params',
    });
    await expect(openWork('new:other:-', 'acme.desk', M)).resolves.toBe(false);
    await expect(openWork('app:acme.demo', 'acme.desk', M)).resolves.toBe(false);
    expect(commands.resumeConversation).not.toHaveBeenCalled();
  });
});
