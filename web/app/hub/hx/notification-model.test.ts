import { describe, expect, it } from 'vitest';

import type { AdminNotification } from '../org/api/notifications';
import type { ShellData } from '../org/types';
import { hxSectionsOf, navOf } from './nav';
import { inScope, noticeOf, noticeTime, withoutOrganization } from './notification-model';

const tenant = { id: 't', slug: 'product', name: 'Product' };
const here = { kind: 'tenant', tenant } as const;
const shell: ShellData = {
  viewer: { id: 'u', name: 'Admin', role: 'admin', adminScope: 'org', teamId: null },
  org: { id: 'o', slug: 'acme', name: 'Acme' },
  tenants: [tenant],
  teams: [],
  orgs: [],
  features: ['env', 'catalog'],
};
const request: AdminNotification = {
  id: '1',
  type: 'machine_trust',
  read: false,
  at: '2026-03-01T04:05:06Z',
  orgId: 'o',
  tenantId: 't',
  machineId: 'm&tab=access',
  machineName: 'devel',
  canOpenMachine: true,
  canTrust: true,
  requester: 'Alex',
  reminder: true,
};

describe('administrative notifications', () => {
  it('only links to an authorized card and keeps the decision pending after reading', () => {
    expect(inScope(request, shell, here)).toBe(true);
    const row = noticeOf({ ...request, read: true }, shell);
    expect(row.request && row.decision).toBe(true);
    expect(row.target?.path).toBe('/machines?m=m%26tab%3Daccess');
    expect(row.search).toContain('alex');
    expect(row.search).toContain('напоминание');
    expect(inScope({ ...request, canTrust: false }, shell, here)).toBe(false);
    expect(inScope({ ...request, canOpenMachine: false }, shell, here)).toBe(false);
    expect(inScope({ ...request, tenantId: 'other' }, shell, here)).toBe(false);
    expect(inScope({ ...request, orgId: 'other' }, shell, { kind: 'org' })).toBe(false);
  });
  it('excludes personal alerts, unknown events, disabled capabilities and member routes', () => {
    expect(inScope({ ...request, type: 'signal', rule: 'chat_waiting' }, shell, here)).toBe(false);
    expect(inScope({ ...request, type: 'private' as AdminNotification['type'] }, shell, here)).toBe(false);
    expect(inScope({ ...request, type: 'env_proposal' }, { ...shell, features: [] }, here)).toBe(false);
    expect(hxSectionsOf('member', [])).not.toContain('notifications');
    expect(navOf('member', null, [])[0].items.map((i) => i.id)).not.toContain('notifications');
    expect(hxSectionsOf('admin', [], false, 'tenant')).toContain('notifications');
  });
  it('does not expose a machine link to an installation admin outside the tenant', () => {
    const connection: AdminNotification = {
      id: 'r',
      read: false,
      type: 'machine_connection',
      at: request.at,
      requester: 'alex@example.org',
    };
    expect(inScope(connection, shell, here)).toBe(false);
    const instance: ShellData = { ...shell, viewer: { ...shell.viewer, adminScope: 'instance' } };
    expect(inScope(connection, instance, here)).toBe(true);
    expect(noticeOf(connection, instance).target).toBeNull();
    expect(withoutOrganization(connection, true, [])).toBe(true);
    expect(withoutOrganization(request, true, [])).toBe(false);
    expect(withoutOrganization({ ...request, orgId: undefined }, false, ['t'])).toBe(true);
  });
  it('groups by local calendar day even just across midnight and preserves the exact instant', () => {
    const now = new Date(2026, 1, 1, 0, 1).getTime();
    const before = new Date(2026, 0, 31, 23, 59).toISOString();
    const t = noticeTime(before, now);
    expect(t.day).toBe('Вчера');
    expect(t.label).toContain('23:59');
    expect(t.label).toContain('2 мин');
    expect(t.dateTime).toEqual(before);
    expect(t.exact).toContain('2026');
    expect(noticeTime(new Date(now).toISOString(), now).label).toContain('только что');
    expect(noticeTime('bad', now).dateTime).toBeUndefined();
    expect(noticeTime('0001-01-01T00:00:00Z', now).label).toBe('Время неизвестно');
  });
});
