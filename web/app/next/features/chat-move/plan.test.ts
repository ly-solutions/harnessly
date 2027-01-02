import { beforeAll, describe, expect, it } from 'vitest';
import type { IMoveAgent, IMoveSource, IMoveTarget } from '@/next/features/chat-move/api';
import {
  calledOf,
  chatAgentsOf,
  filesPlan,
  filesText,
  findModels,
  moveGroups,
  optionOf,
  placeOf,
  shownModels,
  type TFilesCase,
} from '@/next/features/chat-move/plan';
import { pinLocale } from '@/next/i18n';

beforeAll(() => pinLocale('en'));

const model = (id: string, label = id) => ({ id, label, default: false });
const claude: IMoveAgent = {
  provider: 'claude',
  profile: '',
  short: 'Claude',
  models: [model('fable', 'Fable'), model('opus', 'Opus'), model('claude-opus-5-6', 'Opus 5.6 (disabled)')],
};
const qwen: IMoveAgent = {
  provider: 'claude',
  profile: 'qwen',
  short: 'Qwen',
  models: ['q-a', 'q-b', 'q-c', 'q-d', 'q-e', 'q-f', 'qwen-asr'].map((id) => model(id)),
};
const target = (over: Partial<IMoveTarget> = {}): IMoveTarget => ({
  machineId: 'vm2',
  name: 'build',
  online: true,
  ok: true,
  checks: [],
  filesOk: true,
  changesOk: true,
  agents: [claude, qwen],
  ...over,
});
const source = (over: Partial<IMoveSource> = {}): IMoveSource => ({
  ok: true,
  project: true,
  dirty: false,
  busy: false,
  ...over,
});

describe('the models a chat can go on with', () => {
  it('leaves out what is turned off and what is no chat model', () => {
    const agents = chatAgentsOf(target(), [{ profileId: 'qwen', chatModel: 'qwen-asr' }]);
    expect(agents[0].models.map((m) => m.label)).toEqual(['Fable', 'Opus']);
    expect(agents[1].models.map((m) => m.id)).not.toContain('qwen-asr');
  });

  it('keeps a model of the same name on an account that has no such voice model', () => {
    const agents = chatAgentsOf(target(), [{ profileId: 'other', chatModel: 'qwen-asr' }]);
    expect(agents[1].models.map((m) => m.id)).toContain('qwen-asr');
  });

  it('drops an account left with nothing to chat on', () => {
    const only = target({ agents: [{ ...qwen, models: [model('qwen-asr')] }] });
    expect(chatAgentsOf(only, [{ profileId: 'qwen', chatModel: 'qwen-asr' }])).toEqual([]);
  });

  it('finds the chat’s own model, also by its full id, and puts nothing in its place', () => {
    const agents = chatAgentsOf(target(), null);
    const on = (profile: string | null, id: string | null) =>
      optionOf(agents, { provider: 'claude', profile, id })?.model.id ?? null;
    expect(on(null, 'opus')).toBe('opus');
    expect(on(null, 'claude-opus-5-5')).toBe('opus');
    expect(on(null, 'sonnet')).toBeNull();
    expect(on('kimi', 'opus')).toBeNull();
    expect(on(null, null)).toBe('fable');
  });

  it('shows a long list short, with the model in use among the first', () => {
    const [, group] = moveGroups([claude, qwen], []);
    expect(shownModels(group, null).map((m) => m.id)).toEqual(['q-a', 'q-b', 'q-c', 'q-d']);
    expect(shownModels(group, 'q-f').map((m) => m.id)).toEqual(['q-a', 'q-b', 'q-c', 'q-d', 'q-f']);
  });

  it('searches by the account and the model together', () => {
    const groups = moveGroups([claude, qwen], []);
    expect(findModels(groups, 'claude op')[0].models.map((m) => m.id)).toContain('opus');
    expect(findModels(groups, 'qwen q-b').map((g) => g.models.length)).toEqual([1]);
    expect(findModels(groups, 'nothing')).toEqual([]);
  });

  it('tells one account in two CLIs by the CLI', () => {
    const names = moveGroups([qwen, { ...qwen, provider: 'codex' }], []).map((g) => g.name);
    expect(names).toEqual(['Qwen · Claude Code', 'Qwen · Codex']);
  });
});

describe('what becomes of the files', () => {
  const missing = (code: string) => ({ filesOk: false, checks: [{ id: 'project', ok: false, code }] });
  it.each<
    [TFilesCase, Partial<IMoveSource>, Partial<IMoveTarget>, 'all' | 'none', boolean, boolean, boolean]
  >([
    // why, source, target, wanted, choice, withChanges, withoutFiles
    ['same', {}, {}, 'all', false, false, false],
    ['changes', { dirty: true }, {}, 'all', true, true, false],
    ['commits', {}, { needsBundle: true }, 'all', true, true, false],
    ['left', { dirty: true }, {}, 'none', true, false, true],
    ['oldRuntime', { dirty: true }, { changesOk: false }, 'all', false, false, true],
    ['noRepo', {}, missing('project_missing'), 'all', false, false, true],
    ['noCommit', {}, missing('commit_missing'), 'all', false, false, true],
    ['targetDirty', {}, missing('worktree_dirty'), 'all', false, false, true],
    ['noGit', { project: false }, {}, 'all', false, false, false],
    ['snapshot', { project: false, fromSnapshot: true }, {}, 'all', true, false, false],
    ['left', { project: false, fromSnapshot: true }, {}, 'none', true, false, true],
  ])('%s: %j on %j, wanted %s', (why, from, to, want, choice, withChanges, withoutFiles) => {
    expect(filesPlan(source(from), target(to), want)).toEqual({ why, choice, withChanges, withoutFiles });
    // Every case has a sentence, not a key.
    expect(filesText(why)).not.toContain('next.');
  });
});

describe('how a machine is called', () => {
  it('names the server only where it adds something', () => {
    expect(placeOf({ name: 'build', orgName: 'Acme' }, 'srv-1')).toBe('srv-1, Acme');
    expect(placeOf({ name: 'build', orgName: 'Acme' }, 'Build')).toBe('Acme');
    expect(placeOf({ name: 'build' }, null)).toBe('');
  });

  it('tells two machines of one name by the server', () => {
    expect(calledOf({ name: 'ubuntu' }, 'srv-2', ['ubuntu', 'ubuntu'])).toBe('ubuntu (srv-2)');
    expect(calledOf({ name: 'ubuntu' }, 'srv-2', ['mac', 'ubuntu'])).toBe('ubuntu');
  });
});
