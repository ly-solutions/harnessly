import { describe, expect, it } from 'vitest';
import type { IModelChoice, IRoutine } from './api';
import {
  modeOf,
  modelKey,
  modelText,
  tr,
  modelPatch,
  modelsOf,
  moveChoice,
  runKind,
  safeHref,
  statusOf,
} from './presentation';

const rule: IRoutine = {
  id: 'r',
  name: 'Digest',
  enabled: true,
  model: 'sonnet',
  createdAt: '2026-03-01T10:00:00Z',
  updatedAt: '2026-03-01T11:00:00.123Z',
  promptTemplate: 'Digest',
  routine: { delivery: {} },
  trigger: { schedule: { cron: '0 9 * * *' } },
  next: [],
  last: [],
  stats: { runs: 0, ok: 0, quiet: 0, failed: 0 },
};
const first: IModelChoice = { provider: 'codex', model: 'a', effort: 'high' };
const second: IModelChoice = { ...first, effort: 'low' };
const third: IModelChoice = { provider: 'qwen', model: 'b' };

describe('automation model priority', () => {
  it('keeps effort and provider when moving entries in either direction', () => {
    const models = [first, second, third];
    expect(modelKey(first)).not.toEqual(modelKey(second));
    expect(moveChoice(models, 2, 0)).toEqual([third, first, second]);
    expect(moveChoice(models, 0, 2)).toEqual([second, third, first]);
    expect(moveChoice(models, 0, -1)).toBe(models);
    expect(moveChoice(models, 2, 3)).toBe(models);
    expect(models).toEqual([first, second, third]);
  });
  it('sends an explicit empty or strict chain with the original revision', () => {
    expect(modelPatch(rule, [], true)).toEqual({ modelChain: [], expectedUpdatedAt: rule.updatedAt });
    expect(modelPatch(rule, [first], true)).toEqual({
      modelChain: [first],
      expectedUpdatedAt: rule.updatedAt,
    });
    expect(modelsOf({ ...rule, routine: { delivery: {}, modelChain: [] } })).toEqual([]);
  });
  it('retains the scalar contract for legacy machines and chat continuations', () => {
    expect(modelsOf(rule)).toEqual([{ provider: 'claude', model: 'sonnet' }]);
    expect(modelPatch(rule, [], false)).toEqual({ model: 'default' });
    const legacy = { ...rule, routine: { delivery: {}, context: 'continue' } };
    expect(modeOf(legacy)).toBe('persistent');
    expect(modelPatch(legacy, modelsOf(rule), true)).toEqual({
      model: 'sonnet',
      expectedUpdatedAt: rule.updatedAt,
    });
  });
  it('does not infer script-only execution from an agent precondition', () => {
    expect(modeOf({ ...rule, routine: { delivery: {}, gateJs: 'return false' } })).toBe('fresh');
    expect(
      modeOf({
        ...rule,
        routine: {
          delivery: {},
          workflow: { version: 1, execution: 'script', steps: [], description: 'Check' },
        },
      }),
    ).toBe('script');
  });
});
describe('history', () => {
  it('distinguishes no change, skipped runs, and worker retries', () => {
    expect(runKind({ status: 'done', outcome: 'quiet' })).toBe('quiet');
    expect(runKind({ status: 'skipped', outcome: 'quiet' })).toBe('skipped');
    expect(runKind({ status: 'running', workerStatus: 'retry_wait' })).toBe('queued');
    expect(runKind({ status: 'dispatched' })).toBe('running');
    expect(runKind({ status: 'done' })).toBe('ok');
  });
  it('blocks a duplicate after uncertain delivery and ignores an older run while refreshing', () => {
    const run = {
      id: 'a',
      ruleId: 'r',
      fingerprint: 'event',
      createdAt: rule.createdAt,
      status: 'failed',
      errorCode: 'delivery_unknown',
    };
    expect(statusOf(rule, run).review).toBe(true);
    const updated = { ...rule, last: [{ id: 'b', status: 'running', at: rule.updatedAt }] };
    expect(statusOf(updated, run)).toMatchObject({ busy: true, review: false });
  });
});
describe('report links', () => {
  it('allows only web links without embedded credentials', () => {
    expect(safeHref('https://example.com/doc?id=17')).toBe('https://example.com/doc?id=17');
    for (const candidate of [
      'javascript:alert(1)',
      'data:text/html,test',
      'file:///tmp/test',
      '//example.com',
      'https://a:b@example.com',
      'https://x\\@example.com',
    ])
      expect(safeHref(candidate)).toBeUndefined();
  });
});

it('does not present a legacy default as the assigned workflow model', () => {
  const workflow = { version: 1 as const, description: 'test', steps: [] };
  expect(modelText({ ...rule, model: 'auto', routine: { delivery: {}, workflow } }, 'sonnet')).toBe(
    tr('auto'),
  );
});
