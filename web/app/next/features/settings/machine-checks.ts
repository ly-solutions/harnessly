// «Проверка машины» from the runtime's <platform>/machine/checks: what may quietly not work on the machine (a missing
// program, ~/.local/bin off PATH, a voice model that cannot be downloaded…), each with the command that puts it right;
// and the two things only this browser knows: a page without https gets no microphone, and a microphone it was refused.
import { getPage, sendBody } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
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
}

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

const readCheck = (v: unknown): IMachineCheck | null => {
  if (typeof v !== 'object' || v === null) return null;
  const o = v as Record<string, unknown>;
  if (typeof o.id !== 'string' || typeof o.ok !== 'boolean') return null;
  return {
    id: o.id,
    ok: o.ok,
    title: typeof o.title === 'string' ? o.title : o.id,
    detail: typeof o.detail === 'string' ? o.detail : '',
    fixCommand: typeof o.fix_command === 'string' ? o.fix_command : '',
    fixable: o.fixable === true,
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

/** Runs the runtime's own fix of a check, then the checks again; null when it did not go through. */
export const fixMachineCheck = async (machine: MachineId, id: string): Promise<IMachineCheck[] | null> => {
  const page = await sendBody('POST', checksPath(machine, '/fix'), { id }, readChecks, FIX_TIMEOUT_MS);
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

/** Runs a runtime install (`install:claude`, `install:codex`, `install:antigravity`, `install:<basepkg>`) or check fix. */
export const installMachineItem = async (machine: MachineId, id: string): Promise<InstallResult> => {
  const page = await sendBody('POST', checksPath(machine, '/fix'), { id }, readInstallAnswer, FIX_TIMEOUT_MS);
  if ('ok' in page) return page.value;
  return { ok: false, error: '' };
};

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
