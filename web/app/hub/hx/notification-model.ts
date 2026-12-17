import { currentLang } from '../lib/i18n';
import type { AdminNotification } from '../org/api/notifications';
import type { Scope, ShellData } from '../org/types';

const kinds = {
  machine_trust: { topic: 'Подтверждение', icon: 'shield-question', title: 'Заявка на подтверждение' },
  machine_untrusted: { topic: 'Подтверждение', icon: 'shield-question', title: 'Машина ждёт подтверждения' },
  machine_connection: { topic: 'Подключение', icon: 'plug', title: 'Заявка на подключение машины' },
  machine_health: { topic: 'Состояние машин', icon: 'gauge', title: 'Проверьте состояние машины' },
  access_change: { topic: 'Права доступа', icon: 'shield-check', title: 'Изменились права доступа' },
  machine_offline: { topic: 'Связь', icon: 'wifi-off', title: 'Машина не на связи' },
  machine_preflight: { topic: 'Проверка', icon: 'triangle-alert', title: 'Проблема при проверке машины' },
  machine_operation: { topic: 'Операции', icon: 'server', title: 'Не удалось выполнить операцию' },
  env_proposal: { topic: 'Окружение', icon: 'layers', title: 'Предложение по окружению' },
  signal: { topic: 'Сигналы', icon: 'activity', title: 'Сигнал пространства' },
} satisfies Record<AdminNotification['type'], { topic: string; icon: string; title: string }>;

export const isConfirmation = (n: AdminNotification) =>
  n.type === 'machine_trust' || n.type === 'machine_untrusted';

const signalTopics: Record<string, string> = {
  machine_idle: 'Состояние машин',
  invite_pending: 'Приглашения',
  limit_request: 'Лимиты',
  over_80: 'Лимиты',
  budget_runs_out: 'Лимиты',
  window_90: 'Подписки',
  tool_errors_up: 'Инструменты',
  unknown_account: 'Подписки',
  model_no_price: 'Стоимость моделей',
  invoice_mismatch: 'Расходы',
};

const known = (n: AdminNotification) =>
  Object.hasOwn(kinds, n.type) &&
  (n.type !== 'signal' || (!!n.rule && Object.hasOwn(signalTopics, n.rule))) &&
  ((!n.machineId && !n.machineName) || (!!n.machineId && n.canOpenMachine === true)) &&
  (!isConfirmation(n) || (!!n.machineId && n.canTrust === true));

export const withoutOrganization = (n: AdminNotification, admin: boolean, owned: string[]) =>
  known(n) &&
  !n.orgId &&
  (n.type === 'machine_connection' ? admin : !!n.tenantId && owned.includes(n.tenantId));

// The endpoint checks access per item. The header, page and machine cards share this second,
// narrower cut by the current organization, tenant and enabled features.
export const inScope = (n: AdminNotification, shell: ShellData, scope: Scope): boolean => {
  const { viewer } = shell;
  if (!known(n)) return false;
  if (n.type === 'machine_connection' && !n.orgId) return viewer.adminScope === 'instance';
  if (viewer.role === 'member') return false;
  if (isConfirmation(n) && !n.orgId) return scope.kind === 'org';
  if (n.orgId !== shell.org.id) return false;
  if (scope.kind === 'tenant' && n.tenantId !== scope.tenant.id) return false;
  if (viewer.role === 'lead' && (!viewer.teamId || viewer.teamId !== n.teamId)) return false;
  if (n.type === 'machine_connection') return viewer.adminScope === 'instance';
  if (n.type === 'env_proposal')
    return (
      !!shell.features?.includes('env') &&
      !!shell.features.includes('catalog') &&
      (viewer.adminScope === 'org' || viewer.adminScope === 'instance')
    );
  return true;
};

const targetOf = (n: AdminNotification, shell?: ShellData) => {
  if (!shell || !n.orgId) return null;
  if (n.type === 'env_proposal') return { path: '/env', label: 'К предложению' };
  if (n.type === 'machine_connection' && n.tenantId && shell.tenants.some((t) => t.id === n.tenantId)) {
    return { path: '/machines?add=machine&tenant=' + encodeURIComponent(n.tenantId), label: 'Подключить' };
  }
  if (n.machineId && n.canOpenMachine) {
    return {
      path: '/machines?m=' + encodeURIComponent(n.machineId),
      label: isConfirmation(n) ? 'Проверить' : 'К машине',
    };
  }
  if (n.type !== 'signal') return null;
  switch (n.rule) {
    case 'invite_pending':
      return shell.viewer.role === 'admin' ? { path: '/teams?tab=invites', label: 'К приглашениям' } : null;
    case 'limit_request':
      return {
        path:
          (shell.viewer.role === 'admin' ? '/teams' : '/team') +
          (n.userId ? '?p=' + encodeURIComponent(n.userId) : ''),
        label: 'К лимитам',
      };
    case 'window_90':
    case 'unknown_account':
      return { path: '/accounts', label: 'К подпискам' };
    case 'tool_errors_up':
      return { path: '/analytics?s=tools', label: 'К инструментам' };
    case 'invoice_mismatch':
    case 'model_no_price':
    case 'over_80':
    case 'budget_runs_out':
      return { path: '/analytics?s=money', label: 'К расходам' };
    default:
      return null;
  }
};

export const noticeOf = (n: AdminNotification, shell?: ShellData) => {
  const kind = kinds[n.type];
  const topic = n.type === 'signal' ? (signalTopics[n.rule ?? ''] ?? kind.topic) : kind.topic;
  const problem =
    n.type === 'machine_health'
      ? (
          {
            disk_low: 'На диске мало места',
            login_expired: 'Нужен повторный вход',
            agent_old: 'Раннер устарел',
          } as Record<string, string>
        )[n.rule ?? '']
      : null;
  const title = n.title || problem || kind.title;
  const request =
    (n.type === 'signal' && n.rule === 'limit_request') ||
    n.type === 'machine_trust' ||
    n.type === 'machine_connection' ||
    n.type === 'env_proposal';
  const decision = request || n.type === 'machine_untrusted';
  const target = targetOf(n, shell);
  const detail =
    n.detail ||
    (isConfirmation(n)
      ? 'Сверьте владельца и узел перед подтверждением.'
      : n.type === 'machine_connection'
        ? 'Проверьте, кому нужна машина, и согласуйте подключение.'
        : '');
  const context = [n.requester, n.spaceName, detail].filter(Boolean).join(' · ');
  return {
    ...kind,
    topic,
    n,
    title: [title, n.machineName].filter(Boolean).join(' · '),
    context,
    target,
    request,
    decision,
    search: [title, topic, n.machineName, context, n.reminder && 'Напоминание']
      .filter(Boolean)
      .join(' ')
      .toLocaleLowerCase('ru'),
  };
};

export type Notice = ReturnType<typeof noticeOf>;

const formatters = (locale: string) => ({
  clock: new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit' }),
  shortDate: new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'long', year: 'numeric' }),
  fullDate: new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeStyle: 'long' }),
  relative: new Intl.RelativeTimeFormat(locale, { style: 'short' }),
});
const formats = { ru: formatters('ru-RU'), en: formatters('en-US') };
const localDay = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

export const noticeTime = (at: string, now: number) => {
  const lang = currentLang();
  const en = lang === 'en';
  const { clock, shortDate, fullDate, relative } = formats[lang];
  const then = new Date(at);
  if (!Number.isFinite(then.getTime()) || then.getFullYear() < 1970) {
    return {
      day: en ? 'Undated' : 'Без даты',
      label: en ? 'Unknown time' : 'Время неизвестно',
      exact: '',
      dateTime: undefined,
    };
  }
  const today = new Date(now);
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  const day =
    localDay(then) === localDay(today)
      ? en
        ? 'Today'
        : 'Сегодня'
      : localDay(then) === yesterday.getTime()
        ? en
          ? 'Yesterday'
          : 'Вчера'
        : shortDate.format(then);
  const minutes = Math.floor((now - then.getTime()) / 60_000);
  const ago =
    minutes < -1 || minutes >= 1440
      ? ''
      : minutes < 1
        ? en
          ? 'just now'
          : 'только что'
        : minutes < 60
          ? relative.format(-minutes, 'minute')
          : relative.format(-Math.floor(minutes / 60), 'hour');
  return {
    day,
    label: [clock.format(then), ago].filter(Boolean).join(' · '),
    exact: fullDate.format(then),
    dateTime: then.toISOString(),
  };
};
