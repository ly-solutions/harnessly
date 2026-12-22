// The person's connectors (internal/connectors, docs/connectors.md; the runtime's <platform>/connectors routes): the
// catalog drawn from each connector's description, the connections, and the actions outward the agents propose, which
// run only on the person's yes. A secret goes one way: the page sends it with the connect and never gets one back.
import { getPage, sendBody, sendPage, type PageOutcome } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { list, obj, optStr, str } from '@/next/features/connections/api';
import { locale } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;
/** Connecting and checking ask the service: a slow one gets more time. */
const CHECK_TIMEOUT_MS = 50_000;
/** The card's wait for a change of the proposals, a little over the runtime's 25 s. */
const WATCH_TIMEOUT_MS = 30_000;

export const CONNECTOR_KIND = {
  mail: 'mail',
  calendar: 'calendar',
  chat: 'chat',
  files: 'files',
  feed: 'feed',
  webhook: 'webhook',
} as const;
export type TConnectorKind = (typeof CONNECTOR_KIND)[keyof typeof CONNECTOR_KIND];
export const CONNECTOR_KINDS: readonly TConnectorKind[] = Object.values(CONNECTOR_KIND);

export const FIELD_TYPE = {
  text: 'text',
  url: 'url',
  email: 'email',
  number: 'number',
  path: 'path',
  password: 'password',
  choice: 'choice',
  choices: 'choices',
} as const;
export type TFieldType = (typeof FIELD_TYPE)[keyof typeof FIELD_TYPE];

export interface IChoice {
  value: string;
  label: string;
}

/** A field shown only while another (a choice) has one of these values. */
export interface IFieldWhen {
  field: string;
  values: readonly string[];
}

export interface IConnectorField {
  id: string;
  type: TFieldType;
  label: string;
  hint: string;
  placeholder: string;
  optional: boolean;
  defaultValue: string;
  choices: readonly IChoice[];
  secret: boolean;
  when: IFieldWhen | null;
  /** The choices come from the service: the form asks for them with the values filled in so far. */
  discover: boolean;
  /** A secret the machine makes itself (a webhook's key): the form does not ask it. */
  generate: boolean;
}

export type TSourceRouting = 'exclusive' | 'portable' | 'account';
const readRouting = (v: unknown): TSourceRouting | null =>
  v === 'exclusive' || v === 'portable' || v === 'account' ? v : null;

export interface IConnectorSpec {
  sourceRouting: TSourceRouting | null;
  id: string;
  kind: TConnectorKind;
  title: string;
  summary: string;
  /** How the sign-in goes when the form alone is not enough (keys first, then a QR code); '' when it is. */
  signIn: string;
  /** Why this machine cannot connect it, and who can change that; '' when it can. */
  unavailable: string;
  fields: readonly IConnectorField[];
  /** Declared operations, not proof that this account is allowed to perform them. */
  tools?: readonly string[];
  actions?: readonly string[];
}

export const CONNECTION_STATE = { ok: 'ok', error: 'error' } as const;

export interface IConnectorConn {
  id: string;
  connector: string;
  kind: TConnectorKind;
  name: string;
  account: string;
  state: string;
  error: string;
  /** What its source says the person should know while it works (a recipe with more pages than it reads). */
  warning: string;
  /** The step the person still has to do (a Telegram bot's pairing link), null when there is none. */
  next: IConnectorStep | null;
  /** What the person sees once, right after a connect or a reissue: the address, a generated secret. */
  shown: readonly IConnectorShown[];
  /** Names only, for reviewing an explicit transfer of existing credentials. */
  secrets: readonly string[];
  exactRecipe: boolean;
  remoteOnly: boolean;
  /** A new connection authorized hub storage, but ownership has not been confirmed yet. */
  hubPending: boolean;
  hubError?: string;
  /** The execution assignment, when reported by the hub. */
  hub: IConnectorHub | null;
}

/** Whether the hub still needs the person to log in to the provider: '' when it does not know. */
export const HUB_AUTH = {
  none: '',
  ok: 'ok',
  new: 'new',
  relogin: 'relogin',
  noPath: 'no_path',
  pending: 'pending',
} as const;
export type THubAuth = (typeof HUB_AUTH)[keyof typeof HUB_AUTH];

/** The hub's side of a connection: it keeps the state and picks the machine that runs it. */
export interface IConnectorHub {
  sourceRouting: TSourceRouting | null;
  managed: boolean;
  connection: string;
  machine: string;
  machineName: string;
  /** The machine that runs it is this one. */
  here: boolean;
  online: boolean;
  epoch: number;
  /** Unix ms of the last good attempt, 0 when none. */
  lastOk: number;
  /** Why no machine runs it ('' when one does). */
  waiting: string;
  auth: THubAuth;
}

export interface IConnectorStep {
  text: string;
  url: string;
  /** A picture to show with the text: a PNG data URL (a QR code to scan with a phone); '' when none. */
  image: string;
}

export interface IConnectorShown {
  label: string;
  value: string;
}

export interface IConnectorPair {
  name: string;
  value: string;
}

export const PROPOSAL_STATE = {
  waiting: 'waiting',
  done: 'done',
  failed: 'failed',
  declined: 'declined',
  expired: 'expired',
} as const;

export interface IOAuthProposal {
  catalogId: string;
  provider: string;
  serviceName: string;
  anotherAccountOf: string;
  accountName: string;
  extraScopes: boolean;
  serverId: string;
}

export interface IConnectorProposal {
  id: string;
  connection: string;
  name: string;
  title: string;
  args: readonly IConnectorPair[];
  why: string;
  conv: string;
  /** Whom it reaches, as trust keys; empty when the action cannot be trusted. */
  recipients: readonly string[];
  /** Present when the proposal asks the person to sign in via OAuth directly from the chat card. */
  oauth: IOAuthProposal | null;
  state: string;
  result: string;
}

/** The same account the hub already runs from another machine (a refusal `merge_proposed`). */
export interface IHubExisting {
  connection: string;
  name: string;
  machineName: string;
}

export interface IConnectorRefusal {
  refused: string;
  message: string;
  /** `consent_needed`: the fields whose values go to the hub's safe. */
  secrets?: readonly string[];
  /** `merge_proposed`: the connection the hub already runs. */
  existing?: IHubExisting;
}

export type TConnectorAnswer<T> = T | IConnectorRefusal;
export type TConnectorOutcome<T> = PageOutcome<TConnectorAnswer<T>>;

export const isConnectorRefusal = <T>(v: TConnectorAnswer<T>): v is IConnectorRefusal =>
  typeof v === 'object' && v !== null && 'refused' in v;

/** A word of the runtime in the page's language: {en, ru}, Russian falling back to English. */
const word = (v: unknown, what: string): string => {
  if (v === undefined || v === null) return '';
  const o = obj(v, what);
  const en = optStr(o.en, `${what}.en`);
  const ru = optStr(o.ru, `${what}.ru`);
  return locale() === 'ru' && ru !== '' ? ru : en;
};

const kindOf = (v: unknown): TConnectorKind => {
  const found = CONNECTOR_KINDS.find((k) => k === v);
  if (found === undefined) throw new Error('connectors: kind');
  return found;
};

const typeOf = (v: unknown): TFieldType => {
  const found = Object.values(FIELD_TYPE).find((k) => k === v);
  return found ?? FIELD_TYPE.text;
};

const readField = (v: unknown): IConnectorField => {
  const o = obj(v, 'field');
  return {
    id: str(o.id, 'field.id'),
    type: typeOf(o.type),
    label: word(o.label, 'field.label'),
    hint: word(o.hint, 'field.hint'),
    placeholder: optStr(o.placeholder, 'field.placeholder'),
    optional: o.optional === true,
    defaultValue: optStr(o.default, 'field.default'),
    choices: list(o.choices, 'field.choices', (c) => {
      const co = obj(c, 'choice');
      return { value: str(co.value, 'choice.value'), label: word(co.label, 'choice.label') };
    }),
    secret: o.secret === true,
    when:
      o.when === undefined || o.when === null
        ? null
        : (() => {
            const w = obj(o.when, 'field.when');
            return {
              field: str(w.field, 'when.field'),
              values: list(w.values, 'when.values', (x) => str(x, 'when.value')),
            };
          })(),
    discover: o.discover === true,
    generate: o.generate === true,
  };
};

/** Whether a field is asked with these values: a field with when only while its choice has one of the values. */
export const fieldShown = (
  fields: readonly IConnectorField[],
  field: IConnectorField,
  values: Readonly<Record<string, string>>,
): boolean => {
  if (field.when === null) return true;
  const { field: other, values: allowed } = field.when;
  const set = (values[other] ?? '').trim();
  const value = set !== '' ? set : (fields.find((f) => f.id === other)?.defaultValue ?? '');
  return allowed.includes(value);
};

export const readSpec = (v: unknown): IConnectorSpec => {
  const o = obj(v, 'spec');
  return {
    sourceRouting: readRouting(o.sourceRouting),
    id: str(o.id, 'spec.id'),
    kind: kindOf(o.kind),
    title: word(o.title, 'spec.title'),
    summary: word(o.summary, 'spec.summary'),
    signIn: word(o.signIn, 'spec.signIn'),
    unavailable: word(o.unavailable, 'spec.unavailable'),
    fields: list(o.fields, 'spec.fields', readField),
    tools: list(o.tools, 'spec.tools', (v) => str(obj(v, 'tool').name, 'tool.name')),
    actions: list(o.actions, 'spec.actions', (v) => {
      const action = obj(v, 'action');
      return word(action.title, 'action.title') || str(action.name, 'action.name');
    }),
  };
};

export const readConnectorConn = (v: unknown): IConnectorConn => {
  const o = obj(v, 'connection');
  return {
    id: str(o.id, 'id'),
    connector: str(o.connector, 'connector'),
    kind: kindOf(o.kind),
    name: str(o.name, 'name'),
    account: optStr(o.account, 'account'),
    state: str(o.state, 'state'),
    error: optStr(o.error, 'error'),
    warning: optStr(o.warning, 'warning'),
    next: readStep(o.next),
    shown: list(o.shown, 'shown', (v) => {
      const so = obj(v, 'shown');
      return { label: word(so.label, 'shown.label'), value: str(so.value, 'shown.value') };
    }),
    remoteOnly: o.remoteOnly === true,
    secrets: list(o.secrets, 'secrets', (v) => str(v, 'secret field')),
    exactRecipe:
      o.connector === 'mcp-recipe' &&
      typeof o.config === 'object' &&
      o.config !== null &&
      'server' in o.config &&
      typeof o.config.server === 'string' &&
      o.config.server.startsWith('account:mcp:'),
    hubPending: o.hubPending === true,
    hubError: optStr(o.hubError, 'hubError'),
    // Write responses may have the durable hub ID without the live assignment from the listing.
    hub: readHub(o.hub ?? (o.hubId ? { managed: true, connection: o.hubId } : null)),
  };
};

const authOf = (v: unknown): THubAuth => Object.values(HUB_AUTH).find((a) => a === v) ?? HUB_AUTH.none;

const readHub = (v: unknown): IConnectorHub | null => {
  if (v === undefined || v === null) return null;
  const o = obj(v, 'hub');
  return {
    sourceRouting: readRouting(o.sourceRouting),
    managed: o.managed === true,
    connection: optStr(o.connection, 'hub.connection'),
    machine: optStr(o.machine, 'hub.machine'),
    machineName: optStr(o.machineName, 'hub.machineName'),
    here: o.here === true,
    online: o.online !== false,
    epoch: typeof o.epoch === 'number' ? o.epoch : 0,
    lastOk: typeof o.lastOk === 'number' ? o.lastOk : 0,
    waiting: optStr(o.waiting, 'hub.waiting'),
    auth: authOf(o.auth),
  };
};

const readStep = (v: unknown): IConnectorStep | null => {
  if (v === undefined || v === null) return null;
  const o = obj(v, 'next');
  const image = optStr(o.image, 'next.image');
  return {
    text: word(o.text, 'next.text'),
    url: optStr(o.url, 'next.url'),
    // Only a PNG of our own runtime is drawn: never an address a page would fetch.
    image: image.startsWith('data:image/png;base64,') ? image : '',
  };
};

const readOAuthProposal = (v: unknown): IOAuthProposal | null => {
  if (v === undefined || v === null) return null;
  const o = obj(v, 'oauth');
  return {
    catalogId: str(o.catalogId, 'oauth.catalogId'),
    provider: optStr(o.provider, 'oauth.provider'),
    serviceName: optStr(o.serviceName, 'oauth.serviceName'),
    anotherAccountOf: optStr(o.anotherAccountOf, 'oauth.anotherAccountOf'),
    accountName: optStr(o.accountName, 'oauth.accountName'),
    extraScopes: o.extraScopes === true,
    serverId: optStr(o.serverId, 'oauth.serverId'),
  };
};

export const readProposal = (v: unknown): IConnectorProposal => {
  const o = obj(v, 'proposal');
  return {
    id: str(o.id, 'id'),
    connection: str(o.connection, 'connection'),
    name: optStr(o.name, 'name'),
    title: word(o.title, 'title'),
    args: list(o.args, 'args', (a) => {
      const ao = obj(a, 'arg');
      return { name: str(ao.name, 'arg.name'), value: optStr(ao.value, 'arg.value') };
    }),
    why: optStr(o.why, 'why'),
    conv: optStr(o.conv, 'conv'),
    recipients:
      o.recipients === undefined || o.recipients === null
        ? []
        : list(o.recipients, 'recipients', (r) => str(r, 'recipient')),
    oauth: readOAuthProposal(o.oauth),
    state: str(o.state, 'state'),
    result: optStr(o.result, 'result'),
  };
};

const readRefusalBody = (refused: string, o: Record<string, unknown>): IConnectorRefusal => {
  const out: IConnectorRefusal = { refused, message: optStr(o.message, 'message') };
  const secrets =
    o.secrets === undefined || o.secrets === null
      ? null
      : list(o.secrets, 'secrets', (x) => str(x, 'secret'));
  const existing = o.existing === undefined || o.existing === null ? null : obj(o.existing, 'existing');
  return {
    ...out,
    ...(secrets === null ? {} : { secrets }),
    ...(existing === null
      ? {}
      : {
          existing: {
            connection: str(existing.connection, 'existing.connection'),
            name: optStr(existing.name, 'existing.name'),
            machineName: optStr(existing.machineName, 'existing.machineName'),
          },
        }),
  };
};

const orRefusal =
  <T>(read: (o: Record<string, unknown>) => T) =>
  (v: unknown): TConnectorAnswer<T> => {
    const o = obj(v, 'answer');
    const why = typeof o.error === 'string' ? o.error : typeof o.refused === 'string' ? o.refused : null;
    if (why !== null) return readRefusalBody(why, o);
    return read(o);
  };

export interface IConnectorsList {
  catalog: readonly IConnectorSpec[];
  connections: readonly IConnectorConn[];
  /** The connectors that have default rules (internal/connectors/rules). */
  ruled: readonly string[];
  /** Whether non-Direct connector actions wait for a confirmation card in chat (default false: read-write directly). */
  confirmActions?: boolean;
  /** The runtime supports hub storage for new sources, independent of reachability. */
  hubConfigured: boolean;
  /** The hub is answering now (manual storage changes are available). */
  hubAvailable: boolean;
  /** The person's connections the hub keeps that wait for a machine (an exclusive one whose machine is away): this
   * machine may take one by hand (stage 5). */
  hubWaiting: readonly IHubWaiting[];
}

/** A connection of another machine that waits for one. */
export interface IHubWaiting {
  connection: string;
  name: string;
  waiting: string;
  machineName: string;
}

const readHubWaiting = (v: unknown): IHubWaiting => {
  const o = obj(v, 'hubWaiting');
  return {
    connection: str(o.connection, 'hubWaiting.connection'),
    name: optStr(o.name, 'hubWaiting.name'),
    waiting: optStr(o.waiting, 'hubWaiting.waiting'),
    machineName: optStr(o.machineName, 'hubWaiting.machineName'),
  };
};

const readListing = orRefusal((o): IConnectorsList => ({
  catalog: list(o.catalog, 'catalog', readSpec),
  connections: list(o.connections, 'connections', readConnectorConn),
  ruled: o.ruled === undefined ? [] : list(o.ruled, 'ruled', (v) => str(v, 'ruled')),
  confirmActions: o.confirmActions === true,
  hubConfigured: o.hubConfigured === true,
  hubAvailable: o.hubAvailable === true,
  hubWaiting:
    o.hubWaiting === undefined || o.hubWaiting === null
      ? []
      : list(o.hubWaiting, 'hubWaiting', readHubWaiting),
}));
const readOne = orRefusal((o) => readConnectorConn(o.connection));
const readDone = orRefusal(() => true as const);
const readSigninUrl = orRefusal((o) => str(o.url, 'url'));
const readChoices = orRefusal((o) =>
  list(o.choices, 'choices', (c): IChoice => {
    const co = obj(c, 'choice');
    return { value: str(co.value, 'choice.value'), label: word(co.label, 'choice.label') };
  }),
);
/** The chats whose agent asks to turn notifications on (harnessly push ask), each with why. */
const readPushAsk = (v: unknown): Readonly<Record<string, string>> => {
  if (v === undefined || v === null) return {};
  const o = obj(v, 'pushAsk');
  const out: Record<string, string> = {};
  for (const [conv, ask] of Object.entries(o)) out[conv] = optStr(obj(ask, 'pushAsk.item').why, 'why');
  return out;
};

const readProposals = orRefusal((o) => ({
  proposals: list(o.proposals, 'proposals', readProposal),
  rev: optStr(o.rev, 'rev'),
  pushAsk: readPushAsk(o.pushAsk),
  /** How many devices get the machine's notifications; -1 when push is off there (or the runtime is older). */
  pushDevices: typeof o.pushDevices === 'number' ? o.pushDevices : -1,
}));
const readAnswered = orRefusal((o) => readProposal(o.proposal));

const path = (machine: MachineId, rest: `/${string}`) => runtimePath(platformPath(rest), machine);
const one = (id: string, rest = ''): `/${string}` => `/connectors/${encodeURIComponent(id)}${rest}`;

export const loadConnectors = (machine: MachineId) =>
  getPage(path(machine, '/connectors'), readListing, TIMEOUT_MS);

export interface IConnectorInput {
  /** Set only by a create form that disclosed the hub safe before submission. */
  hubStorage?: true;
  connector: string;
  name: string;
  values: Readonly<Record<string, string>>;
}

/** Checks the values against the service and keeps the connection; nothing is kept when the check fails. */
export const connectConnector = (machine: MachineId, input: IConnectorInput) =>
  sendBody('POST', path(machine, '/connectors'), input, readOne, CHECK_TIMEOUT_MS);

export interface IDiscoverInput {
  connector: string;
  field: string;
  values: Readonly<Record<string, string>>;
}

/** The choices of a discovered field (an account's calendars) from the values filled in so far; nothing is kept. */
export const discoverConnector = (machine: MachineId, input: IDiscoverInput) =>
  sendBody('POST', path(machine, '/connectors/discover'), input, readChoices, CHECK_TIMEOUT_MS);

export const checkConnector = (machine: MachineId, id: string) =>
  sendPage('POST', path(machine, one(id, '/check')), readOne, CHECK_TIMEOUT_MS);

/** New values of the connection's generated secrets: the old ones stop working at once, the new ones are shown once. */
export const reissueConnector = (machine: MachineId, id: string) =>
  sendPage('POST', path(machine, one(id, '/reissue')), readOne, TIMEOUT_MS);

export const removeConnector = (machine: MachineId, id: string) =>
  sendPage('DELETE', path(machine, one(id)), readDone, TIMEOUT_MS);

/** The proposals waiting for the person; with rev, the answer waits until they move from it. */
export const loadConnectorProposals = (machine: MachineId, rev: string) =>
  getPage(
    path(machine, rev === '' ? '/connector-actions' : `/connector-actions?rev=${encodeURIComponent(rev)}`),
    readProposals,
    rev === '' ? TIMEOUT_MS : WATCH_TIMEOUT_MS,
  );

export const ANSWER_VERB = { approve: 'approve', decline: 'decline' } as const;
export type TAnswerVerb = (typeof ANSWER_VERB)[keyof typeof ANSWER_VERB];

/** The person's yes or no: a yes runs the action exactly as shown; trust also lets the agent reach its recipients
 * without a card from now on. */
export const answerConnectorProposal = (machine: MachineId, id: string, verb: TAnswerVerb, trust = false) =>
  sendPage(
    'POST',
    path(
      machine,
      `/connector-actions/${encodeURIComponent(id)}/${verb}${trust && verb === 'approve' ? '?trust=1' : ''}`,
    ),
    readAnswered,
    CHECK_TIMEOUT_MS,
  );

export interface IProposalSignIn {
  authUrl: string;
  serverId: string;
}

const readProposalSignIn = (v: unknown): TConnectorAnswer<IProposalSignIn> => {
  const o = obj(v, 'signin');
  const refused = optStr(o.error, 'error');
  if (refused !== '') return readRefusalBody(refused, o);
  return { authUrl: str(o.authUrl, 'authUrl'), serverId: str(o.serverId, 'serverId') };
};

/** Starts OAuth sign-in for an agent's OAuth proposal card in the chat. */
export const startProposalSignIn = (machine: MachineId, id: string, origin: string, returnTo: string) =>
  sendBody(
    'POST',
    path(machine, `/mcp/proposal/${encodeURIComponent(id)}/start-signin`),
    { origin, returnTo },
    readProposalSignIn,
    CHECK_TIMEOUT_MS,
  );

/** A default rule of a connection (internal/connectors/rules): what to do with its events, one switch. */
export interface IConnectorRule {
  id: string;
  title: string;
  summary: string;
  on: boolean;
  /** The words the person can change; null for a rule without them. */
  keywords: readonly string[] | null;
}

const readRule = (v: unknown): IConnectorRule => {
  const o = obj(v, 'rule');
  return {
    id: str(o.id, 'rule.id'),
    title: word(o.title, 'rule.title'),
    summary: word(o.summary, 'rule.summary'),
    on: o.on === true,
    keywords:
      o.keywords === undefined || o.keywords === null
        ? null
        : list(o.keywords, 'rule.keywords', (k) => str(k, 'rule.keyword')),
  };
};
const readRules = orRefusal((o) => list(o.rules, 'rules', readRule));

export const loadConnectorRules = (machine: MachineId, id: string) =>
  getPage(path(machine, one(id, '/rules')), readRules, TIMEOUT_MS);

export interface IConnectorRuleInput {
  rule: string;
  on?: boolean;
  keywords?: readonly string[];
}

/** One switch or the words of one rule; the answer is every rule of the connection as it is now. */
export const setConnectorRule = (machine: MachineId, id: string, input: IConnectorRuleInput) =>
  sendBody('PUT', path(machine, one(id, '/rules')), input, readRules, TIMEOUT_MS);

export interface IConnectorHubInput {
  managed: boolean;
  /** The person agreed to copy the connection's secrets to the hub's safe. */
  consent?: boolean;
}

/** Hands the connection to the hub (or takes it back); the answer is the connection with its `hub`. A refusal
 * `consent_needed` or `merge_proposed` carries what to ask the person. */
export const setConnectorHub = (machine: MachineId, id: string, input: IConnectorHubInput) =>
  sendBody('POST', path(machine, one(id, '/hub')), input, readOne, CHECK_TIMEOUT_MS);

/** Joins the connection with the one the hub already runs for the same account; the connection of this machine goes. */
export const mergeConnectorHub = (machine: MachineId, id: string, connection: string) =>
  sendBody('POST', path(machine, one(id, '/hub/merge')), { connection }, readDone, CHECK_TIMEOUT_MS);

/** Moves a connection the hub keeps (its id given) to this machine, by hand: an exclusive one waiting for its machine. */
export const moveConnectorHub = (machine: MachineId, connection: string) =>
  sendBody('POST', path(machine, one(connection, '/hub/move')), {}, readDone, CHECK_TIMEOUT_MS);

/** The address where the person logs in to the provider through the hub. */
export const signinConnectorHub = (machine: MachineId, id: string) =>
  sendPage('POST', path(machine, one(id, '/hub/signin')), readSigninUrl, TIMEOUT_MS);

/** What the page asks of the person after the hub's answer: confirm the copy, confirm the merge, or nothing. */
export type THubStep = { k: 'consent'; secrets: readonly string[] } | { k: 'merge'; existing: IHubExisting };

export const hubStepOf = (r: IConnectorRefusal): THubStep | null => {
  if (r.refused === 'consent_needed') return { k: 'consent', secrets: r.secrets ?? [] };
  if (r.refused === 'merge_proposed' && r.existing !== undefined) return { k: 'merge', existing: r.existing };
  return null;
};
