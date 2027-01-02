// The person and their settings (spec §5): the cluster's person_settings on Acme, <data>/v2/me.json standalone,
// both behind GET /api/v2/me and PATCH /api/v2/me/settings{rev, patch}. Until the gateway (stage E) serves them the
// source is a stub behind the same interface: defaults, kept in memory.

import { LOCAL_PERSON } from '@/next/core/persist';
import { createStore, useStore } from '@/next/core/store';
import { clusterApi } from '@/next/core/net/machine';
import { getPage, sendJson } from '@/next/core/net/http';
import type { MachineId } from '@/next/protocol/v2';
import { keepRead, keptRead, readGeneration } from '@/next/stores/kept-reads';

/** The recognition models of dictation: the machine's own, OpenAI's, Yandex's. */
export const VOICE_ENGINE_IDS = ['local', 'chatgpt', 'openai', 'yandex'] as const;
export type VoiceEngineId = (typeof VOICE_ENGINE_IDS)[number];

/** A word dictation gets wrong: how it is written and, optionally, how it is heard. */
export interface VoiceWord {
  word: string;
  heard: string[];
}

/** The dictionary's limits, as the runtime keeps them (internal/wire/me.go). */
export const VOICE_LIMITS = { words: 200, wordLen: 64, heard: 10 } as const;

export interface VoiceSettings {
  engine: VoiceEngineId;
  words: VoiceWord[];
  /**
   * The person agreed that the ChatGPT plan's model gets the recording in pieces while they speak, so the words come at
   * once; false: they said no; absent: never asked. Without a yes it gets it whole, after the stop.
   */
  live?: boolean;
}

/**
 * The settings with another model picked. The plan's line says that the recording goes to ChatGPT while the person
 * speaks, so picking it is the yes to that; an account that had picked it before keeps what it agreed to then, and a no
 * once given stays a no.
 */
export const withVoiceEngine = (voice: VoiceSettings, engine: VoiceEngineId): VoiceSettings =>
  engine === 'chatgpt' && voice.engine !== 'chatgpt'
    ? { ...voice, engine, live: voice.live ?? true }
    : { ...voice, engine };

export const NOTICE_COLORS = ['contrast', 'theme'] as const;
export type TNoticeColor = (typeof NOTICE_COLORS)[number];

export const VOICE_MASCOTS = ['h', 'face'] as const;
/** The voice agent's head in the field: `h` — the «h» (the default), `face` — «Головка». */
export type TVoiceMascot = (typeof VOICE_MASCOTS)[number];

export interface PersonSettings {
  uiVersion: 'legacy' | 'next';
  locale: 'ru' | 'en';
  density: 'compact' | 'full';
  textSize: 's' | 'm' | 'l';
  /** What pops up (notices, toasts): `contrast` — the other of the theme (dark on light, light on dark); `theme` — the
   *  theme's own. */
  noticeColor: TNoticeColor;
  /** The voice agent's head in the field while the voice is on. */
  voiceMascot: TVoiceMascot;
  enterSends: boolean;
  sendImmediately: boolean;
  defaultMachine: MachineId | null;
  notify: { types: string[]; sound: boolean; dnd: boolean };
  quickPrompts: string[];
  /** The shortcuts the person changed: an action's id to its shortcuts (features/keys); an empty list turns it off. */
  keys: Record<string, string[]>;
  voice: VoiceSettings;
  /** The Moscow hour the person's day starts at (0–23): «today» of the agent's spend counts from it. */
  dayStartHour: number;
  /** When the person's weekly and monthly limit windows reset (Settings → Models → Limit reset). */
  limitReset: LimitResetSettings;
  /** Selected provider account per provider/profile key ("auto" or "<machineId>[:<account>]"). */
  providerAccounts: Record<string, string>;
  /** The sidebar menu's layout (features/sidebar/nav-layout): empty lists are the default one. */
  nav: NavSettings;
  /** The choices a page keeps in its browser too, for every device (stores/synced-prefs.ts). */
  prefs: PrefsSettings;
}

/** Weekly and monthly limit reset schedule kept in the Hub (`person_settings`). */
export interface LimitResetSettings {
  weekDay: number; // 0..6 (Mon..Sun)
  weekTime: string; // HH:MM
  monthDay: number; // 1..31
  monthTime: string; // HH:MM
}

export const DEFAULT_LIMIT_RESET: LimitResetSettings = {
  weekDay: 0,
  weekTime: '03:00',
  monthDay: 1,
  monthTime: '03:00',
};

/** The browser-kept choices: the browser's own value of each by its key; `synced` once a page moved its ones in. */
export interface PrefsSettings {
  synced: boolean;
  values: Record<string, string>;
}

/** The sidebar menu's layout: a key is an item («newChat», «search», «designly», «apps») or an app («app:<id>»). */
export interface NavSettings {
  /** The top level, in order; an app's key here stands at the top level instead of under «Приложения». */
  order: string[];
  /** The keys not shown, at the top level or under «Приложения». */
  hidden: string[];
  /** The order of the apps under «Приложения» (ids), above the ones it does not name. */
  apps: string[];
}

export interface Me {
  email: string | null;
  name: string | null;
  settings: PersonSettings;
  rev: number;
}

/** Whose browser data this is: the account's e-mail, or the one local person of a standalone runtime. */
export const personKey = (me: Me): string => me.email ?? LOCAL_PERSON;

export type MeState =
  | { k: 'loading' }
  | { k: 'ready'; me: Me }
  | { k: 'signed-out' }
  | { k: 'failed'; code: 'timeout' | 'network' | 'http' };

export const DEFAULT_SETTINGS: PersonSettings = {
  uiVersion: 'next',
  locale: 'ru',
  density: 'compact',
  textSize: 'm',
  noticeColor: 'theme',
  voiceMascot: 'h',
  enterSends: true,
  sendImmediately: false,
  defaultMachine: null,
  notify: { types: ['turn-finished', 'question', 'permission'], sound: false, dnd: false },
  quickPrompts: [],
  keys: {},
  voice: { engine: 'local', words: [] },
  dayStartHour: 3,
  limitReset: DEFAULT_LIMIT_RESET,
  providerAccounts: {},
  nav: { order: [], hidden: [], apps: [] },
  prefs: { synced: false, values: {} },
};

export type PatchResult =
  { r: 'accepted'; me: Me } | { r: 'refused'; code: 'conflict' | 'bad-request' } | { r: 'failed' };

export interface MeSource {
  load(): Promise<MeState>;
  patch(rev: number, patch: Partial<PersonSettings>): Promise<PatchResult>;
}

/** The stand-in until /api/v2/me exists: defaults, revisions in memory. */
export function localMeSource(initial: Partial<Me> = {}): MeSource {
  let me: Me = { email: null, name: null, settings: DEFAULT_SETTINGS, rev: 1, ...initial };
  return {
    load: async () => ({ k: 'ready', me }),
    patch: async (rev, patch) => {
      if (rev !== me.rev) return { r: 'refused', code: 'conflict' };
      me = { ...me, settings: { ...me.settings, ...patch }, rev: me.rev + 1 };
      return { r: 'accepted', me };
    },
  };
}

const SETTINGS_TIMEOUT_MS = 10000;

const isObj = (v: unknown): v is Record<string, unknown> =>
  typeof v === 'object' && v !== null && !Array.isArray(v);
const strOrNull = (v: unknown): v is string | null => v === null || typeof v === 'string';

/**
 * The strict reader of GET /api/v2/me and of the record a settings write answers. A record without its settings, its
 * revision or a person is not one: it throws, and the request reads as failed{http} (a runtime that is restarting
 * mid-upgrade, a proxy's page). A setting the runtime does not send yet (an older runtime of a rolling upgrade) is
 * the default; one of the wrong type is too, so one bad field never takes the page down.
 */
export function readMe(v: unknown): Me {
  if (!isObj(v) || !isObj(v.settings)) throw new Error('me: no settings');
  if (typeof v.rev !== 'number' || !Number.isFinite(v.rev)) throw new Error('me: no rev');
  const email = v.email ?? null;
  const name = v.name ?? null;
  if (!strOrNull(email) || !strOrNull(name)) throw new Error('me: bad person');
  const got = v.settings;
  const settings = { ...DEFAULT_SETTINGS } as Record<string, unknown>;
  for (const [key, def] of Object.entries(DEFAULT_SETTINGS)) {
    const val = got[key];
    if (val === undefined) continue;
    const same =
      def === null
        ? val === null || typeof val === 'string'
        : Array.isArray(def)
          ? Array.isArray(val)
          : typeof val === typeof def && (typeof def !== 'object' || isObj(val));
    if (same) settings[key] = isObj(def) && isObj(val) ? { ...def, ...val } : val;
  }
  return { email, name, settings: settings as unknown as PersonSettings, rev: v.rev };
}

/** GET /api/v2/me: 401 is the sign-in screen; a 404 (no stage E yet) falls back to the local stand-in, and so do
 *  the settings writes where PATCH /api/v2/me/settings is not served. The record goes through readMe: a record that is
 *  not one is a failure, which the page retries, never an exception. */
export function httpMeSource(fallback: MeSource = localMeSource()): MeSource {
  return {
    async load() {
      const res = await getPage(clusterApi('/me'), readMe, 10000);
      if ('ok' in res) return { k: 'ready', me: res.value };
      if (res.r === 'refused')
        return res.code === 'not-found' ? fallback.load() : { k: 'failed', code: 'http' };
      if (res.code !== 'http') return { k: 'failed', code: res.code };
      if (res.status === 401 || res.status === 403) return { k: 'signed-out' };
      return res.status === 404 ? fallback.load() : { k: 'failed', code: 'http' };
    },
    async patch(rev, patch) {
      const res = await sendJson(
        clusterApi('/me/settings'),
        { rev, patch },
        (v) => readMe(isObj(v) ? v.me : undefined),
        SETTINGS_TIMEOUT_MS,
      );
      if ('ok' in res) return { r: 'accepted', me: res.value };
      if (res.r === 'refused') {
        if (res.code === 'not-found') return fallback.patch(rev, patch);
        return res.code === 'conflict' || res.code === 'bad-request'
          ? { r: 'refused', code: res.code }
          : { r: 'failed' };
      }
      return { r: 'failed' };
    },
  };
}

// A kept profile can draw the shell, but its choices may predate edits from another device.
export const initialPrefsPending = createStore(false);
export const meStore = createStore<MeState>({ k: 'loading' });
export const useMe = (): MeState => useStore(meStore);

/** Whether Enter sends in the message field (Settings); until the settings are known it does, as it always has. */
export const useEnterSends = (): boolean => {
  const me = useMe();
  return me.k === 'ready' ? me.me.settings.enterSends : true;
};

/** The Moscow hour the person's day starts at (Settings); until the settings are known, the default one. */
export const useDayStartHour = (): number => {
  const me = useMe();
  return me.k === 'ready' ? me.me.settings.dayStartHour : DEFAULT_SETTINGS.dayStartHour;
};

/** The voice agent's head (Settings → Voice); until the settings are known, the default one. */
export const useVoiceMascot = (): TVoiceMascot => {
  const me = useMe();
  const kind = me.k === 'ready' ? me.me.settings.voiceMascot : DEFAULT_SETTINGS.voiceMascot;
  return VOICE_MASCOTS.includes(kind) ? kind : DEFAULT_SETTINGS.voiceMascot;
};

/** The dictation's settings: the model and the person's words; until the settings are known, the machine's own model. */
export const useVoiceSettings = (): VoiceSettings => {
  const me = useMe();
  return me.k === 'ready' ? me.me.settings.voice : DEFAULT_SETTINGS.voice;
};

/** The same, read once (a dictation that begins). */
export const voiceSettings = (): VoiceSettings => {
  const st = meStore.get();
  return st.k === 'ready' ? st.me.settings.voice : DEFAULT_SETTINGS.voice;
};

let source: MeSource = localMeSource();

export function setMeSource(next: MeSource): void {
  source = next;
}

/** Finished turns fold; «full» was the old default, saved with every other setting, and no page
 *  offers the switch yet: a saved «full» is that default. Goes when the settings get the switch. */
const folded = (st: MeState): MeState =>
  st.k === 'ready' && st.me.settings?.density === 'full'
    ? { ...st, me: { ...st.me, settings: { ...st.me.settings, density: 'compact' } } }
    : st;

export async function loadMe(): Promise<MeState> {
  const owner = readGeneration();
  const request = source;
  const before = meStore.get();
  let st: MeState;
  try {
    st = folded(await request.load());
  } catch {
    // A source that throws (a stand-in, a reader's bug) is a failure like any other, never a page stuck on it.
    st = { k: 'failed', code: 'http' };
  }
  const current = meStore.get();
  if (owner !== readGeneration() || request !== source) return current;
  // A settings write can finish while a conflict reload is still in flight.
  // A kept value present at the start is never proof against the live read.
  if (
    current !== before &&
    current.k === 'ready' &&
    st.k === 'ready' &&
    personKey(current.me) === personKey(st.me) &&
    current.me.rev > st.me.rev
  )
    return current;
  // a live me is kept for the next page; a failed read leaves the one the page shows (kept or live) in place.
  if (st.k === 'ready') keepRead('me', st.me);
  if (st.k !== 'failed' || meStore.get().k !== 'ready') meStore.set(st);
  return st;
}

/** The me the last page read for the person, through readMe again; null when none is kept or it is someone else's. */
export function keptMe(person: string): Me | null {
  const raw = keptRead<unknown>('me');
  if (raw === undefined) return null;
  try {
    const me = readMe(raw);
    return personKey(me) === person ? me : null;
  } catch {
    return null;
  }
}

/** Pessimistic: the settings change on the source's answer; a conflict reloads and reports it. */
export async function patchSettings(patch: Partial<PersonSettings>): Promise<PatchResult> {
  const st = meStore.get();
  if (st.k !== 'ready') return { r: 'failed' };
  const owner = readGeneration();
  const request = source;
  const res = await request.patch(st.me.rev, patch);
  const current = meStore.get();
  if (
    owner !== readGeneration() ||
    request !== source ||
    current.k !== 'ready' ||
    personKey(current.me) !== personKey(st.me)
  )
    return { r: 'failed' };
  if (res.r === 'accepted') {
    if (personKey(res.me) !== personKey(st.me)) return { r: 'failed' };
    if (res.me.rev < current.me.rev) return res;
    meStore.set({ k: 'ready', me: res.me });
    keepRead('me', res.me);
  } else if (res.r === 'refused' && res.code === 'conflict') await loadMe();
  return res;
}
