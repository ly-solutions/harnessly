// «Проверка машины» from the runtime's <platform>/machine/checks: what may quietly not work on the machine (a missing
// program, ~/.local/bin off PATH, a voice model that cannot be downloaded…), each with the command that puts it right;
// and the two things only this browser knows: a page without https gets no microphone, and a microphone it was refused.
import { getPage, sendBody } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { locale, t, type TLang } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 25_000;
/** A fix may update the machine's programs: the runtime answers when they are in place. */
const FIX_TIMEOUT_MS = 10 * 60_000;

export interface IMachineCheck {
  id: string;
  ok: boolean;
  /** The runtime's own short name of the check, for a check this page has no words for. */
  title: string;
  /** What was seen: a version, a path, the error. */
  detail: string;
  /** The command that puts it right, '' when there is none. */
  fixCommand: string;
  /** The runtime does the fix itself, without root. */
  fixable: boolean;
  /** What the installation document says of the check (docs/hub/installation.md); absent without it. */
  description?: string;
  button?: string;
  texts?: Partial<Record<TCheckText, Partial<Record<TLang, string>>>>;
  /** A check of the installation's own: only its own button runs its fix. */
  source?: 'installation';
}

type TCheckText = 'title' | 'description' | 'button';

/** The checks this page has words for (next-settings.json: next.settings.checks.<id>, .hint). */
export const KNOWN_CHECKS = [
  'tmux',
  'git',
  'agent_cli',
  'git_identity',
  'local_bin_path',
  'cli',
  'linger',
  'ffmpeg',
  'voice_engine',
  'voice_download',
  'disk',
  'apps_boundary',
  'apps_boundary_kernel',
  'preview_dns',
  'launch_env_reserved',
  'installation_peers_off',
  'installation_setup_off',
  'installation_deviation',
  'pane_shell',
  'pane_program',
  'pane_keys',
  'https',
  'mic',
] as const;

export const isKnownCheck = (id: string): id is (typeof KNOWN_CHECKS)[number] =>
  KNOWN_CHECKS.includes(id as (typeof KNOWN_CHECKS)[number]);

/** The checks the runtime makes for each agent, `<check>_<cli>` (cmd/runtime/agent_checks.go, agent_clis.go): one text
 *  per check, with the agent's name in it. */
const AGENT_CHECK =
  /^(agent_login|agent_cli_old|agent_cli_new|agent_cli_version|agent_network|agent_proxy|agent_blocked)_(claude|codex|antigravity)$/;

const AGENT_NAMES: Readonly<Record<string, string>> = {
  claude: 'Claude Code',
  codex: 'Codex',
  antigravity: 'Antigravity',
};

/** The key of a check's words and what stands in them; null for a check this page has no words for. */
export const wordsOfCheck = (id: string): { key: string; agent: string } | null => {
  const found = AGENT_CHECK.exec(id);
  if (found) return { key: found[1], agent: AGENT_NAMES[found[2]] };
  return isKnownCheck(id) ? { key: id, agent: '' } : null;
};

/** In order and still worth a word: an agent newer than the versions harnessly was tested with. */
export const isNoteCheck = (c: IMachineCheck): boolean => c.ok && c.id.startsWith('agent_cli_new_');

/** Ids of the installation's own checks start with it. */
export const CUSTOM_CHECK_PREFIX = 'custom:';

/** What the installation wrote for a check in the page's language; '' when nothing. */
export const configuredText = (c: IMachineCheck, what: TCheckText): string => {
  const said = c.texts?.[what]?.[locale()];
  if (said) return said;
  // The runtime's pick is a text in the other language: the page's own words are better where it has some.
  if (c.source !== 'installation') return '';
  return (what === 'title' ? c.title : c[what]) ?? '';
};

/** The page's own words for a check; null for one it has none for. */
const ownWords = (c: IMachineCheck, part: '' | '.hint'): string | null => {
  const words = wordsOfCheck(c.id);
  return words ? t(`next.settings.checks.${words.key}${part}`, { agent: words.agent }) : null;
};

export const checkLabel = (c: IMachineCheck): string =>
  configuredText(c, 'title') || ownWords(c, '') || c.title;

export const checkHint = (c: IMachineCheck): string =>
  configuredText(c, 'description') || (ownWords(c, '.hint') ?? c.description ?? '');

/** A check of the installation's own, with a script of its own. */
export const isCustomCheck = (c: IMachineCheck): boolean => c.id.startsWith(CUSTOM_CHECK_PREFIX);

/** The one line under a check's name in the machine's list: what was seen when it is short, else a word of the page's. */
export const shortCheckSub = (c: IMachineCheck): string => {
  const said = configuredText(c, 'description');
  if (!c.ok) return said || t('next.settings.checks.failed');
  const seen = c.detail.length <= 36 ? c.detail : '';
  if (isCustomCheck(c)) return seen || said || t('next.settings.checks.passed');
  if (c.id.toLowerCase().includes('browser')) {
    const m = /Chrome\/([\d.]+)/i.exec(c.detail);
    return m ? `Chrome ${m[1].split('.')[0]}` : t('next.settings.design.installed');
  }
  return seen || t('next.settings.design.installed');
};

/** The checks «Fix all» puts right: a fix of the installation's own runs only by its own button. */
export const fixableTogether = (checks: readonly IMachineCheck[]): IMachineCheck[] =>
  checks.filter((c) => !c.ok && c.fixable && c.source !== 'installation');

const readTexts = (v: unknown): IMachineCheck['texts'] => {
  if (typeof v !== 'object' || v === null) return undefined;
  const out: NonNullable<IMachineCheck['texts']> = {};
  for (const what of ['title', 'description', 'button'] as const) {
    const text = (v as Record<string, unknown>)[what];
    if (typeof text !== 'object' || text === null) continue;
    for (const lang of ['en', 'ru'] as const) {
      const said = (text as Record<string, unknown>)[lang];
      if (typeof said === 'string' && said !== '') out[what] = { ...out[what], [lang]: said };
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
};

const readCheck = (v: unknown): IMachineCheck | null => {
  if (typeof v !== 'object' || v === null) return null;
  const o = v as Record<string, unknown>;
  if (typeof o.id !== 'string' || typeof o.ok !== 'boolean') return null;
  const texts = readTexts(o.texts);
  return {
    id: o.id,
    ok: o.ok,
    title: typeof o.title === 'string' ? o.title : o.id,
    detail: typeof o.detail === 'string' ? o.detail : '',
    fixCommand: typeof o.fix_command === 'string' ? o.fix_command : '',
    fixable: o.fixable === true,
    ...(typeof o.description === 'string' && o.description !== '' && { description: o.description }),
    ...(typeof o.button === 'string' && o.button !== '' && { button: o.button }),
    ...(texts && { texts }),
    ...(o.source === 'installation' && { source: 'installation' as const }),
  };
};

export const readChecks = (v: unknown): IMachineCheck[] | null => {
  if (typeof v !== 'object' || v === null) return null;
  const list = (v as Record<string, unknown>).checks;
  if (!Array.isArray(list)) return null;
  return list.map(readCheck).filter((c): c is IMachineCheck => c !== null);
};

const checksPath = (machine: MachineId, tail = '') =>
  runtimePath(platformPath(`/machine/checks${tail}`), machine);

/** The machine's checks; null when it does not answer (an older runtime has none). */
export const loadMachineChecks = async (machine: MachineId): Promise<IMachineCheck[] | null> => {
  const page = await getPage(checksPath(machine), readChecks, TIMEOUT_MS);
  return 'ok' in page ? page.value : null;
};

/** Basepkg item IDs that the runtime's `install:<id>` fix knows how to install. */
export const BASEPKG_INSTALLABLE_IDS: ReadonlySet<string> = new Set([
  'tmux',
  'git',
  'bash',
  'curl',
  'ssh',
  'python3',
  'unzip',
  'node',
  'ffmpeg',
  'bubblewrap',
  'jq',
  'ripgrep',
  'chrome',
  'libreoffice',
  'voice',
]);

export type InstallResult = { ok: true; checks: IMachineCheck[] } | { ok: false; error: string };

const readInstallAnswer = (v: unknown): InstallResult => {
  const checks = readChecks(v);
  if (checks !== null) return { ok: true, checks };
  if (typeof v === 'object' && v !== null && typeof (v as Record<string, unknown>).error === 'string') {
    return { ok: false, error: (v as Record<string, unknown>).error as string };
  }
  return { ok: false, error: '' };
};

/**
 * Runs the runtime's own fix of a check, then the checks again; the error is the runtime's text. `explicit` says that the
 * person pressed this very check's button: without it the runtime runs no script of the installation.
 */
export const fixMachineCheck = async (
  machine: MachineId,
  id: string,
  explicit = false,
): Promise<InstallResult> => {
  const page = await sendBody(
    'POST',
    checksPath(machine, '/fix'),
    explicit ? { id, explicit } : { id },
    readInstallAnswer,
    // The check itself is looked at again after its fix.
    FIX_TIMEOUT_MS + TIMEOUT_MS * 2,
  );
  if ('ok' in page) return page.value;
  return { ok: false, error: '' };
};

/** Runs a runtime install (`install:claude`, `install:codex`, `install:antigravity`, `install:<basepkg>`). */
export const installMachineItem = (machine: MachineId, id: string): Promise<InstallResult> =>
  fixMachineCheck(machine, id);

/** Maps a failing machine check to the runtime fix/install ID, when one exists. */
export const installActionOfCheck = (c: IMachineCheck): { id: string; kind: 'install' | 'fix' } | null => {
  if (c.ok) return null;
  if (c.fixable) return { id: c.id, kind: 'fix' };
  if (BASEPKG_INSTALLABLE_IDS.has(c.id)) return { id: `install:${c.id}`, kind: 'install' };
  if (c.id === 'agent_cli') return { id: 'install:claude', kind: 'install' };
  if (c.id === 'apps_boundary' && c.fixCommand.includes('bubblewrap')) {
    return { id: 'install:bubblewrap', kind: 'install' };
  }
  return null;
};

/** Extracts the manual shell command when the runtime reports `run on machine: <cmd>`. */
export const extractManualCommand = (error: string): string | null => {
  const prefix = 'run on machine: ';
  const idx = error.indexOf(prefix);
  if (idx < 0) return null;
  const cmd = error.slice(idx + prefix.length).trim();
  return cmd || null;
};

/** What this browser knows about its microphone: a page that is not https gets none, and one may have been refused. */
export const browserChecks = async (): Promise<IMachineCheck[]> => {
  const secure = window.isSecureContext;
  let refused = false;
  try {
    const state = await navigator.permissions?.query({ name: 'microphone' as PermissionName });
    refused = state?.state === 'denied';
  } catch {
    // A browser that does not tell (older Safari, Firefox) is not known to refuse.
  }
  const check = (id: 'https' | 'mic', ok: boolean): IMachineCheck => ({
    id,
    ok,
    title: id,
    detail: '',
    fixCommand: '',
    fixable: false,
  });
  return [check('https', secure), check('mic', !secure || !refused)];
};
