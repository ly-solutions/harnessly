import type { AdminNotification, NotificationsApi } from '../api/notifications';
import type { EnvApi } from '../api/env';
import { later, type MockCtx } from './ctx';

export const notificationsMock = (ctx: MockCtx, trusted: Set<string>, env: EnvApi): NotificationsApi => {
  const now = Date.now();
  const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();
  const read = new Set(['offline', 'invitation']);
  const admin = ctx.role === 'admin';
  const adminNotifications = async () => {
    const product = { orgId: 'org-acme', tenantId: 't-product', spaceName: 'Продукт' };
    const events: AdminNotification[] = [
      {
        ...product,
        id: 'health',
        type: 'machine_health',
        at: ago(35),
        read: false,
        teamId: 'tm-front',
        machineId: 'm1',
        machineName: 'anya-01',
        canOpenMachine: true,
        detail: 'На диске осталось меньше 10 % свободного места.',
      },
    ];
    if (admin) {
      if (!trusted.has('m3'))
        events.push({
          ...product,
          id: 'trust',
          type: 'machine_trust',
          at: ago(4),
          read: false,
          requester: 'Паша',
          machineId: 'm3',
          machineName: 'pasha-01',
          canTrust: true,
          canOpenMachine: true,
          reminder: true,
        });
      events.push(
        {
          id: 'connection',
          type: 'machine_connection',
          at: ago(18),
          read: false,
          requester: 'Алексей',
          detail: 'Требуется подключение администратором установки.',
        },
        {
          ...product,
          id: 'offline',
          type: 'machine_offline',
          at: ago(300),
          read: true,
          machineId: 'm5',
          machineName: 'andrey-gpu',
          canOpenMachine: true,
        },
        {
          ...product,
          id: 'invitation',
          type: 'signal',
          rule: 'invite_pending',
          title: 'Приглашение ждёт ответа',
          at: ago(1560),
          read: true,
          detail: 'Приглашённый участник пока не присоединился.',
        },
        {
          ...product,
          id: 'limit',
          type: 'signal',
          rule: 'over_80',
          title: 'Команда «Фронт» израсходовала 80 % лимита',
          at: ago(2880),
          read: false,
        },
      );
      for (const p of await env.envProposals('acme'))
        events.push({
          ...product,
          id: p.id,
          type: 'env_proposal',
          at: new Date(p.createdAt).toISOString(),
          read: false,
          requester: p.owner,
          detail: p.name,
        });
    }
    const items = events.map((n) => ({ ...n, read: read.has(n.id) }));
    return later({ enabled: ctx.role !== 'member', items, unread: items.filter((n) => !n.read).length }, 60);
  };
  return {
    adminNotifications,
    setNotificationsRead: (ids, value) => {
      for (const id of ids) {
        if (value) read.add(id);
        else read.delete(id);
      }
      return adminNotifications();
    },
  };
};
