// @vitest-environment jsdom
import { cleanup, fireEvent, render as mount, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { hubJson } from '@/next/core/net/runtime-json';
import type { IRoutine } from './api';
import { useRef, type ReactNode, type ReactElement } from 'react';
import { PortalContext } from '@/next/ui/portal';
import { tr } from './presentation';
import ReplyConsent from './reply-consent';
import { AccessCheck } from './workflow';

vi.mock('@/next/core/net/runtime-json', () => ({
  hubJson: vi.fn(),
  postJson: (body: unknown) => ({ method: 'POST', body: JSON.stringify(body) }),
}));
vi.mock('@/next/stores/machines', () => ({
  useMachine: (machine: string) => ({ machine: { mine: machine !== 'shared' } }),
}));
const Host = ({ children }: { children: ReactNode }) => {
  const container = useRef<HTMLDivElement>(null);
  return (
    <PortalContext value={container}>
      <div ref={container}>{children}</div>
    </PortalContext>
  );
};
const render = (element: ReactElement) => mount(element, { wrapper: Host });
const api = vi.mocked(hubJson);
const rule: IRoutine = {
  id: 'rule-1',
  name: 'Support',
  createdAt: '2026-12-01T10:00:00Z',
  updatedAt: '2026-12-02T10:00:00Z',
  enabled: true,
  model: '',
  trigger: { source: 'signal' },
  promptTemplate: 'Answer only from the handbook.',
  next: [],
  last: [],
  stats: { runs: 0, ok: 0, quiet: 0, failed: 0 },
  routine: {
    delivery: {},
    autonomy: 'act',
    modelChain: [{ provider: 'codex', model: 'agent-1', effort: 'high' }],
    workflow: {
      version: 1,
      description: 'Respond to group questions.',
      steps: [],
      listen: { connection: 'bot-17', threads: ['-10012345'], types: ['telegram.message'] },
      sources: [{ label: 'Handbook', url: 'https://example.com/guide' }],
      grants: [{ connection: 'docs', tools: ['read'], resources: ['id=guide'] }],
    },
  },
};
const answer = {
  available: true,
  approved: false,
  revision: 'opaque-1',
  updatedAt: rule.updatedAt,
  connection: 'bot-17',
  thread: '-10012345',
};
const path = '/automations/rules/rule-1/reply-consent';
const writes = () =>
  api.mock.calls
    .filter(([, init]) => init?.method === 'POST')
    .map(([url, init]) => [url, JSON.parse(String(init?.body))]);
const open = async () => {
  await screen.findByText(tr('reply.drafts'));
  fireEvent.click(screen.getByRole('button', { name: tr('reply.enable') }));
  return within(await screen.findByRole('dialog'));
};
beforeEach(() => {
  api.mockImplementation(async (url, init) => {
    if (url === '/automations/routines') return { routines: [rule], defaultModel: 'default' };
    if (url !== path) throw new Error('Unexpected endpoint');
    if (init?.method === 'POST') return { ...answer, approved: JSON.parse(String(init.body)).approved };
    return answer;
  });
});
afterEach(() => {
  cleanup();
  api.mockReset();
});
describe('Owner approval for Telegram replies', () => {
  it('requires a separate decision after displaying the full scope and supports revocation', async () => {
    render(<ReplyConsent machine="primary" r={rule} />);
    const dialog = await open();
    for (const text of [
      answer.connection,
      answer.thread,
      rule.promptTemplate,
      'Respond to group questions.',
      tr('reply.limit'),
      'https://example.com/guide',
      'id=guide',
      'agent-1 high',
    ]) {
      expect(dialog.getByText(text, { exact: false })).toBeTruthy();
    }
    expect(writes()).toEqual([]);
    fireEvent.click(dialog.getByRole('button', { name: tr('reply.confirm') }));
    await screen.findByText(tr('reply.approved'));
    expect(writes()).toEqual([[path, { approved: true, revision: answer.revision }]]);
    fireEvent.click(screen.getByRole('button', { name: tr('reply.revoke') }));
    const revoke = within(await screen.findByRole('dialog'));
    expect(revoke.getByText(tr('reply.stop'))).toBeTruthy();
    expect(writes()).toHaveLength(1);
    fireEvent.click(revoke.getByRole('button', { name: tr('reply.revoke') }));
    await screen.findByText(tr('reply.drafts'));
    expect(writes()[1]).toEqual([path, { approved: false, revision: answer.revision }]);
  });
  it('never requests consent for draft-only or scheduled rules', () => {
    const view = render(
      <ReplyConsent machine="primary" r={{ ...rule, routine: { ...rule.routine, autonomy: 'draft' } }} />,
    );
    view.rerender(
      <ReplyConsent machine="primary" r={{ ...rule, routine: { delivery: {}, autonomy: 'act' } }} />,
    );
    expect(view.container.querySelector('.reply-consent')).toBeNull();
    expect(api).not.toHaveBeenCalled();
  });
  it.each(['local', 'shared'])('keeps approval disabled for %s', (machine) => {
    render(<ReplyConsent machine={machine} r={rule} />);
    expect(screen.getByRole('button').hasAttribute('disabled')).toBe(true);
    expect(api).not.toHaveBeenCalled();
  });
  it.each([
    { available: false },
    { thread: 'other' },
    { connection: 'other' },
    { revision: '' },
    { updatedAt: 'older' },
  ])('never shows active when the hub scope is unavailable or stale (%o)', async (change) => {
    api.mockResolvedValueOnce({ ...answer, approved: true, ...change });
    render(<ReplyConsent machine="primary" r={rule} />);
    await screen.findByText(tr('available' in change ? 'reply.unavailable' : 'reply.changed'));
    expect(screen.queryByText(tr('reply.approved'))).toBeNull();
    expect(screen.getByRole('button', { name: tr('reply.enable') }).hasAttribute('disabled')).toBe(true);
    expect(writes()).toEqual([]);
  });
  it('does not trust a runtime-supplied prompt even with the same timestamp', async () => {
    render(<ReplyConsent machine="primary" r={{ ...rule, promptTemplate: 'Other task' }} />);
    await screen.findByText(tr('reply.changed'));
    expect(writes()).toEqual([]);
  });
  it('drops an open review when a new version arrives', async () => {
    const view = render(<ReplyConsent machine="primary" r={rule} />);
    await open();
    view.rerender(<ReplyConsent machine="primary" r={{ ...rule, updatedAt: 'newer' }} />);
    await screen.findByText(tr('reply.changed'));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(writes()).toEqual([]);
  });
  it('clears a previously approved status when the owner loses access', async () => {
    api.mockResolvedValueOnce({ ...answer, approved: true });
    const view = render(<ReplyConsent machine="primary" r={rule} />);
    await screen.findByText(tr('reply.approved'));
    view.rerender(<ReplyConsent machine="primary" r={rule} disabled />);
    expect(screen.queryByText(tr('reply.approved'))).toBeNull();
    expect(screen.getByRole('button').hasAttribute('disabled')).toBe(true);
  });
  it('does not send a decision when the owner cancels', async () => {
    render(<ReplyConsent machine="primary" r={rule} />);
    const dialog = await open();
    fireEvent.click(dialog.getByRole('button', { name: tr('cancel') }));
    expect(writes()).toHaveLength(0);
  });
  it('fails closed on a denied hub session', async () => {
    api.mockRejectedValueOnce(new Error('Forbidden'));
    render(<ReplyConsent machine="primary" r={rule} />);
    await screen.findByText(tr('reply.unavailable'));
    expect(api).toHaveBeenCalledTimes(1);
    expect(screen.queryByText(tr('reply.approved'))).toBeNull();
  });
  it('does not claim success after a failed POST', async () => {
    render(<ReplyConsent machine="primary" r={rule} />);
    const dialog = await open();
    api.mockRejectedValueOnce(new Error('Conflict'));
    fireEvent.click(dialog.getByRole('button', { name: tr('reply.confirm') }));
    await screen.findByText(tr('reply.failed'));
    expect(screen.queryByText(tr('reply.approved'))).toBeNull();
    expect(writes()).toHaveLength(1);
  });
  it('rejects a POST receipt for another connection revision', async () => {
    render(<ReplyConsent machine="primary" r={rule} />);
    const dialog = await open();
    api.mockResolvedValueOnce({ ...answer, approved: true, revision: 'opaque-2' });
    fireEvent.click(dialog.getByRole('button', { name: tr('reply.confirm') }));
    await screen.findByText(tr('reply.changed'));
    expect(screen.queryByText(tr('reply.approved'))).toBeNull();
  });
});

describe('Saved scope verification', () => {
  const detail = {
    ...answer,
    listen: rule.routine.workflow!.listen,
    grants: rule.routine.workflow!.grants,
    checks: [true],
    matched: true,
  };
  it('verifies the saved grants and listener without sending an action', async () => {
    api.mockResolvedValueOnce(detail);
    mount(<AccessCheck r={rule} />);
    await screen.findByText((t) => t.includes(tr('grantVerified')));
    expect(screen.getByRole('status').textContent).toContain(tr('listenerVerified'));
    expect(writes()).toHaveLength(0);
    expect(api.mock.calls[0][0]).toBe('/automations/rules/rule-1/access');
  });
  it('does not present a revoked grant as allowed', async () => {
    api.mockResolvedValueOnce({ ...detail, checks: [false], matched: false });
    mount(<AccessCheck r={rule} />);
    await screen.findByText((t) => t.includes(tr('grantMissing')));
    expect(screen.getByRole('status').textContent).toContain(tr('listenerMissing'));
  });
  it.each([
    { ...detail, updatedAt: 'older' },
    { ...detail, listen: { ...detail.listen, threads: ['wrong'] } },
    { ...detail, grants: [{ ...detail.grants![0], resources: ['id=other'] }] },
  ])('rejects stale or unrelated access evidence', async (value) => {
    api.mockResolvedValueOnce(value);
    mount(<AccessCheck r={rule} />);
    await screen.findByText(tr('scopeUnknown'));
    expect(screen.queryByText((t) => t.includes(tr('grantVerified')))).toBeNull();
  });
});
