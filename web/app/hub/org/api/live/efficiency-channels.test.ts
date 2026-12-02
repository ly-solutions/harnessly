import { afterEach, expect, it, vi } from 'vitest';

import type { Scope } from '../../../../hub-api/orgs';
import type { Role } from '../../types';
import { OrgApiError } from '../errors';
import { liveAnalytics } from './analytics';
import { http } from './http';

const query = {
  period: { from: '2026-03-01', to: '2026-03-07' },
  compare: { from: '2026-02-22', to: '2026-02-28' },
};
const apiFor = (role: Role, scope: Scope) =>
  liveAnalytics(() => ({ role, scope, org: 'example', label: '' }));

afterEach(() => vi.restoreAllMocks());

it.each([
  ['admin', { kind: 'org', id: 'one' }],
  ['admin', { kind: 'tenant', id: 'two' }],
  ['lead', { kind: 'team', id: 'three' }],
  ['member', { kind: 'tenant', id: 'two' }],
] as const)('loads channels for %s in %j and the selected dates', async (role, scope) => {
  const get = vi
    .spyOn(http, 'get')
    .mockResolvedValue({ channels: [{ channel: 'tab', costUsd: 7, sessions: 2, mrs: 1 }] });
  expect(await apiFor(role, scope).efficiencyChannels(query)).toEqual([
    { id: 'tab', usd: 7, sessions: 2, mrs: 1 },
  ]);
  expect(get).toHaveBeenCalledWith('/api/orgs/example/efficiency/channels', {
    scope: `${scope.kind}:${scope.id}`,
    personal: role === 'member' ? '1' : undefined,
    from: '2026-03-01',
    to: '2026-03-08',
  });
});

it('omits the breakdown when the selected scope has no channel endpoint', async () => {
  const get = vi.spyOn(http, 'get').mockRejectedValue(new OrgApiError('not_found', ''));
  expect(await apiFor('lead', { kind: 'team', id: 'three' }).efficiencyChannels(query)).toBeNull();
  expect(get).toHaveBeenCalledTimes(1);
});
