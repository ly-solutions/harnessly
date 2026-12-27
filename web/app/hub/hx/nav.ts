// The new hub's menu by role, as the design draws it: the admin sees the tenant, its settings and the organization;
// the lead sees their team; the member sees their own screens. A section that is off for the organization is not shown at all.
import type { AdminScope, Role, Section } from '../org/types';

export interface HxNavItem {
  id: string;
  label: string;
  icon: string;
  /** Absent: shown greyed out and not clickable. */
  section?: Section;
}

export interface HxNavGroup {
  label: string;
  items: HxNavItem[];
}

const item = (id: string, label: string, icon: string, section?: Section): HxNavItem => ({
  id,
  label,
  icon,
  section,
});

/**
 * The board's one group «Организация»: Обзор, Люди и команды, Машины, Окружение, Аналитика, Эффективность, Модели и
 * подписки, Настройки организации — in this order. A lead and a member get «Моя команда» in place of the people.
 */
const isOrgAdmin = (role: Role, adminScope?: AdminScope): boolean =>
  adminScope !== undefined ? adminScope === 'org' || adminScope === 'instance' : role === 'admin';

export const navOf = (
  role: Role,
  _teamName: string | null,
  features: readonly string[],
  _scope: 'org' | 'tenant' = 'tenant',
  extViews = false,
  adminScope?: AdminScope,
): HxNavGroup[] => {
  const orgAdmin = isOrgAdmin(role, adminScope);
  const items: HxNavItem[] = [
    item('overview', 'Обзор', 'house', 'overview'),
    ...(role === 'member' && adminScope !== 'instance'
      ? []
      : [item('notifications', 'Уведомления', 'bell', 'notifications')]),
    item('machines', 'Машины', 'server', 'machines'),
    item('analytics', 'Аналитика', 'chart-column', 'analytics'),
  ];
  if (features.includes('env')) items.push(item('env', 'Окружение', 'layers', 'env'));
  if (role === 'admin') items.push(item('teams', 'Команды и люди', 'users', 'teams'));
  else if (role === 'lead') items.push(item('team', 'Команда', 'users', 'team'));
  if (role !== 'member') items.push(item('accounts', 'Модели и подписки', 'cpu', 'accounts'));
  if (extViews && role !== 'member') items.push(item('extensions', 'Расширения', 'blocks', 'extensions'));
  if (orgAdmin) items.push(item('settings', 'Настройки', 'settings', 'settings'));
  return [{ label: 'Пространство', items }];
};

/** The sections a role may open in the new hub; anything else goes to the overview. */
export const hxSectionsOf = (
  role: Role,
  features: readonly string[],
  extViews = false,
  adminScope?: AdminScope,
): Section[] => {
  const env: Section[] = features.includes('env') ? ['env'] : [];
  const live = features.includes('ui.hx.live');
  // The tools endpoint requires View on the scope, so members only get efficiency (personal view).
  const memberLive: Section[] = live ? ['efficiency'] : [];
  const staffLive: Section[] = live ? ['efficiency', 'tools'] : [];
  // The organization's own settings and capabilities require Manage(org).
  const settings: Section[] = isOrgAdmin(role, adminScope) ? ['settings', 'capabilities'] : [];
  return role === 'member'
    ? [
        'overview',
        'analytics',
        'machines',
        'profile',
        ...memberLive,
        ...env,
        ...(adminScope === 'instance' ? ['notifications' as const] : []),
      ]
    : [
        'overview',
        'notifications',
        'analytics',
        'machines',
        'profile',
        'teams',
        'team',
        'accounts',
        ...staffLive,
        ...env,
        ...(extViews ? (['extensions'] as Section[]) : []),
        ...settings,
      ];
};
