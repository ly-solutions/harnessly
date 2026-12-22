// Shared shapes of the organization hub: who is looking, at which scope, which sections they get. The data
// of each section lives next to its API (org/api/<section>.ts).

export type Role = 'admin' | 'lead' | 'member';
export type Section =
  | 'overview'
  | 'notifications'
  | 'analytics'
  | 'machines'
  | 'teams'
  | 'team'
  | 'env'
  | 'accounts'
  | 'tools'
  | 'efficiency'
  | 'settings'
  | 'capabilities'
  | 'extensions'
  | 'map'
  | 'profile';

export const ROLE_LABEL: Record<Role, string> = {
  admin: 'Админ пространства',
  lead: 'Лид команды',
  member: 'Участник',
};

export type AdminScope = 'instance' | 'org' | 'tenant';

export const ADMIN_LABEL: Record<AdminScope, string> = {
  instance: 'Админ установки',
  org: 'Админ пространства',
  tenant: 'Админ ветки',
};

export interface Viewer {
  adminScope?: AdminScope;
  id: string;
  name: string;
  role: Role;
  /** The team a lead runs, or a member belongs to. */
  teamId: string | null;
}

export interface OrgRef {
  id: string;
  slug: string;
  name: string;
  /** A member connects a machine of their own; false when the organization's admin turned it off. */
  memberMachines?: boolean;
  /** The organization's logo as a data: address; none: harnessly's own. */
  markUrl?: string;
}

export interface TenantRef {
  id: string;
  slug: string;
  name: string;
  /** The place the person pinned it in the switcher. */
  pinned?: boolean;
  recent?: boolean;
}

export interface TeamRef {
  id: string;
  slug: string;
  name: string;
  tenantId?: string;
  parentTeamId?: string | null;
  leadName: string | null;
}

/** An organization the person belongs to (for the switcher's list). */
export interface OrgChoice {
  slug: string;
  name: string;
  roleLabel: string;
}

/** What the shell needs before it draws anything. */
export interface ShellData {
  viewer: Viewer;
  org: OrgRef;
  tenants: TenantRef[];
  /** The teams of the current tenant the person may see (a member: their own). */
  teams: TeamRef[];
  orgs: OrgChoice[];
  /** The organization's switched-on features (`org_features`): `ui.hx`, `env`, `catalog`… Absent on an older hub. */
  features?: string[];
}

/** `all` is the whole organization; anything else is a tenant slug. */
export const ALL_SCOPE = 'all';

export type Scope = { kind: 'org' } | { kind: 'tenant'; tenant: TenantRef };
