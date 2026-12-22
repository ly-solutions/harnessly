// The registry of the model providers a person connects by API (internal/extproviders) as the page reads and
// changes it. A key goes one way only: out in the body of a POST or PATCH; the answers say only whether one is kept.
import { getPage, sendBody, sendJson, sendPage } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { answer, bool, isObj, list, num, obj, opt, str } from '@/next/features/settings/platform-answer';
import type { TLang } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;
/** The machine asks the provider over the internet: a check is given longer than a write. */
const CHECK_TIMEOUT_MS = 40_000;

export const EXT_API = { openai: 'openai', anthropic: 'anthropic', higgsfield: 'higgsfield' } as const;
export type TExtApi = (typeof EXT_API)[keyof typeof EXT_API];

/** The levels of reasoning a model may take (extproviders.ModelEfforts), in their order. */
export const EXT_EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] as const;
export type TExtEffort = (typeof EXT_EFFORTS)[number];

export interface IExtModel {
  id: string;
  label: string;
  /** The levels of reasoning it takes; none: the model has no choice. */
  efforts?: readonly TExtEffort[];
  effortKnown?: boolean;
  /** The one a chat starts on; '' is the model's own. */
  defaultEffort?: TExtEffort | '';
  /** The context window in tokens; 0 or absent: unknown. */
  window?: number;
  /** The list price in dollars per million input and output tokens (OpenRouter's catalog); absent: unknown. */
  inPrice?: number;
  outPrice?: number;
  /** The person added it; a refresh keeps it. */
  manual?: boolean;
  /** The person named it or gave it its levels; a refresh keeps what they gave. */
  edited?: boolean;
}

const isEffort = (v: unknown): v is TExtEffort =>
  typeof v === 'string' && (EXT_EFFORTS as readonly string[]).includes(v);

/** A variable a provider adds to the launch of an agent on it. A secret one comes without its value. */
export interface IExtEnvVar {
  name: string;
  value: string;
  secret: boolean;
  /** The machine has a value for it (always so for a plain one). */
  set: boolean;
}

/** A variable as it is sent: a secret one without a value keeps the value the safe has. */
export interface IExtEnvInput {
  name: string;
  secret: boolean;
  value?: string;
}

/** What the installation says of a provider, by the page's language; the runtime's own language where it is not given. */
export type TExtAbout = Partial<Record<TLang | 'any', string>>;

export interface IExtProvider {
  id: string;
  name: string;
  baseUrl: string;
  host: string;
  api: TExtApi;
  /** The preset it was made from; '' for an address of the person's own. */
  preset: string;
  hasKey: boolean;
  models: readonly IExtModel[];
  /** What the accounts of one provider share; '' from a runtime that keeps one account of a provider. */
  group: string;
  /** The account of its provider that is used where none is named. */
  isDefault: boolean;
  /** It comes from the team's environment: shown, checked and chosen, but changed only in the hub. */
  managed: boolean;
  /** The variables of a launch of Claude Code on it. */
  env: readonly IExtEnvVar[];
  /** The account's own HTTP proxy ('' for the machine's), its password hidden. */
  proxy: string;
  /** It is in the person's list in the hub: its removal reaches their other machines. */
  shared?: boolean;
  /** Only a provider of the installation has it (docs/hub/installation.md). */
  about?: TExtAbout;
}

/** An account that does not travel, or not yet, and why in the runtime's words. Never a key: names and reasons only. */
export interface IExtSyncLeft {
  id: string;
  name: string;
  reason: string;
  message: string;
}

/** The sync of one of the person's lists over their machines (cmd/runtime syncView): the accounts here, the connections
 *  and the memory in person-sync-api.ts. */
export interface IExtSync {
  on: boolean;
  /** The machine's environment set it: the switch is only shown. */
  pinned: boolean;
  /** off, starting, ok, older-hub, refused, away, idle or failed; the page only styles by it and shows the message. */
  state: string;
  message: string;
  /** When the machine was in step last (ms); 0: never. */
  at: number;
  /** When this answer was read, by the device's clock. */
  readAt: number;
  /** What stays on this machine. */
  here: readonly IExtSyncLeft[];
  /** What this machine has not taken yet. */
  waiting: readonly IExtSyncLeft[];
}

export interface IExtPreset {
  id: string;
  name: string;
  baseUrl: string;
  api: TExtApi;
  /** Where the vendor gives out keys; '' when the preset names no page. */
  keyUrl: string;
  /** Only a preset of the installation has it (docs/hub/installation.md). */
  about?: TExtAbout;
}

/** What a check of the connection found: the models on success, else the reason in the runtime's words. */
export interface IExtCheck {
  ok: boolean;
  reason: string;
  message: string;
  models: readonly IExtModel[];
}

export interface IExtRegistry {
  providers: readonly IExtProvider[];
  presets: readonly IExtPreset[];
  /** The runtime keeps several accounts of one provider (an older one keeps one). */
  accounts: boolean;
  /** The runtime starts Claude Code chats on an Anthropic-compatible provider, with the variables typed for it. */
  launch: boolean;
  /** Absent from an older runtime and on a machine whose safe is its own. */
  sync?: IExtSync;
}

const readApi = (v: unknown): TExtApi => {
  if (v !== EXT_API.openai && v !== EXT_API.anthropic && v !== EXT_API.higgsfield)
    throw new Error('answer: api');
  return v;
};

const readModel = (v: unknown): IExtModel => {
  const o = obj(v, 'model');
  const id = str(o.id, 'model.id');
  const efforts = Array.isArray(o.efforts) ? o.efforts.filter(isEffort) : [];
  const defaultEffort = isEffort(o.defaultEffort) ? o.defaultEffort : '';
  const window = typeof o.window === 'number' && o.window > 0 ? o.window : 0;
  return {
    id,
    label: opt(o.label) || id,
    efforts,
    ...(o.effortKnown === true ? { effortKnown: true } : {}),
    defaultEffort,
    window,
    ...(typeof o.inPrice === 'number' && o.inPrice > 0 ? { inPrice: o.inPrice } : {}),
    ...(typeof o.outPrice === 'number' && o.outPrice > 0 ? { outPrice: o.outPrice } : {}),
    manual: o.manual === true,
    edited: o.edited === true,
  };
};

const readEnvVar = (v: unknown): IExtEnvVar => {
  const o = obj(v, 'env');
  return {
    name: str(o.name, 'env.name'),
    value: opt(o.value),
    secret: bool(o.secret, 'env.secret'),
    set: bool(o.set, 'env.set'),
  };
};

const readAbout = (o: Record<string, unknown>): { about?: TExtAbout } => {
  const texts = isObj(o.texts) && isObj(o.texts.description) ? o.texts.description : {};
  const about: TExtAbout = {};
  for (const [lang, text] of [
    ['en', opt(texts.en)],
    ['ru', opt(texts.ru)],
    ['any', opt(o.description)],
  ] as const)
    if (text !== '') about[lang] = text;
  return Object.keys(about).length > 0 ? { about } : {};
};

/** The installation's words in the page's language; '' when it says nothing. */
export const aboutIn = (about: TExtAbout | undefined, lang: TLang): string =>
  about?.[lang] ?? about?.any ?? about?.en ?? about?.ru ?? '';

const readProvider = (v: unknown): IExtProvider => {
  const o = obj(v, 'provider');
  return {
    id: str(o.id, 'id'),
    name: str(o.name, 'name'),
    baseUrl: str(o.baseUrl, 'baseUrl'),
    host: str(o.host, 'host'),
    api: readApi(o.api),
    preset: opt(o.preset),
    hasKey: bool(o.hasKey, 'hasKey'),
    models: list(o.models, 'models', readModel),
    group: opt(o.group),
    isDefault: o.default === true,
    managed: o.managed === true,
    // An older runtime keeps no variables and sends none.
    env: o.env === undefined || o.env === null ? [] : list(o.env, 'env', readEnvVar),
    proxy: opt(o.proxy),
    ...(o.shared === true ? { shared: true } : {}),
    ...readAbout(o),
  };
};

const readLeft = (v: unknown): IExtSyncLeft => {
  const o = obj(v, 'left');
  const id = opt(o.id);
  return { id, name: opt(o.name) || id, reason: opt(o.reason), message: opt(o.message) };
};

export const readSync = (v: unknown): IExtSync => {
  const o = obj(v, 'sync');
  return {
    on: bool(o.on, 'sync.on'),
    pinned: o.pinned === true,
    state: opt(o.state),
    message: opt(o.message),
    at: typeof o.at === 'number' ? o.at : 0,
    readAt: Date.now(),
    here: Array.isArray(o.here) ? list(o.here, 'sync.here', readLeft) : [],
    waiting: Array.isArray(o.waiting) ? list(o.waiting, 'sync.waiting', readLeft) : [],
  };
};

const readPreset = (v: unknown): IExtPreset => {
  const o = obj(v, 'preset');
  return {
    id: str(o.id, 'id'),
    name: str(o.name, 'name'),
    baseUrl: str(o.baseUrl, 'baseUrl'),
    api: readApi(o.api),
    keyUrl: opt(o.keyUrl),
    ...readAbout(o),
  };
};

const readCheck = (o: Record<string, unknown>): IExtCheck => ({
  ok: bool(o.ok, 'ok'),
  reason: opt(o.reason),
  message: opt(o.message),
  models: list(o.models, 'models', readModel),
});

const readOne = answer((o) => readProvider(o.provider));

const url = (machine: MachineId, rest = '') => runtimePath(platformPath(`/ext-providers${rest}`), machine);
const of = (id: string) => `/${encodeURIComponent(id)}`;

/** GET <platform>/ext-providers as the runtime answers it. */
export const readExtRegistry = answer((o): IExtRegistry => ({
  providers: list(o.providers, 'providers', readProvider),
  presets: list(o.presets, 'presets', readPreset),
  accounts: o.accounts === true,
  launch: o.launch === true,
  ...(o.sync === undefined || o.sync === null ? {} : { sync: readSync(o.sync) }),
}));

export const loadExtProviders = (machine: MachineId) => getPage(url(machine), readExtRegistry, TIMEOUT_MS);

export const readSynced = answer((o) => readSync(o.sync));
/** A round asks the hub and writes the keys one by one. */
export const SYNC_TIMEOUT_MS = 60_000;

/** The accounts of this machine follow the person's list, or not. */
export const turnExtSync = (machine: MachineId, on: boolean) =>
  sendBody('PUT', url(machine, '/sync'), { on }, readSynced, SYNC_TIMEOUT_MS);

/** One round now; the answer says how it went. */
export const syncExtProviders = (machine: MachineId) =>
  sendPage('POST', url(machine, '/sync'), readSynced, SYNC_TIMEOUT_MS);

export interface IExtDraft {
  name: string;
  baseUrl: string;
  api: TExtApi;
  preset: string;
  key: string;
  models: readonly IExtModel[];
  /** The account's own HTTP proxy; '' for none. */
  proxy?: string;
}

export const createExtProvider = (machine: MachineId, draft: IExtDraft) =>
  sendBody('POST', url(machine), draft, readOne, TIMEOUT_MS);

/** Changes what the patch names. A key that is '' is not sent: the kept one stays. */
export const patchExtProvider = (
  machine: MachineId,
  id: string,
  patch: Partial<Pick<IExtDraft, 'name' | 'baseUrl' | 'api' | 'key' | 'proxy'>> & {
    default?: true;
    env?: readonly IExtEnvInput[];
    /** The whole list of models, with what the person did to them. */
    models?: readonly IExtModel[];
  },
) => sendJson(url(machine, of(id)), patch, readOne, TIMEOUT_MS);

/** Claude Code's own proxy (its settings' ANTHROPIC_BASE_URL and key) becomes a connection like the others. */
export const adoptClaudeProxy = (machine: MachineId) =>
  sendPage('POST', url(machine, '/adopt-claude-proxy'), readOne, CHECK_TIMEOUT_MS);

export const removeExtProvider = (machine: MachineId, id: string) =>
  sendPage(
    'DELETE',
    url(machine, of(id)),
    answer(() => true),
    TIMEOUT_MS,
  );

/** Checks an address and a key before the provider is made. */
export const checkExtDraft = (
  machine: MachineId,
  draft: Pick<IExtDraft, 'baseUrl' | 'api' | 'key' | 'proxy'> & { id?: string },
) => sendBody('POST', url(machine, '/check'), draft, answer(readCheck), CHECK_TIMEOUT_MS);

/** Checks a kept provider with its kept key; the models it lists are kept by the machine. */
export const checkExtProvider = (machine: MachineId, id: string) =>
  sendPage('POST', url(machine, `${of(id)}/check`), answer(readCheck), CHECK_TIMEOUT_MS);

/** Asks the provider for its models again. `check` is how that went; without it the kept list came back. */
export const refreshExtModels = (machine: MachineId, id: string) =>
  getPage(
    url(machine, `${of(id)}/models?refresh=1`),
    answer((o) => ({
      models: list(o.models, 'models', readModel),
      check: o.check === undefined || o.check === null ? null : readCheck(obj(o.check, 'check')),
      at: o.at === undefined ? 0 : num(o.at, 'at'),
    })),
    CHECK_TIMEOUT_MS,
  );

/** The preset a local model server is made from (extproviders.PresetLocal): the page has its own card for it. */
export const LOCAL_PRESET = 'local';

/** A model server found on this machine or its network (extproviders.LocalServer). */
export interface ILocalServer {
  /** ollama, lmstudio, llamacpp, vllm or custom (an address the person typed). */
  kind: string;
  name: string;
  /** The address a provider is made with. */
  baseUrl: string;
  api: TExtApi;
  models: readonly IExtModel[];
  /** The context a loaded model runs with, in tokens; 0: the server did not say. */
  context: number;
}

export interface ILocalFound {
  servers: readonly ILocalServer[];
  /** How the typed address went; null when none was typed. */
  custom: { address: string; found: boolean } | null;
}

const readServer = (v: unknown): ILocalServer => {
  const o = obj(v, 'server');
  return {
    kind: str(o.kind, 'kind'),
    name: str(o.name, 'name'),
    baseUrl: str(o.baseUrl, 'baseUrl'),
    api: readApi(o.api),
    models: list(o.models, 'models', readModel),
    context: typeof o.context === 'number' && o.context > 0 ? o.context : 0,
  };
};

/** GET <platform>/ext-providers/local: the servers that answered, and the typed address when there is one. */
export const readLocalFound = answer((o): ILocalFound => ({
  servers: list(o.servers, 'servers', readServer),
  custom:
    o.custom === undefined || o.custom === null
      ? null
      : {
          address: str(obj(o.custom, 'custom').address, 'address'),
          found: obj(o.custom, 'custom').found === true,
        },
}));

/** Looks for the local model servers of the machine, and at `address` when the person typed one. */
export const discoverLocal = (machine: MachineId, address = '') =>
  getPage(
    url(machine, `/local${address === '' ? '' : `?address=${encodeURIComponent(address)}`}`),
    readLocalFound,
    TIMEOUT_MS,
  );
