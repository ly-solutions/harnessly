import { afterEach, describe, expect, it, vi } from 'vitest';
import { agentAccountsStore, noteAgentAccount, refreshAgentAccounts } from '@/next/stores/agent-accounts';
import { forgetReads } from '@/next/stores/kept-reads';

const net = vi.hoisted(() => ({ getPage: vi.fn(), sendBody: vi.fn() }));
vi.mock('@/next/core/net/http', () => net);
vi.mock('@/next/core/net/machine', () => ({ gatewayPath: (path: string) => path }));

const list = (who: string) => ({
  ok: true,
  value: [{ machineId: 'host', provider: 'claude', who, firstAt: 1, lastAt: 2 }],
});

afterEach(() => {
  forgetReads();
  net.getPage.mockReset();
  net.sendBody.mockReset();
});

describe('the account history of the current person', () => {
  it('shares reads between cards and never rolls a successful write back with a late read', async () => {
    let finish!: () => void;
    net.getPage.mockReturnValueOnce(new Promise((resolve) => (finish = () => resolve(list('old')))));
    const first = refreshAgentAccounts();
    const second = refreshAgentAccounts();
    expect(net.getPage).toHaveBeenCalledTimes(1);
    net.sendBody.mockResolvedValueOnce(list('current'));
    await noteAgentAccount('host', 'claude', 'current');
    finish();
    await Promise.all([first, second]);
    expect(agentAccountsStore.get()).toEqual(list('current').value);
  });

  it('drops old reads and writes without releasing the new session’s in-flight read', async () => {
    net.getPage.mockResolvedValueOnce(list('previous'));
    await refreshAgentAccounts();
    let finish!: () => void;
    const delayed = new Promise((resolve) => (finish = () => resolve(list('late'))));
    net.getPage.mockReturnValueOnce(delayed);
    net.sendBody.mockReturnValueOnce(delayed);
    const old = Promise.all([refreshAgentAccounts(), noteAgentAccount('host', 'claude', 'late')]);
    forgetReads();
    expect(agentAccountsStore.get()).toBeNull();
    let release!: () => void;
    net.getPage.mockReturnValueOnce(new Promise((resolve) => (release = () => resolve(list('new')))));
    const current = refreshAgentAccounts();
    finish();
    await old;
    expect(agentAccountsStore.get()).toBeNull();
    const joined = refreshAgentAccounts();
    expect(net.getPage).toHaveBeenCalledTimes(3);
    release();
    await Promise.all([current, joined]);
    expect(agentAccountsStore.get()).toEqual(list('new').value);
  });

  it('ignores a write answered after a newer write succeeded', async () => {
    let finish!: () => void;
    net.sendBody.mockReturnValueOnce(new Promise((resolve) => (finish = () => resolve(list('old')))));
    const old = noteAgentAccount('host', 'claude', 'old');
    net.sendBody.mockResolvedValueOnce(list('new'));
    await noteAgentAccount('host', 'claude', 'new');
    finish();
    await old;
    expect(agentAccountsStore.get()).toEqual(list('new').value);
  });
});
