// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import type { MachineId } from '@/next/protocol/v2';
import { runPlan, type IPlanHands, type IRouteAction, type IRoutePlan } from './voice-router';
import { applyPreference, manualSetting, settingFailure } from './control-settings';
import { addAct } from '@/next/features/voice-live/voice-acts';

vi.mock('./control-settings', async (original) => ({
  ...(await original<typeof import('./control-settings')>()),
  applyPreference: vi.fn(),
}));
vi.mock('@/next/features/voice-live/voice-acts', () => ({ addAct: vi.fn(), ACT: {}, updateAct: vi.fn() }));

const hands: IPlanHands = {
  machine: 'm1' as MachineId,
  conv: null,
  folder: null,
  sidebarFolded: false,
  setTheme: vi.fn(),
  toAgent: vi.fn(),
  show: vi.fn(),
  stop: vi.fn(),
  readAloud: vi.fn(),
};
const preference = { do: 'setting', key: 'textSize', value: 'l' };
const plan = (...actions: IRouteAction[]): IRoutePlan => ({ actions, ms: 0, say: 'Готово!' });
beforeEach(() => {
  vi.clearAllMocks();
});

it('announces success only after confirmation', async () => {
  let finish!: (ok: boolean) => void;
  vi.mocked(applyPreference).mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  const pending = runPlan(plan(preference), hands);
  expect(addAct).not.toHaveBeenCalled();
  finish(true);
  expect(await pending).toBe(true);
  expect(addAct).toHaveBeenCalledTimes(1);
});
it('consumes failed settings without a success line or an agent retry', async () => {
  vi.mocked(applyPreference).mockResolvedValueOnce(false).mockRejectedValueOnce(new Error('offline'));
  for (const action of [preference, { do: 'theme', value: 'dark' }]) {
    const p = plan(action);
    expect(await runPlan(p, hands)).toBe(true);
    expect(p.say).toBe(settingFailure);
  }
  expect(hands.toAgent).not.toHaveBeenCalled();
  expect(addAct).not.toHaveBeenCalled();
});
it('never grants access or combines a preference with work', async () => {
  for (const p of [
    plan({ do: 'permit', allow: true }),
    plan(preference, { do: 'agent', text: 'do work' }),
    plan({ do: 'open', page: 'settings' }, { do: 'send', text: 'message' }),
  ]) {
    expect(await runPlan(p, hands)).toBe(true);
    expect(p.say).toBe(manualSetting);
  }
  expect(applyPreference).not.toHaveBeenCalled();
  expect(hands.toAgent).not.toHaveBeenCalled();
});
