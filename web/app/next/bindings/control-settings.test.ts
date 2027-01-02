// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import type { MachineId } from '@/next/protocol/v2';
import { applyPreference } from './control-settings';

const f = vi.hoisted(() => ({
  patch: vi.fn(),
  current: vi.fn(),
  load: vi.fn(),
  save: vi.fn(),
}));
vi.mock('@/next/stores/me', () => ({ patchSettings: f.patch, meStore: { get: f.current } }));
vi.mock('@/next/features/voice-live/api', () => ({
  loadVoiceState: f.load,
  saveVoiceSettings: f.save,
  settingsOf: () => ({ model: 'original' }),
}));
const machine = 'm1' as MachineId;
const change = (key: string, value: string) => applyPreference({ do: 'setting', key, value }, machine);
beforeEach(() => {
  vi.resetAllMocks();
});
it('requires accepted settings and matching current state', async () => {
  const me = { settings: { textSize: 'l' } };
  f.current.mockReturnValue({ k: 'ready', me });
  f.patch
    .mockResolvedValueOnce({ r: 'refused', code: 'conflict' })
    .mockResolvedValueOnce({ r: 'accepted', me: { settings: { textSize: 'm' } } })
    .mockResolvedValue({ r: 'accepted', me });
  expect(await change('textSize', 'l')).toBe(false);
  expect(await change('textSize', 'l')).toBe(false);
  expect(await change('textSize', 'l')).toBe(true);
  f.current.mockReturnValue({ k: 'ready', me: { settings: { textSize: 's' } } });
  expect(await change('textSize', 'l')).toBe(false);
  expect(f.patch).toHaveBeenCalledWith({ textSize: 'l' });
});
it('selects only a unique voice from this machine and verifies its answer', async () => {
  f.load.mockResolvedValue({ ready: true, voices: ['Alloy', 'Echo'] });
  expect(await change('voice', 'unknown')).toBe(false);
  expect(f.save).not.toHaveBeenCalled();
  f.save.mockResolvedValueOnce({ voice: 'Echo' }).mockResolvedValueOnce({ voice: 'Alloy' });
  expect(await change('voice', 'alloy')).toBe(false);
  expect(await change('voice', 'alloy')).toBe(true);
  expect(f.save).toHaveBeenCalledWith(machine, { model: 'original', voice: 'Alloy' });
});
it.each([
  ['enterSends', 'maybe'],
  ['textSize', 'xl'],
  ['dayStartHour', '24'],
  ['dayStartHour', '-1'],
  ['voice', '$(command)'],
  ['voiceMascot', 'other'],
  ['sendImmediately', 'on'],
  ['keys', 'on'],
  ['notificationSound', 'yes'],
  ['microphone', 'on'],
  ['permissions', 'always'],
  ['system', 'on'],
  ['shell', 'echo'],
  ['__proto__', 'on'],
  ['providerAccounts', 'auto'],
  ['prefs', 'on'],
])('rejects %s=%s before any write', async (key, value) => {
  expect(await change(key, value)).toBe(false);
  expect(f.patch).not.toHaveBeenCalled();
  expect(f.load).not.toHaveBeenCalled();
});
it('uses the live notification and feed stores, leaving system permission unchanged', async () => {
  const { notifySnapshot } = await import('@/next/stores/notices');
  const { feedKindsSnapshot } = await import('@/next/stores/feed-kinds');
  const original = notifySnapshot();
  const feed = feedKindsSnapshot();
  expect(await change('notificationSound', 'off')).toBe(true);
  expect(notifySnapshot()).toEqual({ ...original, sound: false });
  expect(await change('preview', 'off')).toBe(true);
  expect(feedKindsSnapshot()).toEqual({ ...feed, preview: false });
  expect(f.patch).not.toHaveBeenCalled();
});
