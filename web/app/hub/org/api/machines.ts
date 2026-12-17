// Machines of a tenant or of the whole organization: the list, a machine's card and the actions on it. The paths of
// the live calls are `GET …/machines`, `PATCH /api/machines/{id}` (team, access), `POST …/restart`, `POST …/disable`,
// `POST …/enable` (hub-architecture §2.11). Money is USD per week for usage and RUB per month for a server.

import type { PendingMachine } from '../../../next/workspace-ui/access';

export type MachineState = 'online' | 'idle' | 'offline' | 'disabled';

/** What a machine is doing right now because someone asked it to (an action in flight, on the hub's side). */
export type MachineBusyKind = 'resize' | 'restart' | 'reboot' | 'drain' | 'off' | 'on';

export interface PersonRef {
  id: string;
  name: string;
}

export type AccessMode = 'owner' | 'team' | 'tenant' | 'pick';

/** How far a line of the list opens the machine (docs/hub/own-work.md, «Levels»): to watch, or to give it tasks too. */
export type AccessLevel = 'view' | 'tasks';

export interface MachineAccess {
  mode: AccessMode;
  /** For `pick`: who may use it, each with a level (absent: tasks). */
  people: (PersonRef & { level?: AccessLevel })[];
  /** For `team`: the team's level (absent: tasks). */
  teamLevel?: AccessLevel;
}

/** What `setMachineAccess` sends: the mode, the people of `pick`, and the levels where they are not tasks. */
export interface AccessChange {
  mode: AccessMode;
  personIds: string[];
  levels?: Record<string, AccessLevel>;
  teamLevel?: AccessLevel;
}

/** An amount in minor units (kopecks, cents) with its currency, as the provider prices it. */
export interface Money {
  amount: number;
  currency: string;
}

/** Which of the machine's capabilities the hub manages (null while the feature is off). */
export interface MachineManaged {
  budget: boolean;
  env: boolean;
  resources: boolean;
  access: boolean;
}

export interface OrgMachine {
  /** A pending confirmation in the viewer's administrative feed. Never persisted with the machine list. */
  trustRequest?: { requester?: string; reminder?: boolean; at: string };
  id: string;
  name: string;
  /** Whose it is; null for a shared one. */
  ownerName: string | null;
  /** The owner's user id when the hub says it (the card leaves them out of the people a machine is handed to). */
  ownerId?: string | null;
  /** The machine waits for its owner to accept it: their own data stays off it. `heldBy`: who may still control it. */
  awaitsOwner?: { heldBy: string | null } | null;
  /** What it is for («сборки и e2e»); null when nobody wrote it. */
  purpose: string | null;
  kind: 'personal' | 'shared';
  tenantId: string;
  tenantSlug: string;
  tenantName: string;
  teamId: string | null;
  teamName: string | null;
  state: MachineState;
  /** When it went offline or idle (RFC 3339); null while online. */
  since: string | null;
  /** The machine is switched off in the hub (disabled_at) — also `state: 'disabled'`, who and when for the hint. */
  disabledBy: string | null;
  disabledAt: string | null;
  busy: {
    kind: MachineBusyKind;
    chats?: number;
    /** The operation in flight on the hub (live); a drain or a restart without a provider call can be cancelled. */
    opId?: string;
    cancellable?: boolean;
  } | null;
  /** Chats running now; null while it is not reachable. */
  chats: number | null;
  /** 0..100; null while it is not reachable. */
  cpu: number | null;
  ram: number | null;
  disk: number | null;
  hw: { cores: number; ramGb: number; diskGb: number; note: string };
  /** A server the hub can resize and reboot (a rented VM); a laptop is changed on the laptop itself. */
  cloud: boolean;
  runnerVersion: string;
  runnerOutdated: boolean;
  /** USD for the last 7 days; null when the money is not visible to this role. */
  weekCostUsd: number | null;
  /** The rent per month in RUB for a cloud machine. */
  monthPriceRub: number | null;
  /** The viewer may change who uses it and restart it (a team lead and above). */
  canManage: boolean;
  /** The viewer may resize and disable it (a tenant's admin and above); `needs` is the hint when not. */
  canAdmin: boolean;
  /** The viewer may read its openings for debugging: the hub's own rule (its creator, who manages the tenant). */
  canSeeDebug?: boolean;
  /** The viewer may change who uses it: `canManage`, or its owner, whose work runs on it (docs/hub/own-work.md). */
  canShare?: boolean;
  /** The viewer may open it to someone only to watch (the level «смотреть»): it comes out with the owner's rule. */
  accessLevels?: boolean;
  needs: 'org_admin' | 'tenant_admin' | 'team_lead' | null;
  /** The viewer's own machine (the «Мои» group of a participant). */
  mine?: boolean;
  /** Chats in the last 7 days; null when the hub does not count them. */
  weekChats?: number | null;
  /** The system on it: «Ubuntu 24.04». */
  os?: string | null;
  /** The rented server: who rents it, which plan and what the provider charges. Absent on a laptop. */
  rent?: { provider: string; plan: string; price: Money | null } | null;
  managed?: MachineManaged | null;
  /** Trust on the hub origin, independent of the agent connection. */
  runtime?: 'ready' | 'needs_trust' | 'blocked';
  /** False when the hub only observes the machine: there is no runtime of it to open here. */
  opensRuntime?: boolean;
  /** The hostname the machine reported; machines of one server share it. */
  host?: string;
  /** The machine was registered but its agent has never connected (the hub's status `pending`). */
  pending?: boolean;
}

/** One agent of the machine as the agent reported it in its hello: installed or not, its version, whether it is signed in. */
export interface MachineAgent {
  provider: 'claude' | 'codex';
  installed: boolean;
  version: string | null;
  login: 'in' | 'out' | 'unknown';
}

/** What the machine's card shows beyond the list row (`GET /api/machines/{id}`: `machine` and `setup`). */
export interface MachineSetup {
  /** Explicitly allowed by the hub on this particular machine, independent of the organization role. */
  canTrust?: boolean;
  /** Whether the hub opens the machine's page: `needs_trust` waits for someone to say the machine is theirs. */
  runtime: 'ready' | 'needs_trust' | 'blocked';
  agents: MachineAgent[];
  /** How many items of the team's environment the machine reported as put in place; null: it has not reported. */
  env: { applied: number; total: number; reportedAt: string | null } | null;
  /** The accounts its agents worked on last (by provider); empty when no chat has run yet. */
  accounts: { provider: string; label: string; kind: string; plan: string }[];
}

export interface MachineGroup {
  key: string;
  name: string;
  /** «лид Аня», «админ Паша», «машины тенанта без команды». */
  sub: string;
  /** Where «Все N машин» leads (a tenant slug), when the group is a tenant of the organization. */
  tenantSlug: string | null;
  /** The tenant is pinned by the viewer (the filter «Закреплённые»). */
  pinned?: boolean;
  total: number;
  offline: number;
  idle: number;
  online: number;
  weekCostUsd: number | null;
  /** The machines loaded for the group, the ones with problems first. */
  machines: OrgMachine[];
}

export interface MachinesSummary {
  total: number;
  online: number;
  idleWeek: number;
  offline: number;
  chatsNow: number;
  /** Null: the hub does not count them. */
  chatsToday: number | null;
  /** Mean CPU of reachable machines, 0..100, and the hottest one. */
  cpuMean: number | null;
  hottest: { name: string; pct: number } | null;
  diskHot: { name: string; pct: number } | null;
  outdatedRunners: number;
  tenantsOffline: number;
  /** A short history of the share online and of chats, for the tiles' bars. */
  onlineSeries: number[];
  chatsSeries: number[];
  loadSeries: number[];
}

export interface MachinesList {
  summary: MachinesSummary;
  groups: MachineGroup[];
  /** The tenants for the filter of the organization's list (empty in a tenant). */
  tenants: { slug: string; name: string }[];
  /** Where the charts and logs of these machines are (ML Core); null when it is not connected. */
  mlCoreUrl: string | null;
}

export interface ResourcePlan {
  cores: number[];
  ramGb: number[];
  diskGb: number[];
  /** RUB per month. */
  price: { core: number; ramGb: number; diskGb: number };
  /** What is used now: the memory cannot go below it, the disk only grows. */
  usedRamGb: number;
  usedDiskGb: number;
}

export interface MachineDetail {
  machine: OrgMachine;
  /** The last 24 hours, newest last, 0..100. */
  series: { cpu: number[]; ram: number[]; disk: number[] };
  plan: ResourcePlan | null;
  access: MachineAccess;
  /** Who can be added to the access list. */
  candidates: PersonRef[];
  teamLabel: string | null;
  /** People who would get access with «команда» and «все в тенанте». */
  audience: { team: number | null; tenant: number };
  /** The provider's console for this server (the fallback when the hub cannot reach the machine). */
  consoleUrl?: string | null;
  /** Why the provider's plans could not be read; the resources editor then stays closed. */
  providerError?: string | null;
  /** What the machine reported to the hub; absent when the hub did not answer. */
  setup?: MachineSetup;
}

/** What a resize would cost: the new price per month and the difference from the current one. */
export interface ResourceQuote {
  price: Money | null;
  current: Money | null;
  delta: Money | null;
}

export interface MachineScopeArg {
  /** A tenant slug, or `all` for the organization. */
  scope: string;
}

export type RestartWhat = 'runner' | 'machine';
export type RestartWhen = 'now' | 'after_chats';

/** What moving a machine to another tenant does (`POST /api/machines/{id}/move`, also with `dry_run`). */
export interface MovePlan {
  from: { id: string; name: string };
  to: { id: string; name: string };
  /** The machine is already there: nothing changes. */
  noop: boolean;
  /** Labels of the team access that is dropped / assigned. */
  teamCleared: string | null;
  teamAssigned: string | null;
  /** Who loses access to the machine. */
  accessRevoked: string[];
  /** Spend limit rules of each tenant (and its teams): new spend counts against the target's. Machines are not capped. */
  limits: { fromRules: number; toRules: number };
  /** What stays as it was (id, key, history). */
  kept: string[];
}

/** What happens to the chats the machine copied for its previous owner: `move` hands them over, `keep` leaves them. */
export type OwnerHistory = 'move' | 'keep';

export interface MachinesApi {
  /** Pending machines of their owner, even if another machine is ready. An id requests access. */
  workspaceAccess(signal: AbortSignal, id?: string): Promise<PendingMachine[]>;
  /** A dry run: the plan of moving the machine to the tenant, nothing changes. */
  planMoveMachine(id: string, tenantId: string, teamId?: string): Promise<MovePlan>;
  /** Moves the machine to another tenant (the hub needs manage rights on both). */
  moveMachine(id: string, tenantId: string, teamId?: string): Promise<MovePlan>;
  machinesList(org: string, arg: MachineScopeArg): Promise<MachinesList>;
  machineDetail(id: string): Promise<MachineDetail>;
  resizeMachine(id: string, to: { cores: number; ramGb: number; diskGb: number }): Promise<MachineDetail>;
  /** The price of a resize, before it is applied. */
  quoteResources(id: string, to: { cores: number; ramGb: number; diskGb: number }): Promise<ResourceQuote>;
  restartMachine(id: string, what: RestartWhat, when: RestartWhen): Promise<MachineDetail>;
  /** Lets chats finish no longer: cancels a restart that waits for them. */
  cancelRestart(id: string): Promise<MachineDetail>;
  disableMachine(id: string): Promise<MachineDetail>;
  enableMachine(id: string): Promise<MachineDetail>;
  setMachineAccess(id: string, access: AccessChange): Promise<MachineDetail>;
  /** `PATCH /api/machines/{id}` with a name: the hub allows it to the owner of the tenant's space. */
  renameMachine(id: string, name: string): Promise<MachineDetail>;
  /** `DELETE /api/machines/{id}`: its key stops working and it leaves the list (the owner of the tenant's space). */
  removeMachine(id: string): Promise<void>;
  /** `POST /api/machines/{id}/owner`: the owner of the machine's space makes a member of it the machine's own owner. */
  assignMachineOwner(id: string, userId: string, history: OwnerHistory): Promise<MachineDetail>;
  /** `POST /api/machines/{id}/accept`: the machine's owner accepts it, and it gets their own data from now on. */
  acceptMachine(id: string): Promise<MachineDetail>;
  /** Where «Открыть» leads: the address of the machine's runtime (`GET /api/machines/{id}/open`). */
  openMachine(id: string): Promise<{ url: string }>;
  /** `POST /api/machines/{id}/trust`: the tenant's owner lets the hub open this machine on its own origin. */
  trustMachine(id: string): Promise<void>;
  /** `POST /api/machines/{id}/debug`: a role the owner's rule keeps out opens the machine for 30 minutes with a reason. */
  debugMachine(id: string, reason: string): Promise<void>;
  /** `GET /api/machines/{id}/debug`: who opened the machine for debugging and why (its owner, admins, managers). */
  debugOpenings(id: string): Promise<DebugOpening[]>;
  /** Starts a sign-in of the machine's agent by a link (the owner of the machine's tenant). */
  startAgentLogin(id: string, provider: MachineAgent['provider']): Promise<AgentLogin>;
  /** Hands the machine the code the provider showed after the sign-in. */
  sendLoginCode(id: string, loginId: string, code: string): Promise<void>;
  cancelAgentLogin(id: string, loginId: string): Promise<void>;
}

/** A sign-in of one of the machine's agents by a link (`POST /api/machines/{id}/agents/{provider}/login`); its later
 *  states come on the tenant's stream as `login` events (docs/hub/api.md). The credentials stay on the machine. */
export interface AgentLogin {
  id: string;
  provider: string;
  state: 'starting' | 'url' | 'waiting' | 'verifying' | 'done' | 'failed' | 'expired' | 'cancelled';
  /** The provider's sign-in page; the hub lets through only the provider's own hosts. */
  url: string | null;
  /** The provider shows a code after the sign-in, and the machine waits for it. */
  needsCode: boolean;
  error: string | null;
}

/** One debug opening of a machine (docs/hub/own-work.md, «Debug mode»). */
export interface DebugOpening {
  id: string;
  name: string;
  email: string;
  reason: string;
  at: string;
  until: string;
}
