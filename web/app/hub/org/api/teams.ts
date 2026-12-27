// People, teams and limits of a tenant (and of one team, for its lead). The paths of the live calls are
// `GET …/scopes/{kind}/{id}/members`, `PUT …/grants`, `GET|PUT|DELETE …/limits`, `GET …/audit`, `GET|POST …/teams`
// (docs/hub/orgs.md). Money is RUB per month here (the organization's display currency). A field the viewer cannot
// change carries `needs`, the role that could: the screen disables it and says «Может поменять: …».

import type { AdminScope } from '../types';
import type { AuditAction, AuditTargetKind } from '../../../hub-api/orgs';

export type Needs = 'org_admin' | 'tenant_admin' | 'team_lead' | 'instance_admin';
export type MemberRole = 'lead' | 'member';

export type LimitScopeKind = 'org' | 'tenant' | 'team' | 'user';
export interface LimitScope {
  kind: LimitScopeKind;
  id: string;
}

/** What a limit is measured on besides the person and the team: an account, a model. */
export type LimitAxis = 'money' | 'account' | 'model';

export interface LimitRule {
  id: string;
  axis: Exclude<LimitAxis, 'money'>;
  /** «Claude Max №2», «Opus». */
  label: string;
  amountRub: number;
  spentRub: number;
  setBy: string | null;
  canEdit: boolean;
  needs: Needs | null;
}

/** A limit that acts on a person: the one that is tightest, and who set it. */
export interface EffectiveLimit {
  amountRub: number | null;
  source: 'personal' | 'team' | 'tenant' | 'none';
  /** Whose hand it is: a name, or null for a default nobody set. */
  setBy: string | null;
  /** RFC 3339. */
  setAt: string | null;
}

export interface Person {
  id: string;
  name: string;
  /** Team role changed by the role editor. */
  role: MemberRole;
  adminScope?: AdminScope;
  /** Null: no team of the tenant. */
  teamId: string | null;
  /** A pending invitation: no account yet. */
  invited: boolean;
  /** RFC 3339; null: never or invited. */
  lastActiveAt: string | null;
  spentRub: number;
  /** The personal limit, null when none was set. */
  limitRub: number | null;
  limitSetBy: string | null;
  limitSetAt: string | null;
  effective: EffectiveLimit;
  chatsWeek: number | null;
  mrsWeek: number | null;
  /** How many machines the person has in this tenant; absent: the hub does not count them yet (shown as «—»). */
  machines?: number | null;
  /**
   * Set when the person is in several tenants and none of their teams says which one an action means (all-tenants
   * view): the limit and removal are hidden and the card points to these tenants instead.
   */
  openIn?: { slug: string; name: string }[];
  /** The viewer themself: nobody changes their own role or limit. */
  self: boolean;
  can: { limit: boolean; role: boolean; team: boolean; remove: boolean };
  needs: { limit: Needs | null; role: Needs | null; team: Needs | null };
  rules: LimitRule[];
}

export interface TeamBlock {
  /** Null: «Без команды». */
  id: string | null;
  /** The tenant the team belongs to (its id); absent when the hub does not say. */
  tenantId?: string;
  /** Parent team id for nested teams / departments; null or absent for root teams. */
  parentTeamId?: string | null;
  /** Whether the viewer can manage this team (create sub-teams under it). */
  canManage?: boolean;
  name: string;
  leadName: string | null;
  spentRub: number;
  /** The team's limit; null for «без команды» (limits come from the tenant). */
  limitRub: number | null;
  limitSetBy: string | null;
  /** Sum of the personal limits as a share of the team's limit (100 = exactly the budget); null without a limit. */
  handedOutPct: number | null;
  /** The share of the tenant's limit given to the other teams. */
  siblingsLimitRub: number;
  can: { limit: boolean };
  needs: { limit: Needs | null };
  people: Person[];
  rules: LimitRule[];
}

export interface ScopeLimit {
  label: string;
  limitRub: number | null;
  spentRub: number;
  setBy: string | null;
  can: { limit: boolean };
  needs: Needs | null;
}

export interface TeamsView {
  scope: ScopeLimit;
  teams: TeamBlock[];
  activeWeek: number;
  total: number;
  /** Seven or fourteen days of the number of people who worked, newest last. */
  activeSeries: number[];
  notAccepted: number;
  notVisiting: number;
  can: { createTeam: boolean; invite: boolean };
  /** The hub counts spend per person and team; false: the amounts are only what the limits have seen. */
  spendKnown: boolean;
}

export type { AuditAction };

/** The contract's AuditEvent (docs/hub/orgs.md), without its scope. */
export interface AuditEntry {
  id: string;
  at: string;
  actor: { userId: string; name: string } | null;
  action: AuditAction;
  target: { kind: AuditTargetKind; id: string; label: string } | null;
  before: Record<string, unknown> | null;
  after: Record<string, unknown> | null;
  self: boolean;
}

export interface AuditPage {
  events: AuditEntry[];
  next: string | null;
}

export interface TeamsApi {
  teamsView(org: string, scope: string): Promise<TeamsView>;
  /** Sets (amountRub) or removes (null) the limit of a person, a team or the tenant. Answers the new view. */
  setLimit(org: string, scope: string, on: LimitScope, amountRub: number | null): Promise<TeamsView>;
  setRole(org: string, scope: string, personId: string, role: MemberRole): Promise<TeamsView>;
  moveToTeam(org: string, scope: string, personId: string, teamId: string | null): Promise<TeamsView>;
  removeFromTenant(org: string, scope: string, personId: string): Promise<TeamsView>;
  /** `tenantId` names the space when creating a root team; `parentTeamId` nests under an existing team. */
  createTeam(
    org: string,
    scope: string,
    name: string,
    tenantId?: string,
    parentTeamId?: string | null,
  ): Promise<TeamsView>;
  renameTeam(org: string, scope: string, teamId: string, name: string): Promise<TeamsView>;
  /** Deletes a team: its people stay in the tenant without a team, its machines keep the tenant. */
  deleteTeam(org: string, scope: string, teamId: string): Promise<TeamsView>;
  teamsAudit(org: string, scope: string, before: string | null): Promise<AuditPage>;
}
